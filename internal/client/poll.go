package client

import (
	"context"
	"encoding/json"
	"errors"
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
// The deadline is per phase: the queue phase starts at call time, and the
// processing phase gets one fresh PollTimeout budget on the first PROCESSING
// response. Each sleep is truncated to the remaining phase budget, and a fetch
// is never started once the phase deadline has been reached. Each status fetch
// is wrapped in doWithRetryUntil, so 5xx/transport retry waits are also bounded
// by the phase deadline; a 429 on the status fetch is terminal (RATE_LIMITED) as
// documented in the tech spec. Cancelling ctx stops the wait at once and returns
// the context error. BatchIndex is left zero; the caller sets it.
func (c *Client) Poll(ctx context.Context, ack domain.SubmissionAck) (domain.BatchResult, error) {
	uuid := ack.AnalysisUUID
	if !analysisUUIDPattern.MatchString(uuid) {
		return domain.BatchResult{}, fmt.Errorf("poll analysis: invalid analysis identifier")
	}

	// The queue phase is bounded from the start of the poll. The processing
	// phase gets its own budget, set once on the first PROCESSING response.
	phase := pollPhaseQueue
	deadline := c.opts.Clock.Now().Add(c.opts.PollTimeout)
	wait := pollInitialWait(ack.PollAfter)
	for step := 0; ; step++ {
		if err := ctx.Err(); err != nil {
			return domain.BatchResult{}, fmt.Errorf("poll analysis %s: %w", uuid, err)
		}
		now := c.opts.Clock.Now()
		if !now.Before(deadline) {
			return domain.BatchResult{}, fmt.Errorf("analysis %s (%s phase): %w", uuid, phase, domain.ErrPollTimeout)
		}
		sleep := wait
		if remaining := deadline.Sub(now); sleep > remaining {
			sleep = remaining
		}
		if err := c.opts.Sleeper.Sleep(ctx, sleep); err != nil {
			return domain.BatchResult{}, fmt.Errorf("poll analysis %s: wait aborted: %w", uuid, err)
		}
		// A sleep truncated to the remaining budget can end exactly at the
		// deadline; never issue a fetch past it.
		if !c.opts.Clock.Now().Before(deadline) {
			return domain.BatchResult{}, fmt.Errorf("analysis %s (%s phase): %w", uuid, phase, domain.ErrPollTimeout)
		}

		result, status, err := c.fetchAnalysis(ctx, uuid, deadline)
		if err != nil {
			if errors.Is(err, domain.ErrPollTimeout) {
				return domain.BatchResult{}, fmt.Errorf("analysis %s (%s phase): %w", uuid, phase, domain.ErrPollTimeout)
			}
			return domain.BatchResult{}, err
		}
		if status == statusCompleted {
			return result, nil
		}
		if status == statusProcessing && phase == pollPhaseQueue {
			phase = pollPhaseProcessing
			deadline = c.opts.Clock.Now().Add(c.opts.PollTimeout)
		}
		wait = pollScheduleAt(step)
	}
}

// Poll phases used for deadlines and error messages.
const (
	pollPhaseQueue      = "queue"
	pollPhaseProcessing = "processing"
)

// fetchAnalysis performs one status fetch with retries bounded by the phase
// deadline. It returns the result and status COMPLETED when the analysis is
// done; otherwise it returns the non-terminal status (QUEUED, PROCESSING or
// unknown) so the caller can advance its poll phase.
func (c *Client) fetchAnalysis(ctx context.Context, uuid string, deadline time.Time) (domain.BatchResult, string, error) {
	var wire analysisWire
	err := c.doWithRetryUntil(ctx, deadline, func() error {
		return c.getAnalysis(ctx, uuid, &wire)
	})
	if err != nil {
		return domain.BatchResult{}, "", fmt.Errorf("poll analysis %s: %w", uuid, err)
	}

	if err := analysisStatusError(wire); err != nil {
		return domain.BatchResult{}, "", err
	}
	if wire.Status == statusCompleted {
		return domain.BatchResult{
			AnalysisUUID:     uuid,
			Status:           wire.Status,
			Duration:         time.Duration(wire.DurationMs) * time.Millisecond,
			Findings:         findingsFromWire(wire.Items, c.logger()),
			Dependencies:     dependenciesFromWire(wire.Dependencies, c.logger()),
			AnalysisCoverage: coverageFromWire(wire.AnalysisCoverage),
		}, statusCompleted, nil
	}
	// Non-terminal states (QUEUED, PROCESSING or unknown) keep polling.
	return domain.BatchResult{}, wire.Status, nil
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
