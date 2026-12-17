// Package testutil provides offline test helpers shared by scanner, config and
// CLI tests. It uses only the standard library and never touches the real
// user home directory or the network.
package testutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// MaxFileBytes mirrors the scanner's per-file size limit (256 KiB).
const MaxFileBytes = 256 * 1024

// fixtureRelPath is the fixture root relative to the module root.
var fixtureRelPath = filepath.Join("testdata", "fixtures")

// ModuleRoot returns the directory containing go.mod, searching upward from
// the current working directory.
func ModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

// FixtureDir returns the absolute path of the read-only source fixture tree
// (testdata/fixtures). Tests must not write into it.
func FixtureDir() (string, error) {
	root, err := ModuleRoot()
	if err != nil {
		return "", fmt.Errorf("locate fixture root: %w", err)
	}
	return filepath.Join(root, fixtureRelPath), nil
}

// IsolateRedalertHome points REDALERT_HOME at a fresh t.TempDir() for the
// duration of the test and returns that directory. The real ~/.redalert is
// never read or written.
func IsolateRedalertHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("REDALERT_HOME", home)
	return home
}

// CopyFixture copies the whole testdata/fixtures tree into a fresh
// t.TempDir() and returns the copy's root. Use it for tests that mutate the
// workspace or run git commands inside it.
func CopyFixture(t *testing.T) string {
	t.Helper()
	src, err := FixtureDir()
	if err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	dst := t.TempDir()
	if err := CopyTree(src, dst); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	return dst
}

// CopyTree recursively copies regular files and directories from src to dst,
// preserving file permission bits. Symbolic links are rejected so that a fixture
// cannot escape its root.
func CopyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk %s: %w", path, walkErr)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("relativize %s: %w", path, err)
		}
		target := filepath.Join(dst, rel)

		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("create directory %s: %w", target, err)
			}
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("refusing to copy symlink %s", path)
		case !d.Type().IsRegular():
			return fmt.Errorf("refusing to copy non-regular file %s", path)
		}

		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("create parent of %s: %w", dst, err)
	}
	if err := os.WriteFile(dst, data, perm); err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}

// WriteOversized creates a file at rel (relative to root) whose size is one
// byte larger than MaxFileBytes. It is generated at test time so the
// repository does not version a 256 KiB artifact.
func WriteOversized(t *testing.T, root, rel string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("write oversized %s: %v", rel, err)
	}
	data := make([]byte, MaxFileBytes+1)
	for i := range data {
		data[i] = 'a' + byte(i%26)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write oversized %s: %v", rel, err)
	}
	return path
}
