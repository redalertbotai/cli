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

// redactReport returns a copy of r whose free-text fields are redacted. The
// caller's slices are never mutated. Redacted fields: finding Title,
// Description, Impact and Recommendation; dependency Summary; batch failure
// Message.
func redactReport(r domain.ConsolidatedReport) domain.ConsolidatedReport {
	findings := make([]domain.Finding, 0, len(r.Findings))
	for _, f := range r.Findings {
		f.Title = redactText(f.Title)
		f.Description = redactText(f.Description)
		f.Impact = redactText(f.Impact)
		f.Recommendation = redactText(f.Recommendation)
		findings = append(findings, f)
	}

	deps := make([]domain.DependencyVulnerability, 0, len(r.Dependencies))
	for _, d := range r.Dependencies {
		d.Summary = redactText(d.Summary)
		deps = append(deps, d)
	}

	errs := make([]domain.BatchFailure, 0, len(r.Errors))
	for _, e := range r.Errors {
		e.Message = redactText(e.Message)
		errs = append(errs, e)
	}

	r.Findings = findings
	r.Dependencies = deps
	r.Errors = errs
	return r
}
