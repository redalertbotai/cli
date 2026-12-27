package report

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/redalertbotai/cli/internal/domain"
)

// jsonSchemaVersion is the versioned contract identifier of the JSON output.
const jsonSchemaVersion = "1.0"

// jsonRenderer writes the stable, versioned JSON report contract.
type jsonRenderer struct {
	opts RenderOptions
}

func newJSONRenderer(opts RenderOptions) Renderer {
	return jsonRenderer{opts: opts}
}

// jsonReport is the wire contract of `--format json`. Every slice is
// initialized to a non-nil empty slice so it serializes as [] and never null.
type jsonReport struct {
	SchemaVersion    string                `json:"schemaVersion"`
	GeneratedAt      string                `json:"generatedAt"`
	Metadata         jsonMetadata          `json:"metadata"`
	Summary          jsonSummary           `json:"summary"`
	Dependencies     []jsonDependency      `json:"dependencies"`
	Findings         []jsonFinding         `json:"findings"`
	Coverage         jsonCoverage          `json:"coverage"`
	AnalysisCoverage *jsonAnalysisCoverage `json:"analysisCoverage,omitempty"`
	Errors           []jsonError           `json:"errors"`
}

type jsonMetadata struct {
	Scope     string   `json:"scope"`
	Branch    string   `json:"branch"`
	CommitSHA string   `json:"commitSha"`
	Stacks    []string `json:"stacks"`
	// Worktree is the normalized working tree state (clean, dirty or unknown).
	Worktree string `json:"worktree"`
	// WorktreeFiles lists changed or untracked paths (always an array, never
	// null; empty when not dirty).
	WorktreeFiles []string `json:"worktreeFiles"`
	DurationMs    int64    `json:"durationMs"`
}

type jsonSummary struct {
	Critical        int    `json:"critical"`
	High            int    `json:"high"`
	Medium          int    `json:"medium"`
	Low             int    `json:"low"`
	Total           int    `json:"total"`
	HighestSeverity string `json:"highestSeverity"`
}

type jsonDependency struct {
	Manifest         string `json:"manifest"`
	PackageName      string `json:"packageName"`
	InstalledVersion string `json:"installedVersion"`
	FixedVersion     string `json:"fixedVersion"`
	CveID            string `json:"cveId"`
	Severity         string `json:"severity"`
	// Summary is kept for compatibility and is populated from the engine description.
	Summary   string `json:"summary"`
	Ecosystem string `json:"ecosystem"`
}

type jsonFinding struct {
	Fingerprint    string `json:"fingerprint"`
	Severity       string `json:"severity"`
	Category       string `json:"category"`
	Title          string `json:"title"`
	File           string `json:"file"`
	StartLine      int    `json:"startLine"`
	EndLine        int    `json:"endLine"`
	Description    string `json:"description"`
	Impact         string `json:"impact"`
	Recommendation string `json:"recommendation"`
	Occurrences    int    `json:"occurrences"`
}

type jsonCoverage struct {
	// FilesScanned is the legacy field and equals FilesAnalyzed.
	FilesScanned     int `json:"filesScanned"`
	FilesInScope     int `json:"filesInScope"`
	FilesAnalyzed    int `json:"filesAnalyzed"`
	ManifestsScanned int `json:"manifestsScanned"`
	BatchesTotal     int `json:"batchesTotal"`
	BatchesCompleted int `json:"batchesCompleted"`
	BatchesFailed    int `json:"batchesFailed"`
	BatchesExecuted  int `json:"batchesExecuted"`
	// FailedBatchFiles lists primary files of failed batches; always an array, never null.
	FailedBatchFiles []string      `json:"failedBatchFiles"`
	ContextFiles     int           `json:"contextFiles"`
	Skipped          []jsonSkipped `json:"skipped"`
	// NotEvaluated is always present and never null (empty array when none).
	NotEvaluated []jsonSkipped `json:"notEvaluated"`
	// ContextOmitted lists context candidates left out by the budget in at least
	// one eligible batch; always an array, never null.
	ContextOmitted []jsonContextOmission `json:"contextOmitted"`
	// IgnoredNotInspected is true when ignored or sensitive files were skipped
	// without inspection (they may contain secrets; no content is read).
	IgnoredNotInspected bool `json:"ignoredNotInspected"`
}

// jsonAnalysisCoverage mirrors the engine's analysisCoverage block (camelCase).
// It is emitted only when the engine reported coverage for the scan.
type jsonAnalysisCoverage struct {
	Knowledge   jsonKnowledgeCoverage `json:"knowledge"`
	Sca         jsonScaCoverage       `json:"sca"`
	Diagnostics jsonDiagnostics       `json:"diagnostics"`
}

type jsonKnowledgeCoverage struct {
	Enabled           bool                  `json:"enabled"`
	Degraded          bool                  `json:"degraded"`
	Queries           int                   `json:"queries"`
	Chunks            int                   `json:"chunks"`
	SurfaceCategories []string              `json:"surfaceCategories"`
	Checklists        jsonChecklistCoverage `json:"checklists"`
}

type jsonChecklistCoverage struct {
	Contexts   int      `json:"contexts"`
	StackItems int      `json:"stackItems"`
	StackIDs   []string `json:"stackIds"`
}

type jsonScaCoverage struct {
	Status                 string                 `json:"status"`
	Manifests              int                    `json:"manifests"`
	DependenciesExtracted  int                    `json:"dependenciesExtracted"`
	DependenciesQueried    int                    `json:"dependenciesQueried"`
	DependenciesUnresolved int                    `json:"dependenciesUnresolved"`
	ManifestCoverage       []jsonManifestCoverage `json:"manifestCoverage"`
	AdvisoryDBIngestedAt   string                 `json:"advisoryDbIngestedAt"`
	CoveredEcosystems      []string               `json:"coveredEcosystems"`
	ObservedEcosystems     []string               `json:"observedEcosystems"`
	UncoveredEcosystems    []string               `json:"uncoveredEcosystems"`
}

// jsonManifestCoverage is the per-manifest SCA breakdown, keyed by (path, ecosystem).
type jsonManifestCoverage struct {
	Path                   string `json:"path"`
	Ecosystem              string `json:"ecosystem"`
	DependenciesExtracted  int    `json:"dependenciesExtracted"`
	DependenciesQueried    int    `json:"dependenciesQueried"`
	DependenciesUnresolved int    `json:"dependenciesUnresolved"`
}

type jsonDiagnostics struct {
	CandidatesParsed   int `json:"candidatesParsed"`
	CandidatesDropped  int `json:"candidatesDropped"`
	LineRangesAdjusted int `json:"lineRangesAdjusted"`
}

type jsonSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// jsonContextOmission is one context candidate omitted in specific batches.
// BatchIndexes lists the omitted batches; IncludedBatchIndexes lists every
// batch where the file is present as primary or context. Both are always arrays.
type jsonContextOmission struct {
	Path                 string `json:"path"`
	Reason               string `json:"reason"`
	BatchIndexes         []int  `json:"batchIndexes"`
	IncludedBatchIndexes []int  `json:"includedBatchIndexes"`
}

type jsonError struct {
	BatchIndex   int    `json:"batchIndex"`
	AnalysisUUID string `json:"analysisUuid"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

// Render writes the report as two-space indented JSON followed by a newline.
// Output is deterministic for a given input and GeneratedAt.
func (j jsonRenderer) Render(w io.Writer, r domain.ConsolidatedReport) error {
	doc := buildJSONReport(redactReport(r, j.opts.Redactor), j.opts)

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("encode json report: %w", err)
	}
	return nil
}
