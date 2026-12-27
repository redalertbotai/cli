package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// SARIF v2.1.0 constants (OASIS specification).
const (
	sarifSchema  = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion = "2.1.0"

	sarifToolName = "Red Alert Bot"
	sarifInfoURI  = "https://redalertbot.ai"

	// sarifFingerprintKey is the partialFingerprints key for location-based fingerprints.
	sarifFingerprintKey = "primaryLocationLineHash/v1"

	// sarifDependencyRuleID is the single rule shared by all SCA results.
	sarifDependencyRuleID = "redalert.sca.vulnerable-dependency"
	// sarifUncategorizedRuleID is used for findings that carry no Category,
	// because SARIF requires every result to reference a non-empty ruleId.
	sarifUncategorizedRuleID = "redalert.uncategorized"
)

// sarifRenderer writes a SARIF v2.1.0 log with one run.
type sarifRenderer struct {
	opts RenderOptions
}

func newSARIFRenderer(opts RenderOptions) Renderer {
	return sarifRenderer{opts: opts}
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool       sarifTool       `json:"tool"`
	Results    []sarifResult   `json:"results"`
	Properties sarifProperties `json:"properties"`
}

// sarifProperties carries additive run-level metadata. It never alters results.
type sarifProperties struct {
	RedalertCoverage sarifCoverage `json:"redalertCoverage"`
}

// sarifCoverage summarizes the honest scan coverage for consumers of the SARIF log.
type sarifCoverage struct {
	FilesInScope     int                    `json:"filesInScope"`
	FilesAnalyzed    int                    `json:"filesAnalyzed"`
	FailedBatchFiles []string               `json:"failedBatchFiles"`
	ContextFiles     int                    `json:"contextFiles"`
	ContextOmitted   []sarifContextOmission `json:"contextOmitted"`
	// Worktree is the normalized working tree state (clean, dirty or unknown).
	// The full list of paths stays in the JSON and Markdown reports.
	Worktree string `json:"worktree"`
}

// sarifContextOmission is one context omission with its omitted and included batches.
type sarifContextOmission struct {
	Path                 string `json:"path"`
	Reason               string `json:"reason"`
	BatchIndexes         []int  `json:"batchIndexes"`
	IncludedBatchIndexes []int  `json:"includedBatchIndexes"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version,omitempty"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	Level               string            `json:"level"`
	Message             sarifMessage      `json:"message"`
	Locations           []sarifLocation   `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints,omitempty"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri,omitempty"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine,omitempty"`
}

// Render writes the report as an indented SARIF v2.1.0 document followed by a newline.
func (s sarifRenderer) Render(w io.Writer, r domain.ConsolidatedReport) error {
	doc := buildSARIFLog(redactReport(r, s.opts.Redactor), s.opts)

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("encode sarif report: %w", err)
	}
	return nil
}

// buildSARIFLog maps a (already redacted) domain report onto a SARIF log.
// Code findings come first in their consolidated order, followed by SCA results.
func buildSARIFLog(r domain.ConsolidatedReport, opts RenderOptions) sarifLog {
	rules := make(map[string]sarifRule)
	results := make([]sarifResult, 0, len(r.Findings)+len(r.Dependencies))

	for _, f := range r.Findings {
		ruleID := ruleIDForCategory(f.Category)
		addRule(rules, ruleID, categoryRuleDescription(ruleID))

		fingerprints := map[string]string(nil)
		if f.Fingerprint != "" {
			fingerprints = map[string]string{sarifFingerprintKey: f.Fingerprint}
		}
		results = append(results, sarifResult{
			RuleID:  ruleID,
			Level:   sarifLevel(f.Severity),
			Message: sarifMessage{Text: findingMessage(f)},
			Locations: []sarifLocation{{
				PhysicalLocation: sarifPhysicalLocation{
					ArtifactLocation: sarifArtifactLocation{URI: filepath.ToSlash(f.File)},
					Region:           sarifRegionFor(f.StartLine, f.EndLine),
				},
			}},
			PartialFingerprints: fingerprints,
		})
	}

	for _, d := range r.Dependencies {
		addRule(rules, sarifDependencyRuleID, "Known vulnerability in a declared dependency (SCA)")

		// SCA entries have no engine fingerprint; derive a stable one from the
		// same composite key that Consolidate uses for deduplication.
		key := strings.Join([]string{d.Manifest, d.PackageName, d.InstalledVersion, d.CveID}, "|")
		sum := sha256.Sum256([]byte(key))
		results = append(results, sarifResult{
			RuleID:  sarifDependencyRuleID,
			Level:   sarifLevel(d.Severity),
			Message: sarifMessage{Text: dependencyMessage(d)},
			Locations: []sarifLocation{{
				PhysicalLocation: sarifPhysicalLocation{
					ArtifactLocation: sarifArtifactLocation{URI: filepath.ToSlash(d.Manifest)},
					Region:           &sarifRegion{StartLine: 1},
				},
			}},
			PartialFingerprints: map[string]string{sarifFingerprintKey: hex.EncodeToString(sum[:])},
		})
	}

	return sarifLog{
		Schema:  sarifSchema,
		Version: sarifVersion,
		Runs: []sarifRun{{
			Tool: sarifTool{Driver: sarifDriver{
				Name:           sarifToolName,
				Version:        opts.Version,
				InformationURI: sarifInfoURI,
				Rules:          sortedRules(rules),
			}},
			Results:    results,
			Properties: sarifProperties{RedalertCoverage: buildSARIFCoverage(r.Coverage, r.Metadata)},
		}},
	}
}

// buildSARIFCoverage maps the domain coverage onto the SARIF run properties.
// Every list is non-nil so the object always serializes with arrays. The worktree
// state comes from the normalized report metadata.
func buildSARIFCoverage(c domain.Coverage, meta domain.ReportMetadata) sarifCoverage {
	inScope, analyzed := coverageFileCounts(c)
	failed := make([]string, 0, len(c.FailedBatchFiles))
	failed = append(failed, c.FailedBatchFiles...)
	omitted := make([]sarifContextOmission, 0, len(c.ContextOmitted))
	for _, s := range c.ContextOmitted {
		omitted = append(omitted, sarifContextOmission{
			Path:                 s.Path,
			Reason:               s.Reason,
			BatchIndexes:         nonNilInts(s.BatchIndexes),
			IncludedBatchIndexes: nonNilInts(s.IncludedBatchIndexes),
		})
	}
	return sarifCoverage{
		FilesInScope:     inScope,
		FilesAnalyzed:    analyzed,
		FailedBatchFiles: failed,
		ContextFiles:     c.ContextFiles,
		ContextOmitted:   omitted,
		Worktree:         string(normalizedWorktreeMeta(meta).State),
	}
}

// sarifLevel maps a severity to a SARIF result level. CRITICAL and HIGH are
// errors, MEDIUM is a warning, and LOW and NONE are notes. NONE is mapped to
// note (never omitted) so every consolidated item stays visible in SARIF viewers.
func sarifLevel(sev domain.Severity) string {
	switch sev {
	case domain.SeverityCritical, domain.SeverityHigh:
		return "error"
	case domain.SeverityMedium:
		return "warning"
	default:
		return "note"
	}
}

// sarifRegionFor returns the region for a code location. It is omitted when
// startLine is not positive, because SARIF requires startLine >= 1. endLine is
// emitted only when it is greater than startLine.
func sarifRegionFor(start, end int) *sarifRegion {
	if start <= 0 {
		return nil
	}
	region := &sarifRegion{StartLine: start}
	if end > start {
		region.EndLine = end
	}
	return region
}

func ruleIDForCategory(category string) string {
	if c := strings.TrimSpace(category); c != "" {
		return c
	}
	return sarifUncategorizedRuleID
}

func categoryRuleDescription(ruleID string) string {
	if ruleID == sarifUncategorizedRuleID {
		return "Security finding without a category"
	}
	return "Security finding in category " + ruleID
}

// addRule registers a rule once; the first description wins, which is
// deterministic because findings arrive in consolidated order.
func addRule(rules map[string]sarifRule, id, description string) {
	if _, ok := rules[id]; ok {
		return
	}
	rules[id] = sarifRule{ID: id, ShortDescription: sarifMessage{Text: description}}
}

func sortedRules(rules map[string]sarifRule) []sarifRule {
	ids := make([]string, 0, len(rules))
	for id := range rules {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]sarifRule, 0, len(ids))
	for _, id := range ids {
		out = append(out, rules[id])
	}
	return out
}

// findingMessage builds message.text from the title, technical description,
// impact and remediation. It falls back to a generic label so the text is never empty.
func findingMessage(f domain.Finding) string {
	parts := make([]string, 0, 4)
	if t := strings.TrimSpace(f.Title); t != "" {
		parts = append(parts, t)
	}
	if d := strings.TrimSpace(f.Description); d != "" {
		parts = append(parts, d)
	}
	if imp := strings.TrimSpace(f.Impact); imp != "" {
		parts = append(parts, "Impact: "+imp)
	}
	if rec := strings.TrimSpace(f.Recommendation); rec != "" {
		parts = append(parts, "Remediation: "+rec)
	}
	if len(parts) == 0 {
		return "Security finding"
	}
	return strings.Join(parts, "\n")
}

// dependencyMessage builds message.text for an SCA entry: package, ecosystem,
// advisory description and the fixed version when one exists.
func dependencyMessage(d domain.DependencyVulnerability) string {
	text := fmt.Sprintf("%s@%s is affected by %s", d.PackageName, d.InstalledVersion, d.CveID)
	if eco := strings.TrimSpace(d.Ecosystem); eco != "" {
		text += " (ecosystem: " + eco + ")"
	}
	if desc := strings.TrimSpace(d.Description); desc != "" {
		text += ": " + desc
	}
	if fixed := strings.TrimSpace(d.FixedVersion); fixed != "" {
		text += ". Upgrade to " + fixed
	}
	return text
}
