// Package graph builds a deterministic import and symbol graph over the source
// files of a scan. It consumes already-extracted metadata (domain.FileMetadata)
// and never parses source code itself, so it has no Tree-sitter, network or
// Cobra dependency.
package graph

import (
	"slices"
	"sort"
	"strings"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// Options carries repository-level resolution inputs.
//
// GoModule is the module path declared by go.mod (see ParseGoModule).
// BaseURL and Paths mirror tsconfig compilerOptions.baseUrl and compilerOptions.paths
// (see ast.LoadTSAliases). When Paths is nil, the fallback alias "@/*" -> "./src/*" applies.
type Options struct {
	GoModule string
	BaseURL  string
	Paths    map[string][]string
}

// Graph is an immutable, deterministic import graph. Paths, neighbours and
// importers are always sorted by path.
type Graph struct {
	paths    []string
	out      map[string][]string
	in       map[string][]string
	external map[string][]string
	symbols  map[string][]string
}

// Build constructs the graph for files. metas maps a file path to its
// extracted metadata; files without an entry contribute a node with no edges.
// Duplicate paths are collapsed, keeping the first occurrence after sorting.
func Build(files []domain.SourceFile, metas map[string]domain.FileMetadata, opts Options) *Graph {
	sorted := slices.Clone(files)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	idx := newIndex(sorted, opts)
	g := &Graph{
		out:      map[string][]string{},
		in:       map[string][]string{},
		external: map[string][]string{},
		symbols:  map[string][]string{},
	}

	seen := map[string]bool{}
	for _, f := range sorted {
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		g.paths = append(g.paths, f.Path)

		meta := metas[f.Path]
		g.symbols[f.Path] = sortedUnique(meta.Symbols)

		targets := map[string]bool{}
		var external []string
		for _, hint := range sortedUnique(meta.InternalImportHints) {
			resolved := idx.resolve(f, hint)
			if len(resolved) == 0 {
				external = append(external, hint)
				continue
			}
			for _, r := range resolved {
				if r != f.Path {
					targets[r] = true
				}
			}
		}
		g.external[f.Path] = external

		out := make([]string, 0, len(targets))
		for t := range targets {
			out = append(out, t)
		}
		sort.Strings(out)
		g.out[f.Path] = out
		for _, t := range out {
			g.in[t] = append(g.in[t], f.Path)
		}
	}

	for p := range g.in {
		sort.Strings(g.in[p])
	}
	return g
}

// Paths returns every node path in sorted order.
func (g *Graph) Paths() []string {
	return slices.Clone(g.paths)
}

// Neighbors returns the in-repo files that path imports, sorted by path.
// It returns nil for unknown paths.
func (g *Graph) Neighbors(p string) []string {
	return slices.Clone(g.out[p])
}

// Importers returns the in-repo files that import path, sorted by path.
func (g *Graph) Importers(p string) []string {
	return slices.Clone(g.in[p])
}

// ImportedBy returns the number of in-repo files that import path.
func (g *Graph) ImportedBy(p string) int {
	return len(g.in[p])
}

// External returns the import hints of path that did not resolve to an in-repo
// file (standard library, third-party packages), sorted.
func (g *Graph) External(p string) []string {
	return slices.Clone(g.external[p])
}

// Symbols returns the unique symbols declared by path, sorted.
func (g *Graph) Symbols(p string) []string {
	return slices.Clone(g.symbols[p])
}

// ParseGoModule returns the module path declared in raw go.mod content, or an
// empty string if none is found. It is pure and tolerates // comments.
func ParseGoModule(raw []byte) string {
	for _, line := range strings.Split(string(raw), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], "\"`")
		}
	}
	return ""
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}
