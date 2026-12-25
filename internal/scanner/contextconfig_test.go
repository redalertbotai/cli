package scanner

import (
	"context"
	"reflect"
	"testing"
	"testing/fstest"
)

func TestContextConfigCuratedTable(t *testing.T) {
	cases := map[string]struct {
		lang string
		ok   bool
	}{
		// Java / Spring.
		"src/main/resources/application.yaml":        {"yaml", true},
		"src/main/resources/application.yml":         {"yaml", true},
		"src/main/resources/application-prod.yaml":   {"yaml", true},
		"src/main/resources/application.properties":  {"properties", true},
		"src/main/resources/logback-spring.xml":      {"xml", true},
		"logback.xml":                                {"xml", true},
		"src/main/resources/logback.xml":             {"xml", true},
		"src/main/resources/banner.txt":              {"", false},
		"src/main/resources/static/index.yaml":       {"", false},
		"src/test/resources/application.yaml":        {"", false},
		"src/test/java/com/x/application.yaml":       {"", false},
		"src/main/java/com/x/ApplicationConfig.java": {"", false},

		// Generic application config at root/config (not tests).
		"application.yml":               {"yaml", true},
		"config/application.yml":        {"yaml", true},
		"config/application.properties": {"properties", true},
		"config/server.yml":             {"yaml", true},

		// Node / TypeScript / JavaScript.
		"next.config.js":        {"", true},
		"next.config.mjs":       {"", true},
		"next.config.cjs":       {"", true},
		"next.config.ts":        {"", true},
		"server.config.ts":      {"", true},
		"logger.config.js":      {"", true},
		"app.config.json":       {"json", true},
		"logging.config.yaml":   {"yaml", true},
		"config/server.ts":      {"", true},
		"config/http.mjs":       {"", true},
		"config/logging.json":   {"json", true},
		"config/logger.yml":     {"yaml", true},
		"vite.config.ts":        {"", false},
		"webpack.config.js":     {"", false},
		"jest.config.js":        {"", false},
		"eslint.config.mjs":     {"", false},
		"tsconfig.json":         {"", false},
		"nested/next.config.js": {"", true},
		"sub/server.config.ts":  {"", true},

		// Python.
		"settings.py":       {"", true},
		"app/config.py":     {"", true},
		"config.py":         {"", true},
		"logging_setup.py":  {"", true},
		"logging.py":        {"", true},
		"settings.yaml":     {"yaml", true},
		"settings.toml":     {"toml", true},
		"settings-dev.yml":  {"yaml", true},
		"logging.toml":      {"toml", true},
		"app/settings.yaml": {"yaml", true},

		// Go and other stacks.
		"config.yaml":           {"yaml", true},
		"config.json":           {"json", true},
		"config.toml":           {"toml", true},
		"config-dev.yml":        {"yaml", true},
		"logging.yaml":          {"yaml", true},
		"settings.json":         {"json", true},
		"configs/app.yaml":      {"yaml", true},
		"configs/db.toml":       {"toml", true},
		"configs/nested/x.yaml": {"", false},
		"internal/config.yaml":  {"", false},
		"config.txt":            {"", false},
		"README.md":             {"", false},

		// Backslash input is normalized.
		"configs\\app.yaml": {"yaml", true},

		// Not a config even when a secret-like name (blocklist applies elsewhere).
		"app.yaml": {"", false},
	}
	for rel, want := range cases {
		lang, ok := ContextConfig(rel)
		if lang != want.lang || ok != want.ok {
			t.Errorf("ContextConfig(%q) = (%q, %v), want (%q, %v)", rel, lang, ok, want.lang, want.ok)
		}
	}
}

func TestContextConfigIsDeterministic(t *testing.T) {
	paths := []string{"settings.py", "config.yaml", "src/main/resources/application.yml", "next.config.ts"}
	first := make([]string, 0, len(paths))
	for _, p := range paths {
		lang, ok := ContextConfig(p)
		first = append(first, p+"="+lang+"="+map[bool]string{true: "1", false: "0"}[ok])
	}
	for i := 0; i < 3; i++ {
		for j, p := range paths {
			lang, ok := ContextConfig(p)
			got := p + "=" + lang + "=" + map[bool]string{true: "1", false: "0"}[ok]
			if got != first[j] {
				t.Fatalf("ContextConfig(%q) not deterministic: %q vs %q", p, got, first[j])
			}
		}
	}
}

func TestWalkContextConfigPrimaryWhenEnabled(t *testing.T) {
	fsys := fstest.MapFS{
		"src/main/resources/application.yaml":   {Data: []byte("server:\n  port: 8080\n")},
		"src/main/resources/logback-spring.xml": {Data: []byte("<configuration/>\n")},
		"next.config.ts":                        {Data: []byte("export default {}\n")},
		"settings.py":                           {Data: []byte("DEBUG = False\n")},
		"config.yaml":                           {Data: []byte("name: app\n")},
		"vite.config.ts":                        {Data: []byte("export default {}\n")},
		"src/test/resources/application.yaml":   {Data: []byte("a: 1\n")},
		"main.go":                               {Data: []byte("package main\n")},
	}

	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeContextConfig: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}

	type entry struct {
		lang string
		ctx  bool
	}
	byPath := map[string]entry{}
	for _, f := range got.Files {
		byPath[f.Path] = entry{f.Language, f.ContextConfig}
	}
	want := map[string]entry{
		"src/main/resources/application.yaml":   {"yaml", true},
		"src/main/resources/logback-spring.xml": {"xml", true},
		"next.config.ts":                        {"typescript", true},
		"settings.py":                           {"python", true},
		"config.yaml":                           {"yaml", true},
		"main.go":                               {"go", false},
		"vite.config.ts":                        {"typescript", false},
	}
	if !reflect.DeepEqual(byPath, want) {
		t.Fatalf("Files = %v, want %v", byPath, want)
	}
	if _, ok := byPath["src/test/resources/application.yaml"]; ok {
		t.Error("src/test resources must not be treated as curated config")
	}
	if len(got.NotEvaluated) != 0 {
		t.Errorf("NotEvaluated = %v, want none when context config is enabled", got.NotEvaluated)
	}
}

func TestWalkContextConfigDisabledNotReadAndNotEvaluated(t *testing.T) {
	fsys := &readTrackingFS{FS: fstest.MapFS{
		"src/main/resources/application.yaml": {Data: []byte("a: 1\n")},
		"settings.py":                         {Data: []byte("DEBUG = False\n")},
		"config.yaml":                         {Data: []byte("name: app\n")},
		"main.go":                             {Data: []byte("package main\n")},
	}, reads: map[string]int{}}

	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}

	for _, f := range got.Files {
		if f.ContextConfig {
			t.Errorf("%s must not be a context config when the flag is off", f.Path)
		}
	}
	var notEvaluated []string
	for _, e := range got.NotEvaluated {
		if e.Reason != "not_evaluated" {
			t.Errorf("NotEvaluated %s reason = %q", e.Path, e.Reason)
		}
		notEvaluated = append(notEvaluated, e.Path)
	}
	wantNotEvaluated := []string{"config.yaml", "settings.py", "src/main/resources/application.yaml"}
	if !reflect.DeepEqual(notEvaluated, wantNotEvaluated) {
		t.Fatalf("NotEvaluated = %v, want %v", notEvaluated, wantNotEvaluated)
	}
	for _, p := range wantNotEvaluated {
		if n := fsys.reads[p]; n != 0 {
			t.Errorf("config %s was read %d time(s) with the flag off; want 0", p, n)
		}
	}
}

func TestWalkContextConfigSensitiveStillBlocked(t *testing.T) {
	fsys := &readTrackingFS{FS: fstest.MapFS{
		".env":        {Data: []byte("SECRET=1\n")},
		"config/.env": {Data: []byte("SECRET=1\n")},
		"config.yaml": {Data: []byte("name: app\n")},
		"id_rsa":      {Data: []byte("key\n")},
		"settings.py": {Data: []byte("KEY = 1\n")},
	}, reads: map[string]int{}}

	got, err := walkWithRoot(context.Background(), fsys, "", 0, &scanState{includeContextConfig: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	skipped := skipMap(got.Skipped)
	for _, p := range []string{".env", "config/.env", "id_rsa"} {
		if skipped[p] != "sensitive" {
			t.Errorf("%s skip reason = %q, want sensitive", p, skipped[p])
		}
		if n := fsys.reads[p]; n != 0 {
			t.Errorf("sensitive %s was read %d time(s); want 0", p, n)
		}
	}
}

func TestWalkContextConfigOversizedNotRead(t *testing.T) {
	fsys := &readTrackingFS{FS: fstest.MapFS{
		"config.yaml": {Data: []byte("name: app-with-a-long-body\n")},
	}, reads: map[string]int{}}

	got, err := walkWithRoot(context.Background(), fsys, "", 4, &scanState{includeContextConfig: true})
	if err != nil {
		t.Fatalf("walkWithRoot: %v", err)
	}
	if skipMap(got.Skipped)["config.yaml"] != "oversized" {
		t.Errorf("config.yaml should be oversized, got %v", got.Skipped)
	}
	if n := fsys.reads["config.yaml"]; n != 0 {
		t.Errorf("oversized config was read %d time(s); want 0", n)
	}
}
