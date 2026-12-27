package scanner

import (
	"context"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestParsePorcelainWorktreeRecords(t *testing.T) {
	tests := []struct {
		name   string
		out    string
		prefix string
		want   []string
	}{
		{
			name: "normal staged and unstaged entries",
			out:  " M modified.go\x00A  added.go\x00",
			want: []string{"added.go", "modified.go"},
		},
		{
			name: "untracked entry",
			out:  "?? new.txt\x00",
			want: []string{"new.txt"},
		},
		{
			name: "delete entry",
			out:  " D gone.go\x00",
			want: []string{"gone.go"},
		},
		{
			name: "rename consumes original path and keeps new path",
			out:  "R  new.go\x00old.go\x00",
			want: []string{"new.go"},
		},
		{
			name: "copy with C in Y consumes original path",
			out:  " C copied.go\x00original.go\x00",
			want: []string{"copied.go"},
		},
		{
			name: "path with space is preserved",
			out:  "?? my file.txt\x00",
			want: []string{"my file.txt"},
		},
		{
			name:   "prefix filters out paths outside the scan root",
			out:    " M sub/a.go\x00 M other/b.go\x00?? sub/c.txt\x00",
			prefix: "sub/",
			want:   []string{"a.go", "c.txt"},
		},
		{
			name:   "prefix without trailing slash is normalized",
			out:    " M sub/a.go\x00",
			prefix: "sub",
			want:   []string{"a.go"},
		},
		{
			name:   "all paths outside scan root yield empty",
			out:    " M other/a.go\x00?? other/b.txt\x00",
			prefix: "sub/",
			want:   nil,
		},
		{
			name: "conflict entry is included",
			out:  "UU conflict.go\x00",
			want: []string{"conflict.go"},
		},
		{
			name: "malformed short token is skipped",
			out:  "AB\x00 M ok.go\x00",
			want: []string{"ok.go"},
		},
		{
			name: "token without status separator is skipped",
			out:  "M\x00xnotsep.go\x00",
			want: nil,
		},
		{
			name: "duplicates are collapsed and sorted",
			out:  " M b.go\x00 M a.go\x00 M b.go\x00",
			want: []string{"a.go", "b.go"},
		},
		{
			name: "empty output yields empty",
			out:  "",
			want: []string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parsePorcelainWorktree([]byte(tc.out), tc.prefix)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parsePorcelainWorktree(%q, %q) = %v, want %v", tc.out, tc.prefix, got, tc.want)
			}
		})
	}
}

func TestGitCLIWorktreeStatusCleanRepository(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	got := NewGitCLI().WorktreeStatus(context.Background(), root)
	if got.State != domain.WorktreeClean {
		t.Fatalf("state = %q, want %q (files %v)", got.State, domain.WorktreeClean, got.Files)
	}
	if got.Files == nil || len(got.Files) != 0 {
		t.Fatalf("files = %v, want empty", got.Files)
	}
}

func TestGitCLIWorktreeStatusDirtyRepository(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	// Commit a tracked file so it can be renamed later.
	writeFile(t, root, "tracked/old.go", "package tracked\n")
	runGit(t, root, "add", "tracked/old.go")
	runGit(t, root, "commit", "-q", "-m", "add tracked")

	// Staged addition.
	writeFile(t, root, "staged.go", "package staged\n")
	runGit(t, root, "add", "staged.go")
	// Unstaged modification of a tracked file.
	writeFile(t, root, "README.md", "changed\n")
	// Untracked file.
	writeFile(t, root, "untracked.txt", "x\n")
	// Delete a tracked file.
	runGit(t, root, "rm", "-q", "-f", "README.md")
	// Rename a tracked file.
	runGit(t, root, "mv", "tracked/old.go", "tracked/new.go")

	got := NewGitCLI().WorktreeStatus(context.Background(), root)
	if got.State != domain.WorktreeDirty {
		t.Fatalf("state = %q, want %q (files %v)", got.State, domain.WorktreeDirty, got.Files)
	}
	want := []string{"README.md", "staged.go", "tracked/new.go", "untracked.txt"}
	if !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("files = %v, want %v", got.Files, want)
	}
}

func TestGitCLIWorktreeStatusSubdirectoryIgnoresChangesOutsideRoot(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)

	writeFile(t, root, "sub/a.go", "package sub\n")
	runGit(t, root, "add", "sub/a.go")
	runGit(t, root, "commit", "-q", "-m", "add sub")
	sub := filepath.Join(root, "sub")

	// Only the file under the scan root should surface.
	writeFile(t, root, "outside/o.go", "package outside\n")
	writeFile(t, root, "sub/a.go", "package sub // edited\n")
	got := NewGitCLI().WorktreeStatus(context.Background(), sub)
	if got.State != domain.WorktreeDirty {
		t.Fatalf("state = %q, want %q", got.State, domain.WorktreeDirty)
	}
	want := []string{"a.go"}
	if !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("files = %v, want %v (repo-wide changes outside root must be dropped)", got.Files, want)
	}

	// A change only outside the scan root keeps the subdirectory clean.
	runGit(t, root, "checkout", "--", "sub/a.go")
	if got := NewGitCLI().WorktreeStatus(context.Background(), sub); got.State != domain.WorktreeClean {
		t.Fatalf("state = %q, want %q (only outside-root changes remain; files %v)", got.State, domain.WorktreeClean, got.Files)
	}
}

func TestGitCLIWorktreeStatusNotARepository(t *testing.T) {
	isolateGitCeiling(t)
	dir := t.TempDir()

	got := NewGitCLI().WorktreeStatus(context.Background(), dir)
	if got.State != domain.WorktreeUnknown {
		t.Fatalf("state = %q, want %q", got.State, domain.WorktreeUnknown)
	}
	if got.Files == nil || len(got.Files) != 0 {
		t.Fatalf("files = %v, want empty", got.Files)
	}
}

func TestGitCLIWorktreeStatusMissingBinary(t *testing.T) {
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	client := newGitCLIWithLookPath(missing)

	got := client.WorktreeStatus(context.Background(), t.TempDir())
	if got.State != domain.WorktreeUnknown {
		t.Fatalf("state = %q, want %q", got.State, domain.WorktreeUnknown)
	}
	if len(got.Files) != 0 {
		t.Fatalf("files = %v, want empty", got.Files)
	}
}

func TestGitCLIWorktreeStatusCanceledContext(t *testing.T) {
	requireGit(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	got := NewGitCLI().WorktreeStatus(ctx, t.TempDir())
	if got.State != domain.WorktreeUnknown {
		t.Fatalf("state = %q, want %q", got.State, domain.WorktreeUnknown)
	}
	if got.Files == nil || len(got.Files) != 0 {
		t.Fatalf("files = %v, want non-nil empty", got.Files)
	}
}
