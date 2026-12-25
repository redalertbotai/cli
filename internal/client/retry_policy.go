package client

import (
	"context"
	"errors"

	"github.com/redalertbotai/cli/internal/domain"
)

// isRetryableSubmissionError reports whether a submission failure that never
// produced an analysisUuid may be retried in a later round. Transient rate
// limits (HTTP 429 that is not quota) and retryable transport/5xx failures are
// retryable. Quota exhaustion, rejected batches, oversized payloads,
// authorization and tenant errors, and process-level cancellation or deadlines
// are terminal.
func isRetryableSubmissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, domain.ErrQuotaExceeded) ||
		errors.Is(err, domain.ErrBatchRejected) ||
		errors.Is(err, domain.ErrPayloadTooLarge) ||
		errors.Is(err, domain.ErrUnauthorized) ||
		errors.Is(err, domain.ErrTenantSuspended) {
		return false
	}
	if errors.Is(err, domain.ErrRateLimited) {
		return true
	}
	// submitPrepared only wraps transport/5xx failures in retryableError after
	// checking that the parent context is still alive. Therefore a retryableError
	// that wraps context.DeadlineExceeded is a transport timeout and is retryable,
	// while a bare process-level deadline/cancellation is terminal.
	if retryable, _ := isRetryable(err); retryable {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return false
}
