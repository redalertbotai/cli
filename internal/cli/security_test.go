package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/report"
)

func TestWriteReportPathsRejectSymlinksAndWriteAtomically(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on windows")
	}
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "report.out")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := writeDryRunReport(cmd, link, domain.ScanResult{}, domain.BatchPlan{}, 250000); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("writeDryRunReport error = %v, want symlink rejection", err)
	}
	renderer, err := report.NewRenderer(report.FormatJSON, report.RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	consolidated := domain.Consolidate(domain.RawAnalysisResult{}, domain.ReportMetadata{})
	if err := renderReport(cmd, link, renderer, consolidated); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("renderReport error = %v, want symlink rejection", err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "original" {
		t.Fatalf("symlink target changed: data=%q err=%v", data, err)
	}

	// A pre-existing regular report is replaced with 0600 and a fresh parent
	// directory is created owner-only, leaving no temporary files behind.
	out := filepath.Join(dir, "newdir", "sub", "report.txt")
	if err := writeDryRunReport(cmd, out, domain.ScanResult{Scope: domain.ScopeFull}, domain.BatchPlan{}, 250000); err != nil {
		t.Fatalf("writeDryRunReport regular: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("report mode = %o, want 0600", perm)
	}
	parent, err := os.Stat(filepath.Dir(out))
	if err != nil {
		t.Fatal(err)
	}
	if perm := parent.Mode().Perm(); perm != 0o700 {
		t.Fatalf("new report directory mode = %o, want 0700", perm)
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(out), ".redalert-report-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary report files left behind: %v", leftovers)
	}
}

func TestRenderDryRunSanitizesControlCharacters(t *testing.T) {
	result := domain.ScanResult{
		Scope:  domain.ScopeFull,
		Stacks: []domain.Stack{domain.Stack("go\x1b[31m")},
		Files: []domain.SourceFile{{
			Path:      "src/evil\x1b]52;c;payload\x07.go",
			Language:  "go",
			SizeBytes: 10,
		}},
		Skipped: []domain.SkippedFile{{
			Path:   "skip\x1bpath\x7f",
			Reason: domain.SkipReasonBinary,
		}},
	}
	plan := domain.BatchPlan{
		Batches: []domain.AnalysisBatch{{
			Index: 1,
			Total: 1,
			Files: []domain.BatchFile{{Path: "src/evil\x1b]52;c;payload\x07.go", Role: domain.RoleShared}},
		}},
	}
	var buf bytes.Buffer
	if err := renderDryRun(&buf, result, plan, 250000); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()
	for _, bad := range []string{"\x1b", "\x07", "\x7f"} {
		if strings.Contains(out, bad) {
			t.Fatalf("dry-run output contains control character %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "src/evil]52;c;payload.go") {
		t.Fatalf("dry-run output lost visible path text:\n%s", out)
	}
}
