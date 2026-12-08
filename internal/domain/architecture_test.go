package domain

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// forbiddenImportPrefixes lists packages internal/domain must never import.
// Matching is by exact path or by path prefix followed by "/".
var forbiddenImportPrefixes = []string{
	"os",
	"os/exec",
	"net/http",
	"github.com/spf13/cobra",
	"github.com/smacker/go-tree-sitter",
	"github.com/tree-sitter",
}

func isForbidden(importPath string) bool {
	for _, p := range forbiddenImportPrefixes {
		if importPath == p || strings.HasPrefix(importPath, p+"/") {
			return true
		}
	}
	return false
}

func TestDomainHasNoForbiddenImports(t *testing.T) {
	cfg := &packages.Config{
		Mode:  packages.NeedName | packages.NeedImports | packages.NeedFiles,
		Tests: false,
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		t.Fatalf("load package: %v", err)
	}
	if len(pkgs) != 1 {
		t.Fatalf("expected 1 package, got %d", len(pkgs))
	}
	if len(pkgs[0].Errors) > 0 {
		t.Fatalf("package errors: %v", pkgs[0].Errors)
	}
	for importPath := range pkgs[0].Imports {
		if isForbidden(importPath) {
			t.Errorf("internal/domain must not import %q", importPath)
		}
	}
}

func TestIsForbiddenMatchesRules(t *testing.T) {
	tests := map[string]bool{
		"os":                           true,
		"os/exec":                      true,
		"net/http":                     true,
		"github.com/spf13/cobra":       true,
		"github.com/tree-sitter/x":     true,
		"strings":                      false,
		"context":                      false,
		"io/fs":                        false,
		"github.com/spf13/cobra-utils": false,
	}
	for path, want := range tests {
		if got := isForbidden(path); got != want {
			t.Errorf("isForbidden(%q) = %v, want %v", path, got, want)
		}
	}
}
