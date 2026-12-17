package scanner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var fullSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// revParseOutput runs git rev-parse in dir for test expectations.
func revParseOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"rev-parse"}, args...)...)
	cmd.Dir = dir
	cmd.Env = gitTestEnv()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// writeBranchFakeGit writes a POSIX stub git that answers the two rev-parse
// queries used by CurrentBranch and HeadSHA, and logs every invocation.
func writeBranchFakeGit(t *testing.T, dir string) string {
	t.Helper()
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"$(dirname \"$0\")/calls.log\"\n" +
		"case \"$*\" in\n" +
		"  *\"rev-parse --abbrev-ref HEAD\") echo feature/fake ;;\n" +
		"  *\"rev-parse HEAD\") echo 0123456789abcdef0123456789abcdef01234567 ;;\n" +
		"  *) echo \"fatal: unexpected\" >&2; exit 128 ;;\n" +
		"esac\n"
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	return path
}

func TestCurrentBranchAndHeadSHAEmptyWhenGitMissing(t *testing.T) {
	client := newGitCLIWithLookPath(func(string) (string, error) {
		return "", errors.New("executable file not found in $PATH")
	})
	root := t.TempDir()

	if got := client.CurrentBranch(context.Background(), root); got != "" {
		t.Errorf("CurrentBranch = %q, want empty when git is missing", got)
	}
	if got := client.HeadSHA(context.Background(), root); got != "" {
		t.Errorf("HeadSHA = %q, want empty when git is missing", got)
	}
}

func TestCurrentBranchAndHeadSHAEmptyOutsideGitRepo(t *testing.T) {
	requireGit(t)
	isolateGitCeiling(t)
	dir := t.TempDir()
	client := NewGitCLI()

	if got := client.CurrentBranch(context.Background(), dir); got != "" {
		t.Errorf("CurrentBranch outside git = %q, want empty", got)
	}
	if got := client.HeadSHA(context.Background(), dir); got != "" {
		t.Errorf("HeadSHA outside git = %q, want empty", got)
	}
}

func TestCurrentBranchAndHeadSHAEmptyWhenGitFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake git shell script requires a POSIX shell")
	}
	dir := t.TempDir()
	fake := writeFakeGit(t, dir)
	client := newGitCLIWithLookPath(func(string) (string, error) { return fake, nil })
	root := t.TempDir()

	if got := client.CurrentBranch(context.Background(), root); got != "" {
		t.Errorf("CurrentBranch on failing git = %q, want empty", got)
	}
	if got := client.HeadSHA(context.Background(), root); got != "" {
		t.Errorf("HeadSHA on failing git = %q, want empty", got)
	}
}

func TestCurrentBranchAndHeadSHAEmptyWhenContextCanceled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake git shell script requires a POSIX shell")
	}
	dir := t.TempDir()
	fake := writeBranchFakeGit(t, dir)
	client := newGitCLIWithLookPath(func(string) (string, error) { return fake, nil })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if got := client.CurrentBranch(ctx, t.TempDir()); got != "" {
		t.Errorf("CurrentBranch with canceled ctx = %q, want empty", got)
	}
	if got := client.HeadSHA(ctx, t.TempDir()); got != "" {
		t.Errorf("HeadSHA with canceled ctx = %q, want empty", got)
	}
}

func TestCurrentBranchAndHeadSHAFromFakeGitBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake git shell script requires a POSIX shell")
	}
	dir := t.TempDir()
	fake := writeBranchFakeGit(t, dir)
	client := newGitCLIWithLookPath(func(string) (string, error) { return fake, nil })
	root := t.TempDir()

	if got := client.CurrentBranch(context.Background(), root); got != "feature/fake" {
		t.Errorf("CurrentBranch = %q, want feature/fake", got)
	}
	if got := client.HeadSHA(context.Background(), root); got != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("HeadSHA = %q, want stub sha", got)
	}
}

func TestCurrentBranchAndHeadSHAFromRealRepo(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)
	client := NewGitCLI()

	wantBranch := revParseOutput(t, root, "--abbrev-ref", "HEAD")
	if wantBranch == "" {
		t.Fatal("expected a non-empty branch name in test repo")
	}
	if got := client.CurrentBranch(context.Background(), root); got != wantBranch {
		t.Errorf("CurrentBranch = %q, want %q", got, wantBranch)
	}

	got := client.HeadSHA(context.Background(), root)
	if !fullSHAPattern.MatchString(got) {
		t.Errorf("HeadSHA = %q, want 40 lowercase hex chars", got)
	}
	if want := revParseOutput(t, root, "HEAD"); got != want {
		t.Errorf("HeadSHA = %q, want %q", got, want)
	}
}

func TestCurrentBranchAndHeadSHAFromSubdirectory(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)
	sub := filepath.Join(root, "pkg")
	writeFile(t, root, "pkg/a.go", "package pkg\n")
	client := NewGitCLI()

	if got := client.HeadSHA(context.Background(), sub); !fullSHAPattern.MatchString(got) {
		t.Errorf("HeadSHA from subdir = %q, want 40 hex chars", got)
	}
	if got := client.CurrentBranch(context.Background(), sub); got == "" {
		t.Errorf("CurrentBranch from subdir is empty, want branch name")
	}
}
