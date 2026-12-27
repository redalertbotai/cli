package scanner

import (
	"context"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/redalertbotai/cli/internal/domain"
)

// readTrackingFS wraps an fs.FS and records every path read through ReadFile
// or Open, so tests can assert that curated infrastructure files are never read.
type readTrackingFS struct {
	fs.FS
	reads map[string]int
}

func (f *readTrackingFS) Open(name string) (fs.File, error) {
	f.reads[name]++
	return f.FS.Open(name)
}

func (f *readTrackingFS) ReadFile(name string) ([]byte, error) {
	f.reads[name]++
	return fs.ReadFile(f.FS, name)
}

func infraFixture() fstest.MapFS {
	return fstest.MapFS{
		"main.go":                        {Data: []byte("package main\n")},
		"go.mod":                         {Data: []byte("module example.com/app\n")},
		".github/workflows/ci.yml":       {Data: []byte("name: ci\n")},
		".github/workflows/release.yaml": {Data: []byte("name: release\n")},
		"Dockerfile":                     {Data: []byte("FROM scratch\n")},
		"Dockerfile.dev":                 {Data: []byte("FROM alpine\n")},
		"docker-compose.yml":             {Data: []byte("services: {}\n")},
		"docker-compose.prod.yaml":       {Data: []byte("services: {}\n")},
		".goreleaser.yaml":               {Data: []byte("version: 2\n")},
		"scripts/install.sh":             {Data: []byte("#!/bin/sh\necho ok\n")},
		"scripts/install.ps1":            {Data: []byte("Write-Output ok\n")},
		"scripts/e2e/run-e2e.sh":         {Data: []byte("#!/bin/sh\n")},
		"README.md":                      {Data: []byte("# readme\n")},
		"LICENSE":                        {Data: []byte("MIT\n")},
	}
}

func TestInfraLanguageCuratedList(t *testing.T) {
	cases := map[string]struct {
		lang string
		ok   bool
	}{
		// CI workflows and compose/goreleaser YAML.
		".github/workflows/ci.yml":          {"yaml", true},
		".github/workflows/release.yaml":    {"yaml", true},
		".github/workflows/notes.txt":       {"", false},
		"docker-compose.yml":                {"yaml", true},
		"docker-compose.prod.yaml":          {"yaml", true},
		"infra/docker-compose.override.yml": {"yaml", true},
		"docker-compose.json":               {"", false},
		".goreleaser.yml":                   {"yaml", true},
		".goreleaser.yaml":                  {"yaml", true},
		// Dockerfile names at any depth: Dockerfile, Dockerfile.* and *.Dockerfile.
		"Dockerfile":                   {"dockerfile", true},
		"Dockerfile.dev":               {"dockerfile", true},
		"sub/Dockerfile":               {"dockerfile", true},
		"deploy/images/Dockerfile.api": {"dockerfile", true},
		"dockerfiles/app.Dockerfile":   {"dockerfile", true},
		"deploy/app.Dockerfile":        {"dockerfile", true},
		"app.Dockerfile":               {"dockerfile", true},
		"deploy/my.app.Dockerfile":     {"dockerfile", true},
		// Any file under dockerfiles/ is curated; scripts/yaml keep their language,
		// Dockerfile names are dockerfile, anything else (docs included) falls back
		// to dockerfile so nothing in the directory stays invisible.
		"dockerfiles/run.sh":          {"shell", true},
		"dockerfiles/setup.ps1":       {"powershell", true},
		"dockerfiles/base.yml":        {"yaml", true},
		"dockerfiles/base.yaml":       {"yaml", true},
		"dockerfiles/README.md":       {"dockerfile", true},
		"dockerfiles/notes.txt":       {"dockerfile", true},
		"dockerfiles/base/Dockerfile": {"dockerfile", true},
		// Scripts under scripts/** and directly at the scan root.
		"scripts/install.sh":     {"shell", true},
		"scripts/install.ps1":    {"powershell", true},
		"scripts/e2e/run-e2e.sh": {"shell", true},
		"backup.sh":              {"shell", true},
		"predictor.sh":           {"shell", true},
		"trainer.sh":             {"shell", true},
		"deploy.ps1":             {"powershell", true},
		// Negatives: generic names, lookalikes and nested non-root scripts.
		"README.md":                    {"", false},
		"LICENSE":                      {"", false},
		"internal/testutil/fixture.go": {"", false},
		"dockerfile":                   {"", false},
		"Dockerfile.md":                {"", false},
		"Dockerfile.":                  {"", false},
		"lib/tools.sh":                 {"", false},
		"tools/deploy.ps1":             {"", false},
		"docs/Dockerfile.md":           {"", false},
		"app.Dockerfile.bak":           {"", false},
	}
	for rel, want := range cases {
		lang, ok := InfraLanguage(rel)
		if lang != want.lang || ok != want.ok {
			t.Errorf("InfraLanguage(%q) = (%q, %v), want (%q, %v)", rel, lang, ok, want.lang, want.ok)
		}
	}
}

func TestWalkRecordsInfraAsNotEvaluatedWithoutReading(t *testing.T) {
	fsys := &readTrackingFS{FS: infraFixture(), reads: map[string]int{}}

	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	var notEvaluated []string
	for _, entry := range got.NotEvaluated {
		if entry.Reason != domain.SkipReasonNotEvaluated {
			t.Errorf("NotEvaluated %s reason = %q, want %q", entry.Path, entry.Reason, domain.SkipReasonNotEvaluated)
		}
		notEvaluated = append(notEvaluated, entry.Path)
	}
	wantNotEvaluated := []string{
		".github/workflows/ci.yml",
		".github/workflows/release.yaml",
		".goreleaser.yaml",
		"Dockerfile",
		"Dockerfile.dev",
		"docker-compose.prod.yaml",
		"docker-compose.yml",
		"scripts/e2e/run-e2e.sh",
		"scripts/install.ps1",
		"scripts/install.sh",
	}
	if !reflect.DeepEqual(notEvaluated, wantNotEvaluated) {
		t.Fatalf("NotEvaluated = %v, want %v", notEvaluated, wantNotEvaluated)
	}

	for _, f := range got.Files {
		if strings.HasPrefix(f.Path, ".github/") || f.Path == "Dockerfile" || strings.HasPrefix(f.Path, "scripts/") {
			t.Errorf("infra file %s must not be in Files without IncludeInfra", f.Path)
		}
	}
	for _, path := range wantNotEvaluated {
		if n := fsys.reads[path]; n != 0 {
			t.Errorf("curated infra file %s was read %d time(s); want 0", path, n)
		}
	}
	// The root README is not infra; without --include-project-docs it is recorded
	// as not_source (path only), and it must not be read.
	if r := skipMap(got.Skipped)["README.md"]; r != domain.SkipReasonNotSource {
		t.Errorf("README.md skip reason = %q, want %q", r, domain.SkipReasonNotSource)
	}
	if n := fsys.reads["README.md"]; n != 0 {
		t.Errorf("README.md was read %d time(s) with docs disabled; want 0", n)
	}
}

func TestWalkIncludeInfraAddsSourceFiles(t *testing.T) {
	fsys := infraFixture()
	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeInfra: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if len(got.NotEvaluated) != 0 {
		t.Fatalf("NotEvaluated = %v, want none when IncludeInfra is set", got.NotEvaluated)
	}

	byPath := make(map[string]domain.SourceFile, len(got.Files))
	for _, f := range got.Files {
		byPath[f.Path] = f
	}
	wantLang := map[string]string{
		".github/workflows/ci.yml": "yaml",
		".goreleaser.yaml":         "yaml",
		"Dockerfile":               "dockerfile",
		"docker-compose.yml":       "yaml",
		"scripts/install.sh":       "shell",
		"scripts/install.ps1":      "powershell",
		"main.go":                  "go",
	}
	for path, lang := range wantLang {
		f, ok := byPath[path]
		if !ok {
			t.Errorf("%s missing from Files with IncludeInfra", path)
			continue
		}
		if f.Language != lang {
			t.Errorf("%s language = %q, want %q", path, f.Language, lang)
		}
		if len(f.Content) == 0 || f.SizeBytes == 0 {
			t.Errorf("%s content/size not populated", path)
		}
	}
	if _, ok := byPath["README.md"]; ok {
		t.Error("README.md must stay out of Files")
	}
}

func TestWalkIncludeInfraRespectsBinarySkip(t *testing.T) {
	fsys := fstest.MapFS{
		"Dockerfile": {Data: []byte("FROM scratch\x00\x01binary")},
	}
	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeInfra: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if len(got.Files) != 0 {
		t.Fatalf("binary infra file included in Files: %v", got.Files)
	}
	if skipMap(got.Skipped)["Dockerfile"] != domain.SkipReasonBinary {
		t.Fatalf("Skipped = %v, want Dockerfile as binary", got.Skipped)
	}
}

func TestWalkInfraStillSubjectToSensitiveIgnoreAndOversize(t *testing.T) {
	fsys := fstest.MapFS{
		".env":               {Data: []byte("TOKEN=x\n")},
		"Dockerfile":         {Data: []byte("FROM scratch\n")},
		"docker-compose.yml": {Data: []byte(strings.Repeat("a", 64))},
		".redalertignore":    {Data: []byte("docker-compose.yml\n")},
		"scripts/install.sh": {Data: []byte("#!/bin/sh\n")},
	}
	got, err := walkWithRoot(context.Background(), fsys, "", 32, &scanState{includeInfra: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}

	skipped := skipMap(got.Skipped)
	if skipped[".env"] != domain.SkipReasonSensitive {
		t.Errorf(".env reason = %q, want sensitive", skipped[".env"])
	}
	if skipped["docker-compose.yml"] != domain.SkipReasonIgnored {
		t.Errorf("docker-compose.yml reason = %q, want ignored", skipped["docker-compose.yml"])
	}
	for _, f := range got.Files {
		if f.Path == "docker-compose.yml" || f.Path == ".env" {
			t.Errorf("%s must not be analyzed", f.Path)
		}
	}
	if !reflect.DeepEqual(sourcePaths(got.Files), []string{"Dockerfile", "scripts/install.sh"}) {
		t.Errorf("Files = %v, want [Dockerfile scripts/install.sh]", sourcePaths(got.Files))
	}

	// Oversize with IncludeInfra false must still be reported as oversized, before NotEvaluated.
	gotDefault, err := Walk(context.Background(), fstest.MapFS{
		"Dockerfile": {Data: []byte(strings.Repeat("a", 64))},
	}, 32)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if skipMap(gotDefault.Skipped)["Dockerfile"] != domain.SkipReasonOversized {
		t.Errorf("oversized infra reason = %v, want oversized before not_evaluated", gotDefault.Skipped)
	}
	if len(gotDefault.NotEvaluated) != 0 {
		t.Errorf("oversized infra must not appear in NotEvaluated: %v", gotDefault.NotEvaluated)
	}
}

func TestWalkNotEvaluatedNeverInSkipped(t *testing.T) {
	got, err := Walk(context.Background(), infraFixture(), 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	for _, s := range got.Skipped {
		if s.Reason == domain.SkipReasonNotEvaluated {
			t.Fatalf("not_evaluated leaked into Skipped: %+v", s)
		}
	}
}

func TestWalkInfraFilesAreSortedByPath(t *testing.T) {
	got, err := Walk(context.Background(), infraFixture(), 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	for i := 1; i < len(got.NotEvaluated); i++ {
		if got.NotEvaluated[i-1].Path > got.NotEvaluated[i].Path {
			t.Fatalf("NotEvaluated not sorted at %d: %v", i, got.NotEvaluated)
		}
	}
}

func sourcePaths(files []domain.SourceFile) []string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	return paths
}

// TestWalkRecordsNotSource proves that no regular, non-empty text file escapes
// the four lists: unclassified text (README, LICENSE, .md, .txt), docs with the
// flag disabled and nested docs are all recorded as not_source (path only),
// while ignored, sensitive and infra files with their options off are never read.
// Unclassified text does go through the existing binary sniff, but only its path
// and reason are kept in the result, never its content.
func TestWalkRecordsNotSource(t *testing.T) {
	const marker = "SECRET_BODY_MARKER"
	fsys := &readTrackingFS{FS: fstest.MapFS{
		"main.go":          {Data: []byte("package main\n")},
		"go.mod":           {Data: []byte("module x\n")},
		"README.md":        {Data: []byte("# " + marker + "\n")},
		"LICENSE":          {Data: []byte(marker + "\n")},
		"HELP.md":          {Data: []byte(marker + "\n")},
		"mvnw.cmd":         {Data: []byte("@echo off\n")},
		"notes/random.txt": {Data: []byte(marker + "\n")},
		"docs/runbook.md":  {Data: []byte(marker + "\n")},
		"docs/sub/deep.md": {Data: []byte(marker + "\n")},
		"Dockerfile":       {Data: []byte("FROM scratch\n")},
		".env":             {Data: []byte("SECRET=1\n")},
		"certs/server.pem": {Data: []byte("pem\n")},
		".redalertignore":  {Data: []byte("ignored.py\n")},
		"ignored.py":       {Data: []byte("print(1)\n")},
		"deploy.sh":        {Data: []byte("#!/bin/sh\n")},
	}, reads: map[string]int{}}

	got, err := Walk(context.Background(), fsys, 0)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	skipped := skipMap(got.Skipped)
	wantNotSource := []string{
		".redalertignore",
		"HELP.md",
		"LICENSE",
		"README.md",
		"docs/runbook.md",
		"docs/sub/deep.md",
		"mvnw.cmd",
		"notes/random.txt",
	}
	var gotNotSource []string
	for _, s := range got.Skipped {
		if s.Reason == domain.SkipReasonNotSource {
			gotNotSource = append(gotNotSource, s.Path)
		}
	}
	if !reflect.DeepEqual(gotNotSource, wantNotSource) {
		t.Fatalf("not_source paths = %v, want %v (sorted, complete)", gotNotSource, wantNotSource)
	}
	if !sortStringsSorted(gotNotSource) {
		t.Errorf("not_source paths are not sorted: %v", gotNotSource)
	}

	// Project docs with the flag off are not_source and are never read; the nested
	// docs/sub/deep.md is not a project doc, so it goes through the fallback (read
	// only for the binary sniff) and is still recorded as not_source.
	for _, path := range []string{"README.md", "docs/runbook.md"} {
		if n := fsys.reads[path]; n != 0 {
			t.Errorf("doc %s was read %d time(s) with docs disabled; want 0", path, n)
		}
	}
	if fsys.reads["docs/sub/deep.md"] > 1 {
		t.Errorf("docs/sub/deep.md read %d times; want at most 1 (binary sniff)", fsys.reads["docs/sub/deep.md"])
	}

	// Reasons other than not_source are preserved at their exact paths.
	for path, want := range map[string]string{
		".env":             domain.SkipReasonSensitive,
		"certs/server.pem": domain.SkipReasonSensitive,
		"ignored.py":       domain.SkipReasonIgnored,
	} {
		if skipped[path] != want {
			t.Errorf("%s reason = %q, want %q", path, skipped[path], want)
		}
	}

	// Infrastructure is not evaluated and is never read with IncludeInfra off.
	if !reflect.DeepEqual(skipMapDocs(got.NotEvaluated), []string{"Dockerfile", "deploy.sh"}) {
		t.Errorf("NotEvaluated = %+v, want [Dockerfile deploy.sh]", got.NotEvaluated)
	}
	for _, path := range []string{"Dockerfile", "deploy.sh", ".env", "certs/server.pem", "ignored.py"} {
		if n := fsys.reads[path]; n != 0 {
			t.Errorf("%s was read %d time(s); want 0", path, n)
		}
	}

	// Files hold only real source; no text landed in Files.
	if files := sourcePaths(got.Files); !reflect.DeepEqual(files, []string{"main.go"}) {
		t.Errorf("Files = %v, want only main.go", files)
	}
	// The not_source listing keeps only {path, reason}; no content marker leaks.
	if strings.Contains(skippedContent(got), marker) {
		t.Fatalf("not_source listing leaked file content")
	}
}

// sortStringsSorted reports whether paths are in non-decreasing order.
func sortStringsSorted(paths []string) bool {
	for i := 1; i < len(paths); i++ {
		if paths[i-1] > paths[i] {
			return false
		}
	}
	return true
}

// skipMapDocs returns the paths of a SkippedFile slice in order.
func skipMapDocs(entries []domain.SkippedFile) []string {
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	return paths
}

// skippedContent concatenates every path/reason string of the skipped files so a
// test can assert no file content marker is present.
func skippedContent(result domain.ScanResult) string {
	var b strings.Builder
	for _, s := range result.Skipped {
		b.WriteString(s.Path)
		b.WriteString(s.Reason)
	}
	return b.String()
}
