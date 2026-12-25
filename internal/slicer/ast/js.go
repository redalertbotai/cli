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
				if jsRouteDecoratorNames[name] {
					f.routeDefining = true
				}
			}
		case "call_expression":
			if jsRouteRegistrationCall(n, content, f.imports) {
				f.routeDefining = true
			}
		case "export_statement":
			if jsExportedHTTPHandler(n, content) {
				f.routeDefining = true
			}
		}
	})
	src := string(content)
	if f.routeDefining {
		f.roles = append(f.roles, domain.RoleEntrypoint)
	}
	if containsAny(src, "express.Router(", "@Controller(", "NextResponse", "export async function GET", "export async function POST") {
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

var jsRouteMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true,
	"options": true, "head": true, "all": true, "use": true, "route": true,
}

var jsRouteDecoratorNames = map[string]bool{
	"Controller": true, "Get": true, "Post": true, "Put": true, "Patch": true,
	"Delete": true, "Options": true, "Head": true, "All": true, "Route": true,
}

var jsServerRouteTokens = map[string]bool{
	"router": true, "routers": true, "route": true, "routes": true,
	"app": true, "server": true, "api": true, "fastify": true, "hono": true,
	"express": true, "koa": true, "nest": true,
}

var jsClientRouteTokens = map[string]bool{
	"client": true, "http": true, "https": true, "axios": true, "fetch": true,
	"gateway": true, "service": true,
}

var jsServerFrameworkImports = []string{
	"express", "fastify", "koa", "@nestjs/common", "hono", "next",
}

var jsClientFrameworkImports = []string{
	"axios", "got", "ky", "superagent", "node-fetch", "undici",
}

var jsExportedHTTPMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true,
	"DELETE": true, "OPTIONS": true, "HEAD": true,
}

// jsRouteRegistrationCall reports whether n registers or declares a server
// route (Express/Fastify/Hono/Koa router methods, app.use with a route prefix).
// Client calls such as apiClient.get or axios.post are rejected.
func jsRouteRegistrationCall(n *sitter.Node, content []byte, imports []string) bool {
	if n == nil || n.Type() != "call_expression" {
		return false
	}
	fn := n.ChildByFieldName("function")
	if fn == nil || fn.Type() != "member_expression" {
		return false
	}
	property := strings.ToLower(strings.TrimSpace(fieldText(fn, "property", content)))
	if !jsRouteMethods[property] {
		return false
	}
	receiverNode := fn.ChildByFieldName("object")
	if receiverNode == nil {
		return false
	}
	receiver := strings.TrimSpace(receiverNode.Content(content))
	receiverTokens := pathTokens(receiver)
	hasClientToken := false
	for _, token := range receiverTokens {
		if jsClientRouteTokens[token] {
			hasClientToken = true
			break
		}
	}
	if hasClientToken {
		return false
	}
	hasServerToken := false
	for _, token := range receiverTokens {
		if jsServerRouteTokens[token] {
			hasServerToken = true
			break
		}
	}
	hasServerImport := hasAnyImportPrefix(imports, jsServerFrameworkImports)
	hasClientImport := hasAnyImportPrefix(imports, jsClientFrameworkImports)
	if hasClientImport && !hasServerImport {
		return false
	}

	args := n.ChildByFieldName("arguments")
	argCount := 0
	firstRouteLiteral := ""
	if args != nil {
		argCount = int(args.NamedChildCount())
		if argCount > 0 {
			first := args.NamedChild(0)
			if first != nil && (first.Type() == "string" || first.Type() == "template_string") {
				firstRouteLiteral = routeLiteral(first.Content(content))
			}
		}
	}

	if property == "use" {
		return firstRouteLiteral != "" && (hasServerToken || hasServerImport)
	}
	if hasServerToken {
		return true
	}
	if hasServerImport && !hasClientImport {
		return true
	}
	if hasClientImport {
		return false
	}
	return firstRouteLiteral != "" && argCount >= 2
}

func hasAnyImportPrefix(imports []string, prefixes []string) bool {
	for _, imported := range imports {
		for _, prefix := range prefixes {
			if imported == prefix || strings.HasPrefix(imported, prefix+"/") {
				return true
			}
		}
	}
	return false
}

func jsExportedHTTPHandler(n *sitter.Node, content []byte) bool {
	decl := n.ChildByFieldName("declaration")
	if decl == nil {
		return false
	}
	switch decl.Type() {
	case "function_declaration", "generator_function_declaration":
		return jsExportedHTTPMethods[strings.TrimSpace(fieldText(decl, "name", content))]
	case "lexical_declaration", "variable_declaration":
		for i := 0; i < int(decl.NamedChildCount()); i++ {
			c := decl.NamedChild(i)
			if c == nil || c.Type() != "variable_declarator" {
				continue
			}
			if jsExportedHTTPMethods[strings.TrimSpace(fieldText(c, "name", content))] {
				return true
			}
		}
	}
	return false
}
