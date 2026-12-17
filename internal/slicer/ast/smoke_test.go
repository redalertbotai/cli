package ast

import (
	"context"
	"testing"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/golang"
	"github.com/smacker/go-tree-sitter/java"
	"github.com/smacker/go-tree-sitter/javascript"
	"github.com/smacker/go-tree-sitter/python"
	"github.com/smacker/go-tree-sitter/typescript/tsx"
	"github.com/smacker/go-tree-sitter/typescript/typescript"
)

// TestGrammarsParseTrivialSnippet proves that each embedded grammar links
// with CGO and parses a minimal, valid snippet without syntax errors.
// It performs no extraction; that is handled by the AST extractors.
func TestGrammarsParseTrivialSnippet(t *testing.T) {
	tests := []struct {
		name     string
		lang     *sitter.Language
		source   string
		wantRoot string
	}{
		{
			name:     "go",
			lang:     golang.GetLanguage(),
			source:   "package main\n\nfunc main() {}\n",
			wantRoot: "source_file",
		},
		{
			name:     "java",
			lang:     java.GetLanguage(),
			source:   "class Hello { void run() {} }\n",
			wantRoot: "program",
		},
		{
			name:     "python",
			lang:     python.GetLanguage(),
			source:   "def run():\n    return 1\n",
			wantRoot: "module",
		},
		{
			name:     "javascript",
			lang:     javascript.GetLanguage(),
			source:   "function run() { return 1; }\n",
			wantRoot: "program",
		},
		{
			name:     "typescript",
			lang:     typescript.GetLanguage(),
			source:   "const n: number = 1;\n",
			wantRoot: "program",
		},
		{
			name:     "tsx",
			lang:     tsx.GetLanguage(),
			source:   "const el = <div>hi</div>;\n",
			wantRoot: "program",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, err := sitter.ParseCtx(context.Background(), []byte(tc.source), tc.lang)
			if err != nil {
				t.Fatalf("parse %s: %v", tc.name, err)
			}
			if root == nil || root.IsNull() {
				t.Fatalf("parse %s: nil root node", tc.name)
			}
			if got := root.Type(); got != tc.wantRoot {
				t.Errorf("root type = %q, want %q", got, tc.wantRoot)
			}
			if root.HasError() {
				t.Errorf("parse %s: tree contains syntax errors", tc.name)
			}
		})
	}
}
