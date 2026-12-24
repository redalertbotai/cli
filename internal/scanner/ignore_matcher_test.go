package scanner

import (
	"strings"
	"testing"
)

func TestIgnoreMatcher(t *testing.T) {
	tests := []struct {
		name    string
		rules   string
		rel     string
		isDir   bool
		ignored bool
	}{
		{"comment and blank lines are ignored", "# comment\n\n", "a.go", false, false},
		{"base name matches at any depth", "*.log", "deep/nested/app.log", false, true},
		{"anchored pattern matches only from root", "/build.txt", "sub/build.txt", false, false},
		{"anchored pattern matches at root", "/build.txt", "build.txt", false, true},
		{"slash in middle anchors the pattern", "docs/*.md", "docs/a.md", false, true},
		{"slash in middle does not match deeper", "docs/*.md", "x/docs/a.md", false, false},
		{"dir-only rule ignores directory", "cache/", "cache", true, true},
		{"dir-only rule skips regular file", "cache/", "cache", false, false},
		{"directory exclusion covers children", "out/", "out/bin/tool", false, true},
		{"question mark matches one char", "file?.txt", "file1.txt", false, true},
		{"double star crosses directories", "**/generated/**", "a/b/generated/x.go", false, true},
		{"negation re-includes a file", "*.log\n!keep.log", "keep.log", false, false},
		{"negation keeps other logs ignored", "*.log\n!keep.log", "other.log", false, true},
		{"last rule wins over earlier negation", "!keep.log\n*.log", "keep.log", false, true},
		{"empty rules ignore nothing", "", "main.go", false, false},
		{"windows-style rel is cleaned", "tmp/", "tmp", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := NewIgnoreMatcher(tt.rules)
			if err != nil {
				t.Fatalf("NewIgnoreMatcher: %v", err)
			}
			if got := m.Match(tt.rel, tt.isDir); got != tt.ignored {
				t.Fatalf("Match(%q, dir=%v) = %v, want %v", tt.rel, tt.isDir, got, tt.ignored)
			}
		})
	}
}

func TestIgnoreMatcherIgnoredAncestorExcludesChildren(t *testing.T) {
	m, err := NewIgnoreMatcher("secret/")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Match("secret/deep/file.txt", false) {
		t.Fatal("file under ignored directory must be excluded")
	}
}

func TestIgnoreMatcherLayeredFiles(t *testing.T) {
	// .gitignore first, .redalertignore after: later layer overrides.
	m, err := NewIgnoreMatcher("*.txt", "!notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if m.Match("notes.txt", false) {
		t.Fatal("notes.txt should be re-included by the later layer")
	}
	if !m.Match("other.txt", false) {
		t.Fatal("other.txt should remain ignored")
	}
}

func TestIgnoreMatcherNilIsSafe(t *testing.T) {
	var m *IgnoreMatcher
	if m.Match("anything.go", false) {
		t.Fatal("nil matcher must ignore nothing")
	}
}

func TestIgnoreMatcherMalformedPattern(t *testing.T) {
	if _, err := NewIgnoreMatcher("[unclosed"); err == nil {
		t.Fatal("expected error for malformed pattern")
	}
}

func TestIgnoreMatcherMalformedErrorDoesNotEchoLine(t *testing.T) {
	const line = "SENSITIVE_LINE_CONTENT_[unclosed"
	_, err := NewIgnoreMatcher(line)
	if err == nil {
		t.Fatal("expected error for malformed pattern")
	}
	if strings.Contains(err.Error(), "SENSITIVE_LINE_CONTENT") {
		t.Fatalf("error must not echo ignore line content: %v", err)
	}
}

func TestDefaultIgnoreRules(t *testing.T) {
	m, err := NewIgnoreMatcher(DefaultIgnoreRules)
	if err != nil {
		t.Fatalf("DefaultIgnoreRules must parse: %v", err)
	}
	ignored := map[string]bool{
		".git":                                true,
		"web/node_modules/x.js":               true,
		"pkg/vendor/lib.go":                   true,
		"app/dist/bundle.js":                  true,
		"static/app.min.js":                   true,
		"src/__pycache__/m.pyc":               true,
		".kilo/node_modules/pkg/package.json": true,
		".kilo/node_modules/pkg/index.d.ts":   true,
		".venv/lib/python3.12/site.py":        true,
		"src/main.go":                         false,
		"docs/build-notes.md":                 false,
	}
	for rel, want := range ignored {
		isDir := rel == ".git"
		if got := m.Match(rel, isDir); got != want {
			t.Errorf("Match(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestIgnoreMatcherNestedBaseScope(t *testing.T) {
	m, err := newIgnoreMatcher(
		ignoreSource{name: "root", content: "*.log\n"},
		ignoreSource{name: "sub/.gitignore", base: "sub", content: "/anchored.txt\n*.tmp\n!keep.tmp\n"},
	)
	if err != nil {
		t.Fatalf("newIgnoreMatcher: %v", err)
	}
	tests := []struct {
		rel     string
		ignored bool
	}{
		{"app.log", true},
		{"other/x.tmp", false},
		{"anchored.txt", false},
		{"sub/anchored.txt", true},
		{"sub/deep/anchored.txt", false},
		{"sub/x.tmp", true},
		{"sub/deep/x.tmp", true},
		{"sub/keep.tmp", false},
	}
	for _, tt := range tests {
		if got := m.Match(tt.rel, false); got != tt.ignored {
			t.Errorf("Match(%q) = %v, want %v", tt.rel, got, tt.ignored)
		}
	}
}
