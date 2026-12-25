package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// eventCollector records progress events safely across worker goroutines.
type eventCollector struct {
	mu     sync.Mutex
	events []ProgressEvent
}

func (c *eventCollector) record(ev ProgressEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *eventCollector) callback() func(ProgressEvent) { return c.record }

func (c *eventCollector) byKind(kind ProgressKind) []ProgressEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ProgressEvent
	for _, ev := range c.events {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

// TestProgressSubmittedAndCompletedForEveryBatch proves RunBatches emits one
// BatchSubmitted and one BatchCompleted per batch, with cumulative Completed
// reaching Total and Failed staying zero, while the legacy channel keeps the
// cumulative success count [1 2 3].
func TestProgressSubmittedAndCompletedForEveryBatch(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 3,
		Progress:    col.callback(),
	})

	progress := make(chan int, 8)
	if _, err := c.RunBatches(context.Background(), batchesWithIndexes(1, 2, 3), testMeta(), progress); err != nil {
		t.Fatalf("RunBatches() error = %v", err)
	}
	close(progress)
	var values []int
	for v := range progress {
		values = append(values, v)
	}
	if len(values) != 3 || values[2] != 3 {
		t.Fatalf("legacy progress = %v, want three updates ending at 3", values)
	}

	submitted := col.byKind(ProgressBatchSubmitted)
	if len(submitted) != 3 {
		t.Fatalf("BatchSubmitted events = %d, want 3", len(submitted))
	}
	for _, ev := range submitted {
		if ev.Total != 3 {
			t.Fatalf("BatchSubmitted Total = %d, want 3", ev.Total)
		}
	}

	completed := col.byKind(ProgressBatchCompleted)
	if len(completed) != 3 {
		t.Fatalf("BatchCompleted events = %d, want 3", len(completed))
	}
	seen := map[int]bool{}
	prev := 0
	for _, ev := range completed {
		if ev.Failed != 0 {
			t.Fatalf("BatchCompleted Failed = %d, want 0", ev.Failed)
		}
		if ev.Completed != prev+1 {
			t.Fatalf("BatchCompleted cumulative = %d, want %d (monotonic)", ev.Completed, prev+1)
		}
		if seen[ev.BatchIndex] {
			t.Fatalf("batch %d completed twice", ev.BatchIndex)
		}
		seen[ev.BatchIndex] = true
		prev = ev.Completed
	}
	if prev != 3 {
		t.Fatalf("final Completed = %d, want 3", prev)
	}
	if failed := col.byKind(ProgressBatchFailed); len(failed) != 0 {
		t.Fatalf("BatchFailed events = %d, want 0", len(failed))
	}
}

// TestProgressRunBatchesReportsFinalFailure proves an accepted batch whose poll
// ends FAILED is reported as a final failure (once) alongside completed batches,
// and it is never resubmitted.
func TestProgressRunBatchesReportsFinalFailure(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			n := posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"analysisUuid":"u-fail","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`)
			_ = n
			return
		}
		_, _ = io.WriteString(w, `{"analysisUuid":"u-fail","status":"FAILED","errorCode":"MCP_REJECTED","resultAvailable":false,"durationMs":5,"items":[]}`)
	}))
	t.Cleanup(srv.Close)

	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 1,
		Progress:    col.callback(),
	})

	_, err := c.RunBatches(context.Background(), batchesWithIndexes(1), testMeta(), nil)
	var runErr *domain.BatchRunError
	if !errors.As(err, &runErr) || len(runErr.Failures) != 1 {
		t.Fatalf("error = %v, want one BatchRunError failure", err)
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("POST calls = %d, want 1: accepted batch must not be resubmitted", got)
	}

	failed := col.byKind(ProgressBatchFailed)
	if len(failed) != 1 {
		t.Fatalf("BatchFailed events = %d, want 1", len(failed))
	}
	ev := failed[0]
	if ev.BatchIndex != 1 || ev.Failed != 1 || ev.Completed != 0 || ev.Total != 1 {
		t.Fatalf("BatchFailed = %+v, want index 1, Failed 1, Completed 0, Total 1", ev)
	}
	if completed := col.byKind(ProgressBatchCompleted); len(completed) != 0 {
		t.Fatalf("BatchCompleted events = %d, want 0 for a poll failure", len(completed))
	}
}

// TestProgressRetryRoundRecoversWithoutFailing proves a retryable round-0 failure
// followed by a round-1 success emits ProgressRetryRound and completes once, with
// no BatchFailed for that batch.
func TestProgressRetryRoundRecoversWithoutFailing(t *testing.T) {
	// Batch 1 fails 429 (own budget too small to wait) in round 0, succeeds in round 1.
	// Batch 2 succeeds in round 0.
	srv, _ := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusAccepted},
		{status: http.StatusAccepted},
	})
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 1,
		MaxRateWait: time.Nanosecond,
		Progress:    col.callback(),
	})

	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil, 1)
	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}

	rounds := col.byKind(ProgressRetryRound)
	if len(rounds) != 1 {
		t.Fatalf("RetryRound events = %d, want 1", len(rounds))
	}
	if r := rounds[0]; r.Round != 1 || r.Rounds != 1 || r.Pending != 1 || r.Total != 2 {
		t.Fatalf("RetryRound = %+v, want Round 1, Rounds 1, Pending 1, Total 2", r)
	}
	if failed := col.byKind(ProgressBatchFailed); len(failed) != 0 {
		t.Fatalf("BatchFailed events = %d, want 0: a retried batch that succeeds must not fail", len(failed))
	}
	completed := col.byKind(ProgressBatchCompleted)
	if len(completed) != 2 {
		t.Fatalf("BatchCompleted events = %d, want 2", len(completed))
	}
	if last := completed[len(completed)-1]; last.Completed != 2 || last.Failed != 0 || last.Total != 2 {
		t.Fatalf("final BatchCompleted = %+v, want Completed 2, Failed 0, Total 2", last)
	}
}

// TestProgressFinalFailureAfterLastRound proves a batch that still fails after the
// last round emits BatchFailed exactly once and the cumulative Failed is correct.
func TestProgressFinalFailureAfterLastRound(t *testing.T) {
	srv, _ := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
	})
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 1,
		MaxRateWait: time.Nanosecond,
		Progress:    col.callback(),
	})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 1)
	if !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
	failed := col.byKind(ProgressBatchFailed)
	if len(failed) != 1 {
		t.Fatalf("BatchFailed events = %d, want 1", len(failed))
	}
	if ev := failed[0]; ev.BatchIndex != 1 || ev.Failed != 1 || ev.Completed != 0 || ev.Total != 1 {
		t.Fatalf("BatchFailed = %+v, want index 1, Failed 1, Completed 0, Total 1", ev)
	}
}

// TestProgressRateLimitWaitAndEnd proves a non-quota 429 with budget available
// emits RateLimitWait (with Wait) and RateLimitEnd once the window releases.
func TestProgressRateLimitWaitAndEnd(t *testing.T) {
	srv, _ := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"RATE_LIMITED","retryAfterSeconds":4}`},
	})
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 1,
		MaxRateWait: time.Minute,
		Progress:    col.callback(),
	})

	if _, err := runOneBatch(t, c); err != nil {
		t.Fatalf("runOneBatch() error = %v", err)
	}
	waits := col.byKind(ProgressRateLimitWait)
	if len(waits) != 1 || waits[0].Wait != 4*time.Second {
		t.Fatalf("RateLimitWait = %+v, want one wait of 4s", waits)
	}
	if ends := col.byKind(ProgressRateLimitEnd); len(ends) == 0 {
		t.Fatal("expected at least one RateLimitEnd after the paced window released")
	}
	if submitted := col.byKind(ProgressBatchSubmitted); len(submitted) != 1 {
		t.Fatalf("BatchSubmitted = %d, want 1", len(submitted))
	}
}

// TestProgressQuotaDoesNotWait proves a quota 429 is terminal without any
// RateLimitWait/RateLimitEnd or retry events.
func TestProgressQuotaDoesNotWait(t *testing.T) {
	srv, calls := rateLimitServer(t, []rateLimitStep{
		{body: `{"code":"PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"}`, retryAfter: "5"},
	})
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 1,
		Progress:    col.callback(),
	})

	_, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1), testMeta(), nil, 3)
	if !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Fatalf("error = %v, want ErrQuotaExceeded", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("POST calls = %d, want 1: quota must not be retried", got)
	}
	for _, kind := range []ProgressKind{ProgressRateLimitWait, ProgressRateLimitEnd, ProgressRetryRound} {
		if evs := col.byKind(kind); len(evs) != 0 {
			t.Fatalf("%s events = %d, want 0 for terminal quota", kind, len(evs))
		}
	}
}

// TestProgressIngressLimitsRateLimitEvents proves CheckIngressLimits emits a
// RateLimitWait before sleeping and a RateLimitEnd after, when Progress is set.
func TestProgressIngressLimitsRateLimitEvents(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(ingressOKBody))
	}))
	t.Cleanup(srv.Close)

	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		MaxRateWait: time.Minute,
		Progress:    col.callback(),
	})

	if _, err := c.CheckIngressLimits(context.Background()); err != nil {
		t.Fatalf("CheckIngressLimits() error = %v", err)
	}
	waits := col.byKind(ProgressRateLimitWait)
	if len(waits) != 1 || waits[0].Wait != 4*time.Second {
		t.Fatalf("RateLimitWait = %+v, want one wait of 4s", waits)
	}
	if ends := col.byKind(ProgressRateLimitEnd); len(ends) != 1 {
		t.Fatalf("RateLimitEnd = %d, want 1", len(ends))
	}
}

// TestProgressNilCallbackIsNoOp proves a nil Progress callback never panics.
func TestProgressNilCallbackIsNoOp(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 2})

	if _, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2, 3), testMeta(), nil, 1); err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v", err)
	}
	// A nil *progressState and nil ProgressFunc must also be safe.
	var nilState *progressState
	nilState.submitted(1)
	nilState.completed(1)
	nilState.failed(1)
	var nilFn ProgressFunc
	nilFn.emit(ProgressEvent{})
}

// TestProgressConcurrentCallbacks proves the callback is invoked safely from many
// workers under -race and the final counters equal Total.
func TestProgressConcurrentCallbacks(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	col := &eventCollector{}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 3,
		Progress:    col.callback(),
	})

	indexes := make([]int, 10)
	for i := range indexes {
		indexes[i] = i + 1
	}
	if _, err := c.RunBatches(context.Background(), batchesWithIndexes(indexes...), testMeta(), nil); err != nil {
		t.Fatalf("RunBatches() error = %v", err)
	}

	completed := col.byKind(ProgressBatchCompleted)
	if len(completed) != 10 {
		t.Fatalf("BatchCompleted events = %d, want 10", len(completed))
	}
	maxCompleted := 0
	for _, ev := range completed {
		if ev.Completed > maxCompleted {
			maxCompleted = ev.Completed
		}
	}
	if maxCompleted != 10 {
		t.Fatalf("max cumulative Completed = %d, want 10", maxCompleted)
	}
}

// TestWithConcurrencyPreservesProgress proves Options.Progress survives a TRIAL
// style WithConcurrency(1) downgrade and that counters stay per run.
func TestWithConcurrencyPreservesProgress(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	// Run 1: three batches.
	col1 := &eventCollector{}
	original := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 3,
		Progress:    col1.callback(),
	})
	limited := original.WithConcurrency(1)
	if limited.opts.Progress == nil {
		t.Fatal("WithConcurrency dropped the Progress callback")
	}
	if _, err := limited.RunBatchesWithRetry(context.Background(), batchesWithIndexes(1, 2, 3), testMeta(), nil, 0); err != nil {
		t.Fatalf("limited RunBatchesWithRetry() error = %v", err)
	}
	if last := lastEvent(col1.byKind(ProgressBatchCompleted)); last == nil || last.Completed != 3 || last.Total != 3 {
		t.Fatalf("run 1 final BatchCompleted = %+v, want Completed 3, Total 3", last)
	}

	// Run 2 on a fresh client with the same callback must start counters over.
	col2 := &eventCollector{}
	second := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{
		Concurrency: 3,
		Progress:    col2.callback(),
	})
	if _, err := second.RunBatches(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil); err != nil {
		t.Fatalf("second RunBatches() error = %v", err)
	}
	completed := col2.byKind(ProgressBatchCompleted)
	if last := lastEvent(completed); last == nil || last.Completed != 2 || last.Total != 2 {
		t.Fatalf("run 2 final BatchCompleted = %+v, want Completed 2, Total 2 (no leak from run 1)", last)
	}
}

func lastEvent(events []ProgressEvent) *ProgressEvent {
	if len(events) == 0 {
		return nil
	}
	ev := events[len(events)-1]
	return &ev
}
