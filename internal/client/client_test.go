package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

func TestValidateEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"https production", "https://api.redalertbot.ai", false},
		{"http localhost", "http://localhost:8080", false},
		{"http loopback v4", "http://127.0.0.1:9000", false},
		{"http loopback v6", "http://[::1]:9000", false},
		{"http remote rejected", "http://api.redalertbot.ai", true},
		{"ftp scheme rejected", "ftp://api.redalertbot.ai", true},
		{"embedded credentials rejected", "https://user:pass@api.redalertbot.ai", true},
		{"missing host rejected", "https://", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateEndpoint(mustURL(t, tt.raw))
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateEndpoint(%q) error = %v, wantErr %v", tt.raw, err, tt.wantErr)
			}
		})
	}
}

func TestValidateEndpointNil(t *testing.T) {
	if err := ValidateEndpoint(nil); err == nil {
		t.Fatal("expected error for nil URL")
	}
}

func TestNewRejectsInsecureEndpointWithoutNetwork(t *testing.T) {
	c := New(mustURL(t, "http://api.redalertbot.ai"), "key", "ua", Options{})
	_, err := c.CheckAuthStatus(context.Background())
	if err == nil {
		t.Fatal("expected endpoint validation error, got nil")
	}
}

func TestNewDefaults(t *testing.T) {
	o := Options{}.withDefaults()
	if o.Concurrency != defaultConcurrency {
		t.Errorf("Concurrency = %d, want %d", o.Concurrency, defaultConcurrency)
	}
	if o.MaxRetries != defaultMaxRetries {
		t.Errorf("MaxRetries = %d, want %d", o.MaxRetries, defaultMaxRetries)
	}
	if o.MaxRetryWait != 60*time.Second {
		t.Errorf("MaxRetryWait = %v, want 60s", o.MaxRetryWait)
	}
	if o.PollTimeout != 360*time.Second {
		t.Errorf("PollTimeout = %v, want 360s", o.PollTimeout)
	}
	if o.MaxRateWait != 5*time.Minute {
		t.Errorf("MaxRateWait = %v, want 5m", o.MaxRateWait)
	}
	if o.Clock == nil || o.Sleeper == nil || o.HTTPDoer == nil {
		t.Error("expected Clock, Sleeper and HTTPDoer defaults to be set")
	}
}

func TestNewDoerTransport(t *testing.T) {
	hc := NewDoer(Options{Concurrency: 5})
	tr, ok := hc.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", hc.Transport)
	}
	if !tr.ForceAttemptHTTP2 {
		t.Error("ForceAttemptHTTP2 = false, want true")
	}
	if tr.MaxIdleConnsPerHost != 6 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 6", tr.MaxIdleConnsPerHost)
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != 0x0303 {
		t.Error("expected TLS 1.2 minimum version")
	}
}

func TestRequestHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"valid":true}`))
	}))
	defer srv.Close()

	c := New(mustURL(t, srv.URL), "secret-key", "red-alert-bot-cli/1.2.3", Options{HTTPDoer: srv.Client()})
	if _, err := c.CheckAuthStatus(context.Background()); err != nil {
		t.Fatalf("CheckAuthStatus: %v", err)
	}
	if got.Get("Authorization") != "Bearer secret-key" {
		t.Errorf("Authorization = %q", got.Get("Authorization"))
	}
	if got.Get("User-Agent") != "red-alert-bot-cli/1.2.3" {
		t.Errorf("User-Agent = %q", got.Get("User-Agent"))
	}
	if got.Get("Accept") != "application/json" {
		t.Errorf("Accept = %q", got.Get("Accept"))
	}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuid.MatchString(got.Get("X-Request-Id")) {
		t.Errorf("X-Request-Id = %q, want UUID v4", got.Get("X-Request-Id"))
	}
}

func TestRequestIDUniquePerCall(t *testing.T) {
	a, err := newRequestID()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newRequestID()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("request ids collided: %q", a)
	}
}

func TestNewRequestWithoutAPIKeyFailsBeforeNetwork(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	c := New(mustURL(t, srv.URL), "", "ua", Options{HTTPDoer: srv.Client()})
	if _, err := c.CheckAuthStatus(context.Background()); err == nil {
		t.Fatal("expected error for empty API key")
	}
	if called {
		t.Fatal("server was called without an API key")
	}
}

func TestAPIKeyNotInErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("echo secret-key"))
	}))
	defer srv.Close()

	c := New(mustURL(t, srv.URL), "secret-key", "ua", Options{HTTPDoer: srv.Client()})
	_, err := c.CheckAuthStatus(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("error leaks API key: %v", err)
	}
}

func TestRealSleeperHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (realSleeper{}).Sleep(ctx, time.Hour); err == nil {
		t.Fatal("expected context error from cancelled Sleep")
	}
}

// TestWithConcurrencyReturnsIndependentCopy verifies that WithConcurrency
// returns a copy with the new limit, leaves the original unchanged, and shares
// the injected HTTPDoer.
func TestWithConcurrencyReturnsIndependentCopy(t *testing.T) {
	doer := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(doer.Close)
	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	original := newTimedClient(t, testBaseURL, doer.Client(), clk, slp, Options{Concurrency: 3})

	copied := original.WithConcurrency(1)

	if original.opts.Concurrency != 3 {
		t.Fatalf("original Concurrency = %d, want 3", original.opts.Concurrency)
	}
	if copied.opts.Concurrency != 1 {
		t.Fatalf("copy Concurrency = %d, want 1", copied.opts.Concurrency)
	}
	if copied == original {
		t.Fatal("WithConcurrency must return a new *Client")
	}
	if copied.opts.HTTPDoer != original.opts.HTTPDoer {
		t.Fatal("copy must share the HTTPDoer with the original")
	}
	if copied.opts.Clock != original.opts.Clock || copied.opts.Sleeper != original.opts.Sleeper {
		t.Fatal("copy must share Clock and Sleeper with the original")
	}
	if defaulted := original.WithConcurrency(0); defaulted.opts.Concurrency != defaultConcurrency {
		t.Fatalf("WithConcurrency(0) Concurrency = %d, want %d", defaulted.opts.Concurrency, defaultConcurrency)
	}
}
