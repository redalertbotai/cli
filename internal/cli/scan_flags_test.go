package cli

import (
	"errors"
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
		"maximum own wait per batch on HTTP 429",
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
		"Not evaluated (infrastructure and config not sent to analysis): 3",
		".github/workflows/ci.yml",
		"Dockerfile",
		"scripts/install.sh",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("dry-run missing %q:\n%s", want, run.stdout)
		}
	}
	if !strings.Contains(run.stdout, "Coverage: primary files 1/1 in batches") {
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
	if !strings.Contains(run.stdout, "to analysis): 0") {
		t.Fatalf("--include-infra must leave no not-evaluated infra:\n%s", run.stdout)
	}
	if !strings.Contains(run.stdout, "Coverage: primary files 4/4 in batches") {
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

func TestScanContextFlagDefaults(t *testing.T) {
	cmd := newScanCommand(scanDeps{})
	noContext, err := cmd.Flags().GetBool(flagNoContextConfig)
	if err != nil || noContext {
		t.Fatalf("--%s default = %v (%v), want false", flagNoContextConfig, noContext, err)
	}
	includeDocs, err := cmd.Flags().GetBool(flagIncludeProjectDocs)
	if err != nil || includeDocs {
		t.Fatalf("--%s default = %v (%v), want false", flagIncludeProjectDocs, includeDocs, err)
	}
	retry, err := cmd.Flags().GetInt(flagRetryFailedBatches)
	if err != nil || retry != 1 {
		t.Fatalf("--%s default = %v (%v), want 1", flagRetryFailedBatches, retry, err)
	}
}

func TestScanHelpDocumentsContextAndRetryFlagsInEnglish(t *testing.T) {
	run := execScan(t, "--help")
	if run.err != nil {
		t.Fatalf("--help failed: %v", run.err)
	}
	for _, want := range []string{
		"--no-context-config",
		"--include-project-docs",
		"--retry-failed-batches",
		"extra submission rounds for batches that failed transiently",
		"redalert scan --include-project-docs --dry-run",
		"redalert scan --no-context-config --yes",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("--help missing %q:\n%s", want, run.stdout)
		}
	}
}

func TestScanRejectsRetryFailedBatchesOutOfRangeBeforeNetwork(t *testing.T) {
	root := newScanWorkspace(t)
	for _, value := range []string{"-1", "4"} {
		run := execScan(t, "--path", root, "--retry-failed-batches", value)
		if run.err == nil {
			t.Fatalf("--retry-failed-batches %s: expected validation error", value)
		}
		const want = "--retry-failed-batches must be between 0 and 3"
		if run.err.Error() != want {
			t.Fatalf("--retry-failed-batches %s: error = %q, want %q", value, run.err.Error(), want)
		}
		var validationErr *ValidationError
		if !errors.As(run.err, &validationErr) {
			t.Fatalf("--retry-failed-batches %s: error is not ValidationError: %T", value, run.err)
		}
	}
}

func TestScanAcceptsRetryFailedBatchesBoundsInDryRun(t *testing.T) {
	root := newScanWorkspace(t)
	for _, value := range []string{"0", "3"} {
		if run := execScan(t, "--dry-run", "--path", root, "--retry-failed-batches", value); run.err != nil {
			t.Fatalf("--retry-failed-batches %s returned error: %v", value, run.err)
		}
	}
}

func TestScanContextOptionsReachDryRunScanner(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":        "module example.com/app\n\ngo 1.23\n",
		"main.go":       "package main\n\nfunc main() {}\n",
		"README.md":     "# Project docs marker\n",
		"config.yaml":   "level: info\n",
		"config/x.yaml": "port: 8080\n",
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

	defaults := execScan(t, "--dry-run", "--path", root)
	if defaults.err != nil {
		t.Fatalf("dry-run failed: %v", defaults.err)
	}
	// Without --include-project-docs, README.md is not sent (no batch/context
	// entry) but must be present in Skipped as not_source, never dropped silently.
	if !strings.Contains(defaults.stdout, "Skipped files:") || !containsSkippedPath(defaults.stdout, "README.md", domain.SkipReasonNotSource) {
		t.Fatalf("README must be listed as %s in Skipped without --include-project-docs:\n%s", domain.SkipReasonNotSource, defaults.stdout)
	}
	if strings.Contains(defaults.stdout, "context: true") {
		t.Fatalf("no context file expected without --include-project-docs:\n%s", defaults.stdout)
	}
	for _, line := range strings.Split(defaults.stdout, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "context ") && strings.Contains(line, "README.md") {
			t.Fatalf("README must not be a context copy without --include-project-docs:\n%s", defaults.stdout)
		}
	}

	withDocs := execScan(t, "--dry-run", "--path", root, "--include-project-docs")
	if withDocs.err != nil {
		t.Fatalf("dry-run --include-project-docs failed: %v", withDocs.err)
	}
	if !strings.Contains(withDocs.stdout, "README.md") {
		t.Fatalf("--include-project-docs must list README.md as context:\n%s", withDocs.stdout)
	}
	if strings.Contains(withDocs.stdout, "Project docs marker") {
		t.Fatalf("dry-run leaked document content:\n%s", withDocs.stdout)
	}

	noContext := execScan(t, "--dry-run", "--path", root, "--no-context-config")
	if noContext.err != nil {
		t.Fatalf("dry-run --no-context-config failed: %v", noContext.err)
	}
	if strings.Contains(noContext.stdout, "port: 8080") || strings.Contains(noContext.stdout, "level: info") {
		t.Fatalf("dry-run leaked config content:\n%s", noContext.stdout)
	}
}

// containsSkippedPath reports whether the dry-run output lists path under the
// given skip reason group, for example "  not_source (2)\n    README.md".
func containsSkippedPath(out, path, reason string) bool {
	inReason := false
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, reason+" (") {
			inReason = true
			continue
		}
		if inReason {
			if trimmed == path {
				return true
			}
			// A new top-level reason group or a non-indented line ends the group.
			if !strings.HasPrefix(line, "    ") {
				inReason = false
			}
		}
	}
	return false
}
