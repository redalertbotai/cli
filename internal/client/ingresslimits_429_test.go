package client

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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

// TestCheckIngressLimitsRateLimitLogLevel proves the ingress rate-limit message
// is emitted only at DEBUG through the injected logger.
func TestCheckIngressLimitsRateLimitLogLevel(t *testing.T) {
	const msg = "rate limited; retrying ingress limits"
	serve := func(t *testing.T, statuses int) *httptest.Server {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if n.Add(1) <= int32(statuses) {
				w.Header().Set("Retry-After", "4")
				w.Header().Set("X-RateLimit-Limit", "10")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(ingressOKBody))
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	t.Run("debug emits", func(t *testing.T) {
		srv := serve(t, 1)
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		clk := newFakeClock()
		slp := &fakeSleeper{clock: clk}
		c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute, Logger: logger})
		if _, err := c.CheckIngressLimits(context.Background()); err != nil {
			t.Fatalf("CheckIngressLimits() error = %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "level=DEBUG") || !strings.Contains(out, msg) {
			t.Fatalf("expected DEBUG ingress log, got %q", out)
		}
		for _, field := range []string{"rate_limited=true", "rate_limit_wait_ms=", "rate_limit_limit=10"} {
			if !strings.Contains(out, field) {
				t.Fatalf("missing technical field %q in %q", field, out)
			}
		}
		if strings.Contains(out, testAPIKey) || strings.Contains(out, "Authorization") {
			t.Fatalf("ingress log leaks secret: %q", out)
		}
	})

	t.Run("info suppressed", func(t *testing.T) {
		srv := serve(t, 1)
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		clk := newFakeClock()
		slp := &fakeSleeper{clock: clk}
		c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute, Logger: logger})
		if _, err := c.CheckIngressLimits(context.Background()); err != nil {
			t.Fatalf("CheckIngressLimits() error = %v", err)
		}
		if strings.Contains(buf.String(), msg) {
			t.Fatalf("ingress rate-limit log must be suppressed at Info: %q", buf.String())
		}
	})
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
