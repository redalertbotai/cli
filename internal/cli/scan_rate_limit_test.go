package cli

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/domain"
)

// cliFakeClock is a deterministic domain.Clock for the CLI integration tests.
// Its time only moves through advance, which cliFakeSleeper drives, so the scan
// never blocks on real sleeps.
type cliFakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newCLIFakeClock() *cliFakeClock {
	return &cliFakeClock{now: time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)}
}

func (c *cliFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *cliFakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// cliFakeSleeper is a domain.Sleeper that advances the shared fake clock
// instead of blocking. It still honours context cancellation so an aborted scan
// unwinds promptly.
type cliFakeSleeper struct {
	clock *cliFakeClock
}

func (s cliFakeSleeper) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.clock.advance(d)
	return nil
}

// withFakeTime returns deps wired to a shared fake clock and sleeper. Both the
// client (Clock/Sleeper) and the progress renderer (deps.clock) read the same
// fake time, so pacing, polling and the countdown advance in lockstep without
// any real wait.
func withFakeTime(deps scanDeps) (scanDeps, *cliFakeClock) {
	clk := newCLIFakeClock()
	inner := deps.newClient
	deps.clock = clk
	deps.newClient = func(u *url.URL, key, ua string, opts client.Options) *client.Client {
		opts.Clock = clk
		opts.Sleeper = cliFakeSleeper{clock: clk}
		return inner(u, key, ua, opts)
	}
	return deps, clk
}

// rateLimitServer is a scripted httptest server for the CLI 429 matrix. It
// answers the first throttlePosts POST /v1/cli/analyses calls with a non-quota
// 429 (TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION) carrying retryAfterSeconds and a
// Retry-After header, then accepts every batch with a distinct analysis UUID.
// Every GET poll returns COMPLETED with one HIGH finding. It records how many
// times each accepted UUID was returned so the test can prove a batch is never
// accepted twice.
type rateLimitServer struct {
	throttlePosts int32

	mu          sync.Mutex
	posts       int32
	acceptedBy  map[string]int
	bodySamples []string
	authSeen    []string
}

func newRateLimitServer(t *testing.T, throttlePosts int32) (*httptest.Server, *rateLimitServer) {
	t.Helper()
	rl := &rateLimitServer{throttlePosts: throttlePosts, acceptedBy: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			rl.recordAuth(r.Header.Get("Authorization"))
			idx := rl.readBatchIndex(r)
			n := atomic.AddInt32(&rl.posts, 1)
			if n <= rl.throttlePosts {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"code":"TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION","message":"slow down","retryAfterSeconds":1}`)
				return
			}
			uuid := fmt.Sprintf("u-batch-%d", idx)
			rl.mu.Lock()
			rl.acceptedBy[uuid]++
			rl.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"/v1/cli/analyses/%s","replayed":false,"pollAfterMs":1}`, uuid, uuid)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/cli/analyses/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/cli/analyses/")
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[%s],"dependencies":[]}`,
				uuid, findingJSON("HIGH", "fp-"+uuid))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rl
}

// readBatchIndex decodes batchIndex from a (possibly gzip) submit body and
// records a small body sample so privacy assertions can look for leakage.
func (s *rateLimitServer) readBatchIndex(r *http.Request) int {
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return 0
		}
		defer gz.Close()
		reader = gz
	}
	raw, _ := io.ReadAll(io.LimitReader(reader, 1<<20))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodySamples = append(s.bodySamples, string(raw))
	var wire struct {
		BatchIndex int `json:"batchIndex"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return 0
	}
	return wire.BatchIndex
}

// recordAuth stores the Authorization header value so privacy assertions can
// confirm it never appears in CLI output.
func (s *rateLimitServer) recordAuth(auth string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authSeen = append(s.authSeen, auth)
}

// acceptedCount returns how many times the given UUID was accepted.
func (s *rateLimitServer) acceptedCount(uuid string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acceptedBy[uuid]
}

// acceptedUUIDs returns the set of accepted UUIDs.
func (s *rateLimitServer) acceptedUUIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.acceptedBy))
	for uuid := range s.acceptedBy {
		out = append(out, uuid)
	}
	return out
}

// defaultLeakMarkers are substrings that must never appear in default stderr:
// internal rate-limit diagnostics, the technical tenant code, logger level
// prefixes and internal fields.
var defaultLeakMarkers = []string{
	"rate limited; retrying submission",
	"rate limited; retrying ingress limits",
	"rate_limit_wait_ms",
	"rate_limit_limit",
	"TENANT_RATE_LIMIT_EXCEEDED_EXCEPTION",
	"level=INFO",
	"level=DEBUG",
	"rate_limited",
}

// assertNoInternalRateLimitLogs fails the test if any defaultLeakMarker is
// present in stderr.
func assertNoInternalRateLimitLogs(t *testing.T, stderr string) {
	t.Helper()
	for _, marker := range defaultLeakMarkers {
		if strings.Contains(stderr, marker) {
			t.Fatalf("default stderr leaked internal rate-limit detail %q:\n%s", marker, stderr)
		}
	}
}

// TestScanOnlineRateLimitCompletesWithFriendlyProgress runs a scan against a
// server that answers two submissions with 429 and then accepts every batch,
// driving pacing/waits through a fake clock and sleeper. It proves the scan
// finishes with all batches, prints friendly progress on stderr, keeps stdout
// report-only, accepts each batch exactly once, and leaks no internal
// rate-limit diagnostics or INFO-level logs.
func TestScanOnlineRateLimitCompletesWithFriendlyProgress(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv, rl := newRateLimitServer(t, 2)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget,
		"--retry-failed-batches", "1", "--max-rate-wait", "5m", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan with simulated 429 failed: %v\nstderr:\n%s", run.err, run.stderr)
	}

	// All three batches completed and none is reported as failed.
	var report struct {
		Coverage coverageJSON `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.Coverage.BatchesCompleted != 3 || report.Coverage.BatchesFailed != 0 {
		t.Fatalf("coverage completed/failed = %d/%d, want 3/0",
			report.Coverage.BatchesCompleted, report.Coverage.BatchesFailed)
	}

	// Each accepted batch is accepted exactly once (no resubmission).
	if n := len(rl.acceptedUUIDs()); n != 3 {
		t.Fatalf("accepted UUIDs = %d, want 3", n)
	}
	for _, uuid := range rl.acceptedUUIDs() {
		if got := rl.acceptedCount(uuid); got != 1 {
			t.Fatalf("batch %s accepted %d times, want exactly once", uuid, got)
		}
	}

	// Friendly progress on stderr, never on stdout.
	for _, want := range []string{"Preparing analysis...", "Analyzing batches", "Rendering report..."} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("stderr missing friendly progress %q:\n%s", want, run.stderr)
		}
	}
	if !strings.Contains(run.stderr, "Waiting for API rate limit") {
		t.Errorf("stderr missing rate-limit wait state:\n%s", run.stderr)
	}
	if strings.Contains(run.stderr, "Lotes") {
		t.Errorf("stderr used the legacy progress label:\n%s", run.stderr)
	}
	if strings.Contains(run.stdout, "Analyzing batches") || strings.Contains(run.stdout, "Waiting for API rate limit") {
		t.Fatalf("progress leaked into stdout:\n%s", run.stdout)
	}

	assertNoInternalRateLimitLogs(t, run.stderr)
}

// TestScanOnlineRateLimitVerboseShowsRedactedDebug proves --verbose surfaces the
// rate-limit DEBUG diagnostics with technical fields, while still never leaking
// the API key, the Authorization header, the request body or source content.
func TestScanOnlineRateLimitVerboseShowsRedactedDebug(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\n\n// " + sourceMarker + "\nfunc main(){}\n",
	})
	srv, rl := newRateLimitServer(t, 1)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--verbose", "--retry-failed-batches", "1", "--max-rate-wait", "5m", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("verbose scan with 429 failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if !strings.Contains(run.stderr, "level=DEBUG") {
		t.Fatalf("--verbose stderr has no DEBUG line:\n%s", run.stderr)
	}
	for _, want := range []string{"rate limited; retrying submission", "rate_limit_wait_ms", "rate_limit_limit"} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("--verbose stderr missing DEBUG field %q:\n%s", want, run.stderr)
		}
	}

	assertNoSecretsOrSource(t, run, rl)
}

// TestScanOnlineRateLimitQuietSuppressesEverything proves --quiet emits no
// progress, no INFO/DEBUG logs and no rate-limit fields, while the stdout report
// stays intact.
func TestScanOnlineRateLimitQuietSuppressesEverything(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv, rl := newRateLimitServer(t, 2)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--quiet", "--concurrency", "1", "--max-payload-chars", onlineBatchBudget,
		"--retry-failed-batches", "1", "--max-rate-wait", "5m", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("quiet scan with 429 failed: %v\nstderr:\n%s", run.err, run.stderr)
	}

	for _, marker := range []string{"Analyzing batches", "Preparing analysis", "Waiting for API rate limit",
		"level=INFO", "level=DEBUG", "rate_limit_"} {
		if strings.Contains(run.stderr, marker) {
			t.Fatalf("--quiet stderr leaked %q:\n%s", marker, run.stderr)
		}
	}
	var report struct {
		Coverage coverageJSON `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("--quiet stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.Coverage.BatchesCompleted != 3 {
		t.Fatalf("coverage.batchesCompleted = %d, want 3", report.Coverage.BatchesCompleted)
	}

	assertNoSecretsOrSource(t, run, rl)
}

// TestScanOnlineProgressLanguageFollowsFlag proves the progress labels follow
// --lang: pt-BR uses the Portuguese labels, the default uses English, and
// --quiet suppresses progress regardless of language.
func TestScanOnlineProgressLanguageFollowsFlag(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		want   string
		absent string
	}{
		{
			name:   "pt-BR flag",
			args:   []string{"--lang", "pt-BR"},
			want:   "Analisando lotes",
			absent: "Analyzing batches",
		},
		{
			name:   "pt alias normalizes",
			args:   []string{"--lang", "pt"},
			want:   "Analisando lotes",
			absent: "Analyzing batches",
		},
		{
			name:   "default en",
			args:   nil,
			want:   "Analyzing batches",
			absent: "Analisando lotes",
		},
		{
			name:   "explicit en",
			args:   []string{"--lang", "en"},
			want:   "Analyzing batches",
			absent: "Analisando lotes",
		},
		{
			name:   "unsupported falls back to english",
			args:   []string{"--lang", "es"},
			want:   "Analyzing batches",
			absent: "Analisando lotes",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := writeOnlineWorkspace(t, map[string]string{
				"main.go":         "package main\nfunc main(){}\n",
				"zeta/handler.go": "package zeta\n",
			})
			srv, _ := newRateLimitServer(t, 1)
			deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))
			args := append([]string{"--path", root, "--yes", "--fail-on", "critical"}, tc.args...)

			run := execScanOnline(t, deps, args...)
			if run.err != nil {
				t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
			}
			if !strings.Contains(run.stderr, tc.want) {
				t.Fatalf("stderr missing %q:\n%s", tc.want, run.stderr)
			}
			if strings.Contains(run.stderr, tc.absent) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", tc.absent, run.stderr)
			}
		})
	}
}

// TestScanOnlineProgressNonTTYHasNoControlSequences proves non-TTY stderr has
// no carriage return or ANSI clear sequence and that the report on stdout has
// none either.
func TestScanOnlineProgressNonTTYHasNoControlSequences(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv, _ := newRateLimitServer(t, 1)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stderr, "\r") {
		t.Fatalf("non-TTY stderr contains a carriage return:\n%q", run.stderr)
	}
	if strings.Contains(run.stderr, ansiEscape) {
		t.Fatalf("non-TTY stderr contains an ANSI escape:\n%q", run.stderr)
	}
	if strings.Contains(run.stdout, "\r") || strings.Contains(run.stdout, ansiEscape) {
		t.Fatalf("stdout report contains control sequences:\n%q", run.stdout)
	}
}

// TestScanOnlineProgressTTYUpdatesSingleLine proves a simulated TTY keeps the
// progress line on one line (carriage returns and ANSI clears) and ends with a
// newline, while the stdout report stays free of control sequences.
func TestScanOnlineProgressTTYUpdatesSingleLine(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go":         "package main\nfunc main(){}\n",
		"zeta/handler.go": "package zeta\n",
	})
	srv, _ := newRateLimitServer(t, 1)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, true))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("TTY scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if !strings.Contains(run.stderr, clearLine) {
		t.Fatalf("TTY stderr missing line-clearing sequence:\n%q", run.stderr)
	}
	if !strings.HasSuffix(run.stderr, "\n") {
		t.Fatalf("TTY stderr did not end with a newline:\n%q", run.stderr)
	}
	if strings.Contains(run.stdout, "\r") || strings.Contains(run.stdout, ansiEscape) {
		t.Fatalf("TTY stdout report contains control sequences:\n%q", run.stdout)
	}
	// The final progress line is complete (a newline precedes the report on
	// stdout only; on stderr the line was rendered with a clear + newline).
	if !strings.Contains(run.stderr, "Rendering report...") {
		t.Fatalf("TTY stderr missing final progress phase:\n%q", run.stderr)
	}
}

// TestScanOnlinePromptPausesProgress proves the confirmation prompt clears the
// active progress line so the prompt is not concatenated with a stale line, and
// then resumes progress once accepted.
func TestScanOnlinePromptPausesProgress(t *testing.T) {
	root := multiBatchWorkspace(t)
	srv, _ := newRateLimitServer(t, 0)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, true))

	run := execScanOnlineStdin(t, deps, "y\n", "--path", root, "--max-payload-chars", onlineBatchBudget,
		"--format", "json", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("interactive scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if !strings.Contains(run.stderr, "Submit 6 analysis batches") {
		t.Fatalf("stderr missing confirmation prompt:\n%q", run.stderr)
	}
	// The prompt must start on its own line: a carriage-return + clear sequence
	// precedes it, never the raw progress text glued to the prompt word.
	if strings.Contains(run.stderr, "batchesSubmit") {
		t.Fatalf("prompt concatenated with progress line:\n%q", run.stderr)
	}
	if !strings.Contains(run.stderr, "Analyzing batches") {
		t.Fatalf("progress did not resume after the prompt:\n%q", run.stderr)
	}
	if strings.Contains(run.stdout, "\r") {
		t.Fatalf("stdout report contains a carriage return:\n%q", run.stdout)
	}
}

// assertNoSecretsOrSource fails the test if the API key, the Authorization
// header value, the source marker or any request-body sample appears in stdout
// or stderr, and if the API key is missing from the request headers.
func assertNoSecretsOrSource(t *testing.T, run scanRun, rl *rateLimitServer) {
	t.Helper()
	combined := run.stdout + run.stderr
	if strings.Contains(combined, onlineAPIKey) {
		t.Fatalf("output leaked the API key:\nstdout:\n%s\nstderr:\n%s", run.stdout, run.stderr)
	}
	if strings.Contains(combined, sourceMarker) {
		t.Fatalf("output leaked source content")
	}
	rl.mu.Lock()
	authSeen := append([]string(nil), rl.authSeen...)
	bodySamples := append([]string(nil), rl.bodySamples...)
	rl.mu.Unlock()
	if len(authSeen) == 0 {
		t.Fatal("server saw no Authorization header; cannot assert non-leakage")
	}
	for _, auth := range authSeen {
		if auth == "" {
			continue
		}
		if strings.Contains(combined, auth) {
			t.Fatalf("output leaked the Authorization header")
		}
	}
	for _, body := range bodySamples {
		if body == "" {
			continue
		}
		if strings.Contains(combined, body) {
			t.Fatalf("output leaked a request body sample")
		}
	}
}

// scanOutReportPath returns a temp path for an --out report with ext.
func scanOutReportPath(t *testing.T, ext string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "report."+ext)
}

// ensure domain.Clock/Sleeper contracts are satisfied by the fakes.
var (
	_ domain.Clock   = (*cliFakeClock)(nil)
	_ domain.Sleeper = cliFakeSleeper{}
)
