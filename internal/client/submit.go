package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

const (
	// defaultMaxPayloadChars is the local ceiling used when RequestMeta does not set one.
	defaultMaxPayloadChars = 500000
	// defaultPollAfter is used when the 202 response has no valid pollAfterMs.
	defaultPollAfter = 2 * time.Second
	// minPollAfter is the safety floor for the first poll interval.
	minPollAfter = 500 * time.Millisecond

	analysesPath = "v1/cli/analyses"
)

// Submit serializes batch with meta and sends it to POST /v1/cli/analyses.
//
// The encoded body is checked against meta.MaxPayloadChars after json.Marshal
// and before any network call. An oversized body returns a
// *domain.PayloadTooLargeError with Local set to true. Submit does not retry:
// retries belong to the worker pool.
func (c *Client) Submit(ctx context.Context, batch domain.AnalysisBatch, meta RequestMeta) (domain.SubmissionAck, error) {
	maxChars := meta.MaxPayloadChars
	if maxChars <= 0 {
		maxChars = defaultMaxPayloadChars
	}

	body, err := json.Marshal(requestFrom(batch, meta))
	if err != nil {
		return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: encode payload: %w", batch.Index, err)
	}
	if len(body) > maxChars {
		return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: %w", batch.Index,
			&domain.PayloadTooLargeError{Local: true, MaxPayloadChars: maxChars})
	}

	req, err := c.newRequest(ctx, http.MethodPost, analysesPath, body)
	if err != nil {
		return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: %w", batch.Index, err)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: %w", batch.Index, ctxErr)
		}
		// Transport failures (timeouts, resets, refused connections) are retryable.
		return domain.SubmissionAck{}, &retryableError{
			err: fmt.Errorf("submit analysis batch %d: transport: %w", batch.Index, err),
		}
	}
	defer drainAndClose(resp)

	op := fmt.Sprintf("submit analysis batch %d", batch.Index)
	if resp.StatusCode != http.StatusAccepted {
		return domain.SubmissionAck{}, classifyStatus(resp, op, c.opts.Clock.Now())
	}

	var wire acceptedWire
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&wire); err != nil {
		return domain.SubmissionAck{}, fmt.Errorf("%s: decode accepted response: %w", op, err)
	}
	if wire.AnalysisUUID == "" {
		return domain.SubmissionAck{}, fmt.Errorf("%s: accepted response has no analysisUuid", op)
	}
	return domain.SubmissionAck{
		AnalysisUUID: wire.AnalysisUUID,
		Status:       wire.Status,
		StatusURL:    wire.StatusURL,
		Replayed:     wire.Replayed,
		PollAfter:    pollAfterFrom(wire.PollAfterMs),
	}, nil
}

// pollAfterFrom converts the raw pollAfterMs value into the first poll delay.
// A missing, non-integer or non-positive value selects defaultPollAfter. Valid
// values below minPollAfter are raised to minPollAfter.
func pollAfterFrom(raw json.RawMessage) time.Duration {
	if len(raw) == 0 {
		return defaultPollAfter
	}
	var ms int64
	if err := json.Unmarshal(raw, &ms); err != nil || ms <= 0 {
		return defaultPollAfter
	}
	if ms > math.MaxInt64/int64(time.Millisecond) {
		return defaultPollAfter
	}
	d := time.Duration(ms) * time.Millisecond
	if d < minPollAfter {
		return minPollAfter
	}
	return d
}

// drainAndClose discards a bounded part of the body and closes it, so the
// connection can be reused.
func drainAndClose(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	_ = resp.Body.Close()
}
