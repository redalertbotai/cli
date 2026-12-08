package scanner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// gitTestEnv returns an isolated environment for git commands in tests: no
// system or global config, and a fixed local identity.
func gitTestEnv() []string {
	return append(os.Environ(),
		"GIT_CEILING_DIRECTORIES="+os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.invalid",
	)
}

// runGit runs git in dir for test setup and fails the test on error.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitTestEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// writeFile creates parent directories and writes content under root.
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// isolateGitCeiling stops git repository discovery at the temp directory so a
// t.TempDir() inside an enclosing work tree cannot be mistaken for a repository.
// It sets the process environment because the GitCLI inherits it.
func isolateGitCeiling(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
}

// requireGit skips the test when the git binary is unavailable.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available in PATH")
	}
}

// newTestRepo creates a repository with one committed file and returns its root.
func newTestRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	writeFile(t, root, "README.md", "base\n")
	runGit(t, root, "add", "README.md")
	runGit(t, root, "commit", "-q", "-m", "base")
	runGit(t, root, "tag", "base")
	return root
}

func TestGitCLIStagedListsOnlyAddedAndModifiedIndexFiles(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	writeFile(t, root, "svc/new.go", "package svc\n")
	runGit(t, root, "add", "svc/new.go")
	// Unstaged modification must not appear in the staged scope.
	writeFile(t, root, "README.md", "unstaged change\n")
	// Staged deletion must be excluded by --diff-filter=ACMR.
	runGit(t, root, "rm", "-q", "--cached", "README.md")

	got, err := NewGitCLI().ChangedFiles(context.Background(), root, domain.GitOpts{Scope: domain.ScopeStaged})
	if err != nil {
		t.Fatalf("ChangedFiles staged: %v", err)
	}
	want := []string{"svc/new.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("staged = %v, want %v", got, want)
	}
}

func TestGitCLIDiffListsFilesBetweenBaseAndHead(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	writeFile(t, root, "internal/app/handler.go", "package app\n")
	writeFile(t, root, "docs/notes.md", "notes\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "feature")

	got, err := NewGitCLI().ChangedFiles(context.Background(), root, domain.GitOpts{
		Scope:   domain.ScopeDiff,
		BaseRef: "base",
	})
	if err != nil {
		t.Fatalf("ChangedFiles diff: %v", err)
	}
	want := []string{"docs/notes.md", "internal/app/handler.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diff = %v, want %v", got, want)
	}
}

func TestGitCLIPathsRelativeToRepoRootWhenRootIsSubdirectory(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	writeFile(t, root, "pkg/a/a.go", "package a\n")
	runGit(t, root, "add", "pkg/a/a.go")

	sub := filepath.Join(root, "pkg")
	got, err := NewGitCLI().ChangedFiles(context.Background(), sub, domain.GitOpts{Scope: domain.ScopeStaged})
	if err != nil {
		t.Fatalf("ChangedFiles from subdir: %v", err)
	}
	want := []string{"pkg/a/a.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("subdir staged = %v, want %v", got, want)
	}
}

func TestGitCLINotARepoReturnsSentinel(t *testing.T) {
	requireGit(t)
	isolateGitCeiling(t)
	dir := t.TempDir()

	_, err := NewGitCLI().ChangedFiles(context.Background(), dir, domain.GitOpts{Scope: domain.ScopeStaged})
	if !errors.Is(err, ErrNotAGitRepo) {
		t.Fatalf("err = %v, want ErrNotAGitRepo", err)
	}
	if !strings.Contains(err.Error(), "NOT_A_GIT_REPO") {
		t.Errorf("error %q lacks NOT_A_GIT_REPO token", err)
	}
}

func TestGitCLIMissingBinaryReturnsSentinelBeforeDiff(t *testing.T) {
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	client := newGitCLIWithLookPath(missing)

	_, err := client.ChangedFiles(context.Background(), t.TempDir(), domain.GitOpts{Scope: domain.ScopeStaged})
	if !errors.Is(err, ErrGitNotFound) {
		t.Fatalf("err = %v, want ErrGitNotFound", err)
	}
	if !strings.Contains(err.Error(), "GIT_NOT_FOUND") {
		t.Errorf("error %q lacks GIT_NOT_FOUND token", err)
	}
}

func TestGitCLIRejectsInvalidOptionsWithoutRunningGit(t *testing.T) {
	calls := 0
	spy := func(string) (string, error) {
		calls++
		return "git", nil
	}
	client := newGitCLIWithLookPath(spy)

	tests := []struct {
		name string
		opts domain.GitOpts
	}{
		{"empty base ref", domain.GitOpts{Scope: domain.ScopeDiff, BaseRef: "  "}},
		{"option-like base ref", domain.GitOpts{Scope: domain.ScopeDiff, BaseRef: "--output=x"}},
		{"full scope unsupported", domain.GitOpts{Scope: domain.ScopeFull}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.ChangedFiles(context.Background(), t.TempDir(), tc.opts); err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
	if calls != 0 {
		t.Errorf("lookPath called %d times, want 0 for invalid options", calls)
	}
}

func TestGitCLIHonorsCanceledContext(t *testing.T) {
	requireGit(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewGitCLI().ChangedFiles(ctx, t.TempDir(), domain.GitOpts{Scope: domain.ScopeStaged})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestParseNulSeparatedKeepsNamesVerbatimAndSkipsEmptyEntries(t *testing.T) {
	got := parseNulSeparated([]byte("a/b.go\x00\x00c.txt\x00x\ny \"q\"\t.txt\x00"))
	want := []string{"a/b.go", "c.txt", "x\ny \"q\"\t.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseNulSeparated = %v, want %v", got, want)
	}
}

func TestParseNulSeparatedEmptyOutput(t *testing.T) {
	if got := parseNulSeparated(nil); len(got) != 0 {
		t.Errorf("parseNulSeparated(nil) = %v, want empty", got)
	}
}

func TestGitCLIReturnsUnescapedNonASCIIPath(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	name := "café é.txt"
	writeFile(t, root, name, "content\n")
	runGit(t, root, "add", name)

	got, err := NewGitCLI().ChangedFiles(context.Background(), root, domain.GitOpts{Scope: domain.ScopeStaged})
	if err != nil {
		t.Fatalf("ChangedFiles staged: %v", err)
	}
	want := []string{name}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("staged = %q, want %q (no quotes or octal escapes)", got, want)
	}
	if strings.ContainsAny(got[0], `"\`) {
		t.Errorf("path %q contains quoting or escape characters", got[0])
	}
}

func TestGitCLIIgnoresUserDiffRelativeConfig(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)
	runGit(t, root, "config", "diff.relative", "true")

	writeFile(t, root, "sub/s.go", "package sub\n")
	runGit(t, root, "add", "sub/s.go")

	// Run from the subdirectory: with diff.relative=true git would report
	// "s.go"; the client must still return paths relative to the repo root.
	sub := filepath.Join(root, "sub")
	got, err := NewGitCLI().ChangedFiles(context.Background(), sub, domain.GitOpts{Scope: domain.ScopeStaged})
	if err != nil {
		t.Fatalf("ChangedFiles from subdir: %v", err)
	}
	want := []string{"sub/s.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("staged with diff.relative=true = %v, want %v", got, want)
	}
}

// writeFakeGit writes a shell script that behaves like a git binary which
// rejects every invocation with "not a git repository". Each invocation is
// appended to calls.log next to the script so tests can assert which commands
// ran.
func writeFakeGit(t *testing.T, dir string) string {
	t.Helper()
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"$(dirname \"$0\")/calls.log\"\n" +
		"echo \"fatal: not a git repository (or any of the parent directories): .git\" >&2\n" +
		"exit 128\n"
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	return path
}

func TestGitCLINotARepoFromFakeGitBinaryWithoutRealRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake git shell script requires a POSIX shell")
	}
	dir := t.TempDir()
	fake := writeFakeGit(t, dir)
	client := newGitCLIWithLookPath(func(string) (string, error) { return fake, nil })

	_, err := client.ChangedFiles(context.Background(), t.TempDir(), domain.GitOpts{Scope: domain.ScopeStaged})
	if !errors.Is(err, ErrNotAGitRepo) {
		t.Fatalf("err = %v, want ErrNotAGitRepo", err)
	}
	if !strings.Contains(err.Error(), "fatal: not a git repository") {
		t.Errorf("error %q lacks bounded git diagnostic", err)
	}

	logBytes, readErr := os.ReadFile(filepath.Join(dir, "calls.log"))
	if readErr != nil {
		t.Fatalf("read calls.log: %v", readErr)
	}
	calls := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	if len(calls) != 1 || !strings.Contains(calls[0], "rev-parse --is-inside-work-tree") {
		t.Errorf("git invocations = %q, want only rev-parse before failing", calls)
	}
}
