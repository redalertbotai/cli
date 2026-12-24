package client

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestSubmissionGateCooldownIsSharedAndSleepsInjected(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(4, clk, slp)

	g.onRateLimited(10*time.Second, 0)
	if err := g.acquire(context.Background(), nil); err != nil {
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

	g.onRateLimited(30*time.Second, 0)
	g.onRateLimited(5*time.Second, 0) // earlier deadline must not shorten cooldown
	if err := g.acquire(context.Background(), nil); err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != 30*time.Second {
		t.Fatalf("cooldown sleeps = %v, want [30s]", got)
	}
}

func TestSubmissionGateLimitShrinksFromHeaderOnly(t *testing.T) {
	clk := newFakeClock()
	g := newSubmissionGate(4, clk, &fakeSleeper{clock: clk})

	g.onRateLimited(0, 2)
	g.mu.Lock()
	if g.limit != 2 {
		g.mu.Unlock()
		t.Fatalf("limit = %d, want 2", g.limit)
	}
	g.mu.Unlock()

	g.onRateLimited(0, 10) // larger header must not grow the limit back
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit != 2 {
		t.Fatalf("limit = %d after larger header, want 2", g.limit)
	}
}

func TestSubmissionGateAcquireBlocksUntilSlotReleased(t *testing.T) {
	clk := newFakeClock()
	g := newSubmissionGate(1, clk, &fakeSleeper{clock: clk})

	if err := g.acquire(context.Background(), nil); err != nil {
		t.Fatalf("first acquire() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.acquire(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("second acquire() error = %v, want context.Canceled", err)
	}
	g.release()
	if err := g.acquire(context.Background(), nil); err != nil {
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

func TestSubmissionGateCooldownRespectsBatchBudget(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(2, clk, slp)
	g.onRateLimited(10*time.Second, 0)

	budget := &rateBudget{max: 5 * time.Second}
	err := g.acquire(context.Background(), budget)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("acquire() error = %v, want ErrRateLimited", err)
	}
	if got := slp.recorded(); len(got) != 0 {
		t.Fatalf("cooldown sleeps = %v, want none: the budget must fail fast", got)
	}
	if budget.spent != 0 {
		t.Fatalf("spent = %v, want 0", budget.spent)
	}
}

func TestSubmissionGateChargesCooldownToBatchBudget(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(2, clk, slp)
	budget := &rateBudget{max: 5 * time.Second}

	g.onRateLimited(3*time.Second, 0)
	if err := g.acquire(context.Background(), budget); err != nil {
		t.Fatalf("first acquire() error = %v", err)
	}
	g.release()
	if budget.spent != 3*time.Second {
		t.Fatalf("spent = %v, want 3s after the granted cooldown", budget.spent)
	}

	g.onRateLimited(3*time.Second, 0)
	err := g.acquire(context.Background(), budget)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("second acquire() error = %v, want ErrRateLimited: 3s + 3s exceeds the 5s budget", err)
	}
}

func TestSubmissionGateConcurrentBatchesFailFastOverBudget(t *testing.T) {
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	g := newSubmissionGate(2, clk, slp)
	g.onRateLimited(10*time.Second, 0)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			budget := &rateBudget{max: 5 * time.Second}
			errs <- g.acquire(context.Background(), budget)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, domain.ErrRateLimited) {
			t.Fatalf("acquire() error = %v, want ErrRateLimited", err)
		}
	}
	if got := slp.recorded(); len(got) != 0 {
		t.Fatalf("cooldown sleeps = %v, want none", got)
	}
}
