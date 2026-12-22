package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// pollSchedule is the delay between polls after the first one. The first delay
// is the server-suggested PollAfter. The last entry repeats once the schedule is
// exhausted.
var pollSchedule = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

// analysisUUIDPattern accepts only the characters a server-issued analysis UUID
// can contain. It keeps the value safe to place in a URL path.
var analysisUUIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

// Analysis status values of AnalysisResponse.status that are not terminal.
const (
	statusQueued     = "QUEUED"
	statusProcessing = "PROCESSING"
	statusCompleted  = "COMPLETED"
)

// Poll waits for the analysis of ack to reach a terminal state and returns its
// normalized result. The first wait is ack.PollAfter; later waits follow
// pollSchedule. The whole poll is bounded by Options.PollTimeout, measured from
// the start of this call on the injected Clock.
//
// Terminal outcomes:
//   - COMPLETED returns the BatchResult, with Findings converted from items and
//     Dependencies converted from dependencies (an absent list yields []).
//   - FAILED returns a *domain.BatchFailedError, which matches domain.ErrBatchFailed.
//   - LLM_OVERRIDE_REJECTED, as status or as HTTP 422 with that code, returns
//     domain.ErrLLMOverrideRejected.
//   - Exceeding the deadline returns domain.ErrPollTimeout.
//
// Each status fetch is wrapped in doWithRetry, so transient 429, 5xx and
// transport errors are retried within the same deadline. Cancelling ctx stops
// the wait at once and returns the context error. BatchIndex is left zero; the
// caller sets it.
func (c *Client) Poll(ctx context.Context, ack domain.SubmissionAck) (domain.BatchResult, error) {
	uuid := ack.AnalysisUUID
	if !analysisUUIDPattern.MatchString(uuid) {
		return domain.BatchResult{}, fmt.Errorf("poll analysis: invalid analysis identifier")
	}

	deadline := c.opts.Clock.Now().Add(c.opts.PollTimeout)
	wait := pollInitialWait(ack.PollAfter)
	for step := 0; ; step++ {
		if err := ctx.Err(); err != nil {
			return domain.BatchResult{}, fmt.Errorf("poll analysis %s: %w", uuid, err)
		}
		if c.opts.Clock.Now().After(deadline) {
			return domain.BatchResult{}, fmt.Errorf("analysis %s: %w", uuid, domain.ErrPollTimeout)
		}
		if err := c.opts.Sleeper.Sleep(ctx, wait); err != nil {
			return domain.BatchResult{}, fmt.Errorf("poll analysis %s: wait aborted: %w", uuid, err)
		}

		result, done, err := c.fetchAnalysis(ctx, uuid)
		if err != nil {
			return domain.BatchResult{}, err
		}
		if done {
			return result, nil
		}
		wait = pollScheduleAt(step)
	}
}

// fetchAnalysis performs one status fetch with retries. It reports done=true
// with the result when the analysis is COMPLETED, and done=false while it is
// still QUEUED or PROCESSING.
func (c *Client) fetchAnalysis(ctx context.Context, uuid string) (domain.BatchResult, bool, error) {
	var wire analysisWire
	err := c.doWithRetry(ctx, func() error {
		return c.getAnalysis(ctx, uuid, &wire)
	})
	if err != nil {
		return domain.BatchResult{}, false, fmt.Errorf("poll analysis %s: %w", uuid, err)
	}

	if err := analysisStatusError(wire); err != nil {
		return domain.BatchResult{}, false, err
	}
	switch wire.Status {
	case statusCompleted:
		return domain.BatchResult{
			AnalysisUUID: uuid,
			Status:       wire.Status,
			Duration:     time.Duration(wire.DurationMs) * time.Millisecond,
			Findings:     findingsFromWire(wire.Items),
			Dependencies: dependenciesFromWire(wire.Dependencies),
		}, true, nil
	case statusQueued, statusProcessing:
		return domain.BatchResult{}, false, nil
	default:
		// Unknown non-terminal states keep polling until the deadline.
		return domain.BatchResult{}, false, nil
	}
}

// getAnalysis issues one GET /v1/cli/analyses/{uuid} and decodes a 200 body
// into out. Other statuses are classified like the POST responses, so a 422
// with code LLM_OVERRIDE_REJECTED maps to domain.ErrLLMOverrideRejected.
func (c *Client) getAnalysis(ctx context.Context, uuid string, out *analysisWire) error {
	op := "poll analysis " + uuid
	req, err := c.newRequest(ctx, http.MethodGet, analysesPath+"/"+uuid, nil, "")
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("%s: %w", op, ctxErr)
		}
		return &retryableError{err: fmt.Errorf("%s: transport: %w", op, err)}
	}
	defer drainAndClose(resp)

	if resp.StatusCode != http.StatusOK {
		return classifyStatus(resp, op, c.opts.Clock.Now())
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("%s: decode analysis response: %w", op, err)
	}
	return nil
}

// pollInitialWait returns the first poll delay: the server suggestion, or the
// default when it is unset, with the minimum floor applied.
func pollInitialWait(pollAfter time.Duration) time.Duration {
	if pollAfter <= 0 {
		return defaultPollAfter
	}
	if pollAfter < minPollAfter {
		return minPollAfter
	}
	return pollAfter
}

// pollScheduleAt returns the delay that follows the step-th non-terminal poll.
// Steps past the end of pollSchedule reuse its last entry.
func pollScheduleAt(step int) time.Duration {
	if step >= len(pollSchedule) {
		return pollSchedule[len(pollSchedule)-1]
	}
	return pollSchedule[step]
}
