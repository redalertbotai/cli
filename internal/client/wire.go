package client

import (
	"encoding/json"
	"fmt"

	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

// RequestMeta carries the run-level values of a POST /v1/cli/analyses request.
// It is shared by every batch of one scan.
type RequestMeta struct {
	ClientVersion   string
	ScanMode        string
	Branch          string // empty when the scan is not inside a git repository
	CommitSHA       string // empty when the scan is not inside a git repository
	DetectedStacks  []string
	Lang            string             // report/response language; empty omits the field
	LLM             config.LLMOverride // sent as llmOverride only when LLM.Set() is true
	MaxPayloadChars int                // effectiveMaxChars; <= 0 selects defaultMaxPayloadChars
}

// analysisRequestWire is the JSON body of POST /v1/cli/analyses.
type analysisRequestWire struct {
	ClientVersion  string           `json:"clientVersion"`
	ScanMode       string           `json:"scanMode"`
	Branch         string           `json:"branch"`
	CommitSHA      string           `json:"commitSha"`
	BatchIndex     int              `json:"batchIndex"`
	TotalBatches   int              `json:"totalBatches"`
	DetectedStacks []string         `json:"detectedStacks"`
	Lang           string           `json:"lang,omitempty"`
	Files          []fileWire       `json:"files"`
	Manifests      []manifestWire   `json:"manifests"`
	LLMOverride    *llmOverrideWire `json:"llmOverride,omitempty"`
}

// fileWire is one source file of the request. Content is the file text as a
// JSON string, matching the backend DTO.
type fileWire struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Role     string   `json:"role"`
	Content  string   `json:"content"`
	Symbols  []string `json:"symbols,omitempty"`
	Imports  []string `json:"imports,omitempty"`
	// Context marks a transversal-context copy. It is serialized only when true,
	// so payloads without context stay byte-identical to the legacy format.
	Context bool `json:"context,omitempty"`
}

// manifestWire is one dependency manifest of the request.
type manifestWire struct {
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"`
	Content   string `json:"content"`
}

// llmOverrideWire is the ephemeral BYOK override. It is held in memory for the
// scan only and is never persisted.
type llmOverrideWire struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
}

// String implements fmt.Stringer without exposing the API key.
func (l llmOverrideWire) String() string {
	return fmt.Sprintf("llmOverride{baseUrl:%s apiKey:*** model:%s}", l.BaseURL, l.Model)
}

// String implements fmt.Stringer for logs and diagnostics. It reports batch
// metadata and counts only: file and manifest content and the BYOK API key are
// never included.
func (r analysisRequestWire) String() string {
	override := "unset"
	if r.LLMOverride != nil {
		override = "set"
	}
	return fmt.Sprintf(
		"analysisRequest{batchIndex:%d totalBatches:%d scanMode:%s files:%d manifests:%d llmOverride:%s}",
		r.BatchIndex, r.TotalBatches, r.ScanMode, len(r.Files), len(r.Manifests), override,
	)
}

// requestFrom converts one batch and the run metadata into the request body.
// Empty collections are encoded as [] rather than null.
func requestFrom(batch domain.AnalysisBatch, meta RequestMeta) analysisRequestWire {
	req := analysisRequestWire{
		ClientVersion:  meta.ClientVersion,
		ScanMode:       meta.ScanMode,
		Branch:         meta.Branch,
		CommitSHA:      meta.CommitSHA,
		BatchIndex:     batch.Index,
		TotalBatches:   batch.Total,
		DetectedStacks: nonNilStrings(meta.DetectedStacks),
		Lang:           meta.Lang,
		Files:          make([]fileWire, 0, len(batch.Files)),
		Manifests:      make([]manifestWire, 0, len(batch.Manifests)),
	}
	for _, f := range batch.Files {
		req.Files = append(req.Files, fileWire{
			Path:     f.Path,
			Language: f.Language,
			Role:     string(f.Role),
			Content:  string(f.Content),
			Symbols:  nonEmptyStrings(f.Symbols),
			Imports:  nonEmptyStrings(f.Imports),
			Context:  f.Context,
		})
	}
	for _, m := range batch.Manifests {
		req.Manifests = append(req.Manifests, manifestWire{
			Path:      m.Path,
			Ecosystem: m.Ecosystem,
			Content:   string(m.Content),
		})
	}
	if meta.LLM.Set() {
		req.LLMOverride = &llmOverrideWire{
			BaseURL: meta.LLM.BaseURL,
			APIKey:  meta.LLM.APIKey,
			Model:   meta.LLM.Model,
		}
	}
	return req
}

// nonNilStrings returns s, or an empty slice when s is nil, so the JSON field is [].
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// nonEmptyStrings returns nil for an empty slice so that omitempty drops the
// optional metadata field from the request JSON.
func nonEmptyStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// envelopeCounterPlaceholder is a 10-digit batch counter that keeps the
// measured request envelope an upper bound for any practical batch index and
// total while fitting in a 32-bit int.
const envelopeCounterPlaceholder = 1_000_000_000

// RequestEnvelopeChars returns the serialized JSON length of the request
// envelope and run metadata for a batch with empty files and manifests arrays.
// Batch counters are reserved at their widest decimal width, so adding the
// marshaled items and array separators to this value never underestimates the
// payload size checked by encodePayload.
func RequestEnvelopeChars(meta RequestMeta) int {
	req := requestFrom(domain.AnalysisBatch{
		Index: envelopeCounterPlaceholder,
		Total: envelopeCounterPlaceholder,
	}, meta)
	raw, err := json.Marshal(req)
	if err != nil {
		return 0
	}
	return len(raw)
}

// acceptedWire is the JSON body of an HTTP 202 response to POST /v1/cli/analyses.
// PollAfterMs is decoded lazily so an invalid value falls back to the default
// instead of failing the whole acceptance.
type acceptedWire struct {
	AnalysisUUID string          `json:"analysisUuid"`
	Status       string          `json:"status"`
	StatusURL    string          `json:"statusUrl"`
	Replayed     bool            `json:"replayed"`
	PollAfterMs  json.RawMessage `json:"pollAfterMs"`
}

// analysisWire is the JSON body of GET /v1/cli/analyses/{analysisUuid}, the
// AnalysisResponse DTO of the backend.
type analysisWire struct {
	AnalysisUUID     string                   `json:"analysisUuid"`
	Status           string                   `json:"status"`
	ErrorCode        string                   `json:"errorCode"`
	ResultAvailable  bool                     `json:"resultAvailable"`
	DurationMs       int64                    `json:"durationMs"`
	Items            []analysisFindingWire    `json:"items"`
	Dependencies     []analysisDependencyWire `json:"dependencies"`
	AnalysisCoverage *analysisCoverageWire    `json:"analysisCoverage"`
}

// analysisDependencyWire is one entry of AnalysisResponse.dependencies, an
// optional software composition analysis (SCA) finding of a manifest. The
// engine sends the advisory text as "description" and the package ecosystem as
// "ecosystem". Unknown fields are ignored by encoding/json.
type analysisDependencyWire struct {
	Manifest         string `json:"manifest"`
	PackageName      string `json:"packageName"`
	InstalledVersion string `json:"installedVersion"`
	FixedVersion     string `json:"fixedVersion"`
	CveID            string `json:"cveId"`
	Severity         string `json:"severity"`
	Description      string `json:"description"`
	Ecosystem        string `json:"ecosystem"`
}

// analysisFindingWire is one entry of AnalysisResponse.items, the
// AnalysisFindingResponse DTO of the backend.
type analysisFindingWire struct {
	Fingerprint    string `json:"fingerprint"`
	Severity       string `json:"severity"`
	FilePath       string `json:"filePath"`
	StartLine      int    `json:"startLine"`
	EndLine        int    `json:"endLine"`
	RuleID         string `json:"ruleId"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	Impact         string `json:"impact"`
	Recommendation string `json:"recommendation"`
	Status         string `json:"status"`
}

// analysisCoverageWire is the camelCase analysisCoverage block of the engine
// response. It carries metadata only; every list may be absent or null.
type analysisCoverageWire struct {
	Knowledge   *knowledgeCoverageWire   `json:"knowledge"`
	Sca         *scaCoverageWire         `json:"sca"`
	Diagnostics *diagnosticsCoverageWire `json:"diagnostics"`
}

// knowledgeCoverageWire is the knowledge block of analysisCoverage.
type knowledgeCoverageWire struct {
	Enabled           bool                    `json:"enabled"`
	Degraded          bool                    `json:"degraded"`
	Queries           int                     `json:"queries"`
	Chunks            int                     `json:"chunks"`
	SurfaceCategories []string                `json:"surfaceCategories"`
	Checklists        *checklistsCoverageWire `json:"checklists"`
}

// checklistsCoverageWire is the checklists block of the knowledge coverage.
type checklistsCoverageWire struct {
	Contexts   int      `json:"contexts"`
	StackItems int      `json:"stackItems"`
	StackIDs   []string `json:"stackIds"`
}

// scaCoverageWire is the sca block of analysisCoverage. DependenciesUnresolved
// and ManifestCoverage are additive fields: older engines omit them, and they
// then decode to their zero value (0 and a nil slice) which coverageFromWire
// normalizes to 0 and an empty, non-nil slice.
type scaCoverageWire struct {
	Status                 string                 `json:"status"`
	Manifests              int                    `json:"manifests"`
	DependenciesExtracted  int                    `json:"dependenciesExtracted"`
	DependenciesQueried    int                    `json:"dependenciesQueried"`
	DependenciesUnresolved int                    `json:"dependenciesUnresolved"`
	ManifestCoverage       []manifestCoverageWire `json:"manifestCoverage"`
	AdvisoryDBIngestedAt   string                 `json:"advisoryDbIngestedAt"`
	CoveredEcosystems      []string               `json:"coveredEcosystems"`
	ObservedEcosystems     []string               `json:"observedEcosystems"`
	UncoveredEcosystems    []string               `json:"uncoveredEcosystems"`
}

// manifestCoverageWire is one entry of the additive sca.manifestCoverage
// breakdown, keyed by (path, ecosystem). It covers any ecosystem (maven, npm,
// pip, go, ...) and is metadata only: it never carries content or secrets.
type manifestCoverageWire struct {
	Path                   string `json:"path"`
	Ecosystem              string `json:"ecosystem"`
	DependenciesExtracted  int    `json:"dependenciesExtracted"`
	DependenciesQueried    int    `json:"dependenciesQueried"`
	DependenciesUnresolved int    `json:"dependenciesUnresolved"`
}

// diagnosticsCoverageWire is the diagnostics block of analysisCoverage.
type diagnosticsCoverageWire struct {
	CandidatesParsed   int `json:"candidatesParsed"`
	CandidatesDropped  int `json:"candidatesDropped"`
	LineRangesAdjusted int `json:"lineRangesAdjusted"`
}

// coverageFromWire converts the analysisCoverage block into the domain type. It
// returns nil when the block is absent or null, so older engines fall back to
// the generic report text. Null lists become empty, non-nil slices.
func coverageFromWire(w *analysisCoverageWire) *domain.AnalysisCoverage {
	if w == nil {
		return nil
	}
	out := &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{
			SurfaceCategories: nonNilStrings(nil),
			Checklists:        domain.ChecklistCoverage{StackIDs: nonNilStrings(nil)},
		},
		Sca: domain.ScaCoverage{
			ManifestCoverage:    []domain.ManifestCoverage{},
			CoveredEcosystems:   nonNilStrings(nil),
			ObservedEcosystems:  nonNilStrings(nil),
			UncoveredEcosystems: nonNilStrings(nil),
		},
	}
	if k := w.Knowledge; k != nil {
		out.Knowledge.Enabled = k.Enabled
		out.Knowledge.Degraded = k.Degraded
		out.Knowledge.Queries = k.Queries
		out.Knowledge.Chunks = k.Chunks
		out.Knowledge.SurfaceCategories = nonNilStrings(k.SurfaceCategories)
		if c := k.Checklists; c != nil {
			out.Knowledge.Checklists = domain.ChecklistCoverage{
				Contexts:   c.Contexts,
				StackItems: c.StackItems,
				StackIDs:   nonNilStrings(c.StackIDs),
			}
		}
	}
	if s := w.Sca; s != nil {
		out.Sca.Status = s.Status
		out.Sca.Manifests = s.Manifests
		out.Sca.DependenciesExtracted = s.DependenciesExtracted
		out.Sca.DependenciesQueried = s.DependenciesQueried
		out.Sca.DependenciesUnresolved = s.DependenciesUnresolved
		out.Sca.ManifestCoverage = manifestCoverageFromWire(s.ManifestCoverage)
		out.Sca.AdvisoryDBIngestedAt = s.AdvisoryDBIngestedAt
		out.Sca.CoveredEcosystems = nonNilStrings(s.CoveredEcosystems)
		out.Sca.ObservedEcosystems = nonNilStrings(s.ObservedEcosystems)
		out.Sca.UncoveredEcosystems = nonNilStrings(s.UncoveredEcosystems)
	}
	if d := w.Diagnostics; d != nil {
		out.Diagnostics = domain.CoverageDiagnostics{
			CandidatesParsed:   d.CandidatesParsed,
			CandidatesDropped:  d.CandidatesDropped,
			LineRangesAdjusted: d.LineRangesAdjusted,
		}
	}
	return out
}

// manifestCoverageFromWire maps the additive per-manifest breakdown to the
// domain type. A nil or absent list becomes an empty, non-nil slice so the
// report never renders null. Entries are copied in the order received: the
// path and ecosystem are preserved verbatim, with no assumption about a
// particular ecosystem or manifest name.
func manifestCoverageFromWire(in []manifestCoverageWire) []domain.ManifestCoverage {
	out := make([]domain.ManifestCoverage, 0, len(in))
	for _, m := range in {
		out = append(out, domain.ManifestCoverage{
			Path:                   m.Path,
			Ecosystem:              m.Ecosystem,
			DependenciesExtracted:  m.DependenciesExtracted,
			DependenciesQueried:    m.DependenciesQueried,
			DependenciesUnresolved: m.DependenciesUnresolved,
		})
	}
	return out
}
