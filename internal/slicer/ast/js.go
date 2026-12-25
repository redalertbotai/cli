package ast

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"github.com/redalertbotai/cli/internal/domain"
)

// extractJS collects ES module and CommonJS import specifiers, exported
// declarations, Express/Next.js/NestJS/ORM role hints, decorator names and
// literal route strings (without interpolation) for JS, TS and TSX.
func extractJS(root *sitter.Node, content []byte) fileFacts {
	var f fileFacts
	walk(root, func(n *sitter.Node) {
		switch n.Type() {
		case "import_statement", "export_statement":
			if src := unquote(fieldText(n, "source", content)); src != "" {
				f.imports = append(f.imports, src)
			}
			if n.Type() == "export_statement" {
				collectExportedName(n, content, &f)
			}
		case "call_expression":
			if fieldText(n, "function", content) == "require" {
				if args := n.ChildByFieldName("arguments"); args != nil && args.NamedChildCount() > 0 {
					if src := unquote(args.NamedChild(0).Content(content)); src != "" {
						f.imports = append(f.imports, src)
					}
				}
			}
		}
	})
	walk(root, func(n *sitter.Node) {
		switch n.Type() {
		case "string", "template_string":
			if r := routeLiteral(n.Content(content)); r != "" {
				f.routeHints = append(f.routeHints, r)
			}
		case "decorator":
			if name := jsDecoratorName(n, content); name != "" {
				f.annotations = append(f.annotations, name)
			}
		}
	})
	src := string(content)
	if containsAny(src, "express.Router(", "app.get(", "app.post(", "router.get(", "@Controller(", "NextResponse", "export async function GET", "export async function POST") {
		f.roles = append(f.roles, domain.RoleEntrypoint)
	}
	if containsAny(src, "prisma.", "mongoose.model(", "sequelize.define(", "knex(") {
		f.roles = append(f.roles, domain.RoleRepository)
	}
	if strings.Contains(src, "@Injectable(") {
		f.roles = append(f.roles, domain.RoleService)
	}
	return f
}

// jsDecoratorName returns the callee name of a decorator such as @UseGuards(...),
// reduced to its simple identifier. Member expressions yield their last segment.
func jsDecoratorName(n *sitter.Node, content []byte) string {
	for i := 0; i < int(n.NamedChildCount()); i++ {
		c := n.NamedChild(i)
		switch c.Type() {
		case "identifier":
			return c.Content(content)
		case "call_expression":
			fn := c.ChildByFieldName("function")
			if fn == nil {
				return ""
			}
			if fn.Type() == "member_expression" {
				return fieldText(fn, "property", content)
			}
			return fn.Content(content)
		case "member_expression":
			return fieldText(c, "property", content)
		}
	}
	return ""
}

// collectExportedName records names of exported functions, classes and
// variable declarations (e.g. `export const x = ...`).
func collectExportedName(n *sitter.Node, content []byte, f *fileFacts) {
	decl := n.ChildByFieldName("declaration")
	if decl == nil {
		return
	}
	switch decl.Type() {
	case "function_declaration", "class_declaration", "generator_function_declaration":
		if name := fieldText(decl, "name", content); name != "" {
			f.symbols = append(f.symbols, name)
		}
	case "lexical_declaration", "variable_declaration":
		for i := 0; i < int(decl.NamedChildCount()); i++ {
			if c := decl.NamedChild(i); c.Type() == "variable_declarator" {
				if name := fieldText(c, "name", content); name != "" {
					f.symbols = append(f.symbols, name)
				}
			}
		}
	}
}
