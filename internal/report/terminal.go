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
	text *reportCatalog
}

func newTerminalRenderer(opts RenderOptions) Renderer {
	return terminalRenderer{opts: opts, text: catalogFor(opts.Lang)}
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
	r = redactReport(r, t.opts.Redactor)
	on := t.colorEnabled()
	var b strings.Builder

	writeHeader(&b, r, t.opts.Version, t.text)
	writeSummary(&b, r.Summary, on, t.text)
	writeDependencies(&b, r, on, t.text)
	writeFindings(&b, r.Findings, on, t.text)
	writeCoverage(&b, r.Coverage, r.Errors, r.AnalysisCoverage, t.text)

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write terminal report: %w", err)
	}
	return nil
}

// terminalSafe redacts secrets and strips ANSI/OSC control characters before
// any untrusted value is written to the terminal renderer.
func terminalSafe(s string) string {
	return domain.SanitizeControl(redactText(s))
}

func writeHeader(b *strings.Builder, r domain.ConsolidatedReport, version string, text *reportCatalog) {
	title := text.terminalTitle
	if v := terminalSafe(version); v != "" {
		title += " (v" + v + ")"
	}
	b.WriteString(title + "\n")
	b.WriteString(terminalRule + "\n")

	m := r.Metadata
	fmt.Fprintf(b, "%-10s%s\n", text.terminalTarget+":", orDash(terminalSafe(m.Scope)))
	branchLabel := text.terminalBranch
	if branch := terminalSafe(m.Branch); branch != "" {
		line := branch
		if sha := terminalSafe(m.CommitSHA); sha != "" {
			line += " (commit " + sha + ")"
		}
		fmt.Fprintf(b, "%-10s%s\n", branchLabel+":", line)
	} else if sha := terminalSafe(m.CommitSHA); sha != "" {
		fmt.Fprintf(b, "%-10s%s\n", text.terminalCommit+":", sha)
	}
	writeTerminalWorktree(b, m, text)
	stacks := make([]string, 0, len(m.Stacks))
	for _, s := range m.Stacks {
		stacks = append(stacks, terminalSafe(s))
	}
	if len(stacks) == 0 {
		fmt.Fprintf(b, "%-10s%s\n", text.terminalStacks+":", text.terminalNoneDetected)
	} else {
		fmt.Fprintf(b, "%-10s%s\n", text.terminalStacks+":", strings.Join(stacks, ", "))
	}
	fmt.Fprintf(b, "%-10s%s\n", text.terminalDuration+":", m.Duration)
	b.WriteString("\n")
}

// writeTerminalWorktree renders the normalized working tree state. A dirty tree
// lists changed/untracked paths (capped like skipped paths); an unknown state
// carries a localized note while keeping the "unknown" token. Only paths and
// state are written, never content.
func writeTerminalWorktree(b *strings.Builder, m domain.ReportMetadata, text *reportCatalog) {
	wt := normalizedWorktreeMeta(m)
	state := terminalSafe(string(wt.State))
	switch wt.State {
	case domain.WorktreeDirty:
		fmt.Fprintf(b, "%-10s%s (%s)\n", text.terminalWorktreeLabel+":", state, fmt.Sprintf(text.worktreeFilesFmt, len(wt.Files)))
		shown, more := capPaths(wt.Files)
		for _, p := range shown {
			fmt.Fprintf(b, "  - %s\n", terminalSafe(p))
		}
		if more > 0 {
			fmt.Fprintf(b, "  %s\n", fmt.Sprintf(text.skippedMoreFmt, more))
		}
	case domain.WorktreeUnknown:
		fmt.Fprintf(b, "%-10s%s (%s)\n", text.terminalWorktreeLabel+":", state, terminalSafe(text.worktreeUnknownNote))
	default:
		fmt.Fprintf(b, "%-10s%s\n", text.terminalWorktreeLabel+":", state)
	}
}

func writeSummary(b *strings.Builder, s domain.ReportSummary, on bool, text *reportCatalog) {
	b.WriteString(text.terminalSummary + "\n")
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
	fmt.Fprintf(b, "  %-9s %d\n", text.terminalTotal, s.Total)
	fmt.Fprintf(b, "%s: %s\n\n", text.terminalHighest, colorize(s.HighestSeverity, s.HighestSeverity.String(), on))
}

func writeDependencies(b *strings.Builder, r domain.ConsolidatedReport, on bool, text *reportCatalog) {
	deps := r.Dependencies
	fmt.Fprintf(b, "%s: %d\n", text.terminalDeps, len(deps))
	if len(deps) == 0 {
		b.WriteString(terminalSCAEmptyMessage(r.AnalysisCoverage, text) + "\n\n")
		return
	}
	for _, d := range deps {
		fixed := terminalSafe(d.FixedVersion)
		if fixed == "" {
			fixed = text.terminalNoFix
		}
		label := fmt.Sprintf("%-8s", d.Severity.String())
		fmt.Fprintf(b, "  %s %s %s -> %s  %s  (%s)\n",
			colorize(d.Severity, label, on),
			terminalSafe(d.PackageName),
			terminalSafe(d.InstalledVersion),
			fixed,
			terminalSafe(d.CveID),
			terminalSafe(d.Manifest),
		)
		if eco := terminalSafe(d.Ecosystem); eco != "" {
			fmt.Fprintf(b, "           ecosystem: %s\n", eco)
		}
		if desc := strings.TrimSpace(terminalSafe(d.Description)); desc != "" {
			for _, line := range strings.Split(desc, "\n") {
				fmt.Fprintf(b, "           %s\n", strings.TrimRight(line, " \t\r"))
			}
		}
	}
	b.WriteString("\n")
}

// terminalSCAEmptyMessage mirrors scaEmptyMessage for the terminal output,
// using terminal-safe values.
func terminalSCAEmptyMessage(c *domain.AnalysisCoverage, text *reportCatalog) string {
	if c == nil {
		return text.terminalNoDeps
	}
	return "  " + scaCoverageMessage(c.Sca, text, terminalSafe)
}

func writeFindings(b *strings.Builder, findings []domain.Finding, on bool, text *reportCatalog) {
	fmt.Fprintf(b, "%s: %d\n", text.terminalFindings, len(findings))
	if len(findings) == 0 {
		b.WriteString(text.terminalNoFindings + "\n\n")
		return
	}
	for i, f := range findings {
		heading := terminalSafe(f.Title)
		if cat := terminalSafe(f.Category); cat != "" {
			heading = cat + " — " + heading
		}
		fmt.Fprintf(b, "[%d] [%s] %s\n", i+1, colorize(f.Severity, f.Severity.String(), on), heading)
		fmt.Fprintf(b, "    %-13s%s\n", text.terminalLocation+":", location(f, text))
		if f.Occurrences > 1 {
			fmt.Fprintf(b, "    %-13s%d\n", text.terminalOccurrences+":", f.Occurrences)
		}
		writeBlock(b, text.terminalAnalysis, f.Description)
		writeBlock(b, text.terminalImpact, f.Impact)
		writeBlock(b, text.terminalRemediation, f.Recommendation)
		b.WriteString("\n")
	}
}

// location renders file:startLine-endLine, omitting line parts that are absent.
func location(f domain.Finding, text *reportCatalog) string {
	file := terminalSafe(f.File)
	if file == "" {
		file = text.noFile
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
	text = strings.TrimSpace(terminalSafe(text))
	if text == "" {
		return
	}
	lines := strings.Split(text, "\n")
	fmt.Fprintf(b, "    %s:\n", label)
	for _, line := range lines {
		fmt.Fprintf(b, "      %s\n", strings.TrimRight(line, " \t\r"))
	}
}

func writeCoverage(b *strings.Builder, c domain.Coverage, errs []domain.BatchFailure, ac *domain.AnalysisCoverage, text *reportCatalog) {
	b.WriteString(text.terminalCoverage + "\n")
	inScope, analyzed := coverageFileCounts(c)
	fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.coverageInScope+":", inScope)
	fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.coverageAnalyzed+":", analyzed)
	fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.coverageContextFiles+":", c.ContextFiles)
	fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.terminalManifests, analysisManifestCount(c, ac))
	fmt.Fprintf(b, "  %-*s%s\n", text.terminalCoverageWidth, text.terminalBatches, batchCoverageSummary(c, errs, text))

	if len(c.Skipped) == 0 {
		fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.terminalSkipped, 0)
	} else {
		fmt.Fprintf(b, "  %-*s%d\n", text.terminalCoverageWidth, text.terminalSkipped, len(c.Skipped))
		writeTerminalSkippedGroups(b, c.Skipped, text)
		if count, _, _ := uninspectedSkipped(c.Skipped); count > 0 {
			fmt.Fprintf(b, "  %s\n", text.coverageUninspectedWarningFmt)
		}
	}

	writeTerminalNotEvaluated(b, c.NotEvaluated, text)
	writeTerminalFailedBatchFiles(b, c.FailedBatchFiles, text)
	writeTerminalContextOmitted(b, c.ContextOmitted, text)

	if len(errs) > 0 {
		fmt.Fprintf(b, "  %s\n", text.terminalFailures)
		for _, e := range errs {
			fmt.Fprintf(b, "    - %s %d [%s]: %s\n", text.terminalBatchPrefix, e.BatchIndex, terminalSafe(e.Code), terminalSafe(e.Message))
		}
	}

	if ac != nil {
		writeTerminalAnalysisCoverage(b, ac, c.TotalBatches, text)
	}
}

// writeTerminalSkippedGroups lists files grouped by reason, capped per reason
// at skippedReasonCap paths followed by an "... and N more" line.
func writeTerminalSkippedGroups(b *strings.Builder, files []domain.SkippedFile, text *reportCatalog) {
	for _, group := range groupSkipped(files) {
		shown, more := capPaths(group.paths)
		fmt.Fprintf(b, "    %s:\n", terminalSafe(group.reason))
		for _, p := range shown {
			fmt.Fprintf(b, "      - %s\n", terminalSafe(p))
		}
		if more > 0 {
			fmt.Fprintf(b, "      %s\n", fmt.Sprintf(text.skippedMoreFmt, more))
		}
	}
}

// writeTerminalNotEvaluated renders infrastructure paths left unevaluated.
func writeTerminalNotEvaluated(b *strings.Builder, notEvaluated []domain.SkippedFile, text *reportCatalog) {
	if len(notEvaluated) == 0 {
		fmt.Fprintf(b, "  %s: %s\n", text.coverageNotEvaluatedTitle, text.coverageNone)
		return
	}
	fmt.Fprintf(b, "  %s: %d\n", text.coverageNotEvaluatedTitle, len(notEvaluated))
	writeTerminalSkippedGroups(b, notEvaluated, text)
}

// writeTerminalFailedBatchFiles lists primary files of failed batches.
func writeTerminalFailedBatchFiles(b *strings.Builder, paths []string, text *reportCatalog) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s: %d\n", text.coverageFailedTitle, len(paths))
	shown, more := capPaths(paths)
	for _, p := range shown {
		fmt.Fprintf(b, "      - %s\n", terminalSafe(p))
	}
	if more > 0 {
		fmt.Fprintf(b, "      %s\n", fmt.Sprintf(text.skippedMoreFmt, more))
	}
}

// writeTerminalContextOmitted lists context candidates omitted in at least one
// eligible batch, showing the omitted and included batch indexes per path.
func writeTerminalContextOmitted(b *strings.Builder, omitted []domain.ContextOmission, text *reportCatalog) {
	if len(omitted) == 0 {
		return
	}
	entries := sortedContextOmissions(omitted)
	fmt.Fprintf(b, "  %s: %d\n", text.coverageContextOmitTitle, len(entries))
	limit := len(entries)
	more := 0
	if limit > skippedReasonCap {
		limit = skippedReasonCap
		more = len(entries) - limit
	}
	for _, entry := range entries[:limit] {
		fmt.Fprintf(b, "      - %s: %s\n", terminalSafe(entry.Path), contextOmissionPhrase(entry, text))
	}
	if more > 0 {
		fmt.Fprintf(b, "      %s\n", fmt.Sprintf(text.skippedMoreFmt, more))
	}
}

// writeTerminalAnalysisCoverage renders the SCA status, manifest/dependency
// counters and diagnostics. Engine knowledge telemetry is intentionally omitted
// from the report and kept only in --verbose diagnostics. Only counts and states
// are written, never content. totalBatches comes from the scan coverage and
// drives the legacy aggregation note.
func writeTerminalAnalysisCoverage(b *strings.Builder, ac *domain.AnalysisCoverage, totalBatches int, text *reportCatalog) {
	w := text.terminalCoverageWidth
	s := ac.Sca
	fmt.Fprintf(b, "  %s\n", text.coverageScaTitle)
	fmt.Fprintf(b, "    %-*s%s\n", w, text.coverageScaStatus+":", scaStatusLabel(domain.EffectiveScaStatus(s), text))
	fmt.Fprintf(b, "    %-*s%d\n", w, text.coverageScaManifests+":", s.Manifests)
	fmt.Fprintf(b, "    %-*s%d\n", w, text.coverageScaExtracted+":", s.DependenciesExtracted)
	fmt.Fprintf(b, "    %-*s%d\n", w, text.coverageScaDependencies+":", s.DependenciesQueried)
	if s.DependenciesUnresolved > 0 {
		fmt.Fprintf(b, "    %-*s%d\n", w, text.coverageScaUnresolved+":", s.DependenciesUnresolved)
	}
	if gap := s.DependenciesExtracted - s.DependenciesQueried - s.DependenciesUnresolved; gap > 0 {
		fmt.Fprintf(b, "    %-*s%d\n", w, text.coverageScaNotQueried+":", gap)
	}
	if list := sortedUniqueNonEmpty(s.UncoveredEcosystems); len(list) > 0 {
		fmt.Fprintf(b, "    %s\n", fmt.Sprintf(text.coverageScaUncoveredNoteFmt, joinSanitized(list, terminalSafe)))
	}
	if len(s.ManifestCoverage) == 0 && s.Manifests > 0 && totalBatches > 1 {
		fmt.Fprintf(b, "    %s\n", text.coverageScaLegacyAggregate)
	}

	d := ac.Diagnostics
	if d.CandidatesDropped > 0 || d.LineRangesAdjusted > 0 {
		fmt.Fprintf(b, "  %s\n", text.coverageDiagnosticsTitle)
		if d.CandidatesDropped > 0 {
			fmt.Fprintf(b, "    %s\n", fmt.Sprintf(text.coverageDroppedWarnFmt, d.CandidatesDropped))
		}
		if d.LineRangesAdjusted > 0 {
			fmt.Fprintf(b, "    %s\n", fmt.Sprintf(text.coverageRangeWarnFmt, d.LineRangesAdjusted))
		}
	}
}

// batchCoverageSummary renders completed/failed counts and, when failures are
// present, the distinct failure codes in deterministic order.
func batchCoverageSummary(c domain.Coverage, errs []domain.BatchFailure, text *reportCatalog) string {
	summary := fmt.Sprintf(text.batchCompletedFmt, c.CompletedBatches, c.TotalBatches)
	if c.FailedBatches == 0 {
		return fmt.Sprintf(text.batchZeroFailedFmt, summary)
	}
	seen := make(map[string]bool, len(errs))
	codes := make([]string, 0, len(errs))
	for _, e := range errs {
		code := strings.TrimSpace(terminalSafe(e.Code))
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		codes = append(codes, code)
	}
	if len(codes) == 0 {
		return fmt.Sprintf(text.batchFailedNoCodeFmt, summary, c.FailedBatches)
	}
	sort.Strings(codes)
	return fmt.Sprintf(text.batchFailedCodesFmt, summary, c.FailedBatches, strings.Join(codes, ", "))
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
