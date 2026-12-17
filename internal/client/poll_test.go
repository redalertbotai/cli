package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

type scriptedResponse struct {
	status int
	body   string
}

// scriptedServer answers GET requests with responses in order; the last entry repeats.
func scriptedServer(t *testing.T, responses []scriptedResponse) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if i >= len(responses) {
			i = len(responses) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(responses[i].status)
		_, _ = io.WriteString(w, responses[i].body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func analysisBody(status string, extra string) string {
	return `{"analysisUuid":"u-1","status":"` + status + `","resultAvailable":false,"durationMs":0` + extra + `}`
}

const completedItems = `,"durationMs":1200,"items":[{"fingerprint":"fp-1","severity":"HIGH","filePath":"src/A.java","startLine":3,"endLine":5,"ruleId":"R1","title":"T","description":"D","recommendation":"Rec","status":"OPEN"}]`

func testAck(pollAfter time.Duration) domain.SubmissionAck {
	return domain.SubmissionAck{AnalysisUUID: "u-1", Status: "QUEUED", PollAfter: pollAfter}
}

func TestPollCompletedFollowsScheduleAndConvertsFindings(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("QUEUED", "")},
		{http.StatusOK, analysisBody("PROCESSING", "")},
		{http.StatusOK, analysisBody("COMPLETED", completedItems)},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	res, err := c.Poll(context.Background(), testAck(3*time.Second))
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("GET calls = %d, want 3", calls.Load())
	}
	want := []time.Duration{3 * time.Second, 2 * time.Second, 5 * time.Second}
	got := slp.recorded()
	if len(got) != len(want) {
		t.Fatalf("sleeps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sleeps = %v, want %v", got, want)
		}
	}
	if res.AnalysisUUID != "u-1" || res.Duration != 1200*time.Millisecond {
		t.Fatalf("result = %+v, want uuid u-1 and duration 1200ms", res)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(res.Findings))
	}
	f := res.Findings[0]
	sev, _ := domain.ParseSeverity("HIGH")
	if f.Fingerprint != "fp-1" || f.Severity != sev || f.File != "src/A.java" || f.StartLine != 3 || f.EndLine != 5 {
		t.Fatalf("finding = %+v, unexpected conversion", f)
	}
}

func TestPollFailedReturnsBatchFailedWithCode(t *testing.T) {
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, `{"analysisUuid":"u-1","status":"FAILED","errorCode":"ENGINE_ERROR","resultAvailable":false,"durationMs":0}`},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{})

	_, err := c.Poll(context.Background(), testAck(time.Second))
	if !errors.Is(err, domain.ErrBatchFailed) {
		t.Fatalf("error = %v, want ErrBatchFailed", err)
	}
	var bf *domain.BatchFailedError
	if !errors.As(err, &bf) || bf.Code != "ENGINE_ERROR" {
		t.Fatalf("error = %v, want BatchFailedError with code ENGINE_ERROR", err)
	}
}

func TestPollLLMOverrideRejectedStatusIsTerminal(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("LLM_OVERRIDE_REJECTED", "")},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{})

	_, err := c.Poll(context.Background(), testAck(time.Second))
	if !errors.Is(err, domain.ErrLLMOverrideRejected) {
		t.Fatalf("error = %v, want ErrLLMOverrideRejected", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("GET calls = %d, want 1 (no retry)", calls.Load())
	}
}

func TestPoll422LLMOverrideRejectedIsTerminalWithoutRetry(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusUnprocessableEntity, `{"code":"LLM_OVERRIDE_REJECTED"}`},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	_, err := c.Poll(context.Background(), testAck(time.Second))
	if !errors.Is(err, domain.ErrLLMOverrideRejected) {
		t.Fatalf("error = %v, want ErrLLMOverrideRejected", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("GET calls = %d, want 1 (no retry)", calls.Load())
	}
}

func TestPollRetriesServerErrorThenCompletes(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusServiceUnavailable, `{}`},
		{http.StatusOK, analysisBody("COMPLETED", completedItems)},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	res, err := c.Poll(context.Background(), testAck(time.Second))
	if err != nil {
		t.Fatalf("Poll() error = %v", err)
	}
	if res.AnalysisUUID != "u-1" || calls.Load() != 2 {
		t.Fatalf("result = %+v, calls = %d; want completed after 2 GETs", res, calls.Load())
	}
}

func TestPollUnexpectedStatusIsTerminal(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusNotFound, `{}`},
	})
	clk := newFakeClock()
	c := newTimedClient(t, srv.URL, srv.Client(), clk, &fakeSleeper{clock: clk}, Options{})

	if _, err := c.Poll(context.Background(), testAck(time.Second)); err == nil {
		t.Fatal("Poll() error = nil, want error for HTTP 404")
	}
	if calls.Load() != 1 {
		t.Fatalf("GET calls = %d, want 1", calls.Load())
	}
}

func TestPollTimeoutReturnsErrPollTimeout(t *testing.T) {
	srv, calls := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("PROCESSING", "")},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: 10 * time.Second})

	_, err := c.Poll(context.Background(), testAck(2*time.Second))
	if !errors.Is(err, domain.ErrPollTimeout) {
		t.Fatalf("error = %v, want ErrPollTimeout", err)
	}
	if calls.Load() == 0 || calls.Load() > 5 {
		t.Fatalf("GET calls = %d, want a bounded number", calls.Load())
	}
}

func TestPollRejectsUnsafeAnalysisIdentifier(t *testing.T) {
	clk := newFakeClock()
	c := newTimedClient(t, testBaseURL, nil, clk, &fakeSleeper{clock: clk}, Options{})

	ack := domain.SubmissionAck{AnalysisUUID: "../admin", PollAfter: time.Second}
	if _, err := c.Poll(context.Background(), ack); err == nil {
		t.Fatal("Poll() error = nil, want error for unsafe identifier")
	}
}

func TestPollCancelledContextReturnsContextError(t *testing.T) {
	clk := newFakeClock()
	c := newTimedClient(t, testBaseURL, nil, clk, &fakeSleeper{clock: clk}, Options{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Poll(ctx, testAck(time.Second))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestPollInitialWaitFallbacksAndFloor(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want time.Duration
	}{
		{0, 2 * time.Second},
		{100 * time.Millisecond, 500 * time.Millisecond},
		{4 * time.Second, 4 * time.Second},
	}
	for _, tc := range cases {
		if got := pollInitialWait(tc.in); got != tc.want {
			t.Fatalf("pollInitialWait(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestPollScheduleIsCappedAtTenSeconds(t *testing.T) {
	want := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second}
	for i, w := range want {
		if got := pollScheduleAt(i); got != w {
			t.Fatalf("pollScheduleAt(%d) = %v, want %v", i, got, w)
		}
	}
}
