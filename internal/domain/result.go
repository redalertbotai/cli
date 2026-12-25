package domain

import "time"

// Finding is one code or architecture issue reported by the analysis engine.
// Fingerprint is the deterministic identifier used for cross-batch deduplication.
type Finding struct {
	Fingerprint    string
	Severity       Severity
	Category       string
	Title          string
	File           string
	StartLine      int
	EndLine        int
	Description    string
	Impact         string
	Recommendation string
	// Occurrences counts how many batch entries produced this fingerprint.
	// It is set by Consolidate; zero means the finding was never consolidated.
	Occurrences int
}

// DependencyVulnerability is one software composition analysis (SCA) finding
// tied to a dependency declared in a manifest file.
type DependencyVulnerability struct {
	Manifest         string
	PackageName      string
	InstalledVersion string
	FixedVersion     string
	CveID            string
	Severity         Severity
	// Description is the engine's advisory text ("description" on the wire) and
	// Ecosystem is the package ecosystem ("ecosystem" on the wire). The JSON
	// report keeps the legacy "summary" key and populates it from Description.
	Description string
	Ecosystem   string
}

// BatchResult is the normalized outcome of one completed analysis batch.
// Status and Duration describe the asynchronous lifecycle of the batch.
type BatchResult struct {
	BatchIndex   int
	AnalysisUUID string
	Status       string
	Duration     time.Duration
	Findings     []Finding
	Dependencies []DependencyVulnerability
	// AnalysisCoverage is the engine's coverage block for this batch, nil when absent.
	AnalysisCoverage *AnalysisCoverage
}

// BatchFailure records a batch that did not complete successfully.
//
// Stage is "prepare", "submit" or "poll" (empty for legacy failures). Retryable is
// true only for submissions that never got an analysisUuid and failed transiently.
type BatchFailure struct {
	BatchIndex   int
	AnalysisUUID string
	Code         string
	Message      string
	Stage        string
	Retryable    bool
}

// Coverage summarizes how much of the planned workspace was analyzed.
//
// FilesScanned is kept for compatibility and is an alias of FilesAnalyzed.
// FilesInScope counts primary source files in scope (SourceFile with ContextOnly false).
// FilesAnalyzed counts distinct primary files of completed batches.
// FailedBatchFiles lists, sorted and unique, the primary files of failed batches.
// ContextFiles counts distinct paths sent as context (Context == true) in completed batches.
type Coverage struct {
	FilesScanned     int
	FilesInScope     int
	FilesAnalyzed    int
	ManifestsScanned int
	TotalBatches     int
	CompletedBatches int
	FailedBatches    int
	FailedBatchFiles []string
	ContextFiles     int
	Skipped          []SkippedFile
	// NotEvaluated lists infrastructure paths that were intentionally not sent
	// for analysis (see SkipReasonNotEvaluated), ordered by Path.
	NotEvaluated []SkippedFile
	// ContextOmitted lists context candidates that did not fit the context budget
	// in at least one eligible batch, ordered by Path.
	ContextOmitted []ContextOmission
}

// RawAnalysisResult aggregates every completed batch of a scan, plus the
// failures and coverage metadata needed by the report stage.
type RawAnalysisResult struct {
	Findings     []Finding
	Dependencies []DependencyVulnerability
	Errors       []BatchFailure
	Coverage     Coverage
	// AnalysisCoverage is the merged engine coverage across batches, nil when none reported it.
	AnalysisCoverage *AnalysisCoverage
}

// AuthStatus is the tenant state returned by GET /v1/cli/auth/status.
// QuotaRemaining is meaningful only when QuotaKnown is true; QuotaKnown=false
// means the server omitted quotaRemaining (unknown, not zero).
// MaxPayloadChars is the server-side ceiling for a single batch; zero means
// the server did not report one.
type AuthStatus struct {
	Valid           bool
	TenantSlug      string
	Plan            string
	QuotaRemaining  int64
	QuotaKnown      bool
	MaxPayloadChars int
}

// IngressLimits is the effective runtime ingest limit snapshot returned by
// GET /v1/analysis/ingress-limits. Zero fields mean the server did not report
// a ceiling for that dimension.
type IngressLimits struct {
	MaxDiffChars           int
	MaxPayloadChars        int
	MaxRelatedContextItems int
	MaxRelatedContextChars int
}

// SubmissionAck is the accepted response of POST /v1/cli/analyses.
// PollAfter is the server-suggested delay before the first poll.
type SubmissionAck struct {
	AnalysisUUID string
	Status       string
	StatusURL    string
	Replayed     bool
	PollAfter    time.Duration
}
