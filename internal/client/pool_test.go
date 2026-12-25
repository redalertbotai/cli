package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// poolServer accepts every POST with a unique analysis UUID and answers every
// GET with COMPLETED. It tracks the peak number of concurrent POSTs.
func poolServer(t *testing.T, postStatus int, postBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var posts, inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				old := peak.Load()
				if cur <= old || peak.CompareAndSwap(old, cur) {
					break
				}
			}
			if postStatus != http.StatusAccepted {
				w.WriteHeader(postStatus)
				_, _ = io.WriteString(w, postBody)
				return
			}
			n := posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-%d","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`, n)
			return
		}
		_, _ = io.WriteString(w, `{"analysisUuid":"done","status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[]}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &peak
}

func batchesWithIndexes(indexes ...int) []domain.AnalysisBatch {
	out := make([]domain.AnalysisBatch, 0, len(indexes))
	for _, idx := range indexes {
		b := testBatch()
		b.Index = idx
		b.Total = len(indexes)
		out = append(out, b)
	}
	return out
}

func TestPoolReturnsResultsOrderedByBatchIndex(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 3})

	pool := NewWorkerPool(c, nil)
	results, err := pool.Run(context.Background(), batchesWithIndexes(3, 1, 2), testMeta())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("results = %d, want 3", len(results))
	}
	for i, want := range []int{1, 2, 3} {
		if results[i].BatchIndex != want {
			t.Fatalf("results[%d].BatchIndex = %d, want %d", i, results[i].BatchIndex, want)
		}
		if results[i].AnalysisUUID == "" {
			t.Fatalf("results[%d] has no analysis UUID", i)
		}
	}
}

func TestPoolRespectsConcurrencyLimit(t *testing.T) {
	srv, peak := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 2})

	indexes := []int{1, 2, 3, 4, 5, 6}
	if _, err := NewWorkerPool(c, nil).Run(context.Background(), batchesWithIndexes(indexes...), testMeta()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if peak.Load() > 2 {
		t.Fatalf("peak concurrent submissions = %d, exceeds Concurrency 2", peak.Load())
	}
}

func TestPoolReportsProgressPerCompletedBatch(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{})

	progress := make(chan int, 8)
	if _, err := NewWorkerPool(c, progress).Run(context.Background(), batchesWithIndexes(1, 2, 3), testMeta()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	var values []int
	for len(progress) > 0 {
		values = append(values, <-progress)
	}
	if len(values) != 3 || values[len(values)-1] != 3 {
		t.Fatalf("progress values = %v, want three updates ending at 3", values)
	}
}

func TestPoolFirstTerminalErrorAbortsRun(t *testing.T) {
	srv, _ := poolServer(t, http.StatusBadRequest, `{"code":"BAD_REQUEST"}`)
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 2})

	results, err := NewWorkerPool(c, nil).Run(context.Background(), batchesWithIndexes(1, 2, 3), testMeta())
	if !errors.Is(err, domain.ErrBatchRejected) {
		t.Fatalf("error = %v, want ErrBatchRejected", err)
	}
	if results != nil {
		t.Fatalf("results = %v, want nil on error", results)
	}
}

func TestPoolCancelledContextReturnsWithoutHanging(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewWorkerPool(c, nil).Run(ctx, batchesWithIndexes(1, 2), testMeta())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestPoolEmptyBatchesReturnsEmptyResult(t *testing.T) {
	clk := newFakeClock()
	c := newTimedClient(t, testBaseURL, nil, clk, &fakeSleeper{clock: clk}, Options{})

	results, err := NewWorkerPool(c, nil).Run(context.Background(), nil, testMeta())
	if err != nil || len(results) != 0 {
		t.Fatalf("Run() = (%v, %v), want empty result and nil error", results, err)
	}
}

func TestPoolDoesNotLeakGoroutines(t *testing.T) {
	srv, _ := poolServer(t, http.StatusAccepted, "")
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 2})
	pool := NewWorkerPool(c, nil)

	// Warm up connections, then take a baseline with idle connections closed.
	if _, err := pool.Run(context.Background(), batchesWithIndexes(1, 2), testMeta()); err != nil {
		t.Fatalf("warm-up Run() error = %v", err)
	}
	srv.Client().CloseIdleConnections()
	before := settledGoroutines()

	if _, err := pool.Run(context.Background(), batchesWithIndexes(1, 2, 3, 4), testMeta()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	srv.Client().CloseIdleConnections()
	after := settledGoroutines()

	// Accept a small transient slack for runtime/transport bookkeeping
	// goroutines that are not owned by the pool; a real leak grows by one per
	// batch, so a sustained rise well above the baseline is what fails.
	if after > before+2 {
		t.Fatalf("goroutines before = %d, after = %d; pool leaked goroutines", before, after)
	}
}

// settledGoroutines yields until the goroutine count stops decreasing or a
// bounded number of iterations elapse, so transient runtime goroutines do not
// skew the leak check.
func settledGoroutines() int {
	prev := runtime.NumGoroutine()
	for i := 0; i < 10000; i++ {
		runtime.Gosched()
		cur := runtime.NumGoroutine()
		if cur >= prev && i > 100 {
			return cur
		}
		prev = cur
	}
	return runtime.NumGoroutine()
}

var _ = json.Valid

// TestRunBatchesUsesUpdatedConcurrency proves that a copy returned by
// WithConcurrency(1) limits the worker pool, while the original keeps its own
// limit. The server holds each POST briefly so overlapping submissions would be
// observed if the limit were ignored.
func TestRunBatchesUsesUpdatedConcurrency(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				old := maxInFlight.Load()
				if cur <= old || maxInFlight.CompareAndSwap(old, cur) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"analysisUuid":"u-1","status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`)
			return
		}
		_, _ = io.WriteString(w, `{"analysisUuid":"done","status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[]}`)
	}))
	t.Cleanup(srv.Close)

	clk := newFakeClock()
	original := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 3})
	limited := original.WithConcurrency(1)

	if _, err := limited.RunBatches(context.Background(), batchesWithIndexes(1, 2, 3, 4), testMeta(), nil); err != nil {
		t.Fatalf("RunBatches() error = %v", err)
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max in-flight submissions = %d, want 1 with WithConcurrency(1)", got)
	}
	if original.opts.Concurrency != 3 {
		t.Fatalf("original Concurrency = %d, want 3", original.opts.Concurrency)
	}
}

// TestRunBatchesLegacyFillsStageAndRetryable proves the single-round RunBatches
// keeps its contract (no retry, same failure list) and that its failures carry
// Stage/Retryable: a 429 at submission is a retryable submit failure, a
// rejected batch is a terminal submit failure.
func TestRunBatchesLegacyFillsStageAndRetryable(t *testing.T) {
	srv, calls := scriptedSubmitServer(t, []submitStep{
		{status: http.StatusTooManyRequests, body: rateLimitedBody},
		{status: http.StatusBadRequest, body: `{"code":"VALIDATION"}`},
	})
	clk := newFakeClock()
	// MaxRateWait 1ns turns the inline 429 into a RATE_LIMITED submit failure.
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{Concurrency: 1, MaxRateWait: time.Nanosecond})

	results, err := c.RunBatches(context.Background(), batchesWithIndexes(1, 2), testMeta(), nil)
	if results != nil {
		t.Fatalf("results = %v, want nil when none completed", results)
	}
	var runErr *domain.BatchRunError
	if !errors.As(err, &runErr) || len(runErr.Failures) != 2 {
		t.Fatalf("error = %v, want BatchRunError with two failures", err)
	}
	first, second := runErr.Failures[0], runErr.Failures[1]
	if first.BatchIndex != 1 || first.Stage != stageSubmit || !first.Retryable || first.Code != "RATE_LIMITED" {
		t.Fatalf("first failure = %+v, want batch 1 submit RATE_LIMITED retryable", first)
	}
	if second.BatchIndex != 2 || second.Stage != stageSubmit || second.Retryable || second.Code != "BATCH_REJECTED" {
		t.Fatalf("second failure = %+v, want batch 2 submit BATCH_REJECTED terminal", second)
	}
	if got := calls(); got != 2 {
		t.Fatalf("POST calls = %d, want 2: legacy RunBatches must not retry", got)
	}
}
