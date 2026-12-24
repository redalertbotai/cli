package slicer

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveGraphOptionsSkipsSymlinkTSConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privileges on windows")
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "tsconfig.json")
	content := `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["./outside/*"]}}}`
	if err := os.WriteFile(outside, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "tsconfig.json")); err != nil {
		t.Fatalf("symlink tsconfig: %v", err)
	}

	opt, err := resolveGraphOptions(root, nil)
	if err != nil {
		t.Fatalf("resolveGraphOptions: %v", err)
	}
	if opt.BaseURL != "" || len(opt.Paths) != 0 {
		t.Fatalf("symlinked tsconfig was loaded: %+v", opt)
	}
}

func TestResolveGraphOptionsBoundsTSConfigRead(t *testing.T) {
	root := t.TempDir()
	content := strings.Repeat(" ", maxTSConfigBytes) + `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["./after-limit/*"]}}}`
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	opt, err := resolveGraphOptions(root, nil)
	if err != nil {
		t.Fatalf("resolveGraphOptions: %v", err)
	}
	if len(opt.Paths) != 0 {
		t.Fatalf("tsconfig content beyond 1 MiB was read: %+v", opt.Paths)
	}
}
