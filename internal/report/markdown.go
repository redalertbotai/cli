package report

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// markdownTitle is the first line of every Markdown report (brain-sec template).
const markdownTitle = "# Red Alert Bot — Security Audit Report"

// mdBlockMarkers are ASCII characters that start a Markdown block construct
// (heading, quote, list, table, rule, HTML, admonition or link) when they open
// a line. Free-text lines beginning with one of them are backslash-escaped.
const mdBlockMarkers = "#>-*+|=<~![`"

// mdInlineReplacer neutralizes Markdown inline syntax in single-line fields
// (table cells, headings, locations, file paths).
var mdInlineReplacer = strings.NewReplacer(
	`\`, `\\`,
	"`", "\\`",
	"*", `\*`,
	"_", `\_`,
	"[", `\[`,
	"]", `\]`,
	"<", `\<`,
	">", `\>`,
	"|", `\|`,
)

// markdownRenderer writes the brain-sec style audit report. Markdown is text:
// it never contains ANSI escape sequences, regardless of RenderOptions.
type markdownRenderer struct {
	opts RenderOptions
}

func newMarkdownRenderer(opts RenderOptions) Renderer {
	return markdownRenderer{opts: opts}
}

// Render writes the full Markdown document. The document is built in memory
// and written once, so a failed write never leaves a partial buffer behind.
func (m markdownRenderer) Render(w io.Writer, r domain.ConsolidatedReport) error {
	r = redactReport(r)
	var b strings.Builder

	writeMarkdownHeader(&b, r.Metadata, m.opts)
	writeMarkdownExecutiveSummary(&b, r)
	writeMarkdownSCA(&b, r.Dependencies)
	writeMarkdownFindings(&b, r.Findings)
	writeMarkdownCoverage(&b, r.Coverage, r.Errors)

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write markdown report: %w", err)
	}
	return nil
}

func writeMarkdownHeader(b *strings.Builder, m domain.ReportMetadata, opts RenderOptions) {
	b.WriteString(markdownTitle + "\n\n")
	fmt.Fprintf(b, "- **Date (UTC):** %s\n", opts.GeneratedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(b, "- **Scope:** %s\n", inlineOrDash(m.Scope))
	fmt.Fprintf(b, "- **Branch:** %s\n", inlineOrDash(m.Branch))
	fmt.Fprintf(b, "- **Commit SHA:** %s\n", inlineOrDash(m.CommitSHA))

	stacks := make([]string, 0, len(m.Stacks))
	for _, s := range m.Stacks {
		if e := escapeMDInline(s); e != "" {
			stacks = append(stacks, e)
		}
	}
	if len(stacks) == 0 {
		b.WriteString("- **Stacks:** none detected\n")
	} else {
		fmt.Fprintf(b, "- **Stacks:** %s\n", strings.Join(stacks, ", "))
	}
	if v := escapeMDInline(opts.Version); v != "" {
		fmt.Fprintf(b, "- **Generator:** redalert v%s\n", v)
	}
	b.WriteString("\n")
}

func writeMarkdownExecutiveSummary(b *strings.Builder, r domain.ConsolidatedReport) {
	s := r.Summary
	b.WriteString("## Executive Summary\n\n")
	b.WriteString("| Severity | Count |\n")
	b.WriteString("| --- | ---: |\n")
	rows := []struct {
		sev   domain.Severity
		count int
	}{
		{domain.SeverityCritical, s.Critical},
		{domain.SeverityHigh, s.High},
		{domain.SeverityMedium, s.Medium},
		{domain.SeverityLow, s.Low},
	}
	for _, row := range rows {
		fmt.Fprintf(b, "| %s | %d |\n", row.sev.String(), row.count)
	}
	fmt.Fprintf(b, "| **TOTAL** | **%d** |\n\n", s.Total)
	fmt.Fprintf(b, "**Highest severity:** %s\n\n", s.HighestSeverity.String())
	b.WriteString("**Overall posture:** " + postureText(r) + "\n\n")
}

// postureText summarizes the risk level and flags incomplete analyses.
func postureText(r domain.ConsolidatedReport) string {
	var text string
	switch {
	case r.Summary.Total == 0:
		text = "No dependency vulnerabilities or code findings were identified in this scan."
	case r.Summary.HighestSeverity == domain.SeverityCritical:
		text = "Critical risk. Immediate remediation is required before release."
	case r.Summary.HighestSeverity == domain.SeverityHigh:
		text = "High risk. Remediation should be prioritized."
	case r.Summary.HighestSeverity == domain.SeverityMedium:
		text = "Medium risk. Remediation is recommended."
	case r.Summary.HighestSeverity == domain.SeverityLow:
		text = "Low risk. Minor hardening is recommended."
	default:
		text = "Findings were reported without a severity ranking."
	}
	if r.Coverage.FailedBatches > 0 {
		text += fmt.Sprintf(" The analysis is incomplete: %d batch(es) failed.", r.Coverage.FailedBatches)
	}
	return text
}

func writeMarkdownSCA(b *strings.Builder, deps []domain.DependencyVulnerability) {
	b.WriteString("## Dependency Vulnerabilities (SCA)\n\n")
	if len(deps) == 0 {
		b.WriteString("No dependency vulnerabilities (SCA) were found in the scanned manifests.\n\n")
		return
	}
	b.WriteString("| Manifest | Package | Current Version | Fixed Version | CVE | Severity |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, d := range deps {
		fixed := escapeMDInline(d.FixedVersion)
		if fixed == "" {
			fixed = "No fix available"
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s |\n",
			inlineOrDash(d.Manifest),
			inlineOrDash(d.PackageName),
			inlineOrDash(d.InstalledVersion),
			fixed,
			inlineOrDash(d.CveID),
			d.Severity.String(),
		)
	}
	b.WriteString("\n")
}

func writeMarkdownFindings(b *strings.Builder, findings []domain.Finding) {
	b.WriteString("## Code & Architecture Findings\n\n")
	if len(findings) == 0 {
		b.WriteString("No code or architecture findings were identified.\n\n")
		return
	}
	for _, f := range findings {
		writeMarkdownFinding(b, f)
	}
}

func writeMarkdownFinding(b *strings.Builder, f domain.Finding) {
	title := escapeMDInline(f.Title)
	if title == "" {
		title = "(untitled finding)"
	}
	heading := fmt.Sprintf("### [%s] %s", f.Severity.String(), title)
	if cat := escapeMDInline(f.Category); cat != "" {
		heading += " (" + cat + ")"
	}
	b.WriteString(heading + "\n\n")
	fmt.Fprintf(b, "- **Location:** %s\n", markdownLocation(f))
	if f.Occurrences > 1 {
		fmt.Fprintf(b, "- **Occurrences:** %d\n", f.Occurrences)
	}
	b.WriteString("\n")

	writeMarkdownSection(b, "Technical Analysis & Exploitation Vector", f.Description)
	writeMarkdownSection(b, "Real-World Impact", f.Impact)
	writeMarkdownSection(b, "Suggested Remediation", f.Recommendation)
}

// markdownLocation renders the finding position as Markdown inline text.
func markdownLocation(f domain.Finding) string {
	file := escapeMDInline(f.File)
	if file == "" {
		file = "(no file)"
	}
	if f.StartLine <= 0 {
		return file
	}
	if f.EndLine > f.StartLine {
		return fmt.Sprintf("%s:%d-%d", file, f.StartLine, f.EndLine)
	}
	return fmt.Sprintf("%s:%d", file, f.StartLine)
}

// writeMarkdownSection writes a bold label followed by its escaped paragraph
// text. Empty fields keep the section visible with an explicit placeholder.
func writeMarkdownSection(b *strings.Builder, label, text string) {
	body := escapeMD(text)
	if body == "" {
		body = "_Not provided._"
	}
	fmt.Fprintf(b, "**%s**\n\n%s\n\n", label, body)
}

func writeMarkdownCoverage(b *strings.Builder, c domain.Coverage, errs []domain.BatchFailure) {
	b.WriteString("## Scan Coverage & Skipped Files\n\n")
	fmt.Fprintf(b, "- **Files scanned:** %d\n", c.FilesScanned)
	fmt.Fprintf(b, "- **Manifests scanned:** %d\n", c.ManifestsScanned)
	fmt.Fprintf(b, "- **Batches:** %d/%d completed, %d failed\n", c.CompletedBatches, c.TotalBatches, c.FailedBatches)
	fmt.Fprintf(b, "- **Skipped files:** %d\n\n", len(c.Skipped))

	b.WriteString("### Skipped Files\n\n")
	if len(c.Skipped) == 0 {
		b.WriteString("No files were skipped.\n\n")
	} else {
		for _, group := range groupSkipped(c.Skipped) {
			fmt.Fprintf(b, "**%s** (%d):\n\n", inlineOrDash(group.reason), len(group.paths))
			for _, p := range group.paths {
				fmt.Fprintf(b, "- %s\n", inlineOrDash(p))
			}
			b.WriteString("\n")
		}
	}

	if len(errs) > 0 {
		b.WriteString("### Batch Failures\n\n")
		for _, e := range errs {
			fmt.Fprintf(b, "- Batch %d [%s]: %s\n", e.BatchIndex, inlineOrDash(e.Code), escapeMDInline(e.Message))
		}
		b.WriteString("\n")
	}
}

// neutralizeFences replaces every run of three backticks with a single
// backtick so no fenced code block can open or close inside report text.
// Repeats until stable, because replacement can recreate a triple run.
func neutralizeFences(s string) string {
	for strings.Contains(s, "```") {
		s = strings.ReplaceAll(s, "```", "`")
	}
	return s
}

// escapeMD makes a free-text paragraph safe to embed in the Markdown layout:
// fences are neutralized, line endings are normalized, each line is stripped
// of leading indentation (which would open a code block) and lines that open
// block constructs are backslash-escaped. Runs of blank lines collapse to one.
func escapeMD(s string) string {
	s = neutralizeFences(redactText(s))
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(out) > 0 && !blank {
				out = append(out, "")
				blank = true
			}
			continue
		}
		blank = false
		out = append(out, escapeBlockLine(line))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// escapeBlockLine neutralizes a single non-empty line that could start a
// Markdown block construct (heading, quote, list item, table, rule, ordered list).
func escapeBlockLine(line string) string {
	if strings.IndexByte(mdBlockMarkers, line[0]) >= 0 {
		return `\` + line
	}
	if i := orderedMarkerIndex(line); i > 0 {
		return line[:i] + `\` + line[i:]
	}
	return line
}

// orderedMarkerIndex returns the index of the '.' or ')' that closes a leading
// ordered-list number such as "12." or "3)", or -1 when there is none.
func orderedMarkerIndex(line string) int {
	i := 0
	for i < len(line) && i < 9 && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i > 0 && i < len(line) && (line[i] == '.' || line[i] == ')') {
		return i
	}
	return -1
}

// escapeMDInline makes a free-text value safe for a single Markdown line such
// as a table cell, heading or file path. All whitespace, including newlines,
// collapses to single spaces, and inline Markdown syntax is backslash-escaped.
func escapeMDInline(s string) string {
	s = neutralizeFences(redactText(s))
	s = strings.Join(strings.Fields(s), " ")
	return mdInlineReplacer.Replace(s)
}

// inlineOrDash returns the escaped inline value, or "-" when it is empty.
func inlineOrDash(s string) string {
	if e := escapeMDInline(s); e != "" {
		return e
	}
	return "-"
}
