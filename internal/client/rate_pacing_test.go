package client

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// tokenBucketServer is an httptest server that enforces a token bucket on POST
// /v1/cli/analyses using the client's fake clock, so retriesAtSeconds mirror the
// simulated refill. It answers every GET with COMPLETED. It is safe for
// concurrent use.
type tokenBucketServer struct {
	burst        float64
	refillPerSec float64

	mu       sync.Mutex
	tokens   float64
	lastFill time.Time
	clock    *fakeClock

	posts       int
	accepted    int
	uuidByBatch map[int]string
	uuidCounts  map[string]int
	postTimes   map[int][]time.Time // batch index -> POST instants
}

func newTokenBucketServer(clk *fakeClock, burst int, refillPerHour float64) *tokenBucketServer {
	return &tokenBucketServer{
		burst:        float64(burst),
		refillPerSec: refillPerHour / 3600.0,
		tokens:       float64(burst),
		lastFill:     clk.Now(),
		clock:        clk,
		uuidByBatch:  map[int]string{},
		uuidCounts:   map[string]int{},
		postTimes:    map[int][]time.Time{},
	}
}

// refillLocked tops the bucket up to now, capped at burst. It requires the lock.
func (s *tokenBucketServer) refillLocked(now time.Time) {
	if now.After(s.lastFill) {
		s.tokens += now.Sub(s.lastFill).Seconds() * s.refillPerSec
		if s.tokens > s.burst {
			s.tokens = s.burst
		}
		s.lastFill = now
	}
}

// retryAfterLocked returns the whole seconds until one token is available.
func (s *tokenBucketServer) retryAfterLocked() int {
	if s.refillPerSec <= 0 {
		return 3600
	}
	deficit := 1 - s.tokens
	if deficit < 0 {
		deficit = 0
	}
	secs := int(deficit / s.refillPerSec)
	if float64(secs) < deficit/s.refillPerSec {
		secs++
	}
	if secs < 1 {
		secs = 1
	}
	return secs
}

func (s *tokenBucketServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		_, _ = io.WriteString(w, `{"analysisUuid":"done","status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[]}`)
		return
	}
	idx := batchIndexFromRequest(r)
	now := s.clock.Now()

	s.mu.Lock()
	s.posts++
	s.postTimes[idx] = append(s.postTimes[idx], now)
	s.refillLocked(now)
	if s.tokens < 1 {
		secs := s.retryAfterLocked()
		s.mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprintf(w, `{"code":"TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION","retryAfterSeconds":%d}`, secs)
		return
	}
	s.tokens--
	s.accepted++
	uuid := fmt.Sprintf("u-batch-%d", idx)
	s.uuidByBatch[idx] = uuid
	s.uuidCounts[uuid]++
	s.mu.Unlock()

	w.WriteHeader(http.StatusAccepted)
	_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"x","replayed":false,"pollAfterMs":1000}`, uuid)
}

// batchIndexFromRequest extracts the numeric batchIndex from the request body,
// transparently decoding gzip, since the payload is compressed on the wire.
func batchIndexFromRequest(r *http.Request) int {
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == contentEncodingGzip {
		if zr, err := gzip.NewReader(r.Body); err == nil {
			defer zr.Close()
			reader = zr
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(reader, 1<<20))
	var wire struct {
		BatchIndex int `json:"batchIndex"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return 0
	}
	return wire.BatchIndex
}

// TestPacingCompletesFifteenBatchesUnderTokenBucket reproduces the baseline
// (15 batches, burst 10, refill 30/h) offline with a fake clock and sleeper: all
// 15 batches complete, none fail RATE_LIMITED, each accepted batch is posted
// exactly once, and the number of 429s stays small (no stampede).
func TestPacingCompletesFifteenBatchesUnderTokenBucket(t *testing.T) {
	const (
		batches     = 15
		concurrency = 3
		burst       = 10
		refillHr    = 30.0
	)
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	bucket := newTokenBucketServer(clk, burst, refillHr)
	srv := httptest.NewServer(bucket)
	t.Cleanup(srv.Close)

	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{
		Concurrency: concurrency,
		MaxRateWait: 5 * time.Minute,
	})

	indexes := make([]int, batches)
	for i := range indexes {
		indexes[i] = i + 1
	}

	wallStart := time.Now()
	results, err := c.RunBatchesWithRetry(context.Background(), batchesWithIndexes(indexes...), testMeta(), nil, 1)
	wallElapsed := time.Since(wallStart)

	if err != nil {
		t.Fatalf("RunBatchesWithRetry() error = %v, want nil (no RATE_LIMITED failures)", err)
	}
	if len(results) != batches {
		t.Fatalf("completed = %d, want %d", len(results), batches)
	}

	bucket.mu.Lock()
	defer bucket.mu.Unlock()
	if bucket.accepted != batches {
		t.Fatalf("accepted = %d, want %d", bucket.accepted, batches)
	}
	// Every accepted batch must be posted and accepted exactly once.
	for idx := 1; idx <= batches; idx++ {
		uuid, ok := bucket.uuidByBatch[idx]
		if !ok {
			t.Fatalf("batch %d was never accepted", idx)
		}
		if bucket.uuidCounts[uuid] != 1 {
			t.Fatalf("batch %d accepted %d times, want exactly once", idx, bucket.uuidCounts[uuid])
		}
	}

	// Two batches drain the initial burst of surplus tokens (burst accepts 10 of
	// 15), so at most 5 are left to trickle through pacing. Without single-flight
	// pacing the herd of ~3 workers per window would produce dozens of 429s.
	rateLimited := bucket.posts - bucket.accepted
	if rateLimited > batches-burst+2 {
		t.Fatalf("429 responses = %d, want <= %d: pacing must not stampede", rateLimited, batches-burst+2)
	}

	// The test must not block for real time despite simulated minutes of pacing.
	if wallElapsed > 10*time.Second {
		t.Fatalf("real elapsed = %v, want well under 10s (no real sleeps)", wallElapsed)
	}

	// Simulated time must have advanced at least (batches-burst) refill windows,
	// proving the fake sleeper drove the pacing instead of real time.
	window := time.Duration(float64(time.Hour) / refillHr)
	simulated := clk.Now().Sub(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	minSimulated := time.Duration(batches-burst) * window
	if simulated < minSimulated {
		t.Fatalf("simulated time = %v, want >= %v", simulated, minSimulated)
	}
}
