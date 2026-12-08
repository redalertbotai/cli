package cli

import (
	"bytes"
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
	"strings"
	"sync/atomic"
	"testing"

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
type fakeGit struct{}

func (fakeGit) ChangedFiles(context.Context, string, domain.GitOpts) ([]string, error) {
	return nil, nil
}

func (fakeGit) CurrentBranch(context.Context, string) string { return "main" }

func (fakeGit) HeadSHA(context.Context, string) string { return "abc" }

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
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			posts.Add(1)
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
	return srv, &posts
}

// depsFor builds scan dependencies that talk to srv through its HTTP doer,
// with REDALERT_HOME in a temp directory, the given API key and tty flag.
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
			return client.New(u, key, ua, client.Options{
				HTTPDoer:    srv.Client(),
				Concurrency: opts.Concurrency,
				PollTimeout: opts.PollTimeout,
			})
		},
		git:        fakeGit{},
		isTerminal: func(io.Reader) bool { return tty },
	}
}

// execScanOnline runs `redalert scan <args...>` with stdin "\n".
func execScanOnline(t *testing.T, deps scanDeps, args ...string) scanRun {
	t.Helper()
	return execScanOnlineStdin(t, deps, "\n", args...)
}

// execScanOnlineStdin runs `redalert scan <args...>` with stdin set to stdin.
// The root carries the global --quiet and --verbose flags and the same logger
// wiring as the production root, redacting the API key from diagnostics.
func execScanOnlineStdin(t *testing.T, deps scanDeps, stdin string, args ...string) scanRun {
	t.Helper()
	var verbose, quiet bool
	redactor := domain.NewRedactor(deps.getenv(config.APIKeyEnvVar))

	root := &cobra.Command{
		Use:           rootCommandName,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			logger := newLogger(cmd.ErrOrStderr(), logLevel(verbose, quiet), redactor)
			cmd.SetContext(withLogger(cmd.Context(), logger))
			return nil
		},
	}
	root.PersistentFlags().BoolVar(&verbose, flagVerbose, false, "enable debug logging on stderr")
	root.PersistentFlags().BoolVar(&quiet, flagQuiet, false, "only log warnings and errors on stderr")
	root.AddCommand(newScanCommand(deps))

	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"scan"}, args...))

	err := root.Execute()
	return scanRun{stdout: out.String(), stderr: errBuf.String(), err: err}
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
	if !strings.Contains(run.stderr, "Lotes") {
		t.Fatalf("stderr missing progress output:\n%s", run.stderr)
	}

	run = execScanOnline(t, deps, "--path", root, "--yes", "--fail-on", "critical", "--quiet")
	if run.err != nil {
		t.Fatalf("quiet scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stderr, "Lotes") {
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
