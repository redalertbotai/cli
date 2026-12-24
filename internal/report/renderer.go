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
		d.Summary = redact(d.Summary)
		deps = append(deps, d)
	}

	errs := make([]domain.BatchFailure, 0, len(r.Errors))
	for _, e := range r.Errors {
		e.Code = redact(e.Code)
		e.Message = redact(e.Message)
		errs = append(errs, e)
	}

	skipped := make([]domain.SkippedFile, len(r.Coverage.Skipped))
	for i, s := range r.Coverage.Skipped {
		s.Path = redact(s.Path)
		s.Reason = redact(s.Reason)
		skipped[i] = s
	}
	r.Coverage.Skipped = skipped

	r.Findings = findings
	r.Dependencies = deps
	r.Errors = errs
	return r
}
