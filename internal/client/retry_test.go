package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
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

// scriptedSubmitServer answers POST /v1/cli/analyses from script, one entry per
// call: a status code and optional extra headers or body, or a 202 when the
// entry is empty. Every call is counted, and the cumulative call count is
// returned by calls(). GET polls answer COMPLETED. It is safe for concurrent use.
type submitStep struct {
	status     int
	retryAfter string
	body       string
}

func scriptedSubmitServer(t *testing.T, steps []submitStep) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	var posts int
	var accepted int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			_, _ = io.WriteString(w, `{"analysisUuid":"done","status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[]}`)
			return
		}
		mu.Lock()
		idx := posts
		posts++
		mu.Unlock()

		step := submitStep{status: http.StatusAccepted}
		if idx < len(steps) {
			step = steps[idx]
		}
		if step.retryAfter != "" {
			w.Header().Set("Retry-After", step.retryAfter)
		}
		if step.status == http.StatusAccepted {
			mu.Lock()
			accepted++
			n := accepted
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-%d","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`, n)
			return
		}
		w.WriteHeader(step.status)
		_, _ = io.WriteString(w, step.body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return posts
	}
}

const rateLimitedBody = `{"code":"RATE_LIMITED","retryAfterSeconds":2}`

func TestRunBatchesWithRetryRecoversFrom429OnRetry(t *testing.T) {
	// Batch 1 is accepted, batch 2 gets 429 on its first submission and 202 on the retry.
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusAccepted},
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil, 1)
	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	if len(results) != 2 || results[0].BatchIndex != 1 || results[1].BatchIndex != 2 {
		t.Fatalf("results = %+v, want batches 1 and 2 in order", results)
	}
	if got := calls(); got != 3 {
		t.Fatalf("POST calls = %d, want 3 (one 429 plus one 202 for batch 2)", got)
	}
}

func TestRunBatchesWithRetryRecovers503Transient(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusServiceUnavailable, body: `{"code":"UNAVAILABLE"}`},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	// MaxRetries 1 disables the inner transport/5xx retry so the first 503 reaches the round.
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1, MaxRetries: 1})

	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 1)
	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	if got := calls(); got != 2 {
		t.Fatalf("POST calls = %d, want 2", got)
	}
}

func TestRunBatchesWithRetryAcceptedThenPollFailureNeverResubmits(t *testing.T) {
	// Batch 1 is accepted (202) and its analysis then ends FAILED; it must not be resubmitted.
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"analysisUuid":"u-fail","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`)
			return
		}
		_, _ = io.WriteString(w, `{"analysisUuid":"u-fail","status":"FAILED","errorCode":"MCP_REJECTED","resultAvailable":false,"durationMs":5,"items":[]}`)
	}))
	t.Cleanup(srv.Close)
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 3)
	var runErr *domain.BatchRunError
	if !errors.As(err, &runErr) || len(runErr.Failures) != 1 {
		t.Fatalf("error = %v, want one BatchRunError failure", err)
	}
	f := runErr.Failures[0]
	if f.Stage != stagePoll || f.Retryable || f.AnalysisUUID != "u-fail" {
		t.Fatalf("failure = %+v, want Stage=poll, not retryable, uuid u-fail", f)
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("POST calls = %d, want 1: an accepted batch must never be resubmitted", got)
	}
}

func TestRunBatchesWithRetryQuotaIsTerminal(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: `{"code":"PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"}`},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 3)
	if !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Fatalf("error = %v, want ErrQuotaExceeded", err)
	}
	if got := calls(); got != 1 {
		t.Fatalf("POST calls = %d, want 1: quota must not be retried", got)
	}
}

func TestRunBatchesWithRetryTerminal4xxIsNotRetried(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusBadRequest, body: `{"code":"VALIDATION"}`},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 3)
	if !errors.Is(err, domain.ErrBatchRejected) {
		t.Fatalf("error = %v, want ErrBatchRejected", err)
	}
	if got := calls(); got != 1 {
		t.Fatalf("POST calls = %d, want 1: 4xx must not be retried", got)
	}
}

func TestRunBatchesWithRetryZeroRoundsDisablesRetry(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	// MaxRateWait 1ns makes the inline 429 wait exceed the budget, so the 429
	// surfaces to the round as a RATE_LIMITED submit failure.
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1, MaxRateWait: time.Nanosecond})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 0)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited with retryRounds=0", err)
	}
	if got := calls(); got != 1 {
		t.Fatalf("POST calls = %d, want 1 with retryRounds=0", got)
	}
}

func TestRunBatchesWithRetryNegativeRoundsRunsOneRound(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1, MaxRateWait: time.Nanosecond})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, -1)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited with retryRounds=-1", err)
	}
	if got := calls(); got != 1 {
		t.Fatalf("POST calls = %d, want 1 with retryRounds=-1", got)
	}
}

func TestRunBatchesWithRetryContextCanceledNotRetried(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, nil)
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.RunBatchesWithRetry(ctx, batchesWithIndexes(1), testMeta(), nil, 3)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if got := calls(); got != 0 {
		t.Fatalf("POST calls = %d, want 0 after cancellation", got)
	}
}

func TestRunBatchesWithRetryRetryAfterCooldownIsSharedAcrossRounds(t *testing.T) {
	// Round 0: batch 1 gets 429 with Retry-After 7s (gate cooldown); batch 2 is accepted.
	// Round 1 must wait for the shared cooldown before resubmitting batch 1.
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, retryAfter: "7", body: `{"code":"RATE_LIMITED"}`},
		{status: http.StatusAccepted},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{Concurrency: 1, MaxRateWait: time.Hour})

	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil, 1)
	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if got := calls(); got != 3 {
		t.Fatalf("POST calls = %d, want 3", got)
	}
	// The 7s cooldown must have been slept at least once before the retry round.
	var total time.Duration
	for _, d := range slp.recorded() {
		total += d
	}
	if total < 7*time.Second {
		t.Fatalf("total slept = %v, want >= 7s from the shared cooldown", total)
	}
}

func TestRunBatchesWithRetryProgressIsCumulativeAndSuccessOnly(t *testing.T) {
	// Batch 1 fails transiently in round 0 and succeeds in round 1; batch 2 succeeds in round 0.
	srv, _ := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusAccepted},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1})

	progress := make(chan int, 8)
	if _, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2), testMeta(), progress, 1); err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	close(progress)
	var values []int
	for v := range progress {
		values = append(values, v)
	}
	// Two successes overall: values must be 1 then 2, never counting the failed attempt.
	if len(values) != 2 || values[0] != 1 || values[1] != 2 {
		t.Fatalf("progress values = %v, want [1 2] (cumulative, success-only)", values)
	}
}

func TestRunBatchesWithRetryRetryFailureReplacesEarlierFailure(t *testing.T) {
	// Batch 1 fails 429 in round 0 and again 429 (quota-free) in round 1: the final failure is the retry's.
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusServiceUnavailable, body: `{"code":"UNAVAILABLE"}`},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1, MaxRetries: 1, MaxRateWait: time.Nanosecond})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 1)
	var runErr *domain.BatchRunError
	if !errors.As(err, &runErr) || len(runErr.Failures) != 1 {
		t.Fatalf("error = %v, want one BatchRunError failure", err)
	}
	if runErr.Failures[0].Stage != stageSubmit || !runErr.Failures[0].Retryable {
		t.Fatalf("failure = %+v, want the retry's submit failure", runErr.Failures[0])
	}
	if got := calls(); got != 2 {
		t.Fatalf("POST calls = %d, want 2", got)
	}
}

func TestBatchFailureStageAndRetryableFields(t *testing.T) {
	transient := &retryableError{err: errors.New("submit: HTTP 503")}
	rate := fmt.Errorf("submit analysis batch 1: %w", domain.ErrRateLimited)

	tests := []struct {
		name      string
		stage     string
		uuid      string
		err       error
		retryable bool
	}{
		{"submit transient 503", stageSubmit, "", transient, true},
		{"submit rate limited", stageSubmit, "", rate, true},
		{"submit quota is terminal", stageSubmit, "", domain.ErrQuotaExceeded, false},
		{"submit bad request is terminal", stageSubmit, "", domain.ErrBatchRejected, false},
		{"submit canceled is terminal", stageSubmit, "", context.Canceled, false},
		{"submit with uuid never retryable", stageSubmit, "u-1", transient, false},
		{"poll failure never retryable", stagePoll, "", transient, false},
		{"prepare never retryable", stagePrepare, "", transient, false},
		{"legacy empty stage never retryable", "", "", transient, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := batchFailure(1, tt.uuid, tt.err, tt.stage)
			if f.Stage != tt.stage {
				t.Fatalf("Stage = %q, want %q", f.Stage, tt.stage)
			}
			if f.Retryable != tt.retryable {
				t.Fatalf("Retryable = %v, want %v", f.Retryable, tt.retryable)
			}
		})
	}
}

func TestIsRetryableSubmissionErrorClassification(t *testing.T) {
	if isRetryableSubmissionError(nil) {
		t.Fatal("nil error must not be retryable")
	}
	timeout := fmt.Errorf("giving up after 1 attempts: %w", &retryableError{err: context.DeadlineExceeded})
	if !isRetryableSubmissionError(timeout) {
		t.Fatal("transport timeout wrapped in retryableError must be retryable")
	}
	if isRetryableSubmissionError(context.DeadlineExceeded) {
		t.Fatal("process deadline must not be retryable")
	}
	if isRetryableSubmissionError(context.Canceled) {
		t.Fatal("cancellation must not be retryable")
	}
	if !isRetryableSubmissionError(domain.ErrRateLimited) {
		t.Fatal("rate limit must be retryable")
	}
	if isRetryableSubmissionError(domain.ErrQuotaExceeded) {
		t.Fatal("quota exhaustion must be terminal")
	}
}
