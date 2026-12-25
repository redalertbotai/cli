package ast

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"github.com/redalertbotai/cli/internal/domain"
)

// extractJava collects import declarations, public types and methods, Spring
// stereotype annotations that determine the file role, annotation names and
// literal route strings. It also marks files that declare route mappings so the
// packer can tell server controllers from HTTP clients that only carry URL
// literals.
func extractJava(root *sitter.Node, content []byte) fileFacts {
	var f fileFacts
	var annotationNames []string
	hasRouteMapping := false
	hasFeignClient := false
	walk(root, func(n *sitter.Node) {
		switch n.Type() {
		case "import_declaration":
			if p := javaImportPath(n, content); p != "" {
				f.imports = append(f.imports, p)
			}
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration":
			if name := fieldText(n, "name", content); name != "" && isPublicJava(n, content) {
				f.symbols = append(f.symbols, name)
			}
		case "method_declaration":
			if name := fieldText(n, "name", content); name != "" && isPublicJava(n, content) {
				f.symbols = append(f.symbols, name)
			}
		case "marker_annotation", "annotation":
			name := annotationSimpleName(fieldText(n, "name", content))
			if name != "" {
				f.annotations = append(f.annotations, name)
				annotationNames = append(annotationNames, name)
			}
			if name == "FeignClient" {
				hasFeignClient = true
			}
			if isJavaRouteMapping(name) {
				hasRouteMapping = true
			}
		case "string_literal":
			if r := routeLiteral(n.Content(content)); r != "" {
				f.routeHints = append(f.routeHints, r)
			}
		}
	})
	for _, imp := range f.imports {
		if imp == "org.springframework.cloud.openfeign.FeignClient" || strings.HasSuffix(imp, ".FeignClient") {
			hasFeignClient = true
		}
	}
	for _, name := range annotationNames {
		if hasFeignClient && isJavaRouteMapping(name) {
			continue
		}
		if role := javaAnnotationRole(name); role != "" {
			f.roles = append(f.roles, role)
		}
	}
	f.routeDefining = hasRouteMapping && !hasFeignClient
	return f
}

func isJavaRouteMapping(name string) bool {
	switch name {
	case "RequestMapping", "GetMapping", "PostMapping", "PutMapping", "DeleteMapping", "PatchMapping":
		return true
	default:
		return false
	}
}

// javaImportPath returns the imported qualified name, without the static keyword,
// the trailing wildcard and the semicolon.
func javaImportPath(n *sitter.Node, content []byte) string {
	for i := 0; i < int(n.NamedChildCount()); i++ {
		c := n.NamedChild(i)
		if c.Type() == "scoped_identifier" || c.Type() == "identifier" {
			return c.Content(content)
		}
	}
	return ""
}

// isPublicJava reports whether the declaration carries a public modifier.
func isPublicJava(n *sitter.Node, content []byte) bool {
	for i := 0; i < int(n.NamedChildCount()); i++ {
		c := n.NamedChild(i)
		if c.Type() == "modifiers" {
			for j := 0; j < int(c.ChildCount()); j++ {
				if c.Child(j).Content(content) == "public" {
					return true
				}
			}
		}
	}
	return false
}

// javaAnnotationRole maps Spring stereotype annotations to file roles.
func javaAnnotationRole(name string) domain.FileRole {
	switch name {
	case "RestController", "Controller", "KafkaListener", "RequestMapping":
		return domain.RoleEntrypoint
	case "Repository":
		return domain.RoleRepository
	case "Service", "Component":
		return domain.RoleService
	case "Configuration":
		return domain.RoleConfig
	default:
		return ""
	}
}
