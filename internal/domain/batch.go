package domain

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Caps applied to per-file AST metadata sent to the engine. Items above the
// caps are omitted (never truncated mid-identifier). Lengths are counted in runes.
const (
	MaxBatchSymbols   = 20
	MaxBatchImports   = 40
	MaxBatchSymbolLen = 64
	MaxBatchImportLen = 256
)

// FileRole classifies a source file inside the analysis graph.
// Values are canonical snake_case identifiers used in reports and dry-run output.
type FileRole string

const (
	// RoleEntrypoint marks HTTP handlers, controllers, listeners and other roots of a call graph.
	RoleEntrypoint FileRole = "entrypoint"
	// RoleService marks business logic invoked by entrypoints.
	RoleService FileRole = "service"
	// RoleRepository marks data-access code (databases, ORMs, sinks).
	RoleRepository FileRole = "repository"
	// RoleConfig marks configuration and wiring files.
	RoleConfig FileRole = "config"
	// RoleShared marks files without a more specific role, including languages without a grammar.
	RoleShared FileRole = "shared"
)

// SkipReasonBatchBudget is used in SkippedFile.Reason when a single file or
// manifest alone exceeds the per-batch character budget. Its content is never truncated.
const SkipReasonBatchBudget = "batch_budget_exceeded"

// RolePrecedence returns the ordering rank of a role: a lower value means a higher priority.
// The canonical order is entrypoint > repository > service > config > shared.
// Unknown roles rank after every canonical role.
//
// The unit is an ordinal rank (0..5), not characters or bytes.
func RolePrecedence(role FileRole) int {
	switch role {
	case RoleEntrypoint:
		return 0
	case RoleRepository:
		return 1
	case RoleService:
		return 2
	case RoleConfig:
		return 3
	case RoleShared:
		return 4
	default:
		return 5
	}
}

// CompareRoles orders two roles by RolePrecedence. It returns a negative value if a
// has higher priority than b, zero if they are equal, and a positive value otherwise.
// Ties between identical ranks are resolved by the caller (for example by Path) to keep output deterministic.
func CompareRoles(a, b FileRole) int {
	return RolePrecedence(a) - RolePrecedence(b)
}

// BatchFile is a source file placed inside an AnalysisBatch.
//
// SizeBytes is len(Content). The packer budgets the serialized JSON length of
// each item, including JSON string escaping and array separators (see the
// slicer packer).
type BatchFile struct {
	Path      string // relative path using '/' separators
	Language  string
	Role      FileRole
	Content   []byte
	SizeBytes int64
	// Symbols and Imports are normalized AST metadata (see NormalizeBatchMetadata).
	// They are advisory hints, not trusted input, and must never be logged.
	Symbols []string
	Imports []string
	// Context is true when the file is a copy included only as transversal context
	// in this batch; the same file is primary in its own batch. It is never counted
	// in TotalFiles. The wire layer serializes it as files[].context.
	Context bool
}

// Caps applied to per-file transversal metadata. Items above the caps are omitted
// (never truncated mid-token). Lengths are counted in runes.
const (
	MaxAnnotations   = 20
	MaxAnnotationLen = 64
	MaxRouteHints    = 20
	MaxRouteHintLen  = 128
)

// NormalizeAnnotations sanitizes AST annotation/decorator names. Each value is trimmed,
// stripped of values with control characters, de-duplicated, and sorted lexically.
// Values longer than MaxAnnotationLen runes are omitted; only the first MaxAnnotations
// are kept. An empty result is returned as nil.
func NormalizeAnnotations(in []string) []string {
	return normalizeMetadataList(in, MaxAnnotations, MaxAnnotationLen)
}

// NormalizeRouteHints sanitizes literal route prefixes found in a file. The rules match
// NormalizeAnnotations, with MaxRouteHints items of at most MaxRouteHintLen runes.
// An empty result is returned as nil.
func NormalizeRouteHints(in []string) []string {
	return normalizeMetadataList(in, MaxRouteHints, MaxRouteHintLen)
}

// NormalizeBatchMetadata sanitizes AST symbols and imports before they are sent
// to the engine. Each list is trimmed, stripped of empty values and values with
// control characters, de-duplicated, and sorted lexically. Items longer than the
// per-item rune cap are omitted, and only the first MaxBatchSymbols/MaxBatchImports
// items are kept. Items are never truncated. An empty result is returned as nil
// so the field stays omitted from JSON.
func NormalizeBatchMetadata(symbols, imports []string) (normSymbols, normImports []string) {
	normSymbols = normalizeMetadataList(symbols, MaxBatchSymbols, MaxBatchSymbolLen)
	normImports = normalizeMetadataList(imports, MaxBatchImports, MaxBatchImportLen)
	return normSymbols, normImports
}

func normalizeMetadataList(in []string, maxItems, maxRunes int) []string {
	seen := make(map[string]struct{}, len(in))
	kept := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" || hasControlRune(v) {
			continue
		}
		if utf8.RuneCountInString(v) > maxRunes {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		kept = append(kept, v)
	}
	sort.Strings(kept)
	if len(kept) > maxItems {
		kept = kept[:maxItems]
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// hasControlRune reports whether s contains any rune SanitizeControl would drop.
func hasControlRune(s string) bool {
	return SanitizeControl(s) != s
}

// AnalysisBatch is one payload candidate for POST /v1/cli/analyses.
//
// TotalChars is the budgeted serialized JSON size of the batch: the root
// request envelope plus the marshaled files and manifests items, including JSON
// escaping and array separators. It never exceeds the configured
// MaxPayloadChars.
type AnalysisBatch struct {
	Index      int // 1-based position of the batch
	Total      int // total number of batches in the plan
	Files      []BatchFile
	Manifests  []ManifestFile
	TotalChars int
}

// BatchPlan is the deterministic output of packing a scan result into batches.
//
// TotalFiles counts source files placed in batches. TotalChars is the sum of
// the batches' TotalChars. Skipped lists files and manifests excluded from analysis.
//
// TotalFiles counts distinct primary files (BatchFile.Context == false) placed in
// batches; context copies are not counted. ContextOmitted lists context candidates
// that did not fit the context budget in at least one eligible batch
// (SkipReasonContextBudget), ordered by Path.
type BatchPlan struct {
	Batches        []AnalysisBatch
	Skipped        []SkippedFile
	TotalFiles     int
	TotalChars     int
	ContextOmitted []ContextOmission
}

// FileMetadata is the neutral result of parsing one source file.
// It carries no Tree-sitter types.
type FileMetadata struct {
	Role                FileRole
	InternalImportHints []string // raw import strings that may resolve to in-repo files
	Symbols             []string
	// Annotations and RouteHints are advisory transversal signals (see NormalizeAnnotations
	// and NormalizeRouteHints). They are never serialized by the domain.
	Annotations []string
	RouteHints  []string
	// RouteDefining reports whether the file declares or registers server routes
	// (controller mappings, route decorators, router registrations). It is advisory,
	// never serialized, and combined with Role==RoleEntrypoint by the packer.
	RouteDefining bool
	// ContextKind is the transversal context classification of the file (ContextKindNone if none).
	ContextKind ContextKind
}

// Parser extracts role and import hints from a single file.
// Implementations must not panic on unsupported languages; they should return
// FileMetadata{Role: RoleShared} instead. Cancellation is handled by the caller.
type Parser interface {
	Extract(rel string, content []byte) (FileMetadata, error)
}
