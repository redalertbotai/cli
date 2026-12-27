package scanner

import (
	"context"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/redalertbotai/cli/internal/domain"
)

// contextFixture mixes curated configs, project docs, sensitive files,
// ignored build configs and ordinary sources in one workspace.
func contextFixture() fstest.MapFS {
	return fstest.MapFS{
		"main.go":                             {Data: []byte("package main\n")},
		"go.mod":                              {Data: []byte("module example.com/app\n")},
		"config.yaml":                         {Data: []byte("name: app\n")},
		"settings.py":                         {Data: []byte("DEBUG = False\n")},
		"next.config.ts":                      {Data: []byte("export default {}\n")},
		"src/main/resources/application.yaml": {Data: []byte("server:\n  port: 8080\n")},
		"vite.config.ts":                      {Data: []byte("export default {}\n")},
		"README.md":                           {Data: []byte("# readme\n")},
		"docs/runbook.md":                     {Data: []byte("# runbook\n")},
		"docs/sub/x.md":                       {Data: []byte("# nested\n")},
		".env":                                {Data: []byte("SECRET=1\n")},
		"id_rsa":                              {Data: []byte("key\n")},
		"certs/server.pem":                    {Data: []byte("pem\n")},
	}
}

func TestWalkContextFixtureDeterministicAcrossRuns(t *testing.T) {
	opts := newScanState(ScanOptions{IncludeContextConfig: true, IncludeProjectDocs: true})
	first, err := walkWithRoot(context.Background(), contextFixture(), "", 0, opts)
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	for i := 0; i < 3; i++ {
		opts := newScanState(ScanOptions{IncludeContextConfig: true, IncludeProjectDocs: true})
		again, err := walkWithRoot(context.Background(), contextFixture(), "", 0, opts)
		if err != nil {
			t.Fatalf("walkWithRoot run %d: %v", i, err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs from the first run", i)
		}
	}
}

func TestWalkSensitiveAndIgnoredWinOverContextAndDocs(t *testing.T) {
	fsys := &readTrackingFS{FS: contextFixture(), reads: map[string]int{}}
	got, err := walkWithRoot(context.Background(), fsys, "", 0, newScanState(ScanOptions{IncludeContextConfig: true, IncludeProjectDocs: true}))
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}

	skipped := skipMap(got.Skipped)
	for _, p := range []string{".env", "id_rsa", "certs/server.pem"} {
		if skipped[p] != domain.SkipReasonSensitive {
			t.Errorf("%s skip reason = %q, want sensitive", p, skipped[p])
		}
		if n := fsys.reads[p]; n != 0 {
			t.Errorf("sensitive %s was read %d time(s); want 0", p, n)
		}
	}
	// Build tooling config is not curated: it stays an ordinary source file.
	var viteSeen bool
	for _, f := range got.Files {
		if f.Path == "vite.config.ts" {
			viteSeen = true
			if f.ContextConfig {
				t.Error("vite.config.ts must not be a curated context config")
			}
		}
	}
	if !viteSeen {
		t.Error("vite.config.ts should be a normal source file")
	}
	// docs/sub/x.md is not project documentation (docs are not recursive), so it
	// is an ordinary text file and now recorded as not_source (path only).
	if r := skipMap(got.Skipped)["docs/sub/x.md"]; r != domain.SkipReasonNotSource {
		t.Errorf("docs/sub/x.md skip reason = %q, want %q", r, domain.SkipReasonNotSource)
	}
}

func TestWalkIgnoreMatcherWinsOverContextConfig(t *testing.T) {
	fsys := fstest.MapFS{
		".redalertignore": {Data: []byte("config.yaml\n")},
		"config.yaml":     {Data: []byte("name: app\n")},
		"main.go":         {Data: []byte("package main\n")},
	}
	got, err := walkWithRoot(context.Background(), fsys, "", 0, newScanState(ScanOptions{IncludeContextConfig: true}))
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if skipMap(got.Skipped)["config.yaml"] != domain.SkipReasonIgnored {
		t.Fatalf("config.yaml should be ignored, got skipped=%v files=%v", got.Skipped, got.Files)
	}
	for _, f := range got.Files {
		if f.Path == "config.yaml" {
			t.Fatal("ignored config must not be analyzed")
		}
	}
}

func TestScanOptionsZeroValueLeavesContextNotEvaluated(t *testing.T) {
	fsys := contextFixture()
	got, err := walkWithRoot(context.Background(), fsys, "", 0, newScanState(ScanOptions{}))
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	for _, f := range got.Files {
		if f.ContextConfig || f.ContextOnly {
			t.Errorf("%s must not be context with zero-value ScanOptions", f.Path)
		}
	}
	var notEvaluated []string
	for _, e := range got.NotEvaluated {
		notEvaluated = append(notEvaluated, e.Path)
	}
	for _, want := range []string{"config.yaml", "next.config.ts", "settings.py", "src/main/resources/application.yaml"} {
		found := false
		for _, p := range notEvaluated {
			if p == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s should be not_evaluated with zero-value ScanOptions; got %v", want, notEvaluated)
		}
	}
}
