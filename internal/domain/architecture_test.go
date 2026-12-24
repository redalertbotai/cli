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

// treeSitterPrefix is the Tree-sitter binding root (including grammar subpackages).
const treeSitterPrefix = "github.com/smacker/go-tree-sitter"

// treeSitterAllowedPkg is the only package allowed to import the Tree-sitter binding.
const treeSitterAllowedPkg = "internal/slicer/ast"

func isTreeSitterImport(importPath string) bool {
	return importPath == treeSitterPrefix || strings.HasPrefix(importPath, treeSitterPrefix+"/")
}

// TestTreeSitterImportsConfinedToSlicerAST scans every package in the module
// (including test packages) and fails if any package other than
// internal/slicer/ast imports the Tree-sitter binding or its grammars.
func TestTreeSitterImportsConfinedToSlicerAST(t *testing.T) {
	cfg := &packages.Config{
		Mode:  packages.NeedName | packages.NeedImports | packages.NeedFiles,
		Dir:   "../..",
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		t.Fatalf("load module packages: %v", err)
	}
	if len(pkgs) == 0 {
		t.Fatal("no packages loaded from module")
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			t.Fatalf("package %s errors: %v", pkg.PkgPath, pkg.Errors)
		}
		if strings.HasSuffix(pkg.PkgPath, "/"+treeSitterAllowedPkg) {
			continue
		}
		for importPath := range pkg.Imports {
			if isTreeSitterImport(importPath) {
				t.Errorf("package %s must not import %q (only %s may)", pkg.PkgPath, importPath, treeSitterAllowedPkg)
			}
		}
	}
}

// TestCoverageFileHasNoForbiddenImports asserts explicitly that coverage.go,
// which holds the pure analysis-coverage model, imports only pure stdlib packages.
func TestCoverageFileHasNoForbiddenImports(t *testing.T) {
	cfg := &packages.Config{
		Mode:  packages.NeedName | packages.NeedImports | packages.NeedFiles | packages.NeedSyntax,
		Tests: false,
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		t.Fatalf("load package: %v", err)
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		t.Fatalf("load domain package: %v", pkgs)
	}
	found := false
	for _, file := range pkgs[0].Syntax {
		name := pkgs[0].Fset.Position(file.Pos()).Filename
		if !strings.HasSuffix(name, "coverage.go") {
			continue
		}
		found = true
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if isForbidden(path) || isTreeSitterImport(path) {
				t.Errorf("coverage.go must not import %q", path)
			}
		}
	}
	if !found {
		t.Fatal("coverage.go not found in internal/domain syntax")
	}
}
