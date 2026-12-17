package client

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

const testBaseURL = "https://api.redalertbot.ai"

// fakeClock is a domain.Clock whose time only moves through Advance.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeSleeper is a domain.Sleeper that records each requested duration and
// advances its clock instead of blocking.
type fakeSleeper struct {
	mu        sync.Mutex
	clock     *fakeClock
	durations []time.Duration
}

func (s *fakeSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.durations = append(s.durations, d)
	if s.clock != nil {
		s.clock.Advance(d)
	}
	return nil
}

func (s *fakeSleeper) recorded() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.durations...)
}

// newTimedClient builds a Client with injected fake time and the given doer.
func newTimedClient(t *testing.T, baseURL string, doer HTTPDoer, clk *fakeClock, slp *fakeSleeper, opts Options) *Client {
	t.Helper()
	opts.HTTPDoer = doer
	opts.Clock = clk
	opts.Sleeper = slp
	return New(mustURL(t, baseURL), testAPIKey, "red-alert-bot-cli-test", opts)
}

func TestDoWithRetryRetriesTransientThenSucceeds(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{})

	calls := 0
	err := c.doWithRetry(context.Background(), func() error {
		calls++
		if calls < 3 {
			return &retryableError{err: errors.New("transient")}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("doWithRetry() error = %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	if got := len(slp.recorded()); got != 2 {
		t.Fatalf("sleeps = %d, want 2", got)
	}
}

func TestDoWithRetryHonorsRetryAfter(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{})

	calls := 0
	err := c.doWithRetry(context.Background(), func() error {
		calls++
		if calls == 1 {
			return &retryableError{err: errors.New("429"), retryAfter: 7 * time.Second}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("doWithRetry() error = %v", err)
	}
	got := slp.recorded()
	if len(got) != 1 || got[0] != 7*time.Second {
		t.Fatalf("sleeps = %v, want [7s]", got)
	}
}

func TestDoWithRetryCapsRetryAfterAtMaxRetryWait(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{MaxRetryWait: 60 * time.Second})

	calls := 0
	err := c.doWithRetry(context.Background(), func() error {
		calls++
		if calls == 1 {
			return &retryableError{err: errors.New("429"), retryAfter: 120 * time.Second}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("doWithRetry() error = %v", err)
	}
	got := slp.recorded()
	if len(got) != 1 || got[0] != 60*time.Second {
		t.Fatalf("sleeps = %v, want [60s]", got)
	}
}

func TestDoWithRetryTerminalErrorIsNotRetried(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{})

	calls := 0
	err := c.doWithRetry(context.Background(), func() error {
		calls++
		return domain.ErrBatchRejected
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if !errors.Is(err, domain.ErrBatchRejected) {
		t.Fatalf("error = %v, want ErrBatchRejected", err)
	}
	if len(slp.recorded()) != 0 {
		t.Fatalf("terminal error must not sleep, got %v", slp.recorded())
	}
}

func TestDoWithRetryExhaustsAttemptBudget(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{MaxRetries: 3})

	calls := 0
	err := c.doWithRetry(context.Background(), func() error {
		calls++
		return &retryableError{err: errors.New("503")}
	})
	if calls != 3 {
		t.Fatalf("calls = %d, want 3 (MaxRetries is the total attempt count)", calls)
	}
	if len(slp.recorded()) != 2 {
		t.Fatalf("sleeps = %d, want 2", len(slp.recorded()))
	}
	var re *retryableError
	if !errors.As(err, &re) {
		t.Fatalf("exhausted error should wrap the last retryable error, got %v", err)
	}
}

func TestDoWithRetryCancelledContextSkipsCall(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, testBaseURL, nil, clk, slp, Options{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	calls := 0
	err := c.doWithRetry(ctx, func() error {
		calls++
		return nil
	})
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestRetryWaitBackoffGrowsWithinJitterBounds(t *testing.T) {
	clk := newFakeClock()
	c := newTimedClient(t, testBaseURL, nil, clk, &fakeSleeper{clock: clk}, Options{MaxRetryWait: 60 * time.Second})

	for i := 0; i < 50; i++ {
		first := c.retryWait(0, 0)
		if first < retryBaseDelay || first >= retryBaseDelay+retryJitter {
			t.Fatalf("attempt 0 wait = %v, want in [500ms, 750ms)", first)
		}
		second := c.retryWait(0, 1)
		if second < 2*retryBaseDelay || second >= 2*retryBaseDelay+retryJitter {
			t.Fatalf("attempt 1 wait = %v, want in [1s, 1.25s)", second)
		}
		if late := c.retryWait(0, 20); late > 60*time.Second {
			t.Fatalf("attempt 20 wait = %v, exceeds MaxRetryWait", late)
		}
	}
}
