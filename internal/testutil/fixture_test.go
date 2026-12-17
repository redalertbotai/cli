package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsolateRedalertHomeUsesTempDir(t *testing.T) {
	home := IsolateRedalertHome(t)
	if got := os.Getenv("REDALERT_HOME"); got != home {
		t.Fatalf("REDALERT_HOME = %q, want %q", got, home)
	}
	if filepath.Dir(home) == os.Getenv("HOME") {
		t.Fatalf("REDALERT_HOME must not be the real home directory: %s", home)
	}
}

func TestCopyFixtureCopiesSensitiveAndBinaryArtifacts(t *testing.T) {
	root := CopyFixture(t)
	wantFiles := []string{
		"java-spring/pom.xml",
		"python-fastapi/requirements.txt",
		"node-nextjs/package.json",
		"node-nextjs/.env",
		"secrets/server.pem",
		"assets/logo.bin",
		".redalertignore",
		".gitignore",
	}
	for _, rel := range wantFiles {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("fixture copy missing %s: %v", rel, err)
		}
	}
}

func TestCopyFixtureIsIndependentOfSource(t *testing.T) {
	src, err := FixtureDir()
	if err != nil {
		t.Fatalf("FixtureDir: %v", err)
	}
	root := CopyFixture(t)
	if err := os.WriteFile(filepath.Join(root, "draft1.md"), []byte("mutated"), 0o600); err != nil {
		t.Fatalf("mutate copy: %v", err)
	}
	original, err := os.ReadFile(filepath.Join(src, "draft1.md"))
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	if string(original) == "mutated" {
		t.Fatal("mutating the copy changed the source fixture")
	}
}

func TestWriteOversizedExceedsLimit(t *testing.T) {
	root := t.TempDir()
	path := WriteOversized(t, root, "big/huge.txt")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat oversized file: %v", err)
	}
	if info.Size() != MaxFileBytes+1 {
		t.Fatalf("size = %d, want %d", info.Size(), MaxFileBytes+1)
	}
}
