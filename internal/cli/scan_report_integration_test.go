package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ansiEscape is the CSI prefix of every ANSI color sequence.
const ansiEscape = "\x1b["

// reportFileExtensions maps each online report format to its --out extension.
var reportFileExtensions = map[string]string{
	"json":     "json",
	"sarif":    "sarif",
	"markdown": "md",
}

// assertOwnerOnlyFile fails the test unless path exists, is non-empty and has
// mode 0600.
func assertOwnerOnlyFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat report %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("report %s is empty", path)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("report %s mode = %o, want 600", path, perm)
	}
}

func TestScanFailedGateAllFormats(t *testing.T) {
	for format, ext := range reportFileExtensions {
		t.Run(format, func(t *testing.T) {
			root := writeOnlineWorkspace(t, map[string]string{
				"main.go": "package main\nfunc main(){}\n",
			})
			srv, _ := newTestServer(t, findingJSON("CRITICAL", "fp-gate"))
			deps := depsFor(t, srv, onlineAPIKey, false)
			out := filepath.Join(t.TempDir(), "report."+ext)

			run := execScanOnline(t, deps, "--path", root, "--format", format, "--out", out,
				"--fail-on", "high", "--yes")
			if !errors.Is(run.err, ErrFailOnGate) {
				t.Fatalf("error = %v, want ErrFailOnGate", run.err)
			}
			if got := ExitCode(run.err); got != ExitFailOnGate {
				t.Fatalf("exit code = %d, want %d", got, ExitFailOnGate)
			}
			// The report is written before the gate decides the exit code.
			assertOwnerOnlyFile(t, out)
		})
	}
}

func TestScanOutPermissions(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)
	out := filepath.Join(t.TempDir(), "a", "b", "report.json")

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--out", out, "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	assertOwnerOnlyFile(t, out)
	if run.stdout != "" {
		t.Fatalf("stdout = %q, want empty when --out is set", run.stdout)
	}
	if !strings.Contains(run.stderr, "Report created at: "+out) {
		t.Fatalf("stderr missing report path confirmation:\n%s", run.stderr)
	}
	if strings.Contains(run.stdout+run.stderr, ansiEscape) {
		t.Fatalf("--out output contains ANSI escape sequences")
	}
}

func TestScanOutReportCreatedPathLocalizedAndQuiet(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		wantText string
	}{
		{name: "english default", wantText: "Report created at: "},
		{name: "portuguese", lang: "pt-BR", wantText: "Relatório criado em: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := writeOnlineWorkspace(t, map[string]string{
				"main.go": "package main\nfunc main(){}\n",
			})
			srv, _ := newTestServer(t, findingJSON("HIGH", "fp-out"))
			deps := depsFor(t, srv, onlineAPIKey, false)
			out := filepath.Join(t.TempDir(), "report.json")

			args := []string{"--path", root, "--format", "json", "--out", out, "--yes", "--fail-on", "critical"}
			if tc.lang != "" {
				args = append(args, "--lang", tc.lang)
			}
			run := execScanOnline(t, deps, args...)
			if run.err != nil {
				t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
			}
			if got, want := lastNonEmptyLine(run.stderr), tc.wantText+out; got != want {
				t.Fatalf("last stderr line = %q, want %q\nstderr:\n%s", got, want, run.stderr)
			}

			quietOut := filepath.Join(t.TempDir(), "quiet-report.json")
			quietArgs := []string{"--path", root, "--format", "json", "--out", quietOut, "--yes", "--quiet", "--fail-on", "critical"}
			if tc.lang != "" {
				quietArgs = append(quietArgs, "--lang", tc.lang)
			}
			quietRun := execScanOnline(t, deps, quietArgs...)
			if quietRun.err != nil {
				t.Fatalf("quiet scan failed: %v\nstderr:\n%s", quietRun.err, quietRun.stderr)
			}
			if got, want := strings.TrimSpace(quietRun.stderr), tc.wantText+quietOut; got != want {
				t.Fatalf("quiet stderr = %q, want only confirmation %q", got, want)
			}
		})
	}
}

func TestScanStdoutRedirectShowsReportPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stdout fd path detection is Unix-specific")
	}
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-redirect"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	reportPath := filepath.Join(t.TempDir(), "report-api.md")
	reportFile, err := os.Create(reportPath)
	if err != nil {
		t.Fatalf("create report file: %v", err)
	}
	t.Cleanup(func() { _ = reportFile.Close() })

	run := execScanOnlineToWriter(t, deps, "\n", reportFile,
		"--path", root, "--format", "markdown", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	last := lastNonEmptyLine(run.stderr)
	const prefix = "Report created at: "
	if !strings.HasPrefix(last, prefix) {
		t.Fatalf("last stderr line = %q, want prefix %q\nstderr:\n%s", last, prefix, run.stderr)
	}
	gotPath, err := filepath.EvalSymlinks(strings.TrimPrefix(last, prefix))
	if err != nil {
		t.Fatalf("resolve reported report path: %v", err)
	}
	wantPath, err := filepath.EvalSymlinks(reportPath)
	if err != nil {
		t.Fatalf("resolve expected report path: %v", err)
	}
	if gotPath != wantPath {
		t.Fatalf("reported report path = %q, want %q", gotPath, wantPath)
	}
	if err := reportFile.Close(); err != nil {
		t.Fatalf("close report file: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	report := string(data)
	if !strings.Contains(report, "# Red Alert Bot — Security Audit Report") {
		t.Fatalf("redirected report missing markdown header:\n%s", report)
	}
	if strings.Contains(report, "Analyzing batches") || strings.Contains(report, "Report created at:") {
		t.Fatalf("redirected report leaked progress:\n%s", report)
	}
	if !strings.Contains(run.stderr, "Analyzing batches") {
		t.Fatalf("progress missing from stderr:\n%s", run.stderr)
	}
}

func TestReportDestination(t *testing.T) {
	if got, ok := reportDestination(nil, "out.json"); !ok || got != "out.json" {
		t.Fatalf("reportDestination(out) = %q, %v; want out.json, true", got, ok)
	}
	if got, ok := reportDestination(&strings.Builder{}, ""); ok || got != "" {
		t.Fatalf("reportDestination(buffer) = %q, %v; want \"\", false", got, ok)
	}
	if runtime.GOOS == "windows" {
		return
	}
	f, err := os.CreateTemp(t.TempDir(), "report-*.md")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer f.Close()
	got, ok := reportDestination(f, "")
	gotEval, gotErr := filepath.EvalSymlinks(got)
	wantEval, wantErr := filepath.EvalSymlinks(f.Name())
	if !ok || gotErr != nil || wantErr != nil || gotEval != wantEval {
		t.Fatalf("reportDestination(file) = %q, %v; want %q, true", got, ok, f.Name())
	}
}

func TestScanNoColorAndOutAreANSIFree(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
	})
	srv, _ := newTestServer(t, findingJSON("HIGH", "fp-1"))
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "terminal", "--no-color", "--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("terminal --no-color scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if strings.Contains(run.stdout, ansiEscape) {
		t.Fatalf("terminal --no-color stdout contains ANSI escape sequences:\n%s", run.stdout)
	}

	for format, ext := range reportFileExtensions {
		out := filepath.Join(t.TempDir(), "report."+ext)
		run := execScanOnline(t, deps, "--path", root, "--format", format, "--out", out, "--yes", "--fail-on", "critical")
		if run.err != nil {
			t.Fatalf("%s --out scan failed: %v\nstderr:\n%s", format, run.err, run.stderr)
		}
		content, err := os.ReadFile(out)
		if err != nil {
			t.Fatalf("read %s report: %v", format, err)
		}
		if strings.Contains(string(content), ansiEscape) {
			t.Fatalf("%s --out report contains ANSI escape sequences", format)
		}
	}
}

func TestScanDependencyFromWire(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\nfunc main(){}\n",
		"pom.xml": "<project/>\n",
	})
	const depJSON = `{"manifest":"pom.xml","packageName":"x","installedVersion":"1.0.0","fixedVersion":"1.0.1","cveId":"CVE-0000-0001","severity":"CRITICAL","summary":"S"}`
	srv, _ := newTestServerWithDeps(t, "", depJSON)
	deps := depsFor(t, srv, onlineAPIKey, false)

	// (a) The SCA entry reaches the JSON report's dependencies[] list.
	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes", "--fail-on", "critical")
	if run.err == nil || !errors.Is(run.err, ErrFailOnGate) {
		t.Fatalf("error = %v, want ErrFailOnGate: SCA CRITICAL must trip --fail-on critical", run.err)
	}
	var report struct {
		Dependencies []struct {
			Manifest string `json:"manifest"`
			CveID    string `json:"cveId"`
			Severity string `json:"severity"`
		} `json:"dependencies"`
		Summary struct {
			HighestSeverity string `json:"highestSeverity"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if len(report.Dependencies) != 1 {
		t.Fatalf("dependencies = %d, want 1:\n%s", len(report.Dependencies), run.stdout)
	}
	dep := report.Dependencies[0]
	if dep.Severity != "CRITICAL" || dep.CveID != "CVE-0000-0001" || dep.Manifest != "pom.xml" {
		t.Fatalf("dependency = %+v, want CRITICAL CVE-0000-0001 in pom.xml", dep)
	}
	// (b) HighestSeverity considers SCA findings.
	if report.Summary.HighestSeverity != "CRITICAL" {
		t.Fatalf("summary.highestSeverity = %q, want CRITICAL", report.Summary.HighestSeverity)
	}
}
