package scanner

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"testing/fstest"

	"github.com/redalertbotai/cli/internal/domain"
)

func stackSet(stacks []domain.Stack) map[domain.Stack]bool {
	set := make(map[domain.Stack]bool, len(stacks))
	for _, s := range stacks {
		set[s] = true
	}
	return set
}

func filePaths[T any](items []T, path func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, path(it))
	}
	return out
}

func TestWalkDetectsStacksFromManifestsAndSources(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod":                  {Data: []byte("module example.com/x\n")},
		"main.go":                 {Data: []byte("package main\n")},
		"web/package.json":        {Data: []byte(`{"dependencies":{"next":"14.0.0","express":"4.0.0"}}`)},
		"web/index.ts":            {Data: []byte("export {}\n")},
		"web/app.js":              {Data: []byte("module.exports = {}\n")},
		"api/requirements.txt":    {Data: []byte("fastapi==0.110\n")},
		"api/main.py":             {Data: []byte("print('hi')\n")},
		"legacy/requirements.txt": {Data: []byte("django==5.0\n")},
		"svc/pom.xml":             {Data: []byte("<dependency><artifactId>spring-boot-starter</artifactId></dependency>")},
	}
	res, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	got := stackSet(res.Stacks)
	for _, want := range []domain.Stack{
		stackGo, stackNodeNextJS, stackNodeExpress, stackTypeScript, stackJavaScript,
		stackPythonFastAPI, stackPythonDjango, stackPython, stackJavaSpring,
	} {
		if !got[want] {
			t.Errorf("stack %q not detected; got %v", want, res.Stacks)
		}
	}
	if !sort.SliceIsSorted(res.Stacks, func(i, j int) bool { return res.Stacks[i] < res.Stacks[j] }) {
		t.Errorf("stacks not sorted: %v", res.Stacks)
	}
}

func TestDetectStacksIgnoresUnrelatedManifestContent(t *testing.T) {
	manifests := []domain.ManifestFile{
		{Path: "package.json", Ecosystem: EcosystemNPM, Content: []byte(`{"dependencies":{"lodash":"4"}}`)},
	}
	if got := DetectStacks(nil, manifests); len(got) != 0 {
		t.Errorf("DetectStacks = %v, want none", got)
	}
}

func TestWalkCollectsManifestContent(t *testing.T) {
	body := []byte("module example.com/x\n")
	res, err := Walk(context.Background(), fstest.MapFS{"go.mod": {Data: body}}, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(res.Manifests) != 1 || !reflect.DeepEqual(res.Manifests[0].Content, body) {
		t.Fatalf("manifest content not populated: %+v", res.Manifests)
	}
}

func TestWalkResultsAreSortedByPath(t *testing.T) {
	fsys := fstest.MapFS{
		"z.go":       {Data: []byte("package z\n")},
		"a.go":       {Data: []byte("package a\n")},
		"m/b.go":     {Data: []byte("package m\n")},
		"z.txt.skip": {Data: []byte{0x00, 0x01}},
		"b/go.mod":   {Data: []byte("module b\n")},
		"a/go.mod":   {Data: []byte("module a\n")},
	}
	res, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	for name, paths := range map[string][]string{
		"files":     filePaths(res.Files, func(f domain.SourceFile) string { return f.Path }),
		"manifests": filePaths(res.Manifests, func(m domain.ManifestFile) string { return m.Path }),
		"skipped":   filePaths(res.Skipped, func(s domain.SkippedFile) string { return s.Path }),
	} {
		if !sort.StringsAreSorted(paths) {
			t.Errorf("%s not sorted: %v", name, paths)
		}
	}
}

func TestScanRequiresBaseRefForDiff(t *testing.T) {
	for _, ref := range []string{"", "   ", "--output=/tmp/x"} {
		_, err := Scan(context.Background(), ScanOptions{Root: t.TempDir(), Scope: domain.ScopeDiff, BaseRef: ref})
		if err == nil {
			t.Errorf("BaseRef %q: expected error", ref)
		}
	}
}

func TestScanFullAndRepeatedRunsAreDeterministic(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "main.go", "package main\n")
	writeFile(t, root, "go.mod", "module example.com/x\n")
	writeFile(t, root, "sub/util.go", "package sub\n")

	first, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	second, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("full scan not deterministic:\n%+v\n%+v", first, second)
	}
}

func TestScanStagedAndDiffScopesOnlyInspectChangedFiles(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)
	isolateGitCeiling(t)

	// Committed change against the "base" tag.
	writeFile(t, root, "service/handler.go", "package service\n")
	writeFile(t, root, "service/app.py", "print('x')\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "feature")

	// Staged-only change; not committed.
	writeFile(t, root, "service/staged.go", "package service\n")
	writeFile(t, root, "service/.env", "SECRET=1\n")
	runGit(t, root, "add", "service/staged.go", "service/.env")

	diff, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeDiff, BaseRef: "base"})
	if err != nil {
		t.Fatalf("diff Scan: %v", err)
	}
	if diff.Scope != domain.ScopeDiff {
		t.Errorf("diff scope = %v", diff.Scope)
	}
	diffFiles := filePaths(diff.Files, func(f domain.SourceFile) string { return f.Path })
	if !reflect.DeepEqual(diffFiles, []string{"service/app.py", "service/handler.go"}) {
		t.Errorf("diff files = %v", diffFiles)
	}

	staged, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeStaged})
	if err != nil {
		t.Fatalf("staged Scan: %v", err)
	}
	stagedFiles := filePaths(staged.Files, func(f domain.SourceFile) string { return f.Path })
	if !reflect.DeepEqual(stagedFiles, []string{"service/staged.go"}) {
		t.Errorf("staged files = %v", stagedFiles)
	}
	for _, s := range staged.Skipped {
		if s.Path == "service/.env" && s.Reason != domain.SkipReasonSensitive {
			t.Errorf(".env skip reason = %v, want sensitive", s.Reason)
		}
	}
}

func TestScanDiffSkipsDeletedFiles(t *testing.T) {
	requireGit(t)
	root := newTestRepo(t)
	isolateGitCeiling(t)

	writeFile(t, root, "old.go", "package old\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "add old")
	runGit(t, root, "rm", "-q", "old.go")
	runGit(t, root, "commit", "-q", "-m", "remove old")

	res, err := Scan(context.Background(), ScanOptions{Root: root, Scope: domain.ScopeDiff, BaseRef: "base"})
	if err != nil {
		t.Fatalf("diff Scan with deleted file: %v", err)
	}
	if len(res.Files) != 0 {
		t.Errorf("deleted file should not be scanned: %v", res.Files)
	}
}

func TestDetectStacksIgnoresTestdataFixtures(t *testing.T) {
	files := []domain.SourceFile{
		{Path: "cmd/main.go", Language: "go"},
		{Path: "testdata/fixtures/package.json", Language: "javascript"},
		{Path: "nested/testdata/fixtures/app.py", Language: "python"},
	}
	manifests := []domain.ManifestFile{
		{Path: "go.mod", Ecosystem: EcosystemGo},
		{Path: "testdata/fixtures/package.json", Ecosystem: EcosystemNPM, Content: []byte(`{"dependencies":{"express":"1","next":"1"}}`)},
		{Path: "nested/testdata/fixtures/requirements.txt", Ecosystem: EcosystemPyPI, Content: []byte("django\n")},
	}

	got := DetectStacks(files, manifests)

	want := []domain.Stack{stackGo}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("DetectStacks = %v, want %v (testdata fixtures must be ignored)", got, want)
	}
}
