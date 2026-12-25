package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

const (
	defaultConcurrency           = 3
	defaultMaxRetries            = 3
	defaultMaxRetryWait          = 60 * time.Second
	defaultPollTimeout           = 360 * time.Second
	defaultMaxRateWait           = 5 * time.Minute
	defaultHTTPTimeout           = 120 * time.Second
	defaultResponseHeaderTimeout = 30 * time.Second
	defaultUserAgent             = "red-alert-bot-cli"

	// maxResponseBytes caps how much of a response body is read or drained.
	maxResponseBytes = 1 << 20
)

// HTTPDoer is the transport port used by Client. Production uses the
// *http.Client returned by NewDoer; tests inject httptest-backed or fake doers.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Options configures a Client. Zero values select the defaults from the tech
// spec: Concurrency 3, MaxRetries 3, MaxRetryWait 60s, PollTimeout 360s,
// MaxRateWait 5m. A
// zero or negative MaxRetries also selects the default; retries are never
// disabled through this field.
//
// DisableCompression defaults to false, which means submission bodies of at
// least 1024 bytes are gzip-compressed in memory. Setting it to true always
// sends the plain JSON body.
type Options struct {
	HTTPDoer     HTTPDoer
	Clock        domain.Clock
	Sleeper      domain.Sleeper
	MaxRetries   int
	MaxRetryWait time.Duration
	// PollTimeout bounds each polling phase (queue and processing) separately.
	// Zero or negative selects 360s.
	PollTimeout time.Duration
	// MaxRateWait bounds the cumulative rate-limit (HTTP 429) wait per batch
	// submission and per ingress-limits call. Zero or negative selects 5m.
	MaxRateWait        time.Duration
	Concurrency        int
	DisableCompression bool
	// Logger receives structured diagnostics from the client. Nil discards them.
	Logger *slog.Logger
	// Progress receives cumulative progress events during a batch run. Nil is a
	// no-op. It may be called from several goroutines at once, so implementations
	// must be safe for concurrent use and must not block. The client never
	// passes file content, paths, headers or credentials through it.
	Progress func(ProgressEvent)
}

// Client calls the Red Alert Bot API. Its API key is held in memory only and
// is never logged or returned in errors.
type Client struct {
	doer      HTTPDoer
	baseURL   *url.URL
	apiKey    string
	userAgent string
	opts      Options
	// err records an invalid endpoint or other construction failure. Every
	// request returns it before any network call is made.
	err error
}

// New builds a Client for baseURL. baseURL is validated with ValidateEndpoint,
// even though the caller already parsed it. An invalid endpoint does not panic:
// the error is returned by every subsequent request method, before any network
// call.
func New(baseURL *url.URL, apiKey, userAgent string, opts Options) *Client {
	opts = opts.withDefaults()
	c := &Client{
		doer:      opts.HTTPDoer,
		baseURL:   baseURL,
		apiKey:    apiKey,
		userAgent: userAgent,
		opts:      opts,
	}
	if err := ValidateEndpoint(baseURL); err != nil {
		c.err = fmt.Errorf("client: invalid API endpoint: %w", err)
	}
	return c
}

// WithConcurrency returns a shallow copy of c with the worker-pool limit set to
// n. n <= 0 selects the default. The copy shares the HTTPDoer, Clock, Sleeper,
// Logger and Progress callback with the original, and the original is never
// modified. Call it before
// RunBatches: the copy is meant to be used for the batch run that follows the
// auth handshake, not while another run is in progress.
func (c *Client) WithConcurrency(n int) *Client {
	clone := *c
	clone.opts.Concurrency = effectiveConcurrency(n)
	return &clone
}

// NewDoer returns the production *http.Client: HTTP/2 enabled, TLS 1.2 as the
// minimum version, and MaxIdleConnsPerHost set to Concurrency+1 so that every
// worker can keep its connection alive. Concurrency defaults to 3 when unset.
// It makes no network call.
func NewDoer(opts Options) *http.Client {
	return newDoer(effectiveConcurrency(opts.Concurrency))
}

// ValidateEndpoint enforces the API endpoint policy. It requires https://, and
// it allows http:// only for localhost, 127.0.0.1 and ::1 (for local tests). It
// also rejects a missing host and embedded credentials. It makes no network call.
func ValidateEndpoint(u *url.URL) error {
	if u == nil {
		return errors.New("endpoint URL is missing")
	}
	if u.User != nil {
		return errors.New("endpoint URL must not embed credentials; use the API key settings instead")
	}
	if u.Hostname() == "" {
		return errors.New("endpoint URL must include a host name")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("plain HTTP is allowed only for localhost, 127.0.0.1 or ::1; use https://")
	default:
		return errors.New("unsupported URL scheme: use https://")
	}
}

// isLoopbackHost reports whether host is a local-only address.
func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

// withDefaults fills unset fields with the tech spec defaults.
func (o Options) withDefaults() Options {
	o.Concurrency = effectiveConcurrency(o.Concurrency)
	if o.MaxRetries <= 0 {
		o.MaxRetries = defaultMaxRetries
	}
	if o.MaxRetryWait <= 0 {
		o.MaxRetryWait = defaultMaxRetryWait
	}
	if o.PollTimeout <= 0 {
		o.PollTimeout = defaultPollTimeout
	}
	if o.MaxRateWait <= 0 {
		o.MaxRateWait = defaultMaxRateWait
	}
	if o.Clock == nil {
		o.Clock = realClock{}
	}
	if o.Sleeper == nil {
		o.Sleeper = realSleeper{}
	}
	if o.HTTPDoer == nil {
		o.HTTPDoer = newDoer(o.Concurrency)
	}
	o.Logger = loggerOrDefault(o.Logger)
	return o
}

// loggerOrDefault returns logger, or a discard logger when logger is nil. It
// never touches the global slog default, so a library or test client without an
// injected logger cannot leak diagnostics to the process stderr.
func loggerOrDefault(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return logger
}

// logger returns the client's injected logger, or a discard logger when none
// was configured. It is never nil.
func (c *Client) logger() *slog.Logger {
	if c == nil {
		return loggerOrDefault(nil)
	}
	return loggerOrDefault(c.opts.Logger)
}

// progress returns the client's injected progress callback, or nil when none
// was configured.
func (c *Client) progress() ProgressFunc {
	if c == nil {
		return nil
	}
	return c.opts.Progress
}

func effectiveConcurrency(n int) int {
	if n <= 0 {
		return defaultConcurrency
	}
	return n
}

// newDoer builds the production transport. It clones http.DefaultTransport so
// proxy and dial settings are kept, then enables HTTP/2, sets TLS 1.2 as the
// minimum version, applies request timeouts and rejects redirects that would
// downgrade HTTPS or move credentials/source payloads to another host.
func newDoer(concurrency int) *http.Client {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.ForceAttemptHTTP2 = true
	tr.MaxIdleConnsPerHost = concurrency + 1
	tr.ResponseHeaderTimeout = defaultResponseHeaderTimeout
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport: tr,
		Timeout:   defaultHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("client: too many redirects")
			}
			if len(via) == 0 {
				return nil
			}
			original := via[0].URL
			if original.Scheme == "https" && req.URL.Scheme != "https" {
				return fmt.Errorf("client: refusing redirect to non-HTTPS scheme %q", req.URL.Scheme)
			}
			if !strings.EqualFold(original.Host, req.URL.Host) {
				return fmt.Errorf("client: refusing cross-host redirect to %s", req.URL.Host)
			}
			return nil
		},
	}
}

// newRequest builds a request for path (relative to the base URL) with the
// standard headers. Authorization is set here and nowhere else. A fresh
// X-Request-Id is generated for every call. body is nil for requests without a
// payload; a non-nil body is sent as application/json. contentEncoding is set
// as the Content-Encoding header only when body is non-empty and the encoding
// is non-empty (for example "gzip"); pass "" when the body is plain.
func (c *Client) newRequest(ctx context.Context, method, path string, body []byte, contentEncoding string) (*http.Request, error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.apiKey == "" {
		return nil, fmt.Errorf("client: API key is not set: %w", domain.ErrUnauthorized)
	}
	requestID, err := newRequestID()
	if err != nil {
		return nil, err
	}

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	endpoint := c.baseURL.JoinPath(path)
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), rd)
	if err != nil {
		return nil, fmt.Errorf("client: build %s request: %w", method, err)
	}

	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-Id", requestID)
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	} else {
		req.Header.Set("User-Agent", defaultUserAgent)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		if len(body) > 0 && contentEncoding != "" {
			req.Header.Set("Content-Encoding", contentEncoding)
		}
	}
	return req, nil
}

// newRequestID returns a random RFC 4122 version 4 UUID built from crypto/rand.
func newRequestID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("client: generate request id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// realClock is the production domain.Clock.
type realClock struct{}

// Now returns the current wall-clock time.
func (realClock) Now() time.Time { return time.Now() }

// realSleeper is the production domain.Sleeper. It returns early with the
// context error when ctx is cancelled.
type realSleeper struct{}

// Sleep waits for d or until ctx is done, whichever comes first.
func (realSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
