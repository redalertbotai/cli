package domain

// ScanScope selects which files a scan considers.
type ScanScope int

const (
	// ScopeFull scans every eligible file under the workspace root.
	ScopeFull ScanScope = iota
	// ScopeDiff scans files changed between a base ref and HEAD.
	ScopeDiff
	// ScopeStaged scans files staged in the git index.
	ScopeStaged
)

// String returns the lower-case scope name used in output.
func (s ScanScope) String() string {
	switch s {
	case ScopeDiff:
		return "diff"
	case ScopeStaged:
		return "staged"
	default:
		return "full"
	}
}

// Skip reasons for SkippedFile.Reason.
const (
	SkipReasonSensitive = "sensitive"
	SkipReasonBinary    = "binary"
	SkipReasonOversized = "oversized"
	SkipReasonIgnored   = "ignored"
	// SkipReasonNotEvaluated marks an infrastructure path that was not sent for
	// analysis by default. It is reported in coverage, never silently dropped.
	SkipReasonNotEvaluated = "not_evaluated"
	// SkipReasonContextBudget marks a context candidate (or project doc) that did not fit
	// the per-batch context budget or the docs byte limit. It is reported, never silently dropped.
	SkipReasonContextBudget = "context_budget_exceeded"
	// SkipReasonNotSource marks a regular, non-empty text file that is not sent for
	// analysis because it is not source code, a manifest, curated infrastructure or
	// project documentation. Only the path is recorded; its content is never kept.
	SkipReasonNotSource = "not_source"
)

// Stack identifies a detected technology stack, for example "go" or "java-spring".
type Stack string

// SourceFile is a source code file eligible for analysis.
//
// ContextConfig marks a curated configuration/wiring file: it is primary (analyzed
// in its own batch) and also a transversal context candidate.
// ContextOnly marks project documentation: it is never primary and never produces
// findings; it is sent only as context (files[].context=true).
type SourceFile struct {
	Path          string
	Language      string
	SizeBytes     int64
	Content       []byte
	ContextConfig bool
	ContextOnly   bool
}

// ManifestFile is a dependency manifest used for SCA.
type ManifestFile struct {
	Path      string
	Ecosystem string
	SizeBytes int64
	Content   []byte
}

// SkippedFile records a path excluded from analysis and why.
type SkippedFile struct {
	Path   string
	Reason string // one of the SkipReason constants
}

// ScanResult is the deterministic inventory produced by a scan.
// Files, Manifests and Skipped are ordered by Path.
type ScanResult struct {
	Scope     ScanScope
	Stacks    []Stack
	Files     []SourceFile
	Manifests []ManifestFile
	Skipped   []SkippedFile
	// NotEvaluated lists curated infrastructure paths left out of Files by default, ordered by Path.
	NotEvaluated []SkippedFile
}
