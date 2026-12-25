package ast

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"github.com/redalertbotai/cli/internal/domain"
)

// extractPython collects imported modules and public top-level functions and
// classes, FastAPI/Flask-style route decorators, decorator names and literal
// route strings.
func extractPython(root *sitter.Node, content []byte) fileFacts {
	var f fileFacts
	walk(root, func(n *sitter.Node) {
		switch n.Type() {
		case "import_statement":
			for i := 0; i < int(n.NamedChildCount()); i++ {
				c := n.NamedChild(i)
				if c.Type() == "dotted_name" {
					f.imports = append(f.imports, c.Content(content))
				} else if c.Type() == "aliased_import" {
					f.imports = append(f.imports, fieldText(c, "name", content))
				}
			}
		case "import_from_statement":
			if m := fieldText(n, "module_name", content); m != "" {
				f.imports = append(f.imports, m)
			}
		case "decorator":
			d := n.Content(content)
			if containsAny(d, "@app.", "@router.", "@bp.", "@blueprint.") {
				f.roles = append(f.roles, domain.RoleEntrypoint)
			}
			if name := pythonDecoratorName(d); name != "" {
				f.annotations = append(f.annotations, name)
			}
		case "string":
			if r := routeLiteral(n.Content(content)); r != "" {
				f.routeHints = append(f.routeHints, r)
			}
		}
	})
	for _, n := range topLevelPythonDefs(root) {
		if name := fieldText(n, "name", content); name != "" && !strings.HasPrefix(name, "_") {
			f.symbols = append(f.symbols, name)
		}
	}
	return f
}

// pythonDecoratorName normalizes a decorator source text such as "@app.middleware('http')"
// to its dotted name "app.middleware". Arguments and the leading "@" are dropped.
func pythonDecoratorName(d string) string {
	d = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(d), "@"))
	if i := strings.IndexAny(d, "(\n\r"); i >= 0 {
		d = d[:i]
	}
	return strings.TrimSpace(d)
}

// topLevelPythonDefs returns module-level function and class definitions,
// unwrapping decorated definitions.
func topLevelPythonDefs(root *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for i := 0; i < int(root.NamedChildCount()); i++ {
		c := root.NamedChild(i)
		if c.Type() == "decorated_definition" {
			c = c.ChildByFieldName("definition")
		}
		if c != nil && (c.Type() == "function_definition" || c.Type() == "class_definition") {
			out = append(out, c)
		}
	}
	return out
}
