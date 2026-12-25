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
	hasURLPatterns := false
	hasDjangoPatternCall := false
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
		case "assignment":
			if strings.TrimSpace(fieldText(n, "left", content)) == "urlpatterns" {
				hasURLPatterns = true
			}
		case "call":
			if isDjangoPatternCall(n, content) {
				hasDjangoPatternCall = true
			}
		case "decorator":
			d := n.Content(content)
			name := pythonDecoratorName(d)
			if isPythonRouteDecorator(name) {
				f.roles = append(f.roles, domain.RoleEntrypoint)
				f.routeDefining = true
			}
			if name != "" {
				f.annotations = append(f.annotations, name)
			}
		case "string":
			if r := routeLiteral(n.Content(content)); r != "" {
				f.routeHints = append(f.routeHints, r)
			}
		}
	})
	if hasURLPatterns && hasDjangoPatternCall {
		f.routeDefining = true
	}
	for _, n := range topLevelPythonDefs(root) {
		if name := fieldText(n, "name", content); name != "" && !strings.HasPrefix(name, "_") {
			f.symbols = append(f.symbols, name)
		}
	}
	return f
}

var pythonRouteMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true,
	"options": true, "head": true, "route": true, "api_route": true, "websocket": true,
}

var pythonRouteReceivers = map[string]bool{
	"app": true, "router": true, "bp": true, "blueprint": true, "api": true,
}

func isPythonRouteDecorator(name string) bool {
	parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(name, "@")), ".")
	if len(parts) < 2 {
		return false
	}
	receiver := strings.ToLower(parts[0])
	method := strings.ToLower(parts[len(parts)-1])
	return pythonRouteReceivers[receiver] && pythonRouteMethods[method]
}

func isDjangoPatternCall(n *sitter.Node, content []byte) bool {
	fn := fieldText(n, "function", content)
	if fn == "" {
		return false
	}
	if i := strings.LastIndex(fn, "."); i >= 0 {
		fn = fn[i+1:]
	}
	fn = strings.TrimSpace(fn)
	if fn != "path" && fn != "re_path" {
		return false
	}
	args := n.ChildByFieldName("arguments")
	if args == nil || args.NamedChildCount() == 0 {
		return false
	}
	first := args.NamedChild(0)
	if first == nil || first.Type() != "string" {
		return false
	}
	return routeLiteral(first.Content(content)) != ""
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
