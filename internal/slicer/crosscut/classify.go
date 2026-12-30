// Package crosscut classifies transversal control files (filters, middlewares, interceptors,
// guards, exception advices, validators and similar cross-cutting controls) from metadata
// that the AST layer has already extracted.
//
// The package is pure: it performs no I/O, reads no clock or randomness, and does not import
// the slicer facade or the Tree-sitter layer. Decisions depend only on the arguments, so the
// same inputs always produce the same ContextKind.
package crosscut

import (
	"path"
	"strings"
	"unicode"

	"github.com/redalertbotai/cli/internal/domain"
)

// strongContracts are framework contract names (lowercase). A match against an annotation or
// symbol makes the file a control. Entries are compared as whole tokens, never as substrings,
// so a generic word such as "handler" can never match.
var strongContracts = map[string]bool{
	// Java / Spring
	"onceperrequestfilter": true,
	"handlerinterceptor":   true,
	"webmvcconfigurer":     true,
	"securityfilterchain":  true,
	"controlleradvice":     true,
	"restcontrolleradvice": true,
	"exceptionhandler":     true,
	"webfilter":            true,
	"enablewebsecurity":    true,
	"securityconfig":       true,
	// Node / NestJS decorators
	"useguards":       true,
	"useinterceptors": true,
	// Python decorators
	"exception_handler": true,
}

// goControlFrameworks are import module paths of Go HTTP routers that expose middleware.
// They use the full module prefix because Go imports include the host and major version.
var goControlFrameworks = []string{
	"github.com/go-chi/chi",
	"github.com/gin-gonic/gin",
	"github.com/gofiber/fiber",
	"github.com/labstack/echo",
}

// nodeFrameworks are JS/TS module names whose middleware/guard files are controls.
var nodeFrameworks = []string{"express", "fastify", "koa", "@nestjs/common", "hono"}

// pythonFrameworks are Python packages whose middleware/dependency/exception handler files are
// controls.
var pythonFrameworks = []string{"fastapi", "starlette", "flask", "django"}

// javaServletPackages mark a servlet Filter when combined with a bare "Filter" symbol.
var javaServletPackages = []string{"jakarta.servlet", "javax.servlet"}

// contextTokens are name tokens that mark a file as a control when combined with a framework
// or language signal. A bare "handler", "controller", "route" or "service" is never enough.
var contextTokens = []string{
	"middleware", "middlewares", "filter", "interceptor", "interceptors", "guard", "guards",
	"advice", "errorhandler", "exceptionhandler", "exception_handler", "dependency", "permission",
	"authentication", "auth", "policy", "sanitizer", "validator",
}

// strongPathTokens classify a file on their own from its path or name.
var strongPathTokens = []string{
	"filter", "middleware", "middlewares", "interceptor", "interceptors", "guard", "guards",
	"advice", "errorhandler", "exceptionhandler", "sanitizer", "security", "trace", "cleanup",
	"requestid", "correlation", "env",
}

// entrypointExcludedTokens classify a non-entrypoint file only. An entrypoint named like
// "SanitizerController" must not become context. Generic auth/validator helpers are not
// path-classified on their own: every class under a package named "auth" (facades, use cases,
// exceptions, DTOs) would become context and crowd out real boundary controls. Framework
// signals and control suffixes (AuthGuard/AuthFilter/RequestValidator) still classify.
var entrypointExcludedTokens = []string{"sanitizer"}

// localEntrypointContracts are annotations/imports that a route handler uses for its own
// methods (@ExceptionHandler) or to attach guards/interceptors (@UseGuards). They do not make
// the handler file itself a transversal control; the advice/guard file is classified separately.
var localEntrypointContracts = map[string]bool{
	"exceptionhandler": true,
	"useguards":        true,
	"useinterceptors":  true,
}

// contextDirectoryTokens are directory names that unambiguously identify a middleware/control
// folder. A generic "filter" directory is intentionally absent because it commonly holds
// helpers such as CIDR parsers and request wrappers that are not controls themselves.
var contextDirectoryTokens = map[string]bool{
	"middleware": true, "middlewares": true,
	"interceptor": true, "interceptors": true,
	"guard": true, "guards": true,
	"security": true, "env": true,
}

// Classify decides whether the file identified by rel (a relative path), its language and
// its extracted metadata is a transversal control.
//
// Evaluation order: test/fixture exclusion, strong stack signals (annotations, symbols,
// framework imports), path/name fallback, then the route decision. It returns
// ContextKindRouteControl when meta.RouteHints is non-empty, ContextKindGlobalControl when the
// file is a control without route prefixes, and ContextKindNone otherwise.
func Classify(rel, language string, meta domain.FileMetadata) domain.ContextKind {
	if isTestOrFixture(rel) {
		return domain.ContextKindNone
	}
	if !isControl(rel, language, meta) {
		return domain.ContextKindNone
	}
	if len(meta.RouteHints) > 0 {
		return domain.ContextKindRouteControl
	}
	return domain.ContextKindGlobalControl
}

// isControl evaluates strong stack signals first, then the path/name fallback.
func isControl(rel, language string, meta domain.FileMetadata) bool {
	tokens := nameTokens(rel)
	isEntrypoint := meta.Role == domain.RoleEntrypoint

	if hasStrongStackSignal(language, meta, tokens) {
		return true
	}
	return hasStrongPathToken(tokens, isEntrypoint)
}

// hasStrongStackSignal reports whether annotations, symbols or framework imports mark the file
// as a control for its language.
func hasStrongStackSignal(language string, meta domain.FileMetadata, tokens map[string]bool) bool {
	isEntrypoint := meta.Role == domain.RoleEntrypoint
	for _, a := range meta.Annotations {
		if isEntrypoint && annotationIsLocalEntrypointContract(a) {
			continue
		}
		if annotationIsControl(a) {
			return true
		}
	}
	for _, s := range meta.Symbols {
		if strongContracts[strings.ToLower(s)] {
			return true
		}
	}

	annTokens := annotationTokens(meta.Annotations)
	imports := lowerAll(meta.InternalImportHints)
	switch strings.ToLower(language) {
	case "java":
		return javaStrongImport(imports, isEntrypoint) || javaServletFilter(meta, imports)
	case "go":
		return goMiddleware(imports, tokens)
	case "typescript", "javascript", "tsx", "jsx":
		return importsFramework(imports, nodeFrameworks) && tokenSignal(tokens, annTokens)
	case "python":
		return importsFramework(imports, pythonFrameworks) && tokenSignal(tokens, annTokens)
	}
	return false
}

// tokenSignal reports whether the path/name tokens or the annotation segments carry a
// control token. Python decorators such as app.middleware are normalized to their
// segments, so the decorator alone is enough once the framework import is present.
func tokenSignal(tokens, annTokens map[string]bool) bool {
	return hasAnyToken(tokens, contextTokens) || hasAnyToken(annTokens, contextTokens)
}

// annotationIsControl reports whether an annotation/decorator is a strong control
// contract as a whole name (UseGuards) or by one of its dotted segments
// (app.exception_handler, org.springframework...RestControllerAdvice).
func annotationIsControl(a string) bool {
	lower := strings.ToLower(strings.TrimSpace(a))
	if strongContracts[lower] {
		return true
	}
	for _, part := range strings.FieldsFunc(lower, annotationSeparator) {
		if strongContracts[part] {
			return true
		}
	}
	return false
}

// annotationTokens returns the lowercase dotted/path segments of annotations.
func annotationTokens(in []string) map[string]bool {
	out := make(map[string]bool, len(in))
	for _, a := range in {
		for _, part := range strings.FieldsFunc(strings.ToLower(a), annotationSeparator) {
			if part != "" {
				out[part] = true
			}
		}
	}
	return out
}

func annotationSeparator(r rune) bool {
	return r == '.' || r == ':' || r == '/' || r == ' '
}

// javaStrongImport reports whether an import references a Spring/Java control contract.
// Import paths are more reliable than class symbols for superclasses/interfaces because the
// AST extracts declared type and method names, not implemented interfaces or extends clauses.
func javaStrongImport(imports []string, isEntrypoint bool) bool {
	for _, imp := range imports {
		last := imp
		if i := strings.LastIndexByte(last, '.'); i >= 0 {
			last = last[i+1:]
		}
		if isEntrypoint && localEntrypointContracts[last] {
			continue
		}
		if strongContracts[last] {
			return true
		}
	}
	return false
}

// annotationIsLocalEntrypointContract reports whether an annotation is a method/route-local
// contract that an entrypoint handler can carry without being a transversal control.
func annotationIsLocalEntrypointContract(a string) bool {
	lower := strings.ToLower(strings.TrimSpace(a))
	if localEntrypointContracts[lower] {
		return true
	}
	for _, part := range strings.FieldsFunc(lower, annotationSeparator) {
		if localEntrypointContracts[part] {
			return true
		}
	}
	return false
}

// javaServletFilter matches a servlet Filter import (jakarta/javax.servlet.*.Filter,
// HttpFilter) or a bare "Filter" symbol combined with a servlet import.
func javaServletFilter(meta domain.FileMetadata, imports []string) bool {
	servlet := false
	for _, imp := range imports {
		for _, pkg := range javaServletPackages {
			if !strings.HasPrefix(imp, pkg) {
				continue
			}
			servlet = true
			last := imp
			if i := strings.LastIndexByte(last, '.'); i >= 0 {
				last = last[i+1:]
			}
			if last == "filter" || last == "httpfilter" {
				return true
			}
		}
	}
	if !servlet {
		return false
	}
	for _, s := range meta.Symbols {
		if s == "Filter" {
			return true
		}
	}
	return false
}

// goMiddleware matches a Go file that imports net/http or a router and is named as a
// middleware-style control. A "handler" name only counts together with such a control token.
func goMiddleware(imports []string, tokens map[string]bool) bool {
	if !hasAnyToken(tokens, contextTokens) {
		return false
	}
	if containsImport(imports, "net/http") {
		return true
	}
	return importsFramework(imports, goControlFrameworks)
}

// importsFramework reports whether any import equals or lies under one of the frameworks.
func importsFramework(imports []string, frameworks []string) bool {
	for _, imp := range imports {
		for _, fw := range frameworks {
			if imp == fw || strings.HasPrefix(imp, fw+"/") || strings.HasPrefix(imp, fw+".") {
				return true
			}
		}
	}
	return false
}

// hasStrongPathToken classifies by strong path/name tokens. Path-only classification is
// suppressed for entrypoints: a SecurityController or AuthController is a route handler, not
// a transversal control. Real filters/configs have non-entrypoint roles from pathRole/annotations,
// and entrypoint files still qualify through strong AST annotation/import signals.
func hasStrongPathToken(tokens map[string]bool, isEntrypoint bool) bool {
	if isEntrypoint {
		return false
	}
	if hasAnyToken(tokens, strongPathTokens) {
		return true
	}
	return hasAnyToken(tokens, entrypointExcludedTokens)
}

// isTestOrFixture reports whether a path is a test or fixture. Such files stay primary and are
// never classified as context.
func isTestOrFixture(rel string) bool {
	lower := strings.ToLower(normalize(rel))
	if strings.Contains(lower, "_test.") ||
		strings.Contains(lower, ".test.") ||
		strings.Contains(lower, ".spec.") ||
		strings.HasPrefix(lower, "testdata/") ||
		strings.Contains(lower, "/testdata/") {
		return true
	}
	for _, marker := range []string{"/test/", "/tests/", "src/test/", "src/tests/"} {
		if strings.Contains("/"+lower, "/"+strings.TrimPrefix(marker, "/")) {
			return true
		}
	}
	base := path.Base(normalize(rel))
	stem := strings.TrimSuffix(base, path.Ext(base))
	words := splitWords(stem)
	for _, w := range words {
		switch w {
		case "test", "tests", "spec":
			return true
		}
	}
	return false
}

// splitWords splits a file stem on separators and camelCase boundaries, lowercasing each word.
func splitWords(stem string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range stem {
		switch {
		case r == '-' || r == '_' || r == '.' || r == ' ':
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return words
}

// nameTokens returns the lowercase token set of a path: directory segments, the file stem and
// its separator-split parts. Every token is an exact word; control tokens also match when a
// compound identifier ends with them (e.g. "traceidfilter" -> "filter"), but a token is never
// matched as a substring in the middle of a word.
func nameTokens(rel string) map[string]bool {
	lower := strings.ToLower(normalize(rel))
	tokens := make(map[string]bool)

	// Directory names count only for unambiguous control folders. A generic
	// "filter" directory also holds CIDR parsers and request wrappers, so
	// helpers there must not become controls by directory alone.
	dir := path.Dir(lower)
	for _, seg := range strings.FieldsFunc(dir, isSeparator) {
		if contextDirectoryTokens[seg] {
			tokens[seg] = true
		}
	}
	stem := strings.TrimSuffix(path.Base(lower), path.Ext(lower))
	tokens[stem] = true
	for _, seg := range strings.FieldsFunc(stem, isSeparator) {
		tokens[seg] = true
	}

	// Compound identifiers: add a control token when a token ends with it. Only control tokens
	// are considered, so generic words such as "handler" can never be produced here.
	for tok := range tokens {
		for _, ct := range append(append([]string{}, strongPathTokens...), entrypointExcludedTokens...) {
			if len(tok) > len(ct) && strings.HasSuffix(tok, ct) {
				tokens[ct] = true
			}
		}
	}
	return tokens
}

func isSeparator(r rune) bool {
	switch r {
	case '/', '.', '-', '_', ' ':
		return true
	}
	return false
}

func hasAnyToken(tokens map[string]bool, want []string) bool {
	for _, w := range want {
		if tokens[w] {
			return true
		}
	}
	return false
}

func containsImport(imports []string, want string) bool {
	for _, imp := range imports {
		if imp == want || strings.HasPrefix(imp, want+"/") {
			return true
		}
	}
	return false
}

func lowerAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.ToLower(s))
	}
	return out
}

// normalize converts Windows separators to forward slashes without touching the OS.
func normalize(rel string) string {
	return strings.ReplaceAll(rel, `\`, "/")
}
