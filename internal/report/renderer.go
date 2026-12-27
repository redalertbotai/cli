// Package report renders a domain.ConsolidatedReport into terminal, Markdown,
// JSON or SARIF v2.1.0 output. It is pure: it depends only on internal/domain
// and the standard library, and writes exclusively to the io.Writer it is given.
// Disk and TTY handling belong to the caller (internal/cli).
package report

import (
	"fmt"
	"io"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// Supported format names accepted by NewRenderer.
const (
	FormatTerminal = "terminal"
	FormatMarkdown = "markdown"
	FormatJSON     = "json"
	FormatSARIF    = "sarif"
)

// RenderOptions carries presentation settings that are decided by the caller.
// Time is injected through GeneratedAt so renderers never read the clock.
type RenderOptions struct {
	// Color enables ANSI escape sequences (terminal format only).
	Color bool
	// NoColor forces ANSI output off regardless of Color.
	NoColor bool
	// IsOut reports that output goes to a file; ANSI is never emitted then.
	IsOut bool
	// Version is written to tool.driver.version (SARIF) and report headers.
	Version string
	// GeneratedAt is the report timestamp, rendered in UTC.
	GeneratedAt time.Time
	// Lang selects the Markdown/Terminal message catalog ("en" or "pt-BR").
	// Empty selects "en".
	Lang string
	// Redactor masks secrets in report output. Nil uses pattern-only redaction.
	Redactor *domain.Redactor
}

// Renderer writes a consolidated report in one output format.
type Renderer interface {
	Render(w io.Writer, r domain.ConsolidatedReport) error
}

// NewRenderer returns the Renderer for format. Unknown formats return an error.
func NewRenderer(format string, opts RenderOptions) (Renderer, error) {
	switch format {
	case FormatTerminal:
		return newTerminalRenderer(opts), nil
	case FormatMarkdown:
		return newMarkdownRenderer(opts), nil
	case FormatJSON:
		return newJSONRenderer(opts), nil
	case FormatSARIF:
		return newSARIFRenderer(opts), nil
	default:
		return nil, fmt.Errorf("unknown report format %q: supported formats are terminal, markdown, json, sarif", format)
	}
}

// defaultRedactor masks credentials and sensitive key assignments in free text.
// It carries no known-secret values, so it is stateless and safe to share.
var defaultRedactor = domain.NewRedactor()

// redactText is the last defensive layer applied to free text before output.
func redactText(s string) string {
	return defaultRedactor.Redact(s)
}

// redactReport returns a copy of r whose user-facing fields are redacted with
// redactor (or the pattern-only default when nil). The caller's slices are
// never mutated.
func redactReport(r domain.ConsolidatedReport, redactor *domain.Redactor) domain.ConsolidatedReport {
	redact := func(s string) string {
		if redactor != nil {
			return redactor.Redact(s)
		}
		return redactText(s)
	}
	r.Metadata.Scope = redact(r.Metadata.Scope)
	r.Metadata.Branch = redact(r.Metadata.Branch)
	r.Metadata.CommitSHA = redact(r.Metadata.CommitSHA)
	stacks := make([]string, len(r.Metadata.Stacks))
	for i, s := range r.Metadata.Stacks {
		stacks[i] = redact(s)
	}
	r.Metadata.Stacks = stacks
	r.Metadata.WorktreeFiles = redactStrings(r.Metadata.WorktreeFiles, redact)

	findings := make([]domain.Finding, 0, len(r.Findings))
	for _, f := range r.Findings {
		f.File = redact(f.File)
		f.Title = redact(f.Title)
		f.Description = redact(f.Description)
		f.Impact = redact(f.Impact)
		f.Recommendation = redact(f.Recommendation)
		findings = append(findings, f)
	}

	deps := make([]domain.DependencyVulnerability, 0, len(r.Dependencies))
	for _, d := range r.Dependencies {
		d.Manifest = redact(d.Manifest)
		d.PackageName = redact(d.PackageName)
		d.InstalledVersion = redact(d.InstalledVersion)
		d.FixedVersion = redact(d.FixedVersion)
		d.CveID = redact(d.CveID)
		d.Description = redact(d.Description)
		d.Ecosystem = redact(d.Ecosystem)
		deps = append(deps, d)
	}

	errs := make([]domain.BatchFailure, 0, len(r.Errors))
	for _, e := range r.Errors {
		e.Code = redact(e.Code)
		e.Message = redact(e.Message)
		errs = append(errs, e)
	}

	r.Coverage.Skipped = redactSkipped(r.Coverage.Skipped, redact)
	r.Coverage.NotEvaluated = redactSkipped(r.Coverage.NotEvaluated, redact)
	r.Coverage.ContextOmitted = redactContextOmissions(r.Coverage.ContextOmitted, redact)
	r.Coverage.FailedBatchFiles = redactStrings(r.Coverage.FailedBatchFiles, redact)
	r.AnalysisCoverage = redactAnalysisCoverage(r.AnalysisCoverage, redact)

	r.Findings = findings
	r.Dependencies = deps
	r.Errors = errs
	return r
}

// redactSkipped returns a fresh slice with every path and reason redacted.
// The input slice is never mutated; nil stays nil.
func redactSkipped(in []domain.SkippedFile, redact func(string) string) []domain.SkippedFile {
	if in == nil {
		return nil
	}
	out := make([]domain.SkippedFile, len(in))
	for i, s := range in {
		s.Path = redact(s.Path)
		s.Reason = redact(s.Reason)
		out[i] = s
	}
	return out
}

// redactContextOmissions returns a deep copy of omissions with paths and reasons
// redacted and batch index slices cloned. It never mutates the input; nil stays nil.
func redactContextOmissions(in []domain.ContextOmission, redact func(string) string) []domain.ContextOmission {
	if in == nil {
		return nil
	}
	out := make([]domain.ContextOmission, len(in))
	for i, s := range in {
		out[i] = domain.ContextOmission{
			Path:                 redact(s.Path),
			Reason:               redact(s.Reason),
			BatchIndexes:         cloneInts(s.BatchIndexes),
			IncludedBatchIndexes: cloneInts(s.IncludedBatchIndexes),
		}
	}
	return out
}

// cloneInts returns a fresh slice copy; nil stays nil.
func cloneInts(in []int) []int {
	if in == nil {
		return nil
	}
	out := make([]int, len(in))
	copy(out, in)
	return out
}

// redactAnalysisCoverage returns a deep copy of c with every string, list
// entry and timestamp redacted. It never mutates c; nil stays nil.
func redactAnalysisCoverage(c *domain.AnalysisCoverage, redact func(string) string) *domain.AnalysisCoverage {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Knowledge.SurfaceCategories = redactStrings(c.Knowledge.SurfaceCategories, redact)
	cp.Knowledge.Checklists.StackIDs = redactStrings(c.Knowledge.Checklists.StackIDs, redact)
	cp.Sca.Status = redact(c.Sca.Status)
	cp.Sca.AdvisoryDBIngestedAt = redact(c.Sca.AdvisoryDBIngestedAt)
	cp.Sca.CoveredEcosystems = redactStrings(c.Sca.CoveredEcosystems, redact)
	cp.Sca.ObservedEcosystems = redactStrings(c.Sca.ObservedEcosystems, redact)
	cp.Sca.UncoveredEcosystems = redactStrings(c.Sca.UncoveredEcosystems, redact)
	cp.Sca.ManifestCoverage = redactManifestCoverage(c.Sca.ManifestCoverage, redact)
	return &cp
}

// redactManifestCoverage returns a fresh slice with every manifest path and
// ecosystem redacted; the input slice is never mutated and nil stays nil.
func redactManifestCoverage(in []domain.ManifestCoverage, redact func(string) string) []domain.ManifestCoverage {
	if in == nil {
		return nil
	}
	out := make([]domain.ManifestCoverage, len(in))
	for i, m := range in {
		m.Path = redact(m.Path)
		m.Ecosystem = redact(m.Ecosystem)
		out[i] = m
	}
	return out
}

// redactStrings returns a fresh slice with every element redacted; nil stays nil.
func redactStrings(in []string, redact func(string) string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = redact(s)
	}
	return out
}

// coverageFileCounts returns the in-scope and analyzed primary file counts.
// Legacy producers fill only FilesScanned, which then stands for the analyzed
// count; the in-scope count falls back to the analyzed count when absent.
func coverageFileCounts(c domain.Coverage) (inScope, analyzed int) {
	analyzed = c.FilesAnalyzed
	if analyzed == 0 {
		analyzed = c.FilesScanned
	}
	inScope = c.FilesInScope
	if inScope == 0 {
		inScope = analyzed
	}
	return inScope, analyzed
}
