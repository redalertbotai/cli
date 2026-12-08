package graph

import (
	"path"
	"sort"
	"strings"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// tsExtensions are tried in order when resolving an extensionless JS/TS specifier.
var tsExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}

// defaultPaths is the fallback alias map used when no tsconfig paths are supplied.
var defaultPaths = map[string][]string{"@/*": {"./src/*"}}

// index holds the lookup tables needed to resolve import hints to in-repo files.
type index struct {
	opts      Options
	files     map[string]bool     // every source path
	languages map[string]string   // path -> language
	goDirs    map[string][]string // directory -> non-test Go files
	javaFQN   map[string][]string // dotted suffix of a Java path -> files
}

func newIndex(files []domain.SourceFile, opts Options) *index {
	idx := &index{
		opts:      opts,
		files:     map[string]bool{},
		languages: map[string]string{},
		goDirs:    map[string][]string{},
		javaFQN:   map[string][]string{},
	}
	for _, f := range files {
		idx.files[f.Path] = true
		idx.languages[f.Path] = f.Language

		switch {
		case f.Language == "go" && strings.HasSuffix(f.Path, ".go") && !strings.HasSuffix(f.Path, "_test.go"):
			dir := path.Dir(f.Path)
			idx.goDirs[dir] = append(idx.goDirs[dir], f.Path)
		case f.Language == "java" && strings.HasSuffix(f.Path, ".java"):
			dotted := strings.ReplaceAll(strings.TrimSuffix(f.Path, ".java"), "/", ".")
			parts := strings.Split(dotted, ".")
			for i := range parts {
				key := strings.Join(parts[i:], ".")
				idx.javaFQN[key] = append(idx.javaFQN[key], f.Path)
			}
		}
	}
	for dir := range idx.goDirs {
		sort.Strings(idx.goDirs[dir])
	}
	for key := range idx.javaFQN {
		sort.Strings(idx.javaFQN[key])
	}
	return idx
}

// resolve maps one raw import hint of file to the in-repo files it targets.
// An empty result means the hint is external.
func (idx *index) resolve(file domain.SourceFile, hint string) []string {
	switch file.Language {
	case "go":
		return idx.resolveGo(hint)
	case "java":
		return idx.resolveJava(hint)
	case "python":
		return idx.resolvePython(hint, path.Dir(file.Path))
	case "typescript", "javascript":
		return idx.resolveJS(hint, path.Dir(file.Path))
	default:
		return nil
	}
}

// resolveGo maps an import path under the go.mod module to every non-test file
// of the target package directory.
func (idx *index) resolveGo(hint string) []string {
	mod := idx.opts.GoModule
	if mod == "" || (hint != mod && !strings.HasPrefix(hint, mod+"/")) {
		return nil
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(hint, mod), "/")
	if rel == "" {
		rel = "."
	}
	return idx.goDirs[path.Clean(rel)]
}

// resolveJava maps a fully qualified class name to the file whose dotted path
// ends with it, which tolerates any source root (src/main/java, src/test/java, ...).
func (idx *index) resolveJava(hint string) []string {
	return idx.javaFQN[hint]
}

// resolvePython maps a dotted module (or a relative one starting with dots) to
// a module file or package __init__.py. Absolute modules are relative to the scan root.
func (idx *index) resolvePython(hint, fileDir string) []string {
	dots := len(hint) - len(strings.TrimLeft(hint, "."))
	rest := hint[dots:]

	base := ""
	if dots > 0 {
		base = fileDir
		for i := 1; i < dots; i++ {
			base = path.Dir(base)
		}
		if base == "." {
			base = ""
		}
	}

	if rest == "" {
		return idx.existing(joinSlash(base, "__init__.py"))
	}
	module := joinSlash(base, strings.ReplaceAll(rest, ".", "/"))
	return idx.existing(module+".py", module+"/__init__.py")
}

// resolveJS resolves relative specifiers against the importing file, and bare
// specifiers through tsconfig paths (or the "@/*" fallback). Other bare
// specifiers are external packages.
func (idx *index) resolveJS(hint, fileDir string) []string {
	if hint == "." || hint == ".." || strings.HasPrefix(hint, "./") || strings.HasPrefix(hint, "../") {
		if p, ok := idx.jsFile(path.Join(fileDir, hint)); ok {
			return []string{p}
		}
		return nil
	}
	for _, candidate := range idx.aliasCandidates(hint) {
		if p, ok := idx.jsFile(candidate); ok {
			return []string{p}
		}
	}
	return nil
}

// aliasCandidates expands hint through the configured path aliases. Keys are
// visited in sorted order so the result is deterministic.
func (idx *index) aliasCandidates(hint string) []string {
	paths := idx.opts.Paths
	if paths == nil {
		paths = defaultPaths
	}
	keys := make([]string, 0, len(paths))
	for k := range paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []string
	for _, key := range keys {
		targets := paths[key]
		if pre, suf, wildcard := strings.Cut(key, "*"); wildcard {
			if len(hint) < len(pre)+len(suf) || !strings.HasPrefix(hint, pre) || !strings.HasSuffix(hint, suf) {
				continue
			}
			capture := hint[len(pre) : len(hint)-len(suf)]
			for _, t := range targets {
				out = append(out, path.Join(idx.opts.BaseURL, strings.Replace(t, "*", capture, 1)))
			}
			continue
		}
		if key == hint {
			for _, t := range targets {
				out = append(out, path.Join(idx.opts.BaseURL, t))
			}
		}
	}
	return out
}

// jsFile returns the first existing file for base, trying the bare path, the
// known extensions, and index files. A ".js" suffix also tries its TS source.
func (idx *index) jsFile(base string) (string, bool) {
	candidates := []string{base}
	for _, ext := range tsExtensions {
		candidates = append(candidates, base+ext)
	}
	for _, ext := range tsExtensions {
		candidates = append(candidates, path.Join(base, "index"+ext))
	}
	switch path.Ext(base) {
	case ".js", ".jsx", ".mjs", ".cjs":
		stem := strings.TrimSuffix(base, path.Ext(base))
		candidates = append(candidates, stem+".ts", stem+".tsx")
	}
	for _, c := range candidates {
		if idx.files[c] {
			return c, true
		}
	}
	return "", false
}

func (idx *index) existing(candidates ...string) []string {
	var out []string
	for _, c := range candidates {
		if idx.files[c] {
			out = append(out, c)
			break
		}
	}
	return out
}

func joinSlash(base, rel string) string {
	if base == "" {
		return rel
	}
	return base + "/" + rel
}
