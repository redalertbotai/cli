package report

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// ANSI SGR sequences used by the terminal formatter. They are emitted only
// when colorize is enabled, which requires Color && !NoColor && !IsOut.
const (
	sgrReset     = "\x1b[0m"
	sgrBoldRed   = "\x1b[1;31m"
	sgrRed       = "\x1b[31m"
	sgrYellow    = "\x1b[33m"
	sgrCyan      = "\x1b[36m"
	terminalRule = "======================================================================"
)

// terminalRenderer writes the human-readable report for interactive use.
type terminalRenderer struct {
	opts RenderOptions
}

func newTerminalRenderer(opts RenderOptions) Renderer {
	return terminalRenderer{opts: opts}
}

// colorEnabled reports whether ANSI escapes may be emitted. Output to files
// (IsOut) and explicit NoColor never receive escape sequences.
func (t terminalRenderer) colorEnabled() bool {
	return t.opts.Color && !t.opts.NoColor && !t.opts.IsOut
}

// colorize wraps text in the SGR sequence for sev when on is true. Otherwise it
// returns text unchanged, so no escape byte reaches the writer.
func colorize(sev domain.Severity, text string, on bool) string {
	if !on {
		return text
	}
	var code string
	switch sev {
	case domain.SeverityCritical:
		code = sgrBoldRed
	case domain.SeverityHigh:
		code = sgrRed
	case domain.SeverityMedium:
		code = sgrYellow
	case domain.SeverityLow:
		code = sgrCyan
	default:
		return text
	}
	return code + text + sgrReset
}

// Render writes the terminal report. The whole document is built in memory
// and written once, so a failed write never leaves a partially built buffer
// behind inside the renderer.
func (t terminalRenderer) Render(w io.Writer, r domain.ConsolidatedReport) error {
	r = redactReport(r)
	on := t.colorEnabled()
	var b strings.Builder

	writeHeader(&b, r, t.opts.Version)
	writeSummary(&b, r.Summary, on)
	writeDependencies(&b, r.Dependencies, on)
	writeFindings(&b, r.Findings, on)
	writeCoverage(&b, r.Coverage, r.Errors)

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write terminal report: %w", err)
	}
	return nil
}

func writeHeader(b *strings.Builder, r domain.ConsolidatedReport, version string) {
	title := "Red Alert Bot — Security Audit"
	if v := redactText(version); v != "" {
		title += " (v" + v + ")"
	}
	b.WriteString(title + "\n")
	b.WriteString(terminalRule + "\n")

	m := r.Metadata
	fmt.Fprintf(b, "Target:   %s\n", orDash(redactText(m.Scope)))
	if branch := redactText(m.Branch); branch != "" {
		line := "Branch:   " + branch
		if sha := redactText(m.CommitSHA); sha != "" {
			line += " (commit " + sha + ")"
		}
		b.WriteString(line + "\n")
	} else if sha := redactText(m.CommitSHA); sha != "" {
		fmt.Fprintf(b, "Commit:   %s\n", sha)
	}
	stacks := make([]string, 0, len(m.Stacks))
	for _, s := range m.Stacks {
		stacks = append(stacks, redactText(s))
	}
	if len(stacks) == 0 {
		b.WriteString("Stacks:   none detected\n")
	} else {
		fmt.Fprintf(b, "Stacks:   %s\n", strings.Join(stacks, ", "))
	}
	fmt.Fprintf(b, "Duration: %s\n", m.Duration)
	b.WriteString("\n")
}

func writeSummary(b *strings.Builder, s domain.ReportSummary, on bool) {
	b.WriteString("Severity Summary\n")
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
		label := fmt.Sprintf("%-9s", row.sev.String())
		fmt.Fprintf(b, "  %s %d\n", colorize(row.sev, label, on), row.count)
	}
	fmt.Fprintf(b, "  %-9s %d\n", "TOTAL", s.Total)
	fmt.Fprintf(b, "Highest severity: %s\n\n", colorize(s.HighestSeverity, s.HighestSeverity.String(), on))
}

func writeDependencies(b *strings.Builder, deps []domain.DependencyVulnerability, on bool) {
	fmt.Fprintf(b, "Dependency Vulnerabilities (SCA): %d\n", len(deps))
	if len(deps) == 0 {
		b.WriteString("  No dependency vulnerabilities found.\n\n")
		return
	}
	for _, d := range deps {
		fixed := redactText(d.FixedVersion)
		if fixed == "" {
			fixed = "no fix available"
		}
		label := fmt.Sprintf("%-8s", d.Severity.String())
		fmt.Fprintf(b, "  %s %s %s -> %s  %s  (%s)\n",
			colorize(d.Severity, label, on),
			redactText(d.PackageName),
			redactText(d.InstalledVersion),
			fixed,
			redactText(d.CveID),
			redactText(d.Manifest),
		)
	}
	b.WriteString("\n")
}

func writeFindings(b *strings.Builder, findings []domain.Finding, on bool) {
	fmt.Fprintf(b, "Code & Architecture Findings: %d\n", len(findings))
	if len(findings) == 0 {
		b.WriteString("  No code or architecture findings.\n\n")
		return
	}
	for i, f := range findings {
		heading := redactText(f.Title)
		if cat := redactText(f.Category); cat != "" {
			heading = cat + " — " + heading
		}
		fmt.Fprintf(b, "[%d] [%s] %s\n", i+1, colorize(f.Severity, f.Severity.String(), on), heading)
		fmt.Fprintf(b, "    Location:    %s\n", location(f))
		if f.Occurrences > 1 {
			fmt.Fprintf(b, "    Occurrences: %d\n", f.Occurrences)
		}
		writeBlock(b, "Analysis", f.Description)
		writeBlock(b, "Impact", f.Impact)
		writeBlock(b, "Remediation", f.Recommendation)
		b.WriteString("\n")
	}
}

// location renders file:startLine-endLine, omitting line parts that are absent.
func location(f domain.Finding) string {
	file := redactText(f.File)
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

// writeBlock prints a labelled free-text field, indenting continuation lines.
// Empty fields are skipped entirely.
func writeBlock(b *strings.Builder, label, text string) {
	text = strings.TrimSpace(redactText(text))
	if text == "" {
		return
	}
	lines := strings.Split(text, "\n")
	fmt.Fprintf(b, "    %s:\n", label)
	for _, line := range lines {
		fmt.Fprintf(b, "      %s\n", strings.TrimRight(line, " \t\r"))
	}
}

func writeCoverage(b *strings.Builder, c domain.Coverage, errs []domain.BatchFailure) {
	b.WriteString("Scan Coverage\n")
	fmt.Fprintf(b, "  Files scanned:     %d\n", c.FilesScanned)
	fmt.Fprintf(b, "  Manifests scanned: %d\n", c.ManifestsScanned)
	fmt.Fprintf(b, "  Batches:           %s\n", batchCoverageSummary(c, errs))

	if len(c.Skipped) == 0 {
		b.WriteString("  Skipped files:     0\n")
	} else {
		fmt.Fprintf(b, "  Skipped files:     %d\n", len(c.Skipped))
		for _, group := range groupSkipped(c.Skipped) {
			fmt.Fprintf(b, "    %s:\n", redactText(group.reason))
			for _, p := range group.paths {
				fmt.Fprintf(b, "      - %s\n", redactText(p))
			}
		}
	}

	if len(errs) > 0 {
		b.WriteString("  Batch failures:\n")
		for _, e := range errs {
			fmt.Fprintf(b, "    - batch %d [%s]: %s\n", e.BatchIndex, redactText(e.Code), redactText(e.Message))
		}
	}
}

// batchCoverageSummary renders completed/failed counts and, when failures are
// present, the distinct failure codes in deterministic order.
func batchCoverageSummary(c domain.Coverage, errs []domain.BatchFailure) string {
	summary := fmt.Sprintf("%d/%d completed", c.CompletedBatches, c.TotalBatches)
	if c.FailedBatches == 0 {
		return summary + ", 0 failed"
	}
	seen := make(map[string]bool, len(errs))
	codes := make([]string, 0, len(errs))
	for _, e := range errs {
		code := strings.TrimSpace(e.Code)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		codes = append(codes, code)
	}
	if len(codes) == 0 {
		return fmt.Sprintf("%s (%d failed)", summary, c.FailedBatches)
	}
	sort.Strings(codes)
	return fmt.Sprintf("%s (%d failed: %s)", summary, c.FailedBatches, strings.Join(codes, ", "))
}

// skippedGroup holds the sorted paths excluded for one reason.
type skippedGroup struct {
	reason string
	paths  []string
}

// groupSkipped groups skipped files by reason. Groups and paths are sorted so
// the output is deterministic regardless of input order.
func groupSkipped(skipped []domain.SkippedFile) []skippedGroup {
	byReason := make(map[string][]string)
	for _, s := range skipped {
		byReason[s.Reason] = append(byReason[s.Reason], s.Path)
	}
	reasons := make([]string, 0, len(byReason))
	for reason := range byReason {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)

	groups := make([]skippedGroup, 0, len(reasons))
	for _, reason := range reasons {
		paths := byReason[reason]
		sort.Strings(paths)
		groups = append(groups, skippedGroup{reason: reason, paths: paths})
	}
	return groups
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
