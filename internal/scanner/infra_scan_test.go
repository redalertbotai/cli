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
		".github/workflows/ci.yml":          {"yaml", true},
		".github/workflows/release.yaml":    {"yaml", true},
		".github/workflows/notes.txt":       {"", false},
		"Dockerfile":                        {"dockerfile", true},
		"Dockerfile.dev":                    {"dockerfile", true},
		"sub/Dockerfile":                    {"dockerfile", true},
		"deploy/images/Dockerfile.api":      {"dockerfile", true},
		"docker-compose.yml":                {"yaml", true},
		"docker-compose.prod.yaml":          {"yaml", true},
		"infra/docker-compose.override.yml": {"yaml", true},
		"docker-compose.json":               {"", false},
		".goreleaser.yml":                   {"yaml", true},
		".goreleaser.yaml":                  {"yaml", true},
		"scripts/install.sh":                {"shell", true},
		"scripts/install.ps1":               {"powershell", true},
		"scripts/e2e/run-e2e.sh":            {"shell", true},
		"README.md":                         {"", false},
		"LICENSE":                           {"", false},
		"internal/testutil/fixture.go":      {"", false},
		"dockerfile":                        {"", false},
		"Dockerfile.":                       {"dockerfile", true},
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
	if _, ok := skipMap(got.Skipped)["README.md"]; ok {
		t.Error("README.md must not be skipped or evaluated as infrastructure")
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
