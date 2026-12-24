package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// newInfraWorkspace creates a workspace with a Go entrypoint and curated
// infrastructure files for dry-run coverage checks.
func newInfraWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                   "module example.com/app\n\ngo 1.23\n",
		"main.go":                  "package main\n\nfunc main() {}\n",
		".github/workflows/ci.yml": "name: ci\non: push\n",
		"Dockerfile":               "FROM scratch\n",
		"scripts/install.sh":       "#!/bin/sh\necho ok\n",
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

func TestScanHelpDocumentsNewFlagsInEnglish(t *testing.T) {
	run := execScan(t, "--help")
	if run.err != nil {
		t.Fatalf("--help failed: %v", run.err)
	}
	for _, want := range []string{
		"--include-infra",
		"analyze curated infrastructure files",
		"--max-rate-wait",
		"maximum total wait per batch for HTTP 429",
		"--poll-timeout",
		"(default 6m0s)",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("--help missing %q:\n%s", want, run.stdout)
		}
	}
}

func TestScanRejectsNonPositiveMaxRateWaitBeforeNetwork(t *testing.T) {
	root := newScanWorkspace(t)
	for _, value := range []string{"0", "0s", "-1s"} {
		run := execScan(t, "--path", root, "--max-rate-wait", value)
		if run.err == nil {
			t.Fatalf("--max-rate-wait %s: expected validation error", value)
		}
		if !strings.Contains(run.err.Error(), "--max-rate-wait must be positive") {
			t.Fatalf("--max-rate-wait %s: unexpected error %v", value, run.err)
		}
	}
}

func TestScanDefaultPollTimeoutAndMaxRateWait(t *testing.T) {
	if defaultPollTimeout != 360*time.Second {
		t.Fatalf("defaultPollTimeout = %v, want 360s", defaultPollTimeout)
	}
	if defaultMaxRateWait != 5*time.Minute {
		t.Fatalf("defaultMaxRateWait = %v, want 5m", defaultMaxRateWait)
	}
	cmd := newScanCommand(scanDeps{})
	pollTimeout, err := cmd.Flags().GetDuration(flagPollTimeout)
	if err != nil || pollTimeout != 360*time.Second {
		t.Fatalf("--%s default = %v (%v), want 360s", flagPollTimeout, pollTimeout, err)
	}
	maxRateWait, err := cmd.Flags().GetDuration(flagMaxRateWait)
	if err != nil || maxRateWait != 5*time.Minute {
		t.Fatalf("--%s default = %v (%v), want 5m", flagMaxRateWait, maxRateWait, err)
	}
	includeInfra, err := cmd.Flags().GetBool(flagIncludeInfra)
	if err != nil || includeInfra {
		t.Fatalf("--%s default = %v (%v), want false", flagIncludeInfra, includeInfra, err)
	}
}

func TestScanDryRunListsNotEvaluatedByDefault(t *testing.T) {
	root := newInfraWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	for _, want := range []string{
		"Not evaluated (infrastructure, use --include-infra to analyze): 3",
		".github/workflows/ci.yml",
		"Dockerfile",
		"scripts/install.sh",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("dry-run missing %q:\n%s", want, run.stdout)
		}
	}
	if !strings.Contains(run.stdout, "Coverage: source files 1/1 in batches") {
		t.Errorf("infra files must not count as source files without --include-infra:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "name: ci") || strings.Contains(run.stdout, "FROM scratch") {
		t.Fatalf("dry-run leaked infra content:\n%s", run.stdout)
	}
}

func TestScanDryRunIncludeInfraAddsFilesAndConfigRole(t *testing.T) {
	root := newInfraWorkspace(t)

	run := execScan(t, "--dry-run", "--path", root, "--include-infra")
	if run.err != nil {
		t.Fatalf("dry-run --include-infra failed: %v", run.err)
	}
	if !strings.Contains(run.stdout, "use --include-infra to analyze): 0") {
		t.Fatalf("--include-infra must leave no not-evaluated infra:\n%s", run.stdout)
	}
	if !strings.Contains(run.stdout, "Coverage: source files 4/4 in batches") {
		t.Errorf("--include-infra must count infra files in the plan:\n%s", run.stdout)
	}
	if !strings.Contains(run.stdout, "config") {
		t.Errorf("infra files must carry the config role in dry-run:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "name: ci") || strings.Contains(run.stdout, "FROM scratch") {
		t.Fatalf("dry-run leaked infra content:\n%s", run.stdout)
	}
}

func TestScanDryRunGoEntrypointRoleFromCmdPath(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":              "module example.com/app\n\ngo 1.23\n",
		"cmd/app/main.go":     "package main\n\nfunc main() {}\n",
		"internal/app/run.go": "package app\n",
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	run := execScan(t, "--dry-run", "--path", root)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	if !strings.Contains(run.stdout, string(domain.RoleEntrypoint)) {
		t.Fatalf("expected an entrypoint role for cmd/app/main.go:\n%s", run.stdout)
	}
}

func TestScanExitCodeAndFailOnUnchangedByNewFlags(t *testing.T) {
	root := newInfraWorkspace(t)
	// Dry-run never reaches the gate; the flags must not change its success.
	for _, args := range [][]string{
		{"--dry-run", "--path", root, "--fail-on", "high"},
		{"--dry-run", "--path", root, "--include-infra", "--fail-on", "none"},
	} {
		if run := execScan(t, args...); run.err != nil {
			t.Fatalf("%v returned error: %v", args, run.err)
		}
	}
}
