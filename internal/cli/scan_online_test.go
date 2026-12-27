package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

// onlineAPIKey is the API key used by the online tests. It is distinct enough
// that a match in the output can only be a real leak.
const onlineAPIKey = "rab-online-secret-5c1e"

const onlineAuthStatusBody = `{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`

const onlineSubmitBody = `{"analysisUuid":"u-1","status":"QUEUED","statusUrl":"/v1/cli/analyses/u-1","replayed":false,"pollAfterMs":1}`

// fakeGit implements domain.GitClient with fixed answers and no process execution.
type fakeGit struct {
	// worktree is returned by WorktreeStatus. The zero value normalizes to
	// unknown, so tests that assert clean or dirty must set it explicitly.
	worktree domain.WorktreeStatus
}

func (fakeGit) ChangedFiles(context.Context, string, domain.GitOpts) ([]string, error) {
	return nil, nil
}

func (fakeGit) CurrentBranch(context.Context, string) string { return "main" }

func (fakeGit) HeadSHA(context.Context, string) string { return "abc" }

func (f fakeGit) WorktreeStatus(_ context.Context, _ string) domain.WorktreeStatus {
	return f.worktree
}

// countingGit wraps fakeGit and counts WorktreeStatus calls, so a dry-run can
// assert git status was never consulted.
type countingGit struct {
	fakeGit
	calls *atomic.Int32
}

func (g countingGit) WorktreeStatus(ctx context.Context, root string) domain.WorktreeStatus {
	g.calls.Add(1)
	return g.fakeGit.WorktreeStatus(ctx, root)
}

// findingJSON returns one analysis item with the given severity and fingerprint.
func findingJSON(severity, fingerprint string) string {
	return fmt.Sprintf(`{"fingerprint":%q,"severity":%q,"filePath":"src/A.java","startLine":3,"endLine":5,"ruleId":"R1","title":"T","description":"D","recommendation":"Rec","status":"OPEN"}`,
		fingerprint, severity)
}

// newTestServer serves the auth status, submit and poll endpoints on loopback.
// Every analysis completes on its first poll with items as its findings. The
// returned counter tracks POST /v1/cli/analyses calls.
func newTestServer(t *testing.T, items string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	return newTestServerWithDeps(t, items, "")
}

// newTestServerWithDeps behaves like newTestServer and additionally serves
// depsJSON, the comma-separated entries of the poll body's dependencies[] list.
// An empty depsJSON yields an empty list.
func newTestServerWithDeps(t *testing.T, items, depsJSON string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	srv, posts, _ := newTestServerWithAuth(t, items, depsJSON, onlineAuthStatusBody)
	return srv, posts
}

// newTestServerWithAuth behaves like newTestServerWithDeps but answers
// GET /v1/cli/auth/status with authBody. It also returns the peak number of
// concurrent POST /v1/cli/analyses requests observed while in flight.
func newTestServerWithAuth(t *testing.T, items, depsJSON, authBody string) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var posts, inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, authBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			posts.Add(1)
			n := inFlight.Add(1)
			for {
				m := maxInFlight.Load()
				if n <= m || maxInFlight.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			inFlight.Add(-1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":1200,"items":[%s],"dependencies":[%s]}`, items, depsJSON)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &posts, &maxInFlight
}

// depsFor builds scan dependencies that talk to srv through its HTTP doer,
// with REDALERT_HOME in a temp directory, the given API key and tty flag.
//
// The client factory forwards every option the CLI passes (Logger, Progress,
// MaxRateWait, Concurrency, PollTimeout, DisableCompression and Clock/Sleeper)
// so the progress renderer and rate-limit diagnostics behave as in production.
// Tests that need a fake clock or sleeper (for example the 429 matrix in the
// next task) can wrap deps.newClient and set opts.Clock/opts.Sleeper before
// calling client.New; see defaultClientFor. The tty flag drives both the
// confirmation prompt (stdin) and the progress/stderr console.
func depsFor(t *testing.T, srv *httptest.Server, apiKey string, tty bool) scanDeps {
	t.Helper()
	home := t.TempDir()
	return scanDeps{
		getenv: func(key string) string {
			switch key {
			case config.HomeEnvVar:
				return home
			case config.APIKeyEnvVar:
				return apiKey
			case config.APIURLEnvVar:
				return srv.URL
			default:
				return ""
			}
		},
		newClient: func(u *url.URL, key, ua string, opts client.Options) *client.Client {
			return defaultClientFor(srv)(u, key, ua, opts)
		},
		git:        fakeGit{},
		isTerminal: func(io.Reader) bool { return tty },
	}
}

// defaultClientFor returns a client factory that forwards every option the CLI
// passes to client.New and points the HTTP doer at srv. It preserves Logger,
// Progress, MaxRateWait, Concurrency, PollTimeout, DisableCompression, Clock
// and Sleeper without dropping any field.
func defaultClientFor(srv *httptest.Server) func(u *url.URL, key, ua string, opts client.Options) *client.Client {
	return func(u *url.URL, key, ua string, opts client.Options) *client.Client {
		opts.HTTPDoer = srv.Client()
		return client.New(u, key, ua, opts)
	}
}

// execScanOnline runs `redalert scan <args...>` with stdin "\n".
func execScanOnline(t *testing.T, deps scanDeps, args ...string) scanRun {
	t.Helper()
	return execScanOnlineStdin(t, deps, "\n", args...)
}

// execScanOnlineStdin runs `redalert scan <args...>` with stdin set to stdin.
// The root carries the global --quiet and --verbose flags and the same console
// and logger wiring as the production root: a consoleWriter over the captured
// stderr buffer installed in the context (withConsole) and handed to the
// logger, so progress and log lines coordinate as they do in production. The
// TTY flag for the console mirrors deps.isTerminal (as set by depsFor), which
// lets tests simulate a terminal without a real one.
func execScanOnlineStdin(t *testing.T, deps scanDeps, stdin string, args ...string) scanRun {
	t.Helper()
	var out bytes.Buffer
	run := execScanOnlineToWriter(t, deps, stdin, &out, args...)
	run.stdout = out.String()
	return run
}

// execScanOnlineToWriter is execScanOnlineStdin with an explicit stdout
// destination, so tests can exercise a real os.File redirection path without
// touching the process-wide os.Stdout.
func execScanOnlineToWriter(t *testing.T, deps scanDeps, stdin string, stdout io.Writer, args ...string) scanRun {
	t.Helper()
	var verbose, quiet bool
	redactor := domain.NewRedactor(deps.getenv(config.APIKeyEnvVar))
	tty := deps.isTerminal != nil && deps.isTerminal(nil)

	var errBuf bytes.Buffer

	root := &cobra.Command{
		Use:           rootCommandName,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cw := newConsoleWriter(cmd.ErrOrStderr(), isTerminalWriter(cmd.ErrOrStderr()) || tty)
			logger := newLogger(cw, logLevel(verbose, quiet), redactor)
			ctx := withRedactor(cmd.Context(), redactor)
			ctx = withLogger(ctx, logger)
			ctx = withConsole(ctx, cw)
			cmd.SetContext(ctx)
			return nil
		},
	}
	root.PersistentFlags().BoolVar(&verbose, flagVerbose, false, "enable debug logging on stderr")
	root.PersistentFlags().BoolVar(&quiet, flagQuiet, false, "only log warnings and errors on stderr")
	root.AddCommand(newScanCommand(deps))

	root.SetOut(stdout)
	root.SetErr(&errBuf)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"scan"}, args...))

	err := root.Execute()
	return scanRun{stderr: errBuf.String(), err: err}
}

// writeOnlineWorkspace creates files under a temp directory and returns its path.
func writeOnlineWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return root
}

// newLangCaptureServer behaves like newTestServer and records the lang field
// sent in POST /v1/cli/analyses.
func newLangCaptureServer(t *testing.T, items string) (*httptest.Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var captured string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer gz.Close()
				body = gz
			}
			var req struct {
				Lang string `json:"lang"`
			}
			if err := json.NewDecoder(body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			captured = req.Lang
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":1200,"items":[%s],"dependencies":[]}`, items)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() string {
		mu.Lock()
		defer mu.Unlock()
		return captured
	}
}

func TestScanOnlineLangPrecedenceAndPayload(t *testing.T) {
	tests := []struct {
		name       string
		configYAML string
		envLang    string
		flagLang   string
		wantLang   string
	}{
		{name: "default", wantLang: "en"},
		{name: "config", configYAML: "lang: pt-BR\n", wantLang: "pt-BR"},
		{name: "env overrides config", configYAML: "lang: en\n", envLang: "pt", wantLang: "pt-BR"},
		{name: "flag overrides env and config", configYAML: "lang: pt-BR\n", envLang: "pt-BR", flagLang: "en", wantLang: "en"},
		{name: "pt alias normalizes", flagLang: "pt", wantLang: "pt-BR"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := writeOnlineWorkspace(t, map[string]string{"main.go": "package main\nfunc main(){}\n"})
			home := t.TempDir()
			if tc.configYAML != "" {
				if err := os.WriteFile(config.FilePath(home), []byte(tc.configYAML), 0o600); err != nil {
					t.Fatalf("write config: %v", err)
				}
			}
			srv, capturedLang := newLangCaptureServer(t, "")
			deps := depsFor(t, srv, onlineAPIKey, false)
			baseGetenv := deps.getenv
			deps.getenv = func(key string) string {
				switch key {
				case config.HomeEnvVar:
					return home
				case config.LangEnvVar:
					return tc.envLang
				default:
					return baseGetenv(key)
				}
			}

			args := []string{"--path", root, "--format", "json", "--yes", "--fail-on", "critical"}
			if tc.flagLang != "" {
				args = append(args, "--lang", tc.flagLang)
			}
			run := execScanOnline(t, deps, args...)
			if run.err != nil {
				t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
			}
			if got := capturedLang(); got != tc.wantLang {
				t.Fatalf("payload lang = %q, want %q", got, tc.wantLang)
			}
		})
	}
}

func TestScanOnlineUnsupportedLanguageFallsBackToEnglish(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{"main.go": "package main\nfunc main(){}\n"})
	srv, capturedLang := newLangCaptureServer(t, findingJSON("HIGH", "fp-es"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "markdown", "--yes", "--lang", "es", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	for _, want := range []string{
		"# Red Alert Bot — Security Audit Report",
		"## Executive Summary",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("fallback report missing %q:\n%s", want, run.stdout)
		}
	}
	if !strings.Contains(run.stderr, "Analyzing batches") || strings.Contains(run.stderr, "Analisando lotes") {
		t.Fatalf("progress did not fall back to English:\n%s", run.stderr)
	}
	if got := capturedLang(); got != "en" {
		t.Fatalf("payload lang = %q, want en", got)
	}
}

func TestScanOnlinePortugueseReportAndPayload(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{"main.go": "package main\nfunc main(){}\n"})
	srv, capturedLang := newLangCaptureServer(t, findingJSON("HIGH", "fp-pt"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "markdown", "--lang", "pt", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	for _, want := range []string{
		"# Red Alert Bot — Relatório de Auditoria de Segurança",
		"## Resumo Executivo",
		"## Achados de Código e Arquitetura",
		"## Cobertura da Análise e Arquivos Ignorados",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("pt-BR report missing %q:\n%s", want, run.stdout)
		}
	}
	if got := capturedLang(); got != "pt-BR" {
		t.Fatalf("payload lang = %q, want pt-BR", got)
	}
}

func TestScanOnlineRespectsIngressLimitsBelowDefault(t *testing.T) {
	root := threeBatchWorkspace(t)
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, `{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/analysis/ingress-limits":
			_, _ = io.WriteString(w, `{"maxDiffChars":200000,"maxPayloadChars":1500,"maxRelatedContextItems":30,"maxRelatedContextChars":60000}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			_, _ = io.WriteString(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[],"dependencies":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if got := posts.Load(); got != 3 {
		t.Fatalf("submitted batches = %d, want 3 under ingress maxPayloadChars=1500", got)
	}
}

// onlineBatchBudget is the --max-payload-chars value for the batch-guard tests.
// Each multi-batch file costs about 800+128 characters, so two never share a
// batch. A single file's encoded submit body stays under the budget, which the
// client enforces on the whole JSON envelope.
const onlineBatchBudget = "1500"

// multiBatchWorkspace returns a workspace whose six files sit in distinct
// directories, so under onlineBatchBudget each file becomes its own batch.
func multiBatchWorkspace(t *testing.T) string {
	t.Helper()
	filler := strings.Repeat("x", 800)
	files := make(map[string]string, 6)
	for i := 1; i <= 6; i++ {
		files[fmt.Sprintf("pkg%d/x.go", i)] = fmt.Sprintf("package p%d\n// %s\n", i, filler)
	}
	return writeOnlineWorkspace(t, files)
}

// threeBatchWorkspace returns a workspace whose three files sit in distinct
// directories, yielding three batches under onlineBatchBudget.
func threeBatchWorkspace(t *testing.T) string {
	t.Helper()
	filler := strings.Repeat("x", 800)
	files := make(map[string]string, 3)
	for i := 1; i <= 3; i++ {
		files[fmt.Sprintf("pkg%d/x.go", i)] = fmt.Sprintf("package p%d\n// %s\n", i, filler)
	}
	return writeOnlineWorkspace(t, files)
}

// newPartialBatchServer serves three analyses keyed by batchIndex: batches 1
// and 3 complete with distinct findings and batch 2 fails with MCP_REJECTED.
func newPartialBatchServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer gz.Close()
				body = gz
			}
			var req struct {
				BatchIndex int `json:"batchIndex"`
			}
			if err := json.NewDecoder(body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uuid := fmt.Sprintf("u-%d", req.BatchIndex)
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"/v1/cli/analyses/%s","replayed":false,"pollAfterMs":1}`, uuid, uuid)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/cli/analyses/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/cli/analyses/")
			if uuid == "u-2" {
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"FAILED","errorCode":"MCP_REJECTED","resultAvailable":false,"durationMs":10}`, uuid)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":20,"items":[%s],"dependencies":[]}`,
				uuid, findingJSON("HIGH", "fp-batch-"+strings.TrimPrefix(uuid, "u-")))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestScanOnlineEndToEnd(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
		"go.mod":  "module example.com/app\n\ngo 1.23\n",
	})
	srv, posts := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() == 0 {
		t.Fatal("no analysis batch was submitted")
	}
	for _, want := range []string{"Scan Coverage", "[HIGH]", "src/A.java"} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, run.stdout)
		}
	}
	if strings.Contains(run.stderr, onlineAPIKey) || strings.Contains(run.stderr, "package main") {
		t.Fatalf("stderr leaked secret or source:\n%s", run.stderr)
	}
}

func TestScanOnlineFailOnGate(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("CRITICAL", "fp-c"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--fail-on", "high", "--yes")
	if got := ExitCode(run.err); got != ExitFailOnGate {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, ExitFailOnGate, run.err)
	}
}

func TestScanOnlineJSONFormat(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	var report struct {
		SchemaVersion string `json:"schemaVersion"`
		Findings      []struct {
			Fingerprint string `json:"fingerprint"`
			Severity    string `json:"severity"`
		} `json:"findings"`
		Coverage struct {
			BatchesExecuted int `json:"batchesExecuted"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.SchemaVersion != "1.0" {
		t.Fatalf("schemaVersion = %q, want 1.0", report.SchemaVersion)
	}
	if len(report.Findings) != 1 || report.Findings[0].Severity != "HIGH" {
		t.Fatalf("findings = %+v, want one HIGH finding", report.Findings)
	}
	if report.Coverage.BatchesExecuted < 1 {
		t.Fatalf("coverage.batchesExecuted = %d, want >= 1", report.Coverage.BatchesExecuted)
	}
}

func TestScanOnlinePartialFailureRendersCompletedBatches(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := newPartialBatchServer(t)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "critical")
	if run.err == nil {
		t.Fatalf("partial scan succeeded, want error\nstdout:\n%s", run.stdout)
	}
	if got := ExitCode(run.err); got != ExitFailure {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, ExitFailure, run.err)
	}
	if !strings.Contains(run.err.Error(), "MCP_REJECTED") {
		t.Fatalf("error = %q, want partial failure with MCP_REJECTED", run.err)
	}

	var report struct {
		Findings []struct {
			Fingerprint string `json:"fingerprint"`
			Severity    string `json:"severity"`
		} `json:"findings"`
		Coverage struct {
			BatchesTotal     int `json:"batchesTotal"`
			BatchesCompleted int `json:"batchesCompleted"`
			BatchesFailed    int `json:"batchesFailed"`
		} `json:"coverage"`
		Errors []struct {
			BatchIndex int    `json:"batchIndex"`
			Code       string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if len(report.Findings) != 2 {
		t.Fatalf("findings = %d, want 2 from completed batches:\n%s", len(report.Findings), run.stdout)
	}
	gotFingerprints := map[string]bool{}
	for _, f := range report.Findings {
		gotFingerprints[f.Fingerprint] = true
	}
	for _, want := range []string{"fp-batch-1", "fp-batch-3"} {
		if !gotFingerprints[want] {
			t.Errorf("findings missing %q: %+v", want, report.Findings)
		}
	}
	if report.Coverage.BatchesTotal != 3 || report.Coverage.BatchesCompleted != 2 || report.Coverage.BatchesFailed != 1 {
		t.Errorf("coverage = %+v, want total=3 completed=2 failed=1", report.Coverage)
	}
	if len(report.Errors) != 1 || report.Errors[0].BatchIndex != 2 || report.Errors[0].Code != "MCP_REJECTED" {
		t.Errorf("errors = %+v, want batch 2 MCP_REJECTED", report.Errors)
	}
}

func TestScanOnlinePartialFailureReportsGateAndFailure(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := newPartialBatchServer(t)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--yes", "--concurrency", "1",
		"--max-payload-chars", onlineBatchBudget, "--fail-on", "high")
	if got := ExitCode(run.err); got != ExitFailOnGate {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, ExitFailOnGate, run.err)
	}
	if run.err == nil {
		t.Fatal("partial scan with gate tripped returned nil error")
	}
	for _, want := range []string{"partial scan: 2/3 batches completed", "MCP_REJECTED", ErrFailOnGate.Error()} {
		if !strings.Contains(run.err.Error(), want) {
			t.Errorf("combined error missing %q: %v", want, run.err)
		}
	}
}

func TestScanOnlineBatchGuardNonTTY(t *testing.T) {
	root := multiBatchWorkspace(t)
	srv, posts := newTestServer(t, findingJSON("HIGH", "fp-1"))

	run := execScanOnline(t, depsFor(t, srv, onlineAPIKey, false), "--path", root, "--max-payload-chars", onlineBatchBudget)
	if !errors.Is(run.err, ErrConfirmationRequired) {
		t.Fatalf("error = %v, want ErrConfirmationRequired", run.err)
	}
	if posts.Load() != 0 {
		t.Fatalf("POST calls = %d before confirmation, want 0", posts.Load())
	}

	run = execScanOnline(t, depsFor(t, srv, onlineAPIKey, false), "--path", root, "--max-payload-chars", onlineBatchBudget, "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan with --yes failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() == 0 {
		t.Fatal("POST calls = 0 after --yes, want > 0")
	}
}

func TestScanOnlineBatchGuardTTYDecline(t *testing.T) {
	root := multiBatchWorkspace(t)
	srv, posts := newTestServer(t, findingJSON("HIGH", "fp-1"))

	run := execScanOnlineStdin(t, depsFor(t, srv, onlineAPIKey, true), "n\n", "--path", root, "--max-payload-chars", onlineBatchBudget)
	if !errors.Is(run.err, errScanDeclined) {
		t.Fatalf("error = %v, want errScanDeclined", run.err)
	}
	if posts.Load() != 0 {
		t.Fatalf("POST calls = %d after decline, want 0", posts.Load())
	}

	run = execScanOnlineStdin(t, depsFor(t, srv, onlineAPIKey, true), "y\n", "--path", root, "--max-payload-chars", onlineBatchBudget, "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan after confirmation failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() == 0 {
		t.Fatal("POST calls = 0 after confirmation, want > 0")
	}
}

func TestScanOnlineProgressAndQuiet(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go":         "package main\nfunc main(){}\n",
		"zeta/handler.go": "package zeta\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if !strings.Contains(run.stderr, "Analyzing batches") {
		t.Fatalf("stderr missing progress output:\n%s", run.stderr)
	}
	if strings.Contains(run.stderr, "Lotes") {
		t.Fatalf("stderr used the legacy progress label:\n%s", run.stderr)
	}
	if strings.Contains(run.stdout, "Analyzing batches") || strings.Contains(run.stdout, "Preparing analysis") {
		t.Fatalf("progress leaked into stdout:\n%s", run.stdout)
	}

	run = execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--quiet")
	if run.err != nil {
		t.Fatalf("quiet scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stderr, "Analyzing batches") || strings.Contains(run.stderr, "Lotes") {
		t.Fatalf("--quiet still printed progress:\n%s", run.stderr)
	}
}

func TestScanOnlineVerboseRedaction(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\n\n// " + sourceMarker + "\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--verbose")
	if run.err != nil {
		t.Fatalf("verbose scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if !strings.Contains(run.stderr, "submitting analysis batches") {
		t.Fatalf("--verbose produced no debug output:\n%s", run.stderr)
	}
	for name, output := range map[string]string{"stdout": run.stdout, "stderr": run.stderr} {
		if strings.Contains(output, sourceMarker) {
			t.Errorf("%s leaked source content under --verbose", name)
		}
		if strings.Contains(output, onlineAPIKey) {
			t.Errorf("%s leaked the API key under --verbose", name)
		}
	}
}

// sixBatchBudgetArgs is the flag set that yields six batches from multiBatchWorkspace.
var sixBatchBudgetArgs = []string{"--max-payload-chars", onlineBatchBudget}

func TestScanTrialForcesConcurrencyOne(t *testing.T) {
	root := multiBatchWorkspace(t)
	const trialAuth = `{"valid":true,"tenantSlug":"acme","plan":"TRIAL","quotaRemaining":42,"maxPayloadChars":500000}`
	srv, posts, maxInFlight := newTestServerWithAuth(t, findingJSON("HIGH", "fp-1"), "", trialAuth)

	args := append([]string{"--path", root, "--yes", "--fail-on", "critical"}, sixBatchBudgetArgs...)
	run := execScanOnline(t, depsFor(t, srv, onlineAPIKey, false), args...)
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() != 6 {
		t.Fatalf("POST calls = %d, want 6", posts.Load())
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max in-flight submissions = %d, want 1 on TRIAL", got)
	}
	if !strings.Contains(run.stderr, "TRIAL plan detected: limiting concurrency to 1") {
		t.Fatalf("stderr missing TRIAL warning:\n%s", run.stderr)
	}
}

func TestScanTrialExplicitConcurrencyWarns(t *testing.T) {
	root := multiBatchWorkspace(t)
	const trialAuth = `{"valid":true,"tenantSlug":"acme","plan":"TRIAL","quotaRemaining":42,"maxPayloadChars":500000}`
	srv, posts, maxInFlight := newTestServerWithAuth(t, findingJSON("HIGH", "fp-1"), "", trialAuth)

	args := append([]string{"--path", root, "--yes", "--fail-on", "critical", "--concurrency", "2"}, sixBatchBudgetArgs...)
	run := execScanOnline(t, depsFor(t, srv, onlineAPIKey, false), args...)
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() != 6 {
		t.Fatalf("POST calls = %d, want 6", posts.Load())
	}
	if got := maxInFlight.Load(); got > 2 {
		t.Fatalf("max in-flight submissions = %d, want <= 2", got)
	}
	if !strings.Contains(run.stderr, "TRIAL plan: --concurrency above 1 may be rate limited (HTTP 429)") {
		t.Fatalf("stderr missing explicit TRIAL warning:\n%s", run.stderr)
	}
}

func TestScanQuotaInsufficientAborts(t *testing.T) {
	root := multiBatchWorkspace(t)
	const lowQuotaAuth = `{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":1,"maxPayloadChars":500000}`
	srv, posts, _ := newTestServerWithAuth(t, findingJSON("HIGH", "fp-1"), "", lowQuotaAuth)

	args := append([]string{"--path", root, "--fail-on", "critical"}, sixBatchBudgetArgs...)
	run := execScanOnlineStdin(t, depsFor(t, srv, onlineAPIKey, true), "y\n", args...)
	want := "insufficient quota: scan requires 6 batches, but only 1 remain"
	if run.err == nil || run.err.Error() != want {
		t.Fatalf("error = %v, want %q", run.err, want)
	}
	if got := ExitCode(run.err); got != ExitFailure {
		t.Fatalf("exit code = %d, want %d", got, ExitFailure)
	}
	if posts.Load() != 0 {
		t.Fatalf("POST calls = %d, want 0", posts.Load())
	}
	if strings.Contains(run.stderr, "Submit 6 analysis batches") {
		t.Fatalf("quota failure must not prompt:\n%s", run.stderr)
	}
}

func TestScanQuotaUnknownSkipsCheck(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	const noQuotaAuth = `{"valid":true,"tenantSlug":"acme","plan":"pro","maxPayloadChars":500000}`
	srv, posts, _ := newTestServerWithAuth(t, findingJSON("HIGH", "fp-1"), "", noQuotaAuth)

	run := execScanOnline(t, depsFor(t, srv, onlineAPIKey, false), "--path", root, "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() == 0 {
		t.Fatal("POST calls = 0, want > 0 when quota is unknown")
	}
}

func TestScanCompressionEndToEnd(t *testing.T) {
	filler := strings.Repeat("y", 2000)
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\n// " + filler + "\nfunc main(){}\n",
	})

	var (
		mu        sync.Mutex
		encodings []string
		bodies    [][]byte
	)
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			encodings = append(encodings, r.Header.Get("Content-Encoding"))
			bodies = append(bodies, raw)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":1,"items":[%s]}`, findingJSON("HIGH", "fp-1"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(inner.Close)
	deps := depsFor(t, inner, onlineAPIKey, false)

	compressed := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--format", "json")
	if compressed.err != nil {
		t.Fatalf("compressed scan failed: %v\nstderr:\n%s", compressed.err, compressed.stderr)
	}
	plain := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--format", "json", "--no-compression")
	if plain.err != nil {
		t.Fatalf("--no-compression scan failed: %v\nstderr:\n%s", plain.err, plain.stderr)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(encodings) != 2 {
		t.Fatalf("POST calls = %d, want 2", len(encodings))
	}
	if encodings[0] != "gzip" {
		t.Fatalf("first run Content-Encoding = %q, want gzip", encodings[0])
	}
	gz, err := gzip.NewReader(bytes.NewReader(bodies[0]))
	if err != nil {
		t.Fatalf("first run body is not gzip: %v", err)
	}
	decoded, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("decompress first run body: %v", err)
	}
	if !json.Valid(decoded) {
		t.Fatal("decompressed first run body is not valid JSON")
	}
	if encodings[1] != "" {
		t.Fatalf("--no-compression run Content-Encoding = %q, want empty", encodings[1])
	}
	if !json.Valid(bodies[1]) {
		t.Fatal("--no-compression body is not valid JSON")
	}
	var got, want struct {
		Findings json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal([]byte(compressed.stdout), &got); err != nil {
		t.Fatalf("compressed report is not valid JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(plain.stdout), &want); err != nil {
		t.Fatalf("plain report is not valid JSON: %v", err)
	}
	if string(got.Findings) != string(want.Findings) || len(got.Findings) == 0 {
		t.Fatalf("findings differ between compressed and uncompressed runs:\n%s\n%s", got.Findings, want.Findings)
	}
}

func TestScanOnlineRedactsFlagLLMAPIKeyInReport(t *testing.T) {
	const secret = "sk-byok-flag-secret-7d1e"
	root := writeOnlineWorkspace(t, map[string]string{"main.go": "package main\nfunc main(){}\n"})
	items := fmt.Sprintf(`{"fingerprint":"fp-byok","severity":"HIGH","filePath":"src/A.java","startLine":1,"endLine":2,"ruleId":"R1","title":"leak %s","description":"key %s","recommendation":"none","status":"OPEN"}`, secret, secret)
	srv, _ := newTestServer(t, items)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps,
		"--path", root, "--format", "markdown", "--yes", "--fail-on", "critical",
		"--llm-base-url", "https://llm.example.com/v1",
		"--llm-api-key", secret,
		"--llm-model", "test-model",
	)
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stdout, secret) || strings.Contains(run.stderr, secret) {
		t.Fatalf("BYOK flag key leaked:\nstdout:\n%s\nstderr:\n%s", run.stdout, run.stderr)
	}
	if !strings.Contains(run.stdout, "[REDACTED]") {
		t.Fatalf("report has no redaction marker:\n%s", run.stdout)
	}
}

// newIngressLimitsServer answers ingress limits with body and counts submitted
// batches on a fixed accepted/polled analysis UUID.
func newIngressLimitsServer(t *testing.T, limitsBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/analysis/ingress-limits":
			_, _ = io.WriteString(w, limitsBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			posts.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[],"dependencies":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &posts
}

func TestScanOnlineUsesDynamicMaxDiffChars(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv, posts := newIngressLimitsServer(t, `{"maxDiffChars":1300,"maxPayloadChars":500000}`)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--format", "json")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if got := posts.Load(); got != 3 {
		t.Fatalf("submitted batches = %d, want 3 under dynamic maxDiffChars=1300", got)
	}
}

func TestScanOnlineMaxBatchCharsEnvAndFlagClamp(t *testing.T) {
	t.Run("env overrides dynamic budget when lower", func(t *testing.T) {
		root := threeBatchWorkspace(t)
		srv, posts := newIngressLimitsServer(t, `{"maxDiffChars":200000,"maxPayloadChars":500000}`)
		deps := depsFor(t, srv, onlineAPIKey, false)
		baseGetenv := deps.getenv
		deps.getenv = func(key string) string {
			if key == config.MaxBatchCharsEnvVar {
				return "1300"
			}
			return baseGetenv(key)
		}
		run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--format", "json")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		if got := posts.Load(); got != 3 {
			t.Fatalf("submitted batches = %d, want 3 under REDALERT_MAX_BATCH_CHARS=1300", got)
		}
	})

	t.Run("flag above API value is clamped to the API limit", func(t *testing.T) {
		root := threeBatchWorkspace(t)
		srv, posts := newIngressLimitsServer(t, `{"maxDiffChars":1300,"maxPayloadChars":500000}`)
		deps := depsFor(t, srv, onlineAPIKey, false)
		run := execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical",
			"--format", "json", "--max-batch-chars", "999999")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		if got := posts.Load(); got != 3 {
			t.Fatalf("submitted batches = %d, want 3 after clamping --max-batch-chars to maxDiffChars=1300", got)
		}
	})
}

// TestScanOnlineContextFlagsAndRetryWireSubmit verifies the submit path honours
// the context flags and the retry round count: the scan completes with one
// accepted analysis per batch and no resubmission, and an out-of-range
// --retry-failed-batches makes no analysis POST at all.
func TestScanOnlineContextFlagsAndRetryWireSubmit(t *testing.T) {
	srv, posts := newTestServer(t, `{"file":"pkg1/x.go","severity":"LOW","title":"t","description":"d","fingerprint":"fp-ctx"}`)
	root := writeOnlineWorkspace(t, map[string]string{
		"pkg1/x.go":       "package p1\n",
		"config/app.yaml": "level: info\n",
	})
	deps := depsFor(t, srv, "test-key", false)

	run := execScanOnline(t, deps, "--path", root, "--no-context-config", "--include-project-docs", "--retry-failed-batches", "2", "--fail-on", "none", "--yes")
	if run.err != nil {
		t.Fatalf("submit with context flags failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() < 1 {
		t.Fatalf("expected at least one analysis submission, got %d", posts.Load())
	}

	before := posts.Load()
	bad := execScanOnline(t, deps, "--path", root, "--retry-failed-batches", "4", "--yes")
	if bad.err == nil || bad.err.Error() != "--retry-failed-batches must be between 0 and 3" {
		t.Fatalf("expected range validation error, got %v", bad.err)
	}
	if posts.Load() != before {
		t.Fatalf("out-of-range --retry-failed-batches must not submit (posts %d -> %d)", before, posts.Load())
	}
}

// captureSubmitBody records the request meta of POST /v1/cli/analyses so tests
// can prove the working tree state never enters the request payload.
type captureSubmitBody struct {
	mu   sync.Mutex
	body []byte
	raw  string
}

func (c *captureSubmitBody) snapshot() ([]byte, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body, c.raw
}

// newCaptureSubmitServer behaves like newTestServer and additionally records the
// decoded-agnostic raw and re-encoded POST body of the first submission. It also
// accepts a per-batch analysisCoverage JSON fragment served on every poll when
// coverJSON is non-empty (empty keeps the default body without coverage).
func newCaptureSubmitServer(t *testing.T, items, coverJSON string, capture *captureSubmitBody) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			posts.Add(1)
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer gz.Close()
				body = gz
			}
			raw, err := io.ReadAll(body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			capture.mu.Lock()
			if capture.body == nil {
				capture.body = raw
				capture.raw = string(raw)
			}
			capture.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, onlineSubmitBody)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/analyses/u-1":
			if coverJSON != "" {
				_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[%s],"dependencies":[],"analysisCoverage":%s}`, items, coverJSON)
				return
			}
			_, _ = fmt.Fprintf(w, `{"analysisUuid":"u-1","status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[%s],"dependencies":[]}`, items)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &posts
}

// singleBatchWorkspace returns a workspace whose one Go file is sent as a single
// batch under the default budget.
func singleBatchWorkspace(t *testing.T) string {
	t.Helper()
	return writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
		"go.mod":  "module example.com/app\n\ngo 1.23\n",
	})
}

func TestScanOnlineWorktreeDirtyInJSONAndMarkdown(t *testing.T) {
	root := singleBatchWorkspace(t)

	t.Run("json", func(t *testing.T) {
		srv, _ := newTestServer(t, "")
		deps := depsFor(t, srv, onlineAPIKey, false)
		deps.git = fakeGit{worktree: domain.WorktreeStatus{
			State: domain.WorktreeDirty,
			// Unordered and duplicated: normalization sorts and de-duplicates.
			Files: []string{"src/b.go", "src/a.go", "src/a.go"},
		}}

		run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "none")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		var report struct {
			Metadata struct {
				Worktree      string   `json:"worktree"`
				WorktreeFiles []string `json:"worktreeFiles"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
		}
		if report.Metadata.Worktree != "dirty" {
			t.Fatalf("metadata.worktree = %q, want dirty", report.Metadata.Worktree)
		}
		want := []string{"src/a.go", "src/b.go"}
		if !reflect.DeepEqual(report.Metadata.WorktreeFiles, want) {
			t.Fatalf("metadata.worktreeFiles = %v, want %v", report.Metadata.WorktreeFiles, want)
		}
		if strings.Contains(run.stderr, "src/a.go") || strings.Contains(run.stderr, "src/b.go") {
			t.Fatalf("stderr leaked a worktree path:\n%s", run.stderr)
		}
	})

	t.Run("markdown", func(t *testing.T) {
		srv, _ := newTestServer(t, "")
		deps := depsFor(t, srv, onlineAPIKey, false)
		deps.git = fakeGit{worktree: domain.WorktreeStatus{
			State: domain.WorktreeDirty,
			Files: []string{"src/b.go", "src/a.go"},
		}}

		run := execScanOnline(t, deps, "--path", root, "--format", "markdown", "--yes", "--fail-on", "none")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		for _, want := range []string{"- **Worktree:** dirty (2 files)", "  - src/a.go", "  - src/b.go"} {
			if !strings.Contains(run.stdout, want) {
				t.Errorf("markdown missing %q:\n%s", want, run.stdout)
			}
		}
	})
}

func TestScanOnlineWorktreeRedactsSensitivePath(t *testing.T) {
	root := singleBatchWorkspace(t)
	srv, _ := newTestServer(t, "")
	deps := depsFor(t, srv, onlineAPIKey, false)
	deps.git = fakeGit{worktree: domain.WorktreeStatus{
		State: domain.WorktreeDirty,
		Files: []string{"src/" + onlineAPIKey + ".go"},
	}}

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "none")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stdout, onlineAPIKey) {
		t.Fatalf("report leaked the API key through a worktree path:\n%s", run.stdout)
	}
	var report struct {
		Metadata struct {
			Worktree      string   `json:"worktree"`
			WorktreeFiles []string `json:"worktreeFiles"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.Metadata.Worktree != "dirty" || len(report.Metadata.WorktreeFiles) != 1 {
		t.Fatalf("worktree = %+v, want one redacted dirty file", report.Metadata)
	}
	if !strings.Contains(report.Metadata.WorktreeFiles[0], "[REDACTED]") {
		t.Fatalf("worktree file = %q, want a redacted path", report.Metadata.WorktreeFiles[0])
	}
}

func TestScanOnlineWorktreeCleanAndUnknown(t *testing.T) {
	root := singleBatchWorkspace(t)

	tests := []struct {
		name  string
		state domain.WorktreeStatus
		want  string
	}{
		{name: "clean", state: domain.WorktreeStatus{State: domain.WorktreeClean}, want: "clean"},
		{name: "unknown", state: domain.WorktreeStatus{State: domain.WorktreeUnknown}, want: "unknown"},
		// A zero-valued status (no state) is normalized to unknown, never claimed clean.
		{name: "zero value", state: domain.WorktreeStatus{}, want: "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, "")
			deps := depsFor(t, srv, onlineAPIKey, false)
			deps.git = fakeGit{worktree: tc.state}

			run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "none")
			if run.err != nil {
				t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
			}
			var report struct {
				Metadata struct {
					Worktree      string   `json:"worktree"`
					WorktreeFiles []string `json:"worktreeFiles"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
				t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
			}
			if report.Metadata.Worktree != tc.want {
				t.Fatalf("metadata.worktree = %q, want %q", report.Metadata.Worktree, tc.want)
			}
			if len(report.Metadata.WorktreeFiles) != 0 {
				t.Fatalf("metadata.worktreeFiles = %v, want empty for %s", report.Metadata.WorktreeFiles, tc.want)
			}
			if strings.Contains(run.stdout, `"worktreeFiles": null`) {
				t.Fatalf("worktreeFiles must never be null:\n%s", run.stdout)
			}
		})
	}
}

// threeBatchCoverageServer serves three queues whose polls all return the same
// manifestCoverage (pom.xml, 13 extracted / 5 queried / 8 unresolved), so the
// distinct merge must collapse the identical entries into one manifest.
func threeBatchCoverageServer(t *testing.T) *httptest.Server {
	t.Helper()
	const cover = `{"knowledge":{"enabled":true,"degraded":false,"queries":1,"chunks":1,"surfaceCategories":[],"checklists":{"contexts":0,"stackItems":0,"stackIds":[]}},"sca":{"status":"ok","manifests":1,"dependenciesExtracted":13,"dependenciesQueried":5,"dependenciesUnresolved":8,"manifestCoverage":[{"path":"pom.xml","ecosystem":"maven","dependenciesExtracted":13,"dependenciesQueried":5,"dependenciesUnresolved":8}],"advisoryDbIngestedAt":"2026-01-01T00:00:00Z","coveredEcosystems":["maven"],"observedEcosystems":["maven"],"uncoveredEcosystems":[]},"diagnostics":{"candidatesParsed":0,"candidatesDropped":0,"lineRangesAdjusted":0}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				gz, err := gzip.NewReader(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer gz.Close()
				body = gz
			}
			var req struct {
				BatchIndex int `json:"batchIndex"`
			}
			if err := json.NewDecoder(body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uuid := fmt.Sprintf("u-%d", req.BatchIndex)
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"/v1/cli/analyses/%s","replayed":false,"pollAfterMs":1}`, uuid, uuid)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/cli/analyses/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/cli/analyses/")
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[],"dependencies":[],"analysisCoverage":%s}`, uuid, cover)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestScanOnlineDistinctSCACoverageAcrossThreeBatches(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := threeBatchCoverageServer(t)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "markdown", "--yes", "--concurrency", "1",
		"--max-payload-chars", onlineBatchBudget, "--fail-on", "none")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}

	// JSON: the identical manifest reported by three batches counts once.
	var report struct {
		AnalysisCoverage *struct {
			Sca struct {
				Status                 string `json:"status"`
				Manifests              int    `json:"manifests"`
				DependenciesExtracted  int    `json:"dependenciesExtracted"`
				DependenciesQueried    int    `json:"dependenciesQueried"`
				DependenciesUnresolved int    `json:"dependenciesUnresolved"`
				ManifestCoverage       []struct {
					Path      string `json:"path"`
					Ecosystem string `json:"ecosystem"`
				} `json:"manifestCoverage"`
			} `json:"sca"`
		} `json:"analysisCoverage"`
	}
	runJSON := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--concurrency", "1",
		"--max-payload-chars", onlineBatchBudget, "--fail-on", "none")
	if runJSON.err != nil {
		t.Fatalf("json scan failed: %v\nstderr:\n%s", runJSON.err, runJSON.stderr)
	}
	if err := json.Unmarshal([]byte(runJSON.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, runJSON.stdout)
	}
	if report.AnalysisCoverage == nil {
		t.Fatalf("analysisCoverage missing from report:\n%s", runJSON.stdout)
	}
	sca := report.AnalysisCoverage.Sca
	if sca.Manifests != 1 || sca.DependenciesExtracted != 13 || sca.DependenciesQueried != 5 || sca.DependenciesUnresolved != 8 {
		t.Fatalf("sca = %+v, want 1/13/5/8", sca)
	}
	if sca.Status != "degraded" {
		t.Fatalf("sca.status = %q, want degraded (unresolved > 0)", sca.Status)
	}
	if len(sca.ManifestCoverage) != 1 || sca.ManifestCoverage[0].Path != "pom.xml" || sca.ManifestCoverage[0].Ecosystem != "maven" {
		t.Fatalf("manifestCoverage = %+v, want one pom.xml/maven entry", sca.ManifestCoverage)
	}

	// Markdown: distinct counters, a degraded status label, and no conclusive SCA
	// "Completed"/"no vulnerabilities" message.
	if !strings.Contains(run.stdout, "SCA manifests:** 1") {
		t.Errorf("markdown missing distinct manifest count:\n%s", run.stdout)
	}
	if !strings.Contains(run.stdout, "Unresolved dependencies:** 8") {
		t.Errorf("markdown missing unresolved dependency count:\n%s", run.stdout)
	}
	if !strings.Contains(run.stdout, "Partial") {
		t.Errorf("markdown missing degraded (Partial) status:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "Completed") {
		t.Errorf("markdown must not report SCA as Completed with unresolved dependencies:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "no known vulnerable dependencies") {
		t.Errorf("markdown must not report a conclusive SCA message:\n%s", run.stdout)
	}
}

// ignoredWorkspace returns a workspace with a source file, a sensitive file and
// a file matched by .gitignore, so the report has ignored and sensitive skips.
func ignoredWorkspace(t *testing.T) string {
	t.Helper()
	return writeOnlineWorkspace(t, map[string]string{
		"main.go":        "package main\nfunc main(){}\n",
		"go.mod":         "module example.com/app\n\ngo 1.23\n",
		".env":           "API_TOKEN=not-a-real-token\n",
		".gitignore":     "generated/\n",
		"generated/x.go": "package generated\n",
	})
}

func TestScanOnlineIgnoredNotInspectedFlagAndWarning(t *testing.T) {
	root := ignoredWorkspace(t)

	t.Run("with ignored or sensitive", func(t *testing.T) {
		srv, _ := newTestServer(t, "")
		deps := depsFor(t, srv, onlineAPIKey, false)

		run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "none")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		var report struct {
			Coverage struct {
				IgnoredNotInspected bool `json:"ignoredNotInspected"`
			} `json:"coverage"`
		}
		if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
		}
		if !report.Coverage.IgnoredNotInspected {
			t.Fatalf("coverage.ignoredNotInspected = false, want true:\n%s", run.stdout)
		}
		if strings.Contains(run.stdout, "not-a-real-token") {
			t.Fatalf("report leaked sensitive file content:\n%s", run.stdout)
		}

		md := execScanOnline(t, deps, "--path", root, "--format", "markdown", "--yes", "--fail-on", "none")
		if md.err != nil {
			t.Fatalf("markdown scan failed: %v\nstderr:\n%s", md.err, md.stderr)
		}
		if !strings.Contains(md.stdout, "not inspected and may contain secrets") {
			t.Fatalf("markdown missing the not-inspected warning:\n%s", md.stdout)
		}
	})

	t.Run("without ignored or sensitive", func(t *testing.T) {
		cleanRoot := writeOnlineWorkspace(t, map[string]string{
			"main.go": "package main\nfunc main(){}\n",
			"go.mod":  "module example.com/app\n\ngo 1.23\n",
		})
		srv, _ := newTestServer(t, "")
		deps := depsFor(t, srv, onlineAPIKey, false)

		run := execScanOnline(t, deps, "--path", cleanRoot, "--format", "json", "--yes", "--fail-on", "none")
		if run.err != nil {
			t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
		}
		var report struct {
			Coverage struct {
				IgnoredNotInspected bool `json:"ignoredNotInspected"`
			} `json:"coverage"`
		}
		if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
		}
		if report.Coverage.IgnoredNotInspected {
			t.Fatalf("coverage.ignoredNotInspected = true, want false:\n%s", run.stdout)
		}
	})
}

func TestScanOnlineRequestPayloadExcludesWorktree(t *testing.T) {
	root := singleBatchWorkspace(t)
	capture := &captureSubmitBody{}
	srv, posts := newCaptureSubmitServer(t, "", "", capture)
	deps := depsFor(t, srv, onlineAPIKey, false)
	deps.git = fakeGit{worktree: domain.WorktreeStatus{
		State: domain.WorktreeDirty,
		Files: []string{"src/changed.go"},
	}}

	run := execScanOnline(t, deps, "--path", root, "--no-compression", "--yes", "--fail-on", "none")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if posts.Load() == 0 {
		t.Fatal("no analysis batch was submitted")
	}
	body, raw := capture.snapshot()
	if len(body) == 0 {
		t.Fatal("no request body captured")
	}
	for _, forbidden := range []string{"worktree", "worktreeFiles", "Worktree", "changed.go"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("request payload must not contain %q:\n%s", forbidden, raw)
		}
	}
	// The request carries the existing top-level fields only; worktree state is
	// local report metadata and must never be added to the payload.
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("request body is not valid JSON: %v\n%s", err, body)
	}
	allowed := map[string]bool{
		"clientVersion": true, "scanMode": true, "branch": true, "commitSha": true,
		"batchIndex": true, "totalBatches": true, "detectedStacks": true, "lang": true,
		"files": true, "manifests": true, "llmOverride": true,
	}
	for key := range req {
		if !allowed[key] {
			t.Fatalf("unexpected request field %q:\n%s", key, body)
		}
	}
}

func TestScanDryRunNeverCallsWorktreeStatus(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go":   "package main\nfunc main(){}\n",
		"go.mod":    "module example.com/app\n\ngo 1.23\n",
		"README.md": "# Project docs\n",
		"LICENSE":   "MIT\n",
	})
	var calls atomic.Int32
	home := t.TempDir()
	deps := scanDeps{
		getenv: func(key string) string {
			if key == config.HomeEnvVar {
				return home
			}
			return ""
		},
		git: countingGit{calls: &calls},
	}

	var out, errBuf bytes.Buffer
	rootCmd := &cobra.Command{
		Use:           "redalert",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	rootCmd.AddCommand(newScanCommand(deps))
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errBuf)
	rootCmd.SetArgs([]string{"scan", "--dry-run", "--path", root})

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("dry-run failed: %v\nstderr:\n%s", err, errBuf.String())
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("dry-run called WorktreeStatus %d times, want 0", got)
	}
	for _, want := range []string{"README.md", "LICENSE"} {
		if !containsSkippedPath(out.String(), want, domain.SkipReasonNotSource) {
			t.Errorf("dry-run must list %q as %s in Skipped:\n%s", want, domain.SkipReasonNotSource, out.String())
		}
	}
	if strings.Contains(out.String(), "func main()") {
		t.Fatalf("dry-run leaked source content:\n%s", out.String())
	}
}
