package client

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	if _, err := c.submitWithGate(context.Background(), gate, 1, payload, newProgressState(1, c.progress())); err != nil {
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

// TestRateLimitHeaderDoesNotShrinkGate proves X-RateLimit-Limit is never applied
// as the gate concurrency: it stays parsed for DEBUG diagnostics only.
func TestRateLimitHeaderDoesNotShrinkGate(t *testing.T) {
	srv, _ := rateLimitServer(t, []rateLimitStep{{retryAfter: "1", limit: "1"}})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})
	gate := newSubmissionGate(4, clk, slp)
	payload, err := c.encodePayload(testBatch(), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if _, err := c.submitWithGate(context.Background(), gate, 1, payload, newProgressState(1, c.progress())); err != nil {
		t.Fatalf("submitWithGate() error = %v", err)
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.limit != 4 {
		t.Fatalf("gate limit = %d, want 4: X-RateLimit-Limit must not be applied as concurrency", gate.limit)
	}
	if !gate.pacing {
		t.Fatal("gate must be in pacing mode after a non-quota 429")
	}
}

// TestRateLimitOwnWaitFailsOverBudget proves a batch whose own accumulated wait
// exceeds MaxRateWait fails fast with ErrRateLimited and is retryable.
func TestRateLimitOwnWaitFailsOverBudget(t *testing.T) {
	// Two 3s waits fit a 5s budget on the first but not on the second; the second
	// 429 must fail fast without sleeping again.
	srv, calls := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"RATE_LIMITED","retryAfterSeconds":3}`},
		{body: `{"code":"RATE_LIMITED","retryAfterSeconds":3}`},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{Concurrency: 1, MaxRateWait: 5 * time.Second})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 0)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
	if code := batchFailureCode(err); code != "RATE_LIMITED" {
		t.Fatalf("batchFailureCode = %q, want RATE_LIMITED", code)
	}
	var runErr *domain.BatchRunError
	if !errors.As(err, &runErr) || len(runErr.Failures) != 1 || !runErr.Failures[0].Retryable {
		t.Fatalf("error = %v, want one retryable submit failure", err)
	}
	// Two POSTs: the first 429 was charged (3s slept), the second exceeded the
	// remaining 2s and failed without another sleep.
	if got := calls.Load(); got != 2 {
		t.Fatalf("POST calls = %d, want 2", got)
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != 3*time.Second {
		t.Fatalf("sleeps = %v, want exactly [3s]: the over-budget wait must not sleep", got)
	}
}

// TestRateLimitThirdPartyCooldownDoesNotDebitBudget proves a batch that never
// received a 429 itself waits out the shared pacing window without its budget
// being charged, so it can still succeed even with a tiny MaxRateWait.
func TestRateLimitThirdPartyCooldownDoesNotDebitBudget(t *testing.T) {
	// Batch 1 (index 1) is 429'd exactly once, opening a 10s pacing window and
	// charging its own budget. Batch 2 (index 2) never sees a 429 and must be
	// accepted after pacing allows the next window, without being charged. The
	// 10s budget fits exactly one 10s wait, so any spurious charge to batch 2
	// would make it fail.
	const waitSec = 10
	var mu sync.Mutex
	postsByBatch := map[int]int{}
	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			_, _ = io.WriteString(w, `{"analysisUuid":"done","status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[]}`)
			return
		}
		capture := &capturingWriter{status: http.StatusAccepted}
		recordPost(r, capture, postsByBatch, &mu, waitSec)
		w.WriteHeader(capture.status)
		_, _ = w.Write(capture.body)
	}))
	t.Cleanup(base.Close)

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, base.URL, base.Client(), clk, slp, Options{Concurrency: 2, MaxRateWait: waitSec * time.Second})

	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil, 0)
	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v, want success", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2 completed", len(results))
	}
	mu.Lock()
	defer mu.Unlock()
	if postsByBatch[1] != 2 {
		t.Fatalf("batch 1 posts = %d, want 2 (one 429 plus one accepted retry)", postsByBatch[1])
	}
	if postsByBatch[2] != 1 {
		t.Fatalf("batch 2 posts = %d, want 1: it must be accepted on its first attempt", postsByBatch[2])
	}
}

// capturingWriter buffers a response so a handler can decide the status after
// the client's request body was inspected for the batch index.
type capturingWriter struct {
	status int
	body   []byte
}

// recordPost reads the batch index from the (possibly gzip-compressed) request
// body and scripts the response: batch 1 gets a single 429 then 202, batch 2
// always gets 202.
func recordPost(r *http.Request, w *capturingWriter, postsByBatch map[int]int, mu *sync.Mutex, waitSec int) {
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == contentEncodingGzip {
		if zr, err := gzip.NewReader(r.Body); err == nil {
			defer zr.Close()
			reader = zr
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(reader, 1<<20))
	idx := batchIndexFromBody(raw)
	mu.Lock()
	postsByBatch[idx]++
	n := postsByBatch[idx]
	mu.Unlock()
	if idx == 1 && n == 1 {
		w.status = http.StatusTooManyRequests
		w.body = []byte(fmt.Sprintf(`{"code":"RATE_LIMITED","retryAfterSeconds":%d}`, waitSec))
		return
	}
	w.status = http.StatusAccepted
	w.body = []byte(fmt.Sprintf(`{"analysisUuid":"u-%d-%d","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`, idx, n))
}

// batchIndexFromBody extracts the numeric batch index from the payload envelope.
func batchIndexFromBody(raw []byte) int {
	var wire struct {
		BatchIndex int `json:"batchIndex"`
	}
	if err := json.Unmarshal(raw, &wire); err == nil {
		return wire.BatchIndex
	}
	return 0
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

// TestRateLimitSubmissionLogLevels proves the submission rate-limit message is
// emitted only at DEBUG through the injected logger, with technical fields and
// no secret/content.
func TestRateLimitSubmissionLogLevels(t *testing.T) {
	steps := []rateLimitStep{
		{body: `{"code":"TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION"}`, retryAfter: "3", limit: "10"},
	}
	const msg = "rate limited; retrying submission"

	t.Run("debug logger emits structured fields", func(t *testing.T) {
		srv, _ := rateLimitServer(t, steps)
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		clk := newFakeClock()
		slp := &fakeSleeper{clock: clk}
		c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute, Logger: logger})

		if _, err := runOneBatch(t, c); err != nil {
			t.Fatalf("runOneBatch() error = %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "level=DEBUG") || !strings.Contains(out, msg) {
			t.Fatalf("expected DEBUG rate-limit log, got %q", out)
		}
		for _, field := range []string{"batch=", "rate_limited=true", "rate_limit_wait_ms=", "rate_limit_limit=10", "code=TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION"} {
			if !strings.Contains(out, field) {
				t.Fatalf("missing technical field %q in %q", field, out)
			}
		}
		// Never log the API key, Authorization header or payload content.
		for _, secret := range []string{testAPIKey, "Authorization", "Bearer"} {
			if strings.Contains(out, secret) {
				t.Fatalf("log leaks %q: %s", secret, out)
			}
		}
	})

	for _, level := range []slog.Level{slog.LevelInfo, slog.LevelWarn} {
		t.Run("suppressed at "+level.String(), func(t *testing.T) {
			srv, _ := rateLimitServer(t, steps)
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level}))
			clk := newFakeClock()
			slp := &fakeSleeper{clock: clk}
			c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute, Logger: logger})

			if _, err := runOneBatch(t, c); err != nil {
				t.Fatalf("runOneBatch() error = %v", err)
			}
			if strings.Contains(buf.String(), msg) {
				t.Fatalf("rate-limit log must be suppressed at %s: %q", level, buf.String())
			}
		})
	}
}

// TestRateLimitSubmissionLogNilLoggerNoPanic proves the nil logger path is safe.
func TestRateLimitSubmissionLogNilLoggerNoPanic(t *testing.T) {
	srv, _ := rateLimitServer(t, []rateLimitStep{{retryAfter: "1"}})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute})
	if _, err := runOneBatch(t, c); err != nil {
		t.Fatalf("runOneBatch() error = %v", err)
	}
}

// TestSubmitWithGateSuccessLogsNothingRateLimited proves a successful submission
// after pacing releases the gate, does not leave it in-flight, and emits no
// INFO/WARN rate-limit log through the injected logger.
func TestSubmitWithGateSuccessLogsNothingRateLimited(t *testing.T) {
	srv, _ := rateLimitServer(t, []rateLimitStep{{body: `{"code":"RATE_LIMITED"}`, retryAfter: "2"}})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	var buf bytes.Buffer
	for _, level := range []slog.Level{slog.LevelInfo, slog.LevelWarn} {
		buf.Reset()
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level}))
		c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{MaxRateWait: time.Minute, Logger: logger})
		gate := newSubmissionGate(2, clk, slp)
		payload, err := c.encodePayload(testBatch(), testMeta())
		if err != nil {
			t.Fatalf("encodePayload() error = %v", err)
		}
	if _, err := c.submitWithGate(context.Background(), gate, 1, payload, newProgressState(1, c.progress())); err != nil {
			t.Fatalf("submitWithGate() error = %v", err)
		}
		gate.mu.Lock()
		inFlight := gate.inFlight
		gate.mu.Unlock()
		if inFlight != 0 {
			t.Fatalf("inFlight = %d, want 0: success must release the gate", inFlight)
		}
		if strings.Contains(buf.String(), "rate limited") {
			t.Fatalf("success must not log rate limit at %s: %q", level, buf.String())
		}
	}
}
