package scanner

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestIsProjectDocPaths(t *testing.T) {
	cases := map[string]bool{
		"README.md":             true,
		"docs/runbook.md":       true,
		"docs/ARCHITECTURE.md":  true,
		"docs/sub/x.md":         false,
		"docs/sub/deep/x.md":    false,
		"docs/":                 false,
		"docs/notes.txt":        false,
		"docs/runbook.md.bak":   false,
		"sub/README.md":         false,
		"readme.md":             false,
		"Docs/runbook.md":       false,
		"README.txt":            false,
		"other/docs/runbook.md": false,
		"docs/.env.md":          true, // blocklist applies by name before this check
	}
	for rel, want := range cases {
		if got := IsProjectDoc(rel); got != want {
			t.Errorf("IsProjectDoc(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestDefaultProjectDocsMaxBytes(t *testing.T) {
	if DefaultProjectDocsMaxBytes != 32*1024 {
		t.Fatalf("DefaultProjectDocsMaxBytes = %d, want 32768", DefaultProjectDocsMaxBytes)
	}
}

func TestWalkProjectDocsAcceptedAsContextOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"README.md":       {Data: []byte("# readme\n")},
		"docs/runbook.md": {Data: []byte("# runbook\n")},
		"docs/sub/x.md":   {Data: []byte("# nested\n")},
		"docs/notes.txt":  {Data: []byte("text\n")},
		"main.go":         {Data: []byte("package main\n")},
		"go.mod":          {Data: []byte("module x\n")},
	}

	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeProjectDocs: true, docsBudgetBytes: DefaultProjectDocsMaxBytes})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}

	var docs []string
	for _, f := range got.Files {
		if f.ContextOnly {
			if f.Language != "markdown" {
				t.Errorf("%s language = %q, want markdown", f.Path, f.Language)
			}
			if f.ContextConfig {
				t.Errorf("%s must not be both ContextConfig and ContextOnly", f.Path)
			}
			docs = append(docs, f.Path)
		}
	}
	wantDocs := []string{"README.md", "docs/runbook.md"}
	if !reflect.DeepEqual(docs, wantDocs) {
		t.Fatalf("context docs = %v, want %v", docs, wantDocs)
	}
	// docs/sub/x.md is not project documentation (docs are not recursive); it is
	// an ordinary text file recorded as not_source (path only).
	if r := skipMap(got.Skipped)["docs/sub/x.md"]; r != domain.SkipReasonNotSource {
		t.Errorf("docs/sub/x.md skip reason = %q, want %q", r, domain.SkipReasonNotSource)
	}
}

func TestWalkProjectDocsDisabledNotReadAndNotIncluded(t *testing.T) {
	fsys := &readTrackingFS{FS: fstest.MapFS{
		"README.md":       {Data: []byte("# readme\n")},
		"docs/runbook.md": {Data: []byte("# runbook\n")},
	}, reads: map[string]int{}}

	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if len(got.Files) != 0 {
		t.Fatalf("Files = %v, want none with docs disabled", got.Files)
	}
	for _, p := range []string{"README.md", "docs/runbook.md"} {
		if r := skipMap(got.Skipped)[p]; r != domain.SkipReasonNotSource {
			t.Errorf("doc %s skip reason = %q, want %q with the flag off", p, r, domain.SkipReasonNotSource)
		}
		if n := fsys.reads[p]; n != 0 {
			t.Errorf("doc %s was read %d time(s) with the flag off; want 0", p, n)
		}
	}
}

func TestWalkProjectDocsBudgetExceededSkippedWithoutRead(t *testing.T) {
	big := strings.Repeat("a", 40)
	fsys := &readTrackingFS{FS: fstest.MapFS{
		"README.md": {Data: []byte("# readme\n" + big)}, // 49 bytes, fits first
		"docs/a.md": {Data: []byte("# a\n" + big)},      // 45 bytes, exceeds remaining budget
		"docs/b.md": {Data: []byte("# b\n")},            // 4 bytes, fits
	}, reads: map[string]int{}}

	// Budget 60: README (49) fits; docs/a.md (45) exceeds the remaining 11 bytes;
	// docs/b.md (4) fits the remaining 11 bytes. Lexicographic order is
	// README.md, docs/a.md, docs/b.md.
	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeProjectDocs: true, docsBudgetBytes: 60})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if skipMap(got.Skipped)["docs/a.md"] != domain.SkipReasonContextBudget {
		t.Errorf("docs/a.md skip reason = %q, want %q", skipMap(got.Skipped)["docs/a.md"], domain.SkipReasonContextBudget)
	}
	if n := fsys.reads["docs/a.md"]; n != 0 {
		t.Errorf("over-budget doc was read %d time(s); want 0", n)
	}
	var accepted []string
	for _, f := range got.Files {
		accepted = append(accepted, f.Path)
	}
	wantAccepted := []string{"README.md", "docs/b.md"}
	if !reflect.DeepEqual(accepted, wantAccepted) {
		t.Fatalf("accepted docs = %v, want %v", accepted, wantAccepted)
	}
}

func TestWalkProjectDocsDefaultBudgetApplied(t *testing.T) {
	fsys := fstest.MapFS{
		"README.md": {Data: []byte("# readme\n")},
	}
	got, err := walkWithRoot(context.Background(), fsys, "", 0, newScanState(ScanOptions{IncludeProjectDocs: true}))
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if len(got.Files) != 1 || !got.Files[0].ContextOnly {
		t.Fatalf("Files = %+v, want one context-only README", got.Files)
	}
}

func TestDocsNeverProduceStack(t *testing.T) {
	files := []domain.SourceFile{{Path: "README.md", Language: "markdown", ContextOnly: true}, {Path: "docs/runbook.md", Language: "markdown", ContextOnly: true}}
	if stacks := DetectStacks(files, nil); len(stacks) != 0 {
		t.Fatalf("DetectStacks(docs) = %v, want none", stacks)
	}
}

func TestConfigSourceLanguageKeepsStack(t *testing.T) {
	files := []domain.SourceFile{
		{Path: "settings.py", Language: "python", ContextConfig: true},
		{Path: "next.config.ts", Language: "typescript", ContextConfig: true},
		{Path: "config.yaml", Language: "yaml", ContextConfig: true},
	}
	got := DetectStacks(files, nil)
	want := []domain.Stack{stackPython, stackTypeScript}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DetectStacks = %v, want %v", got, want)
	}
}
