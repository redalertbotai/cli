package scanner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestScanSkipsSymlinkedIgnoreAndGitControls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on windows")
	}
	isolateIgnoreEnvironment(t)
	base := t.TempDir()
	outsideIgnore := filepath.Join(base, "outside-ignore")
	if err := os.WriteFile(outsideIgnore, []byte("*.go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideGit := filepath.Join(base, "outside-git")
	writeFile(t, outsideGit, "info/exclude", "*.go\n")
	root := filepath.Join(base, "root")
	writeFile(t, root, "main.go", "package main\n")
	for _, name := range []string{".gitignore", ".redalertignore"} {
		if err := os.Symlink(outsideIgnore, filepath.Join(root, name)); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
	}
	if err := os.Symlink(outsideGit, filepath.Join(root, ".git")); err != nil {
		t.Fatalf("symlink .git: %v", err)
	}

	got, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Fatalf("Files = %+v, want only main.go (symlinked controls must not be read)", got.Files)
	}
}

func TestScanRejectsGitDirOutsideRoot(t *testing.T) {
	isolateIgnoreEnvironment(t)
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	writeFile(t, outside, "info/exclude", "*.go\n")
	root := filepath.Join(base, "root")
	writeFile(t, root, "main.go", "package main\n")
	writeFile(t, root, ".git", "gitdir: ../outside\n")

	got, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Fatalf("Files = %+v, want only main.go (outside gitdir must be ignored)", got.Files)
	}
}

func TestScanRejectsCommonDirOutsideRoot(t *testing.T) {
	isolateIgnoreEnvironment(t)
	base := t.TempDir()
	writeFile(t, base, "outside/info/exclude", "*.go\n")
	root := filepath.Join(base, "root")
	writeFile(t, root, "main.go", "package main\n")
	writeFile(t, root, ".git", "gitdir: gitmeta/worktrees/wt\n")
	writeFile(t, root, "gitmeta/worktrees/wt/commondir", "../../../../outside\n")

	got, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Fatalf("Files = %+v, want only main.go (outside commondir must be ignored)", got.Files)
	}
}

func TestScanIgnoresLocalCoreExcludesFileConfig(t *testing.T) {
	isolateIgnoreEnvironment(t)
	base := t.TempDir()
	excludes := filepath.Join(base, "excludes")
	if err := os.WriteFile(excludes, []byte("*.go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	writeFile(t, root, "main.go", "package main\n")
	writeFile(t, root, ".git/config", "[core]\n\texcludesFile = "+excludes+"\n")

	got, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Fatalf("Files = %+v, want only main.go (local core.excludesFile must be ignored)", got.Files)
	}
}

func TestScanBoundsIgnoreFileRead(t *testing.T) {
	isolateIgnoreEnvironment(t)
	root := t.TempDir()
	writeFile(t, root, "main.go", "package main\n")
	huge := strings.Repeat("a", maxControlFileBytes) + "\n*.go\n"
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Fatalf("Files = %+v, want main.go (rules after the 1 MiB ceiling must not be read)", got.Files)
	}
}
