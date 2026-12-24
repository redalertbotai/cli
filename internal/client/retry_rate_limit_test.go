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

// rateLimitStep describes one scripted 429 response.
type rateLimitStep struct {
	body       string
	retryAfter string
	limit      string
}

// rateLimitServer answers POST /v1/cli/analyses with the scripted 429 steps in
// order, then 202 Accepted.
func rateLimitServer(t *testing.T, steps []rateLimitStep) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if i < len(steps) {
			st := steps[i]
			if st.retryAfter != "" {
				w.Header().Set("Retry-After", st.retryAfter)
			}
			if st.limit != "" {
				w.Header().Set("X-RateLimit-Limit", st.limit)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			if st.body != "" {
				_, _ = w.Write([]byte(st.body))
			}
			return
		}
		writeAccepted(w, "")
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func runOneBatch(t *testing.T, c *Client) (domain.BatchResult, error) {
	t.Helper()
	gate := newSubmissionGate(1, c.opts.Clock, c.opts.Sleeper)
	payload, err := c.encodePayload(testBatch(), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if _, err := c.submitWithGate(context.Background(), gate, 1, payload); err != nil {
		return domain.BatchResult{}, err
	}
	return domain.BatchResult{}, nil
}

func TestRateLimitPrefersBodyRetryAfterOverHeaderAndCap(t *testing.T) {
	srv, calls := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"RATE_LIMITED","retryAfterSeconds":120}`, retryAfter: "3"},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRetryWait: 60 * time.Second, MaxRateWait: 5 * time.Minute})

	if _, err := runOneBatch(t, c); err != nil {
		t.Fatalf("runOneBatch() error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("POST calls = %d, want 2", calls.Load())
	}
	got := slp.recorded()
	if len(got) != 1 || got[0] != 120*time.Second {
		t.Fatalf("sleeps = %v, want [120s] (body hint beats header, no 60s cap)", got)
	}
}

func TestRateLimitRetryAfterHTTPDate(t *testing.T) {
	clk := newFakeClock()
	when := clk.Now().Add(45 * time.Second).UTC().Format(http.TimeFormat)
	srv, _ := rateLimitServer(t, []rateLimitStep{{retryAfter: when}})
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	if _, err := runOneBatch(t, c); err != nil {
		t.Fatalf("runOneBatch() error = %v", err)
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != 45*time.Second {
		t.Fatalf("sleeps = %v, want [45s] from HTTP-date", got)
	}
}

func TestRateLimitHeaderLimitShrinksGate(t *testing.T) {
	srv, _ := rateLimitServer(t, []rateLimitStep{{retryAfter: "1", limit: "1"}})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})
	gate := newSubmissionGate(4, clk, slp)
	payload, err := c.encodePayload(testBatch(), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if _, err := c.submitWithGate(context.Background(), gate, 1, payload); err != nil {
		t.Fatalf("submitWithGate() error = %v", err)
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.limit != 1 {
		t.Fatalf("gate limit = %d, want 1 from X-RateLimit-Limit", gate.limit)
	}
}

func TestRateLimitQuotaIsTerminalWithoutSleep(t *testing.T) {
	srv, calls := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"}`, retryAfter: "5"},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	_, err := runOneBatch(t, c)
	if !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Fatalf("error = %v, want ErrQuotaExceeded", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("POST calls = %d, want 1", calls.Load())
	}
	if len(slp.recorded()) != 0 {
		t.Fatalf("quota must not sleep, got %v", slp.recorded())
	}
	if code := batchFailureCode(err); code != "QUOTA_EXCEEDED" {
		t.Fatalf("batchFailureCode = %q, want QUOTA_EXCEEDED", code)
	}
}

func TestRateLimitBudgetExceededFailsWithoutSleeping(t *testing.T) {
	srv, calls := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"RATE_LIMITED","retryAfterSeconds":200}`},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: 60 * time.Second})

	_, err := runOneBatch(t, c)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("POST calls = %d, want 1 (no sleep before failing)", calls.Load())
	}
	if len(slp.recorded()) != 0 {
		t.Fatalf("budget exceeded must not sleep, got %v", slp.recorded())
	}
	if code := batchFailureCode(err); code != "RATE_LIMITED" {
		t.Fatalf("batchFailureCode = %q, want RATE_LIMITED", code)
	}
}

func TestRateLimitDoesNotConsumeMaxRetries(t *testing.T) {
	// Five 429s in a row with MaxRetries=2 must still succeed on the sixth call,
	// because rate limits are governed by MaxRateWait, not the attempt budget.
	steps := make([]rateLimitStep, 5)
	for i := range steps {
		steps[i] = rateLimitStep{retryAfter: "1"}
	}
	srv, calls := rateLimitServer(t, steps)
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRetries: 2, MaxRateWait: time.Minute})

	if _, err := runOneBatch(t, c); err != nil {
		t.Fatalf("runOneBatch() error = %v", err)
	}
	if calls.Load() != 6 {
		t.Fatalf("POST calls = %d, want 6", calls.Load())
	}
}

func TestServerErrorStillUsesMaxRetries(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRetries: 3})

	if _, err := runOneBatch(t, c); err == nil {
		t.Fatal("expected error")
	}
	if n.Load() != 3 {
		t.Fatalf("POST calls = %d, want 3 (MaxRetries)", n.Load())
	}
}
