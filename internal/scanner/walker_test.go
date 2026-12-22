package scanner

import (
	"context"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/testutil"
)

func skipMap(skipped []domain.SkippedFile) map[string]string {
	m := make(map[string]string, len(skipped))
	for _, s := range skipped {
		m[s.Path] = s.Reason
	}
	return m
}

func TestWalkClassifiesFilesAndManifests(t *testing.T) {
	fsys := fstest.MapFS{
		"main.go":               {Data: []byte("package main\n")},
		"src/app.ts":            {Data: []byte("export {}\n")},
		"src/notes.md":          {Data: []byte("# notes\n")},
		"go.mod":                {Data: []byte("module x\n")},
		"web/package.json":      {Data: []byte("{}\n")},
		"pom.xml":               {Data: []byte("<project/>\n")},
		"web/package-lock.json": {Data: []byte("{}\n")},
	}

	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if got.Scope != domain.ScopeFull {
		t.Errorf("Scope = %v, want ScopeFull", got.Scope)
	}

	var files []string
	for _, f := range got.Files {
		files = append(files, f.Path+"="+f.Language)
	}
	wantFiles := []string{"main.go=go", "src/app.ts=typescript"}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("Files = %v, want %v", files, wantFiles)
	}

	var manifests []string
	for _, m := range got.Manifests {
		manifests = append(manifests, m.Path+"="+m.Ecosystem)
	}
	wantManifests := []string{"go.mod=go", "pom.xml=maven", "web/package.json=npm"}
	if !reflect.DeepEqual(manifests, wantManifests) {
		t.Errorf("Manifests = %v, want %v", manifests, wantManifests)
	}

	// Lockfile is ignored; the unclassified markdown file is omitted entirely.
	skipped := skipMap(got.Skipped)
	if skipped["web/package-lock.json"] != domain.SkipReasonIgnored {
		t.Errorf("lockfile reason = %q, want %q", skipped["web/package-lock.json"], domain.SkipReasonIgnored)
	}
	if _, ok := skipped["src/notes.md"]; ok {
		t.Errorf("unclassified text file must not be listed as skipped")
	}
}

func TestWalkSkipReasons(t *testing.T) {
	big := strings.Repeat("a", 64)
	fsys := fstest.MapFS{
		".gitignore":       {Data: []byte("build/\n*.tmp\n")},
		".redalertignore":  {Data: []byte("private.go\n")},
		".env":             {Data: []byte("SECRET=1\n")},
		"config/id_rsa":    {Data: []byte("key\n")},
		"certs/server.pem": {Data: []byte("pem\n")},
		"build/out.go":     {Data: []byte("package build\n")},
		"scratch.tmp":      {Data: []byte("x\n")},
		"private.go":       {Data: []byte("package p\n")},
		"assets/logo.bin":  {Data: []byte{0x89, 0x00, 0x01}},
		"big/huge.go":      {Data: []byte(big)},
		"ok/fine.py":       {Data: []byte("print(1)\n")},
	}

	got, err := Walk(context.Background(), fsys, 32)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	wantSkipped := map[string]string{
		".env":             domain.SkipReasonSensitive,
		"config/id_rsa":    domain.SkipReasonSensitive,
		"certs/server.pem": domain.SkipReasonSensitive,
		"build":            domain.SkipReasonIgnored,
		"scratch.tmp":      domain.SkipReasonIgnored,
		"private.go":       domain.SkipReasonIgnored,
		"assets/logo.bin":  domain.SkipReasonBinary,
		"big/huge.go":      domain.SkipReasonOversized,
	}
	if got := skipMap(got.Skipped); !reflect.DeepEqual(got, wantSkipped) {
		t.Errorf("Skipped = %v, want %v", got, wantSkipped)
	}

	if len(got.Files) != 1 || got.Files[0].Path != "ok/fine.py" || got.Files[0].Language != "python" {
		t.Errorf("Files = %+v, want only ok/fine.py (python)", got.Files)
	}
}

func TestWalkSensitiveBeforeIgnore(t *testing.T) {
	// .env is matched by an ignore rule and is sensitive: sensitive wins because
	// the blocklist is checked first and before any read.
	fsys := fstest.MapFS{
		".gitignore": {Data: []byte(".env\n")},
		".env":       {Data: []byte("SECRET=1\n")},
	}
	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if r := skipMap(got.Skipped)[".env"]; r != domain.SkipReasonSensitive {
		t.Errorf(".env reason = %q, want %q", r, domain.SkipReasonSensitive)
	}
}

func TestWalkDeterministicOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"z/last.go":  {Data: []byte("package z\n")},
		"a/first.go": {Data: []byte("package a\n")},
		"m/mid.py":   {Data: []byte("x = 1\n")},
		"b.env":      {Data: []byte("x\n")},
		"a/beta.bin": {Data: []byte{0, 1}},
	}
	first, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	for i := 0; i < 5; i++ {
		again, err := Walk(context.Background(), fsys, 0)
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs from first run", i)
		}
	}
	for i := 1; i < len(first.Files); i++ {
		if first.Files[i-1].Path > first.Files[i].Path {
			t.Errorf("Files not sorted: %q before %q", first.Files[i-1].Path, first.Files[i].Path)
		}
	}
	for i := 1; i < len(first.Skipped); i++ {
		if first.Skipped[i-1].Path > first.Skipped[i].Path {
			t.Errorf("Skipped not sorted: %q before %q", first.Skipped[i-1].Path, first.Skipped[i].Path)
		}
	}
}

func TestWalkCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Walk(ctx, fstest.MapFS{"a.go": {Data: []byte("package a\n")}}, 0)
	if err == nil {
		t.Fatal("expected context error, got nil")
	}
}

func TestWalkSkipsGitDirectory(t *testing.T) {
	fsys := fstest.MapFS{
		".gitignore":                    {Data: []byte("!.git/\n.git/\n")},
		"main.go":                       {Data: []byte("package main\n")},
		".git/index":                    {Data: []byte("DIRC\x00\x01")},
		".git/config":                   {Data: []byte("[core]\n")},
		".git/objects/pack/pack-x.pack": {Data: []byte("PACK\x00\x00")},
		"vendor/x/.git/config":          {Data: []byte("[remote]\n")},
		"vendor/x/lib.go":               {Data: []byte("package x\n")},
		"src/app.py":                    {Data: []byte("print(1)\n")},
	}

	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	for _, s := range got.Skipped {
		if hasGitSegment(s.Path) {
			t.Errorf("git path listed in Skipped: %s", s.Path)
		}
	}
	for _, f := range got.Files {
		if hasGitSegment(f.Path) {
			t.Errorf("git path listed in Files: %s", f.Path)
		}
	}
	for _, m := range got.Manifests {
		if hasGitSegment(m.Path) {
			t.Errorf("git path listed in Manifests: %s", m.Path)
		}
	}

	var files []string
	for _, f := range got.Files {
		files = append(files, f.Path)
	}
	wantFiles := []string{"main.go", "src/app.py", "vendor/x/lib.go"}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("Files = %v, want %v", files, wantFiles)
	}
}

func TestWalkSkipsGitFile(t *testing.T) {
	// Worktree/submodule: .git is a regular file pointing elsewhere.
	fsys := fstest.MapFS{
		".git":    {Data: []byte("gitdir: /elsewhere/.git/worktrees/wt\n")},
		"main.go": {Data: []byte("package main\n")},
	}

	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if _, ok := skipMap(got.Skipped)[".git"]; ok {
		t.Errorf(".git file must not be recorded in Skipped: %v", got.Skipped)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.go" {
		t.Errorf("Files = %+v, want only main.go", got.Files)
	}
	if len(got.Skipped) != 0 {
		t.Errorf("Skipped = %v, want empty", got.Skipped)
	}
}

// noStatFile fails the test if the pipeline reaches stat or read for a git path.
type noStatFile struct{ t *testing.T }

func (n noStatFile) stat() (fs.FileInfo, bool, error) {
	n.t.Helper()
	n.t.Error("stat must not be called for git paths")
	return nil, false, nil
}

func TestInspectFileSkipsGitPaths(t *testing.T) {
	fsys := fstest.MapFS{
		".git/index":       {Data: []byte("DIRC\x00\x01")},
		"a/.git/config":    {Data: []byte("[core]\n")},
		"a/.git/objects/x": {Data: []byte("zlib\n")},
	}
	matcher, err := NewIgnoreMatcher()
	if err != nil {
		t.Fatalf("NewIgnoreMatcher: %v", err)
	}

	for _, p := range []string{".git/index", "a/.git/config", "a/.git/objects/x"} {
		var result domain.ScanResult
		probe := noStatFile{t: t}
		if err := inspectFile(fsys, p, matcher, MaxFileSizeBytes, &result, probe.stat); err != nil {
			t.Fatalf("inspectFile(%s): %v", p, err)
		}
		if len(result.Files)+len(result.Manifests)+len(result.Skipped) != 0 {
			t.Errorf("inspectFile(%s) altered result: %+v", p, result)
		}
	}
}

func TestScanDiffRequiresBaseRef(t *testing.T) {
	_, err := Scan(context.Background(), ScanOptions{Root: t.TempDir(), Scope: domain.ScopeDiff})
	if err == nil {
		t.Fatal("expected error for diff scope without base ref, got nil")
	}
}

func TestScanRejectsUnsupportedScope(t *testing.T) {
	_, err := Scan(context.Background(), ScanOptions{Root: t.TempDir(), Scope: domain.ScanScope(99)})
	if err == nil {
		t.Fatal("expected error for unsupported scope, got nil")
	}
}

func TestScanFixtureInvariants(t *testing.T) {
	dir, err := testutil.FixtureDir()
	if err != nil {
		t.Fatalf("FixtureDir: %v", err)
	}
	got, err := Scan(context.Background(), ScanOptions{Root: dir, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan fixtures: %v", err)
	}
	if len(got.Files)+len(got.Manifests) == 0 {
		t.Fatal("fixture scan produced no files or manifests")
	}
	for _, f := range got.Files {
		if IsSensitive(f.Path) {
			t.Errorf("sensitive file included in Files: %s", f.Path)
		}
	}
	for _, m := range got.Manifests {
		if IsSensitive(m.Path) {
			t.Errorf("sensitive file included in Manifests: %s", m.Path)
		}
	}
	for _, s := range got.Skipped {
		if s.Reason == "" {
			t.Errorf("skipped %s has empty reason", s.Path)
		}
	}
	again, err := Scan(context.Background(), ScanOptions{Root: dir, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	if !reflect.DeepEqual(got, again) {
		t.Error("fixture scan is not deterministic")
	}
}
