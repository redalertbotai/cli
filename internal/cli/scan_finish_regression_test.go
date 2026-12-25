package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// lastNonEmptyLine returns the last non-empty trimmed line of s.
func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// assertReportOnlyStdout fails the test if stdout carries any progress text;
// the report on stdout must contain only report content.
func assertReportOnlyStdout(t *testing.T, stdout string) {
	t.Helper()
	for _, marker := range []string{
		"Preparing analysis", "Scanning workspace", "Planning batches",
		"Analyzing batches", "Rendering report", "Waiting for API rate limit",
	} {
		if strings.Contains(stdout, marker) {
			t.Fatalf("stdout leaked progress %q:\n%s", marker, stdout)
		}
	}
	if strings.Contains(stdout, "\r") {
		t.Fatalf("stdout report contains a carriage return")
	}
}

// TestScanOnlineFinishBeforePartialReport proves that a partially failed scan
// finishes the progress line before rendering the report and returning the
// combined error: coverage, failedBatchFiles and errors stay honest and the
// exit code is preserved.
func TestScanOnlineFinishBeforePartialReport(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := newPartialBatchServer(t)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "none")
	if run.err == nil {
		t.Fatalf("partial scan succeeded, want error\nstdout:\n%s", run.stdout)
	}
	if got := ExitCode(run.err); got != ExitFailure {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, ExitFailure, run.err)
	}
	if !strings.Contains(run.err.Error(), "partial scan: 2/3 batches completed") {
		t.Fatalf("error = %q, want partial scan 2/3", run.err.Error())
	}

	// The final stderr line before the report is the reporting phase; the
	// progress renderer finished before the report was rendered.
	if got := lastNonEmptyLine(run.stderr); got != "Rendering report..." {
		t.Fatalf("stderr did not end with the reporting phase before the report: last=%q\n%s", got, run.stderr)
	}
	assertReportOnlyStdout(t, run.stdout)

	var report struct {
		SchemaVersion string       `json:"schemaVersion"`
		Coverage      coverageJSON `json:"coverage"`
		Errors        []struct {
			BatchIndex int    `json:"batchIndex"`
			Code       string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.SchemaVersion != "1.0" {
		t.Fatalf("schemaVersion = %q, want 1.0", report.SchemaVersion)
	}
	c := report.Coverage
	if c.BatchesTotal != 3 || c.BatchesCompleted != 2 || c.BatchesFailed != 1 {
		t.Fatalf("coverage = %+v, want total=3 completed=2 failed=1", c)
	}
	if len(c.FailedBatchFiles) != 1 {
		t.Fatalf("failedBatchFiles = %v, want one file", c.FailedBatchFiles)
	}
	if len(report.Errors) != 1 || report.Errors[0].BatchIndex != 2 || report.Errors[0].Code != "MCP_REJECTED" {
		t.Fatalf("errors = %+v, want batch 2 MCP_REJECTED", report.Errors)
	}
}

// TestScanOnlineFinishBeforeGateError proves the --fail-on gate still trips on a
// partial scan and the combined partial+gate error is returned with the gate
// exit code, after the report was rendered and the progress finished.
func TestScanOnlineFinishBeforeGateError(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := newPartialBatchServer(t)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "high")
	if got := ExitCode(run.err); got != ExitFailOnGate {
		t.Fatalf("exit code = %d, want %d (err: %v)", got, ExitFailOnGate, run.err)
	}
	for _, want := range []string{"partial scan: 2/3 batches completed", "MCP_REJECTED", ErrFailOnGate.Error()} {
		if !strings.Contains(run.err.Error(), want) {
			t.Errorf("combined error missing %q: %v", want, run.err)
		}
	}
	if got := lastNonEmptyLine(run.stderr); got != "Rendering report..." {
		t.Fatalf("stderr did not end with the reporting phase: last=%q\n%s", got, run.stderr)
	}
	assertReportOnlyStdout(t, run.stdout)
}

// TestScanOnlineQuotaTerminalFinishBeforeReport proves a terminal quota error on
// one batch is reported as QUOTA_EXCEEDED with the partial report and error, and
// the progress finished before both.
func TestScanOnlineQuotaTerminalFinishBeforeReport(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := retryCoverageServer(t, "quota")
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget,
		"--retry-failed-batches", "1", "--max-rate-wait", "5s", "--fail-on", "none")
	if run.err == nil {
		t.Fatalf("scan with terminal quota succeeded, want error\nstdout:\n%s", run.stdout)
	}
	if !strings.Contains(run.err.Error(), "partial scan: 2/3 batches completed") {
		t.Fatalf("error = %q, want partial scan 2/3", run.err.Error())
	}
	if got := lastNonEmptyLine(run.stderr); got != "Rendering report..." {
		t.Fatalf("stderr did not end with the reporting phase: last=%q\n%s", got, run.stderr)
	}
	assertReportOnlyStdout(t, run.stdout)

	var report struct {
		Coverage coverageJSON `json:"coverage"`
		Errors   []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("stdout is not valid JSON: %v\n%s", err, run.stdout)
	}
	if report.Coverage.BatchesFailed != 1 {
		t.Fatalf("coverage.batchesFailed = %d, want 1", report.Coverage.BatchesFailed)
	}
	if len(report.Errors) != 1 || report.Errors[0].Code != "QUOTA_EXCEEDED" {
		t.Fatalf("errors = %+v, want one QUOTA_EXCEEDED", report.Errors)
	}
}

// TestScanOnlinePartialSARIFSchemaUnchanged proves the SARIF report keeps its
// 2.1.0 schema and carries the coverage counters on a partial scan, with no
// progress leaking into the report.
func TestScanOnlinePartialSARIFSchemaUnchanged(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := newPartialBatchServer(t)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	run := execScanOnline(t, deps, "--path", root, "--format", "sarif", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "none")
	if run.err == nil {
		t.Fatalf("partial SARIF scan succeeded, want error\nstdout:\n%s", run.stdout)
	}
	assertReportOnlyStdout(t, run.stdout)

	var doc struct {
		Version string `json:"version"`
		Runs    []struct {
			Properties struct {
				RedalertCoverage struct {
					FilesInScope     int      `json:"filesInScope"`
					FilesAnalyzed    int      `json:"filesAnalyzed"`
					FailedBatchFiles []string `json:"failedBatchFiles"`
				} `json:"redalertCoverage"`
			} `json:"properties"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &doc); err != nil {
		t.Fatalf("stdout is not valid SARIF JSON: %v\n%s", err, run.stdout)
	}
	if doc.Version != "2.1.0" {
		t.Fatalf("SARIF version = %q, want 2.1.0", doc.Version)
	}
	if len(doc.Runs) == 0 {
		t.Fatalf("SARIF has no runs:\n%s", run.stdout)
	}
	c := doc.Runs[0].Properties.RedalertCoverage
	if c.FilesInScope != 3 || c.FilesAnalyzed != 2 || len(c.FailedBatchFiles) != 1 {
		t.Fatalf("SARIF coverage = %+v, want inScope=3 analyzed=2 failedFiles=1", c)
	}
}

// TestScanOnlineOutReportKeepsProgressOnStderr proves an --out report contains
// no progress text, no control sequences and no secrets, while progress goes to
// stderr only.
func TestScanOnlineOutReportKeepsProgressOnStderr(t *testing.T) {
	root := writeOnlineWorkspace(t, map[string]string{
		"main.go": "package main\n\n// " + sourceMarker + "\nfunc main(){}\n",
	})
	srv, rl := newRateLimitServer(t, 1)
	deps, _ := withFakeTime(depsFor(t, srv, onlineAPIKey, false))

	out := scanOutReportPath(t, "json")
	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--out", out,
		"--yes", "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan with --out failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	if run.stdout != "" {
		t.Fatalf("stdout = %q, want empty when --out is set", run.stdout)
	}
	if !strings.Contains(run.stderr, "Analyzing batches") {
		t.Fatalf("progress missing from stderr with --out:\n%s", run.stderr)
	}
	if got, want := lastNonEmptyLine(run.stderr), "Report created at: "+out; got != want {
		t.Fatalf("last stderr line = %q, want %q\nstderr:\n%s", got, want, run.stderr)
	}

	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	report := string(content)
	for _, marker := range []string{"Analyzing batches", "Rendering report", "Preparing analysis"} {
		if strings.Contains(report, marker) {
			t.Fatalf("--out report leaked progress %q:\n%s", marker, report)
		}
	}
	if strings.Contains(report, "\r") || strings.Contains(report, ansiEscape) {
		t.Fatalf("--out report contains control sequences")
	}
	if strings.Contains(report, onlineAPIKey) || strings.Contains(report, sourceMarker) {
		t.Fatalf("--out report leaked a secret or source content")
	}

	rl.mu.Lock()
	authSeen := append([]string(nil), rl.authSeen...)
	rl.mu.Unlock()
	for _, auth := range authSeen {
		if auth != "" && (strings.Contains(report, auth) || strings.Contains(run.stderr, auth)) {
			t.Fatalf("output leaked the Authorization header")
		}
	}
}
