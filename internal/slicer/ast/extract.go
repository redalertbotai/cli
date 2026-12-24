package ast

import (
	"context"
	"path"
	"sort"
	"strings"
	"sync"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/golang"
	"github.com/smacker/go-tree-sitter/java"
	"github.com/smacker/go-tree-sitter/javascript"
	"github.com/smacker/go-tree-sitter/python"
	"github.com/smacker/go-tree-sitter/typescript/tsx"
	"github.com/smacker/go-tree-sitter/typescript/typescript"

	"github.com/redalertbotai/cli/internal/domain"
)

// Language identifiers used internally and in FileMetadata-adjacent logic.
const (
	langGo         = "go"
	langJava       = "java"
	langPython     = "python"
	langJavaScript = "javascript"
	langTypeScript = "typescript"
	langTSX        = "tsx"
)

// extractor walks a parsed tree and returns raw imports, symbols and role hints.
type extractor func(root *sitter.Node, content []byte) fileFacts

// fileFacts is the internal intermediate result produced by a language extractor.
type fileFacts struct {
	imports []string
	symbols []string
	roles   []domain.FileRole // role candidates from content heuristics
}

type grammar struct {
	lang    *sitter.Language
	extract extractor
}

var grammars = map[string]grammar{
	langGo:         {golang.GetLanguage(), extractGo},
	langJava:       {java.GetLanguage(), extractJava},
	langPython:     {python.GetLanguage(), extractPython},
	langJavaScript: {javascript.GetLanguage(), extractJS},
	langTypeScript: {typescript.GetLanguage(), extractJS},
	langTSX:        {tsx.GetLanguage(), extractJS},
}

// parserPools reuses one *sitter.Parser per language across calls (one per worker).
var parserPools = func() map[string]*sync.Pool {
	pools := make(map[string]*sync.Pool, len(grammars))
	for name, g := range grammars {
		g := g
		pools[name] = &sync.Pool{New: func() any {
			p := sitter.NewParser()
			p.SetLanguage(g.lang)
			return p
		}}
	}
	return pools
}()

// detectLanguage maps a relative path to a grammar identifier by extension.
// It returns "" for unsupported files.
func detectLanguage(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".go":
		return langGo
	case ".java":
		return langJava
	case ".py":
		return langPython
	case ".ts":
		return langTypeScript
	case ".tsx":
		return langTSX
	case ".js", ".jsx", ".mjs", ".cjs":
		return langJavaScript
	default:
		return ""
	}
}

// Extract parses one source file and returns its role, raw internal import hints
// and exported symbols. Output slices are sorted and deduplicated. Unsupported
// languages return Role=shared with no error. Parse errors do not abort: the
// partial result is returned with Role derived from what was recognized.
func Extract(rel string, content []byte) (domain.FileMetadata, error) {
	lang := detectLanguage(rel)
	if lang == "" {
		return domain.FileMetadata{Role: domain.RoleShared}, nil
	}

	pool := parserPools[lang]
	parser := pool.Get().(*sitter.Parser)
	defer pool.Put(parser)

	tree, err := parser.ParseCtx(context.Background(), nil, content)
	if err != nil {
		return domain.FileMetadata{}, err
	}
	if tree == nil {
		return domain.FileMetadata{Role: domain.RoleShared}, nil
	}
	defer tree.Close()

	facts := grammars[lang].extract(tree.RootNode(), content)

	roles := append([]domain.FileRole{pathRole(rel)}, facts.roles...)
	return domain.FileMetadata{
		Role:                bestRole(roles),
		InternalImportHints: sortedUnique(facts.imports),
		Symbols:             sortedUnique(facts.symbols),
	}, nil
}

// bestRole returns the highest-precedence role among candidates, defaulting to shared.
func bestRole(candidates []domain.FileRole) domain.FileRole {
	best := domain.RoleShared
	for _, r := range candidates {
		if r == "" {
			continue
		}
		if domain.CompareRoles(r, best) < 0 {
			best = r
		}
	}
	return best
}

// pathRole infers a fallback role from directory or file names.
func pathRole(rel string) domain.FileRole {
	lower := strings.ToLower(rel)
	switch {
	case containsAny(lower, "repositor", "/store/", "/dao/"):
		return domain.RoleRepository
	case containsAny(lower, "/service", "services/"):
		return domain.RoleService
	case strings.HasPrefix(lower, "cmd/") || containsAny(lower, "/handler", "/route", "/controller", "/api/", "/cmd/"):
		return domain.RoleEntrypoint
	case containsAny(lower, "config", "next.config", "tsconfig"):
		return domain.RoleConfig
	default:
		return domain.RoleShared
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// walk visits every named node in depth-first order.
func walk(n *sitter.Node, fn func(*sitter.Node)) {
	if n == nil {
		return
	}
	fn(n)
	for i := 0; i < int(n.NamedChildCount()); i++ {
		walk(n.NamedChild(i), fn)
	}
}

// fieldText returns the content of a named field child, or "" when absent.
func fieldText(n *sitter.Node, field string, content []byte) string {
	c := n.ChildByFieldName(field)
	if c == nil {
		return ""
	}
	return c.Content(content)
}

// unquote strips surrounding quotes or backticks from a string literal.
func unquote(s string) string {
	return strings.Trim(s, "\"'`")
}

// extractGo collects import paths, exported top-level symbols and router/ORM roles.
func extractGo(root *sitter.Node, content []byte) fileFacts {
	var f fileFacts
	hasCobraCommand := false
	walk(root, func(n *sitter.Node) {
		switch n.Type() {
		case "import_spec":
			if p := unquote(fieldText(n, "path", content)); p != "" {
				f.imports = append(f.imports, p)
			}
		case "function_declaration", "method_declaration", "type_spec":
			if name := fieldText(n, "name", content); isExportedGo(name) {
				f.symbols = append(f.symbols, name)
			}
		case "composite_literal":
			if isCobraRunLiteral(n, content) {
				hasCobraCommand = true
			}
		}
	})
	for _, imp := range f.imports {
		if containsAny(imp, "database/sql", "gorm.io", "jmoiron/sqlx", "go.mongodb.org") {
			f.roles = append(f.roles, domain.RoleRepository)
		}
		if containsAny(imp, "net/http", "gin-gonic", "labstack/echo", "gofiber", "go-chi/chi") {
			f.roles = append(f.roles, domain.RoleEntrypoint)
		}
	}
	// A Cobra command is an entrypoint only when the file imports cobra and
	// builds a cobra.Command literal with a Run or RunE field. The check is
	// structural (AST nodes), so comments and string literals never match.
	if hasCobraCommand && hasCobraImport(f.imports) {
		f.roles = append(f.roles, domain.RoleEntrypoint)
	}
	return f
}

// cobraImportPath is the module path of the Cobra command framework.
const cobraImportPath = "github.com/spf13/cobra"

// hasCobraImport reports whether any import is cobra or one of its subpackages.
func hasCobraImport(imports []string) bool {
	for _, imp := range imports {
		if imp == cobraImportPath || strings.HasPrefix(imp, cobraImportPath+"/") {
			return true
		}
	}
	return false
}

// isCobraRunLiteral reports whether n is a composite literal of type
// cobra.Command (qualified by the package identifier "cobra") that sets a Run
// or RunE field by key. The package qualifier must be exactly "cobra"; the
// import check in extractGo guards against unrelated packages with that name.
func isCobraRunLiteral(n *sitter.Node, content []byte) bool {
	typ := n.ChildByFieldName("type")
	if typ == nil || typ.Type() != "qualified_type" {
		return false
	}
	pkg := typ.ChildByFieldName("package")
	name := typ.ChildByFieldName("name")
	if pkg == nil || name == nil || pkg.Content(content) != "cobra" || name.Content(content) != "Command" {
		return false
	}
	body := n.ChildByFieldName("body")
	if body == nil || body.Type() != "literal_value" {
		return false
	}
	for i := 0; i < int(body.NamedChildCount()); i++ {
		el := body.NamedChild(i)
		if el == nil || el.Type() != "keyed_element" {
			continue
		}
		key := el.NamedChild(0)
		if key == nil || key.Type() != "literal_element" || key.NamedChildCount() == 0 {
			continue
		}
		ident := key.NamedChild(0)
		if ident == nil || ident.Type() != "identifier" {
			continue
		}
		if field := ident.Content(content); field == "Run" || field == "RunE" {
			return true
		}
	}
	return false
}

func isExportedGo(name string) bool {
	return name != "" && name[0] >= 'A' && name[0] <= 'Z'
}
