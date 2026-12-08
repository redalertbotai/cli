package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/red-alert-bot-cli/internal/config"
	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// sourceMarker is file content that must never appear in dry-run output.
const sourceMarker = "SOURCE_CONTENT_MARKER_9d1e"

// scanRun is the captured result of one scan command invocation.
type scanRun struct {
	stdout string
	stderr string
	err    error
}

// newScanWorkspace creates a temporary workspace with a Go manifest, a source
// file containing sourceMarker, and sensitive files that must be skipped.
func newScanWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":           "module example.com/app\n\ngo 1.23\n",
		"main.go":          "package main\n\n// " + sourceMarker + "\nfunc main() {}\n",
		"zeta/handler.go":  "package zeta\n",
		"alpha/service.go": "package alpha\n",
		".env":             "API_TOKEN=" + testKey + "\n",
		"certs/server.key": "-----BEGIN PRIVATE KEY-----\n",
		"certs/id_rsa":     "not a real key\n",
	}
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

// execScan executes `redalert scan <args...>` with an isolated config home.
func execScan(t *testing.T, args ...string) scanRun {
	t.Helper()
	home := t.TempDir()
	deps := scanDeps{getenv: func(key string) string {
		if key == config.HomeEnvVar {
			return home
		}
		return ""
	}}

	root := &cobra.Command{
		Use:           "redalert",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(newScanCommand(deps))

	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(append([]string{"scan"}, args...))

	err := root.Execute()
	return scanRun{stdout: out.String(), stderr: errBuf.String(), err: err}
}

func TestScanDryRunPrintsOnlyPathsAndSizes(t *testing.T) {
	root := newScanWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	if strings.Contains(run.stdout, sourceMarker) {
		t.Fatalf("dry-run output leaked source content:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, testKey) {
		t.Fatalf("dry-run output leaked a secret")
	}
	for _, want := range []string{"Dry run: no network requests were made.", "Scope: full", "main.go", "go.mod", "Skipped files:", "sensitive"} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, run.stdout)
		}
	}
}

func TestScanDryRunOutputIsSorted(t *testing.T) {
	root := newScanWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	alpha := strings.Index(run.stdout, "alpha/service.go")
	zeta := strings.Index(run.stdout, "zeta/handler.go")
	if alpha < 0 || zeta < 0 || alpha > zeta {
		t.Fatalf("source files not sorted by path:\n%s", run.stdout)
	}
}

func TestScanDryRunWritesOutFileOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits are not meaningful on windows")
	}
	root := newScanWorkspace(t)
	out := filepath.Join(t.TempDir(), "report.txt")

	run := execScan(t, "--dry-run", "--path", root, "--out", out)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if !strings.Contains(string(data), "main.go") {
		t.Fatalf("report missing expected path:\n%s", data)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat report: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("report mode = %o, want 0600", perm)
	}
}

func TestScanPartialBYOKFailsWithCanonicalMessage(t *testing.T) {
	root := newScanWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root, "--llm-base-url", "http://localhost:8080")
	if run.err == nil {
		t.Fatal("expected partial BYOK override to fail")
	}
	if run.err.Error() != canonicalPartialOverride {
		t.Fatalf("error = %q, want %q", run.err.Error(), canonicalPartialOverride)
	}
}

func TestScanCompleteBYOKDoesNotLeakKeyOrPersist(t *testing.T) {
	root := newScanWorkspace(t)
	home := t.TempDir()
	deps := scanDeps{getenv: func(key string) string {
		if key == config.HomeEnvVar {
			return home
		}
		return ""
	}}
	cmd := &cobra.Command{Use: "redalert", SilenceErrors: true, SilenceUsage: true}
	cmd.AddCommand(newScanCommand(deps))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"scan", "--dry-run", "--path", root,
		"--llm-base-url", "https://llm.example.com/v1",
		"--llm-api-key", testKey,
		"--llm-model", "test-model",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("complete BYOK dry-run failed: %v", err)
	}
	if strings.Contains(out.String()+errBuf.String(), testKey) {
		t.Fatal("LLM API key leaked into command output")
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read home: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("scan persisted files into config home: %v", entries)
	}
}

func TestScanWithoutDryRunIsUnavailable(t *testing.T) {
	root := newScanWorkspace(t)

	run := execScan(t, "--path", root)
	if run.err == nil || run.err != ErrSubmissionUnavailable {
		t.Fatalf("error = %v, want ErrSubmissionUnavailable", run.err)
	}
}

func TestScanDiffAndStagedAreMutuallyExclusive(t *testing.T) {
	root := newScanWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root, "--diff", "main", "--staged")
	if run.err == nil {
		t.Fatal("expected --diff and --staged to conflict")
	}
}

func TestScanRejectsInvalidFlags(t *testing.T) {
	root := newScanWorkspace(t)
	cases := map[string][]string{
		"fail-on":        {"--dry-run", "--path", root, "--fail-on", "severe"},
		"format":         {"--dry-run", "--path", root, "--format", "xml"},
		"dry-run-format": {"--dry-run", "--path", root, "--format", "json"},
		"max-payload":    {"--dry-run", "--path", root, "--max-payload-chars", "0"},
		"diff-empty":     {"--dry-run", "--path", root, "--diff", ""},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if run := execScan(t, args...); run.err == nil {
				t.Fatalf("expected error for %v", args)
			}
		})
	}
}

func TestRenderDryRunGroupsSkippedByReason(t *testing.T) {
	result := domain.ScanResult{
		Scope:  domain.ScopeDiff,
		Stacks: []domain.Stack{"node", "go"},
		Skipped: []domain.SkippedFile{
			{Path: "b.bin", Reason: domain.SkipReasonBinary},
			{Path: "a.key", Reason: domain.SkipReasonSensitive},
			{Path: "a.bin", Reason: domain.SkipReasonBinary},
		},
	}
	var buf bytes.Buffer
	if err := renderDryRun(&buf, result); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Scope: diff") || !strings.Contains(out, "Stacks: go, node") {
		t.Fatalf("unexpected header:\n%s", out)
	}
	binary := strings.Index(out, "binary (2)")
	sensitive := strings.Index(out, "sensitive (1)")
	if binary < 0 || sensitive < 0 || binary > sensitive {
		t.Fatalf("skip reasons not grouped and sorted:\n%s", out)
	}
	if strings.Index(out, "a.bin") > strings.Index(out, "b.bin") {
		t.Fatalf("skipped paths not sorted:\n%s", out)
	}
}
