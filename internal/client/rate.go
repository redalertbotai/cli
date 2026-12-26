package client

import (
	"context"
	"sync"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// rateLimitError marks an HTTP 429 response. It is never retried by
// doWithRetry: the submission loop honours wait within the MaxRateWait budget,
// while quota exhaustion is terminal. wait is the server-suggested delay (zero
// when absent), limit is the X-RateLimit-Limit value (zero when absent, kept
// only for DEBUG diagnostics and never applied as a concurrency limit) and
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

// submissionGate bounds in-flight submissions for one RunBatches call and, once a
// non-quota 429 is seen, switches into a single-flight pacing mode that allows at
// most one submission per learned window. It is safe for concurrent use. Waits
// use the injected Clock and Sleeper, so tests advance fake time instead of
// blocking, and no wait is ever charged to a batch budget here: the per-batch
// MaxRateWait budget lives in submitWithGate.
type submissionGate struct {
	mu             sync.Mutex
	limit          int           // configured concurrency before pacing
	inFlight       int           // submissions currently holding a slot
	pacing         bool          // true after the first non-quota 429
	pacingInterval time.Duration // learned window between paced submissions (min 1s)
	nextSubmitAt   time.Time     // earliest instant the next paced submission may start
	changed        chan struct{} // closed and recreated on every state change
	clock          domain.Clock
	sleeper        domain.Sleeper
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

// acquire claims a submission slot and returns nil, or returns ctx.Err() when the
// context is done first. It never touches a rate budget.
//
// Before the first 429 it grants a slot while fewer than limit are in flight.
// In pacing mode it waits (outside the lock, via the Sleeper) until nextSubmitAt,
// then grants a single slot when no other submission is in flight and reserves
// the next window, so workers cannot stampede the server. A granted paced slot is
// single-flight: the next submission waits for both release and the next window.
func (g *submissionGate) acquire(ctx context.Context) error {
	for {
		g.mu.Lock()
		now := g.clock.Now()
		if g.pacing {
			if now.Before(g.nextSubmitAt) {
				wait := g.nextSubmitAt.Sub(now)
				g.mu.Unlock()
				if err := g.sleeper.Sleep(ctx, wait); err != nil {
					return err
				}
				continue
			}
			if g.inFlight == 0 {
				g.inFlight++
				g.nextSubmitAt = now.Add(g.pacingInterval)
				g.mu.Unlock()
				return nil
			}
		} else if g.inFlight < g.limit {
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

// onRateLimited records a non-quota 429 and switches the gate into pacing mode.
// The wait is raised to 1s when non-positive (the caller already resolved the
// server hint through rateLimitWait). The first 429 starts pacing with that wait
// as the interval and nextSubmitAt; later 429s never shorten either the interval
// or the next submission time. limit is never changed here.
func (g *submissionGate) onRateLimited(wait time.Duration) {
	if wait <= 0 {
		wait = time.Second
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	until := g.clock.Now().Add(wait)
	if !g.pacing {
		g.pacing = true
		g.pacingInterval = wait
		g.nextSubmitAt = until
	} else {
		if wait > g.pacingInterval {
			g.pacingInterval = wait
		}
		if until.After(g.nextSubmitAt) {
			g.nextSubmitAt = until
		}
	}
	g.notifyLocked()
}

// pacingActive reports whether the gate is currently in single-flight pacing
// mode. It is a read-only helper for callers that want to emit a progress event
// once a paced window released; it never changes pacing state.
func (g *submissionGate) pacingActive() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pacing
}

// notifyLocked wakes every waiter by closing the change channel and replacing it.
// The caller must hold g.mu.
func (g *submissionGate) notifyLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// rateBudget tracks the cumulative own rate-limit wait of one batch against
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
