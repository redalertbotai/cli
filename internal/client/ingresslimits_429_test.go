package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

const ingressOKBody = `{"maxPayloadChars":150000}`

func TestCheckIngressLimitsRetriesWithinMaxRateWait(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(ingressOKBody))
	}))
	defer srv.Close()

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute})

	got, err := c.CheckIngressLimits(context.Background())
	if err != nil {
		t.Fatalf("CheckIngressLimits() error = %v", err)
	}
	if got.MaxPayloadChars != 150000 {
		t.Fatalf("MaxPayloadChars = %d, want 150000", got.MaxPayloadChars)
	}
	if s := slp.recorded(); len(s) != 1 || s[0] != 4*time.Second {
		t.Fatalf("sleeps = %v, want [4s]", s)
	}
	if n.Load() != 2 {
		t.Fatalf("GET calls = %d, want 2", n.Load())
	}
}

func TestCheckIngressLimitsBudgetExceededReturnsRateLimited(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: 2 * time.Second})

	_, err := c.CheckIngressLimits(context.Background())
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
	var total time.Duration
	for _, d := range slp.recorded() {
		total += d
	}
	if total > 2*time.Second {
		t.Fatalf("total wait = %v, exceeds MaxRateWait 2s", total)
	}
}

func TestCheckIngressLimits429DoesNotConsumeMaxRetries(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 4 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(ingressOKBody))
	}))
	defer srv.Close()

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRetries: 2, MaxRateWait: time.Minute})

	if _, err := c.CheckIngressLimits(context.Background()); err != nil {
		t.Fatalf("CheckIngressLimits() error = %v, want success after 4 rate limits", err)
	}
	if n.Load() != 5 {
		t.Fatalf("GET calls = %d, want 5", n.Load())
	}
}

func TestCheckIngressLimitsQuotaIsTerminal(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":"PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"}`))
	}))
	defer srv.Close()

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	_, err := c.CheckIngressLimits(context.Background())
	if !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Fatalf("error = %v, want ErrQuotaExceeded", err)
	}
	if n.Load() != 1 || len(slp.recorded()) != 0 {
		t.Fatalf("quota must fail at once: calls=%d sleeps=%v", n.Load(), slp.recorded())
	}
}
