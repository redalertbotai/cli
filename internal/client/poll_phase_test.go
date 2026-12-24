package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestPollPhaseDeadlineResetsOnceOnProcessing(t *testing.T) {
	// QUEUED for a while, then PROCESSING. The processing budget starts at the
	// first PROCESSING response, so a long queue must not eat it.
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("QUEUED", "")},
		{http.StatusOK, analysisBody("QUEUED", "")},
		{http.StatusOK, analysisBody("PROCESSING", "")},
		{http.StatusOK, analysisBody("COMPLETED", completedItems)},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: 20 * time.Second})

	if _, err := c.Poll(context.Background(), testAck(2*time.Second)); err != nil {
		t.Fatalf("Poll() error = %v, want completion within per-phase budgets", err)
	}
}

func TestPollQueueTimeoutNamesQueuePhase(t *testing.T) {
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("QUEUED", "")},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: 10 * time.Second})

	_, err := c.Poll(context.Background(), testAck(2*time.Second))
	if !errors.Is(err, domain.ErrPollTimeout) {
		t.Fatalf("error = %v, want ErrPollTimeout", err)
	}
	if !strings.Contains(err.Error(), "queue") {
		t.Fatalf("error = %q, want queue phase named", err.Error())
	}
}

func TestPollProcessingTimeoutNamesProcessingPhase(t *testing.T) {
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("PROCESSING", "")},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: 10 * time.Second})

	_, err := c.Poll(context.Background(), testAck(2*time.Second))
	if !errors.Is(err, domain.ErrPollTimeout) {
		t.Fatalf("error = %v, want ErrPollTimeout", err)
	}
	if !strings.Contains(err.Error(), "processing") {
		t.Fatalf("error = %q, want processing phase named", err.Error())
	}
}

func TestPollSleepsNeverExceedPhaseDeadline(t *testing.T) {
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("QUEUED", "")},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	const budget = 7 * time.Second
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: budget})

	_, _ = c.Poll(context.Background(), testAck(2*time.Second))
	var total time.Duration
	for _, d := range slp.recorded() {
		total += d
	}
	if total > budget {
		t.Fatalf("total sleep = %v, exceeds phase budget %v", total, budget)
	}
}

func TestPollTheoreticalMaximumIsTwoPhases(t *testing.T) {
	srv, _ := scriptedServer(t, []scriptedResponse{
		{http.StatusOK, analysisBody("PROCESSING", "")},
	})
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	const budget = 10 * time.Second
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: budget})

	_, _ = c.Poll(context.Background(), testAck(2*time.Second))
	var total time.Duration
	for _, d := range slp.recorded() {
		total += d
	}
	// Queue phase then one reset on PROCESSING: the theoretical ceiling is two
	// phase budgets, never more.
	if total > 2*budget {
		t.Fatalf("total sleep = %v, exceeds two phase budgets %v", total, 2*budget)
	}
}

func TestPollDefaultTimeoutIs360s(t *testing.T) {
	if got := (Options{}).withDefaults().PollTimeout; got != 360*time.Second {
		t.Fatalf("PollTimeout default = %v, want 360s", got)
	}
}

func TestPollRetryWaitsAreBoundedByPhaseDeadline(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	const budget = 10 * time.Second
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: budget})

	start := clk.Now()
	_, err := c.Poll(context.Background(), testAck(2*time.Second))
	if !errors.Is(err, domain.ErrPollTimeout) {
		t.Fatalf("error = %v, want ErrPollTimeout bounded by the phase deadline", err)
	}
	if elapsed := clk.Now().Sub(start); elapsed > budget {
		t.Fatalf("poll waited %s, want at most the %s phase budget", elapsed, budget)
	}
	if requests.Load() == 0 {
		t.Fatal("expected the 503 to be fetched at least once")
	}
}

func TestPollDoesNotFetchWhenSleepReachesDeadline(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(analysisBody("QUEUED", "")))
	}))
	t.Cleanup(srv.Close)

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	const budget = 2 * time.Second
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{PollTimeout: budget})

	_, err := c.Poll(context.Background(), testAck(2*time.Second))
	if !errors.Is(err, domain.ErrPollTimeout) {
		t.Fatalf("error = %v, want ErrPollTimeout", err)
	}
	if !strings.Contains(err.Error(), "queue") {
		t.Fatalf("error = %q, want queue phase named", err.Error())
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("requests = %d, want 0: no fetch may start at the phase deadline", got)
	}
}
