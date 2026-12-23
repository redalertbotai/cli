package domain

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
type BatchPlan struct {
	Batches    []AnalysisBatch
	Skipped    []SkippedFile
	TotalFiles int
	TotalChars int
}

// FileMetadata is the neutral result of parsing one source file.
// It carries no Tree-sitter types.
type FileMetadata struct {
	Role                FileRole
	InternalImportHints []string // raw import strings that may resolve to in-repo files
	Symbols             []string
}

// Parser extracts role and import hints from a single file.
// Implementations must not panic on unsupported languages; they should return
// FileMetadata{Role: RoleShared} instead. Cancellation is handled by the caller.
type Parser interface {
	Extract(rel string, content []byte) (FileMetadata, error)
}
