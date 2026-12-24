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
)

// Stack identifies a detected technology stack, for example "go" or "java-spring".
type Stack string

// SourceFile is a source code file eligible for analysis.
type SourceFile struct {
	Path      string
	Language  string
	SizeBytes int64
	Content   []byte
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
