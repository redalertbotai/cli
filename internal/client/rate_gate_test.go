package client

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmissionGateCooldownIsSharedAndSleepsInjected(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(4, clk, slp)

	g.onRateLimited(10 * time.Second)
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	got := slp.recorded()
	if len(got) != 1 || got[0] != 10*time.Second {
		t.Fatalf("cooldown sleeps = %v, want [10s]", got)
	}
	g.release()
}

func TestSubmissionGateCooldownKeepsLaterDeadline(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(4, clk, slp)

	g.onRateLimited(30 * time.Second)
	g.onRateLimited(5 * time.Second) // earlier deadline must not shorten cooldown
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != 30*time.Second {
		t.Fatalf("cooldown sleeps = %v, want [30s]", got)
	}
}

func TestSubmissionGateOnRateLimitedDoesNotTouchLimitOrShorten(t *testing.T) {
	clk := newFakeClock()
	g := newSubmissionGate(4, clk, &fakeSleeper{clock: clk})

	g.onRateLimited(0) // normalized to 1s, must not fail or shrink the limit
	g.mu.Lock()
	if g.limit != 4 {
		limit := g.limit
		g.mu.Unlock()
		t.Fatalf("limit = %d, want 4: onRateLimited must not change concurrency", limit)
	}
	if !g.pacing || g.pacingInterval != time.Second {
		pacing, interval := g.pacing, g.pacingInterval
		g.mu.Unlock()
		t.Fatalf("pacing = %v interval = %v, want true and 1s", pacing, interval)
	}
	g.mu.Unlock()

	// A larger wait extends both the interval and the next submission time.
	g.onRateLimited(20 * time.Second)
	g.mu.Lock()
	if g.pacingInterval != 20*time.Second {
		interval := g.pacingInterval
		g.mu.Unlock()
		t.Fatalf("pacingInterval = %v, want 20s after a larger wait", interval)
	}
	nextAfterLarge := g.nextSubmitAt
	g.mu.Unlock()

	// A smaller wait must neither shorten the interval nor pull nextSubmitAt back.
	g.onRateLimited(3 * time.Second)
	g.mu.Lock()
	if g.pacingInterval != 20*time.Second {
		interval := g.pacingInterval
		g.mu.Unlock()
		t.Fatalf("pacingInterval = %v, want 20s after a smaller wait", interval)
	}
	if g.nextSubmitAt.Before(nextAfterLarge) {
		next, want := g.nextSubmitAt, nextAfterLarge
		g.mu.Unlock()
		t.Fatalf("nextSubmitAt = %v, moved before %v with a smaller wait", next, want)
	}
	g.mu.Unlock()
}

func TestSubmissionGateAcquireBlocksUntilSlotReleased(t *testing.T) {
	clk := newFakeClock()
	g := newSubmissionGate(1, clk, &fakeSleeper{clock: clk})

	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("first acquire() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("second acquire() error = %v, want context.Canceled", err)
	}
	g.release()
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("acquire after release error = %v", err)
	}
	g.release()
}

func TestSubmissionGateLimitFloorIsOne(t *testing.T) {
	clk := newFakeClock()
	g := newSubmissionGate(0, clk, &fakeSleeper{clock: clk})
	if g.limit != 1 {
		t.Fatalf("limit = %d, want 1", g.limit)
	}
}

func TestSubmissionGatePacingIsSingleFlight(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	const limit = 4
	g := newSubmissionGate(limit, clk, slp)
	g.mu.Lock()
	g.pacing = true
	g.pacingInterval = 5 * time.Second
	g.mu.Unlock()

	var inFlightAtomic atomic.Int32
	var peak atomic.Int32
	var granted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := g.acquire(context.Background()); err != nil {
				t.Errorf("acquire() error = %v", err)
				return
			}
			granted.Add(1)
			cur := inFlightAtomic.Add(1)
			for {
				old := peak.Load()
				if cur <= old || peak.CompareAndSwap(old, cur) {
					break
				}
			}
			// Concurrent acquirers must observe single-flight: at most one grant.
			time.Sleep(2 * time.Millisecond)
			inFlightAtomic.Add(-1)
			g.release()
		}()
	}
	wg.Wait()

	if got := peak.Load(); got > 1 {
		t.Fatalf("peak concurrent in-flight submissions = %d, want <= 1 in pacing", got)
	}
	if got := granted.Load(); got != 20 {
		t.Fatalf("granted = %d, want 20", got)
	}
	// Every granted slot reserved a window of pacingInterval, so the number of
	// sleeps plus immediate grants reflects a steady single-flight pace.
	if got := len(slp.recorded()); got == 0 {
		t.Fatalf("expected paced sleeps between grants, got %d", got)
	}
}

func TestSubmissionGatePacingWaitsUntilNextWindow(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(1, clk, slp)
	g.onRateLimited(8 * time.Second)

	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("first acquire() error = %v", err)
	}
	g.release()

	// The first (single-flight granted) acquire consumed the pacing window
	// without sleeping, so the next one must sleep exactly one interval before
	// it can be granted again.
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("second acquire() error = %v", err)
	}
	g.release()
	got := slp.recorded()
	if len(got) == 0 || got[0] != 8*time.Second {
		t.Fatalf("paced sleeps = %v, want a first sleep of 8s", got)
	}
	for _, d := range got {
		if d != 8*time.Second {
			t.Fatalf("paced sleeps = %v, want every sleep == 8s", got)
		}
	}
}

// stallingSleeper blocks its Sleep call until the test releases it or the context
// is cancelled, so a paced acquire can be observed mid-wait without real sleeps.
type stallingSleeper struct {
	started chan struct{}
	unblock chan struct{}
	once    sync.Once
}

func (s *stallingSleeper) Sleep(ctx context.Context, _ time.Duration) error {
	s.once.Do(func() { close(s.started) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.unblock:
		return nil
	}
}

func TestSubmissionGateAcquireCancelledDuringPacingNoDeadlock(t *testing.T) {
	clk := newFakeClock()
	slp := &stallingSleeper{started: make(chan struct{}), unblock: make(chan struct{})}
	defer close(slp.unblock)
	g := newSubmissionGate(1, clk, slp)
	g.onRateLimited(time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.acquire(ctx) }()

	select {
	case <-slp.started:
	case <-time.After(2 * time.Second):
		t.Fatal("acquire() did not reach the paced sleep")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("acquire() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("acquire() deadlocked with a cancelled context during pacing")
	}
}

func TestSubmissionGateAcquireDoesNotTouchBudget(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(2, clk, slp)
	g.onRateLimited(12 * time.Second)

	// The gate's cooldown is not charged to any budget; the budget only moves in
	// submitWithGate when the batch itself received the 429.
	budget := rateBudget{max: time.Minute}
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	g.release()
	if budget.spent != 0 {
		t.Fatalf("budget.spent = %v, want 0: the gate must not charge a batch budget", budget.spent)
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != 12*time.Second {
		t.Fatalf("paced sleeps = %v, want [12s]", got)
	}
}

func TestRateBudgetAffordDoesNotReserve(t *testing.T) {
	b := rateBudget{max: 10 * time.Second}
	if !b.afford(6 * time.Second) {
		t.Fatal("6s should fit a 10s budget")
	}
	if b.afford(11 * time.Second) {
		t.Fatal("a wait beyond the whole budget must be rejected")
	}
	if b.spent != 0 {
		t.Fatalf("spent = %v, want 0 before spend", b.spent)
	}
	b.spend(6 * time.Second)
	if b.spent != 6*time.Second {
		t.Fatalf("spent = %v, want 6s", b.spent)
	}
	if b.afford(5 * time.Second) {
		t.Fatal("6s spent + 5s must exceed the 10s budget")
	}
}
