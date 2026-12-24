package client

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// rateLimitError marks an HTTP 429 response. It is never retried by
// doWithRetry: the submission loop honours wait within the MaxRateWait budget,
// while quota exhaustion is terminal. wait is the server-suggested delay (zero
// when absent), limit is the X-RateLimit-Limit value (zero when absent) and
// quota is true when the backend reports the tenant quota as exhausted.
// Headers and response bodies are never stored here or logged.
type rateLimitError struct {
	err   error
	wait  time.Duration
	limit int
	quota bool
	code  string
}

// Error implements error.
func (e *rateLimitError) Error() string { return e.err.Error() }

// Unwrap maps the error to the matching domain sentinel: ErrQuotaExceeded for
// quota exhaustion and ErrRateLimited otherwise.
func (e *rateLimitError) Unwrap() error {
	if e.quota {
		return domain.ErrQuotaExceeded
	}
	return domain.ErrRateLimited
}

// quotaExceededCode is the backend code for an exhausted tenant analysis quota.
const quotaExceededCode = "PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"

// submissionGate bounds in-flight submissions for one RunBatches call and holds
// the cooldown shared by every worker after a rate-limit response. It is safe
// for concurrent use. Waits use the injected Clock and Sleeper, so tests advance
// fake time instead of blocking.
type submissionGate struct {
	mu            sync.Mutex
	limit         int
	inFlight      int
	cooldownUntil time.Time
	changed       chan struct{} // closed and recreated on every state change
	clock         domain.Clock
	sleeper       domain.Sleeper
}

// newSubmissionGate returns a gate with limit slots and the injected time ports.
// limit <= 0 is raised to 1 so a run can always make progress.
func newSubmissionGate(limit int, clock domain.Clock, sleeper domain.Sleeper) *submissionGate {
	if limit <= 0 {
		limit = 1
	}
	return &submissionGate{
		limit:   limit,
		changed: make(chan struct{}),
		clock:   clock,
		sleeper: sleeper,
	}
}

// acquire waits for the shared cooldown to end and for a free slot, then claims
// one slot. It returns ctx.Err() when the context is done first. The cooldown
// sleep happens outside the lock.
//
// When budget is non-nil, a shared cooldown that does not fit the batch's
// remaining MaxRateWait fails immediately with domain.ErrRateLimited, and a
// granted cooldown wait is charged to that batch once the sleep returns. This
// keeps --max-rate-wait a true per-batch bound even when the cooldown was set by
// another worker.
func (g *submissionGate) acquire(ctx context.Context, budget *rateBudget) error {
	for {
		g.mu.Lock()
		now := g.clock.Now()
		if now.Before(g.cooldownUntil) {
			remaining := g.cooldownUntil.Sub(now)
			if budget != nil && !budget.afford(remaining) {
				g.mu.Unlock()
				return fmt.Errorf("shared rate-limit cooldown of %s exceeds the batch wait budget: %w", remaining, domain.ErrRateLimited)
			}
			g.mu.Unlock()
			if err := g.sleeper.Sleep(ctx, remaining); err != nil {
				return err
			}
			if budget != nil {
				budget.spend(remaining)
			}
			continue
		}
		if g.inFlight < g.limit {
			g.inFlight++
			g.mu.Unlock()
			return nil
		}
		wake := g.changed
		g.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		}
	}
}

// release frees the slot claimed by acquire and wakes waiting workers.
func (g *submissionGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inFlight > 0 {
		g.inFlight--
	}
	g.notifyLocked()
}

// onRateLimited records a rate-limit response: the shared cooldown extends to
// now+wait when that is later than the current one, and the concurrency limit
// shrinks to headerLimit when the header is valid and smaller. Limits never
// grow back during a run.
func (g *submissionGate) onRateLimited(wait time.Duration, headerLimit int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if wait > 0 {
		until := g.clock.Now().Add(wait)
		if until.After(g.cooldownUntil) {
			g.cooldownUntil = until
		}
	}
	if headerLimit > 0 && headerLimit < g.limit {
		g.limit = headerLimit
	}
	g.notifyLocked()
}

// notifyLocked wakes every waiter by closing the change channel and replacing it.
// The caller must hold g.mu.
func (g *submissionGate) notifyLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// rateBudget tracks the cumulative rate-limit wait of one batch against
// Options.MaxRateWait. It is used by a single goroutine and needs no lock.
type rateBudget struct {
	max   time.Duration
	spent time.Duration
}

// afford reports whether wait fits in the remaining budget. It never mutates
// the budget; callers charge the actual wait with spend once it was paid.
func (b *rateBudget) afford(wait time.Duration) bool {
	return b.spent+wait <= b.max
}

// spend charges a wait that was actually paid to the budget.
func (b *rateBudget) spend(wait time.Duration) {
	b.spent += wait
}

// rateLimitWait resolves the delay to honour for a rate-limited response. It
// returns the server hint or 1s when there is none; the caller decides whether
// the budget allows it.
func rateLimitWait(rl *rateLimitError) time.Duration {
	if rl.wait > 0 {
		return rl.wait
	}
	return time.Second
}
