package client

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

const (
	// retryBaseDelay is the first backoff step; each attempt doubles it.
	retryBaseDelay = 500 * time.Millisecond
	// retryJitter bounds the random addition to each backoff step.
	retryJitter = 250 * time.Millisecond
)

// doWithRetry runs fn until it succeeds, fails with a terminal error, the
// attempt budget is spent, or ctx is cancelled. Only errors classified by
// isRetryable (5xx and transport failures) are retried. HTTP 429 is terminal
// here: rate limits are handled by the submission loop within MaxRateWait.
//
// Options.MaxRetries is the total number of attempts, the initial call included.
// Waits go through the injected Sleeper, so tests advance a fake clock instead of
// sleeping. A 503 with a Retry-After hint waits for the hint, capped at
// Options.MaxRetryWait; every other retry uses exponential backoff with jitter.
//
// Terminal errors are returned unchanged so errors.Is and errors.As still match
// the sentinels. Errors are never retried after the context is cancelled.
func (c *Client) doWithRetry(ctx context.Context, fn func() error) error {
	attempts := c.opts.MaxRetries
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("request cancelled before attempt %d: %w", attempt+1, err)
		}
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		retryable, hint := isRetryable(lastErr)
		if !retryable {
			return lastErr
		}
		if attempt == attempts-1 {
			break
		}
		if err := c.opts.Sleeper.Sleep(ctx, c.retryWait(hint, attempt)); err != nil {
			return fmt.Errorf("retry wait aborted after attempt %d: %w", attempt+1, err)
		}
	}
	return fmt.Errorf("giving up after %d attempts: %w", attempts, lastErr)
}

// retryWait returns how long to wait before retry number attempt+1. hint is the
// Retry-After value of the failed attempt, or zero when the server sent none.
// The result never exceeds Options.MaxRetryWait.
func (c *Client) retryWait(hint time.Duration, attempt int) time.Duration {
	limit := c.opts.MaxRetryWait
	if hint > 0 {
		if hint > limit {
			return limit
		}
		return hint
	}
	backoff := retryBaseDelay
	for i := 0; i < attempt && backoff < limit; i++ {
		backoff *= 2
	}
	backoff += rand.N(retryJitter)
	if backoff > limit {
		return limit
	}
	return backoff
}

// doWithRetryUntil is doWithRetry bounded by a phase deadline measured on the
// injected Clock. It never starts an attempt at or after the deadline and never
// sleeps past it; reaching the deadline returns domain.ErrPollTimeout.
func (c *Client) doWithRetryUntil(ctx context.Context, deadline time.Time, fn func() error) error {
	attempts := c.opts.MaxRetries
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("request cancelled before attempt %d: %w", attempt+1, err)
		}
		if !c.opts.Clock.Now().Before(deadline) {
			return fmt.Errorf("retry deadline reached before attempt %d: %w", attempt+1, domain.ErrPollTimeout)
		}
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		retryable, hint := isRetryable(lastErr)
		if !retryable {
			return lastErr
		}
		if attempt == attempts-1 {
			break
		}
		wait := c.retryWait(hint, attempt)
		remaining := deadline.Sub(c.opts.Clock.Now())
		if remaining <= 0 {
			return fmt.Errorf("retry deadline reached after attempt %d: %w", attempt+1, domain.ErrPollTimeout)
		}
		if wait > remaining {
			wait = remaining
		}
		if err := c.opts.Sleeper.Sleep(ctx, wait); err != nil {
			if !c.opts.Clock.Now().Before(deadline) {
				return fmt.Errorf("retry deadline reached during wait: %w", domain.ErrPollTimeout)
			}
			return fmt.Errorf("retry wait aborted after attempt %d: %w", attempt+1, err)
		}
	}
	return fmt.Errorf("giving up after %d attempts: %w", attempts, lastErr)
}
