package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/report"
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
	for _, want := range []string{"Dry run: no network requests were made.", "Scope: full", "budget: 250000 chars per batch", "main.go", "go.mod", "Skipped files:", "sensitive"} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, run.stdout)
		}
	}
}

func TestScanDryRunOutputIsSorted(t *testing.T) {
	root := newScanWorkspace(t)

	first := execScan(t, "--dry-run", "--path", root)
	if first.err != nil {
		t.Fatalf("dry-run failed: %v", first.err)
	}
	second := execScan(t, "--dry-run", "--path", root)
	if second.err != nil {
		t.Fatalf("dry-run failed: %v", second.err)
	}
	if first.stdout != second.stdout {
		t.Fatalf("dry-run output is not deterministic:\n%s\n---\n%s", first.stdout, second.stdout)
	}
	header := "Batches: "
	headerAt := strings.Index(first.stdout, header)
	if headerAt < 0 {
		t.Fatalf("missing batch count:\n%s", first.stdout)
	}
	fields := strings.Fields(first.stdout[headerAt+len(header):])
	count, err := strconv.Atoi(fields[0])
	if err != nil || count < 1 {
		t.Fatalf("invalid batch count %q:\n%s", fields[0], first.stdout)
	}
	prev := -1
	for i := 1; i <= count; i++ {
		pos := strings.Index(first.stdout, fmt.Sprintf("Batch %d/%d", i, count))
		if pos < 0 || pos <= prev {
			t.Fatalf("batches not listed in index order:\n%s", first.stdout)
		}
		prev = pos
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
	if err := renderDryRun(&buf, result, domain.BatchPlan{}, 500000); err != nil {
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

func TestRenderDryRunListsBatchesWithoutSourceContent(t *testing.T) {
	result := domain.ScanResult{
		Scope:  domain.ScopeFull,
		Stacks: []domain.Stack{"go"},
		Files: []domain.SourceFile{
			{Path: "internal/a.go", Language: "go", SizeBytes: 10, Content: []byte(sourceMarker)},
			{Path: "internal/b.go", Language: "go", SizeBytes: 20, Content: []byte(sourceMarker)},
		},
		Manifests: []domain.ManifestFile{{Path: "go.mod", Ecosystem: "go", SizeBytes: 5, Content: []byte(sourceMarker)}},
	}
	plan := domain.BatchPlan{
		TotalFiles: 2,
		TotalChars: 1200,
		Batches: []domain.AnalysisBatch{
			{
				Index:      2,
				Total:      2,
				TotalChars: 300,
				Files:      []domain.BatchFile{{Path: "internal/b.go", Role: domain.RoleService, SizeBytes: 20}},
			},
			{
				Index:      1,
				Total:      2,
				TotalChars: 900,
				Files: []domain.BatchFile{
					{Path: "internal/a.go", Role: domain.RoleEntrypoint, SizeBytes: 10},
					{Path: "internal/c.go", Role: domain.RoleService, SizeBytes: 30},
				},
				Manifests: []domain.ManifestFile{{Path: "go.mod", Ecosystem: "go", SizeBytes: 5}},
			},
		},
		Skipped: []domain.SkippedFile{{Path: "big.go", Reason: domain.SkipReasonBatchBudget}},
	}

	var buf bytes.Buffer
	if err := renderDryRun(&buf, result, plan, 250000); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, sourceMarker) {
		t.Fatalf("dry-run output leaked source content:\n%s", out)
	}
	if !strings.Contains(out, "Batches: 2") {
		t.Fatalf("missing batch count:\n%s", out)
	}
	first := strings.Index(out, "Batch 1/2")
	second := strings.Index(out, "Batch 2/2")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("batches not ordered by index:\n%s", out)
	}
	if !strings.Contains(out, "entrypoint=1 service=1") {
		t.Fatalf("roles should be ordered by precedence:\n%s", out)
	}
	if !strings.Contains(out, "batch_budget_exceeded (1)") {
		t.Fatalf("budget skip not grouped by reason:\n%s", out)
	}
	if strings.Index(out, "internal/a.go") > strings.Index(out, "internal/c.go") {
		t.Fatalf("batch files not sorted by path:\n%s", out)
	}
}

func TestRenderReportWritesOutFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath := filepath.Join(dir, "nested", "report.json")

	renderer, err := report.NewRenderer(report.FormatJSON, report.RenderOptions{})
	if err != nil {
		t.Fatalf("build renderer: %v", err)
	}
	cmd := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	rep := domain.Consolidate(domain.RawAnalysisResult{}, domain.ReportMetadata{Scope: "workspace"})
	if err := renderReport(cmd, outPath, renderer, rep); err != nil {
		t.Fatalf("renderReport: %v", err)
	}

	if got := stdout.String(); got != "" {
		t.Fatalf("stdout not clean: %q", got)
	}
	if !strings.Contains(stderr.String(), "Report saved to "+outPath) {
		t.Fatalf("stderr missing confirmation: %q", stderr.String())
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat out file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("out file perm = %o, want 600", perm)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out file: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("out file is empty")
	}
}

func TestResolveBatchCharsDynamicLimitsAndOverride(t *testing.T) {
	tests := []struct {
		name          string
		authMax       int64
		limits        domain.IngressLimits
		limitsOK      bool
		override      int64
		payloadCap    int64
		payloadCapSet bool
		want          int64
	}{
		{
			name:     "ingress unavailable falls back to 250000",
			authMax:  500000,
			limitsOK: false,
			want:     250000,
		},
		{
			name:     "uses maxDiffChars below payload ceiling",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxDiffChars: 400000, MaxPayloadChars: 500000},
			want:     400000,
		},
		{
			name:     "keeps 15 percent margin below maxPayloadChars",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxDiffChars: 500000, MaxPayloadChars: 400000},
			want:     340000,
		},
		{
			name:     "missing maxDiffChars falls back to 250000 bounded by payload",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxPayloadChars: 500000},
			want:     250000,
		},
		{
			name:     "missing maxDiffChars falls back and respects lower payload",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxPayloadChars: 150000},
			want:     150000,
		},
		{
			name:     "override lower than API is honored",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxDiffChars: 400000, MaxPayloadChars: 500000},
			override: 120000,
			want:     120000,
		},
		{
			name:     "override above API is capped by API",
			authMax:  500000,
			limitsOK: true,
			limits:   domain.IngressLimits{MaxDiffChars: 400000, MaxPayloadChars: 500000},
			override: 900000,
			want:     400000,
		},
		{
			name:          "explicit max-payload-chars caps budget",
			authMax:       500000,
			limitsOK:      true,
			limits:        domain.IngressLimits{MaxDiffChars: 400000, MaxPayloadChars: 500000},
			payloadCap:    1500,
			payloadCapSet: true,
			want:          1500,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveBatchChars(tt.authMax, tt.limits, tt.limitsOK, tt.override, tt.payloadCap, tt.payloadCapSet)
			if got != tt.want {
				t.Fatalf("resolveBatchChars = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestScanRejectsInvalidMaxBatchChars(t *testing.T) {
	root := newScanWorkspace(t)
	if run := execScan(t, "--dry-run", "--path", root, "--max-batch-chars", "0"); run.err == nil {
		t.Fatal("expected error for --max-batch-chars 0")
	}
	if run := execScan(t, "--dry-run", "--path", root, "--max-batch-chars", "-5"); run.err == nil {
		t.Fatal("expected error for negative --max-batch-chars")
	}
}
