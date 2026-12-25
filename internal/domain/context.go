package domain

// ContextKind classifies a file that is sent as transversal context (`context=true`)
// alongside primary files of other batches. ContextKindNone means the file is not a
// context candidate. The zero value is ContextKindNone.
type ContextKind string

const (
	// ContextKindNone marks a file that is not a transversal context candidate.
	ContextKindNone ContextKind = ""
	// ContextKindGlobalControl marks a cross-cutting control that applies without a route prefix
	// (filters, middlewares, interceptors, guards, advices, validators, sanitizers).
	ContextKindGlobalControl ContextKind = "global_control"
	// ContextKindRouteControl marks a cross-cutting control bound to literal route prefixes.
	ContextKindRouteControl ContextKind = "route_control"
	// ContextKindConfig marks curated application, wiring or logging configuration.
	ContextKindConfig ContextKind = "config"
	// ContextKindDocs marks project documentation included as context only.
	ContextKindDocs ContextKind = "docs"
)

// IsContext reports whether k identifies a transversal context candidate.
func (k ContextKind) IsContext() bool {
	return k != ContextKindNone
}

// Priority returns the selection rank of a context kind: a lower value means a higher
// priority. The order is global_control < route_control < config < docs < none.
// Unknown values rank as none. This is the single source of context ordering.
func (k ContextKind) Priority() int {
	switch k {
	case ContextKindGlobalControl:
		return 0
	case ContextKindRouteControl:
		return 1
	case ContextKindConfig:
		return 2
	case ContextKindDocs:
		return 3
	default:
		return 4
	}
}

// ContextOmission records that a context candidate was offered to at least one
// eligible batch but did not fit the context budget in one or more batches.
// Indexes are 1-based AnalysisBatch.Index values, sorted ascending and unique.
// The domain carries no JSON tags; the report package owns the wire shape.
type ContextOmission struct {
	Path   string
	Reason string
	// BatchIndexes lists eligible batches where the candidate was omitted.
	BatchIndexes []int
	// IncludedBatchIndexes lists all batches where the path is present, either
	// as a primary file or as a context copy. It is always the union of both.
	IncludedBatchIndexes []int
}
