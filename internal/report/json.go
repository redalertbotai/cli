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
	SchemaVersion string           `json:"schemaVersion"`
	GeneratedAt   string           `json:"generatedAt"`
	Metadata      jsonMetadata     `json:"metadata"`
	Summary       jsonSummary      `json:"summary"`
	Dependencies  []jsonDependency `json:"dependencies"`
	Findings      []jsonFinding    `json:"findings"`
	Coverage      jsonCoverage     `json:"coverage"`
	Errors        []jsonError      `json:"errors"`
}

type jsonMetadata struct {
	Scope      string   `json:"scope"`
	Branch     string   `json:"branch"`
	CommitSHA  string   `json:"commitSha"`
	Stacks     []string `json:"stacks"`
	DurationMs int64    `json:"durationMs"`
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
	Summary          string `json:"summary"`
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
	FilesScanned     int           `json:"filesScanned"`
	ManifestsScanned int           `json:"manifestsScanned"`
	BatchesTotal     int           `json:"batchesTotal"`
	BatchesCompleted int           `json:"batchesCompleted"`
	BatchesFailed    int           `json:"batchesFailed"`
	BatchesExecuted  int           `json:"batchesExecuted"`
	Skipped          []jsonSkipped `json:"skipped"`
}

type jsonSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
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
