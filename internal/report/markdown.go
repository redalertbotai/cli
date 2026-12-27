package report

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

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
	text *reportCatalog
}

func newMarkdownRenderer(opts RenderOptions) Renderer {
	return markdownRenderer{opts: opts, text: catalogFor(opts.Lang)}
}

// Render writes the full Markdown document. The document is built in memory
// and written once, so a failed write never leaves a partial buffer behind.
func (m markdownRenderer) Render(w io.Writer, r domain.ConsolidatedReport) error {
	r = redactReport(r, m.opts.Redactor)
	var b strings.Builder

	writeMarkdownHeader(&b, r.Metadata, m.opts, m.text)
	writeMarkdownExecutiveSummary(&b, r, m.text)
	writeMarkdownSCA(&b, r, m.text)
	writeMarkdownFindings(&b, r.Findings, m.text)
	writeMarkdownCoverage(&b, r.Coverage, r.Errors, r.AnalysisCoverage, m.text)

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write markdown report: %w", err)
	}
	return nil
}

func writeMarkdownHeader(b *strings.Builder, m domain.ReportMetadata, opts RenderOptions, text *reportCatalog) {
	b.WriteString(text.markdownTitle + "\n\n")
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownDate, opts.GeneratedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownScope, inlineOrDash(m.Scope))
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownBranch, inlineOrDash(m.Branch))
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownCommitSHA, inlineOrDash(m.CommitSHA))
	writeMarkdownWorktree(b, m, text)

	stacks := make([]string, 0, len(m.Stacks))
	for _, s := range m.Stacks {
		if e := escapeMDInline(s); e != "" {
			stacks = append(stacks, e)
		}
	}
	if len(stacks) == 0 {
		fmt.Fprintf(b, "- **%s:** %s\n", text.markdownStacks, text.markdownNoneDetected)
	} else {
		fmt.Fprintf(b, "- **%s:** %s\n", text.markdownStacks, strings.Join(stacks, ", "))
	}
	if v := escapeMDInline(opts.Version); v != "" {
		fmt.Fprintf(b, "- **%s:** redalert v%s\n", text.markdownGenerator, v)
	}
	b.WriteString("\n")
}

// writeMarkdownWorktree renders the normalized working tree state right after
// the commit SHA. A dirty tree lists the changed/untracked paths (capped like
// skipped paths); an unknown state carries a localized note while keeping the
// "unknown" token. Only paths and state are written, never content.
func writeMarkdownWorktree(b *strings.Builder, m domain.ReportMetadata, text *reportCatalog) {
	wt := normalizedWorktreeMeta(m)
	state := escapeMDInline(string(wt.State))
	switch wt.State {
	case domain.WorktreeDirty:
		fmt.Fprintf(b, "- **%s:** %s (%s)\n", text.worktreeLabel, state, fmt.Sprintf(text.worktreeFilesFmt, len(wt.Files)))
		shown, more := capPaths(wt.Files)
		for _, p := range shown {
			fmt.Fprintf(b, "  - %s\n", inlineOrDash(p))
		}
		if more > 0 {
			b.WriteString("  - " + fmt.Sprintf(text.skippedMoreFmt, more) + "\n")
		}
	case domain.WorktreeUnknown:
		fmt.Fprintf(b, "- **%s:** %s (%s)\n", text.worktreeLabel, state, escapeMDInline(text.worktreeUnknownNote))
	default:
		fmt.Fprintf(b, "- **%s:** %s\n", text.worktreeLabel, state)
	}
}

func writeMarkdownExecutiveSummary(b *strings.Builder, r domain.ConsolidatedReport, text *reportCatalog) {
	s := r.Summary
	fmt.Fprintf(b, "## %s\n\n", text.markdownSummary)
	fmt.Fprintf(b, "| %s | %s |\n", text.markdownSeverityHeader, text.markdownCountHeader)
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
	fmt.Fprintf(b, "| **%s** | **%d** |\n\n", text.markdownTotalLabel, s.Total)
	fmt.Fprintf(b, "**%s:** %s\n\n", text.markdownHighestLabel, s.HighestSeverity.String())
	fmt.Fprintf(b, "**%s:** %s\n\n", text.markdownPostureLabel, postureText(r, text))
}

// postureText summarizes the risk level and flags incomplete analyses.
func postureText(r domain.ConsolidatedReport, text *reportCatalog) string {
	var body string
	switch {
	case r.Summary.Total == 0:
		body = text.postureNoFindings
	case r.Summary.HighestSeverity == domain.SeverityCritical:
		body = text.postureCritical
	case r.Summary.HighestSeverity == domain.SeverityHigh:
		body = text.postureHigh
	case r.Summary.HighestSeverity == domain.SeverityMedium:
		body = text.postureMedium
	case r.Summary.HighestSeverity == domain.SeverityLow:
		body = text.postureLow
	default:
		body = text.postureUnknown
	}
	if r.Coverage.FailedBatches > 0 {
		body += fmt.Sprintf(text.postureIncompleteFmt, r.Coverage.FailedBatches)
	}
	return body
}

func writeMarkdownSCA(b *strings.Builder, r domain.ConsolidatedReport, text *reportCatalog) {
	fmt.Fprintf(b, "## %s\n\n", text.markdownSCA)
	deps := r.Dependencies
	if len(deps) == 0 {
		b.WriteString(scaEmptyMessage(r.AnalysisCoverage, text) + "\n\n")
		return
	}
	b.WriteString(text.markdownSCAHeader + "\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, d := range deps {
		fixed := escapeMDInline(d.FixedVersion)
		if fixed == "" {
			fixed = text.noFixAvailable
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s |\n",
			inlineOrDash(d.Manifest),
			inlineOrDash(d.PackageName),
			inlineOrDash(d.InstalledVersion),
			fixed,
			inlineOrDash(d.CveID),
			d.Severity.String(),
			inlineOrDash(d.Ecosystem),
		)
	}
	b.WriteString("\n")

	// Descriptions follow the table so the table rows stay contiguous.
	for _, d := range deps {
		desc := escapeMD(d.Description)
		if desc == "" {
			continue
		}
		fmt.Fprintf(b, "**%s** (%s):\n\n%s\n\n", inlineOrDash(d.CveID), inlineOrDash(d.PackageName), desc)
	}
}

// scaEmptyMessage returns the Markdown SCA text shown when no dependency
// vulnerabilities exist. It never claims "no vulnerabilities" for ecosystems the
// engine did not evaluate, and falls back to the generic text when coverage is absent.
func scaEmptyMessage(c *domain.AnalysisCoverage, text *reportCatalog) string {
	if c == nil {
		return text.markdownNoDeps
	}
	return scaCoverageMessage(c.Sca, text, escapeMDInline)
}

// scaCoverageMessage maps the effective SCA status and ecosystem coverage to a
// message. It never returns a conclusive "no vulnerabilities" claim for an
// effective degraded state: degraded combines the unresolved, not-queried and
// uncovered phrases that apply (or falls back to the generic degraded text).
// The sanitize function is renderer-specific (Markdown or terminal) and is
// applied to every engine-provided value that is interpolated.
func scaCoverageMessage(s domain.ScaCoverage, text *reportCatalog, sanitize func(string) string) string {
	switch domain.EffectiveScaStatus(s) {
	case domain.ScaStatusDegraded:
		return degradedScaMessage(s, text, sanitize)
	case domain.ScaStatusDisabled:
		return fmt.Sprintf(text.scaStatusDisabledText, sanitize(s.Status))
	case domain.ScaStatusSkipped:
		return fmt.Sprintf(text.scaStatusSkippedText, sanitize(s.Status))
	case domain.ScaStatusOK:
		// A reported ok status is conclusive for the covered ecosystems below.
	default:
		// A coverage block without a known SCA status (for example a batch that
		// reported knowledge coverage only) must never imply absence of findings.
		return text.scaStatusUnknownText
	}
	if list := sortedUniqueNonEmpty(s.UncoveredEcosystems); len(list) > 0 {
		return fmt.Sprintf(text.scaUncoveredFmt, joinSanitized(list, sanitize))
	}
	covered := text.coverageNone
	if list := sortedUniqueNonEmpty(s.CoveredEcosystems); len(list) > 0 {
		covered = joinSanitized(list, sanitize)
	}
	return fmt.Sprintf(text.scaNoVulnsCoveredFmt, covered)
}

// degradedScaMessage builds the message for an effective degraded SCA state. It
// combines the unresolved, not-queried and uncovered phrases that apply; when
// none applies it falls back to the generic degraded text. It never returns the
// conclusive "no vulnerabilities" message.
func degradedScaMessage(s domain.ScaCoverage, text *reportCatalog, sanitize func(string) string) string {
	var phrases []string
	if s.DependenciesUnresolved > 0 {
		phrases = append(phrases, fmt.Sprintf(text.scaStatusDegradedUnresolved, s.DependenciesUnresolved))
	}
	if gap := s.DependenciesExtracted - s.DependenciesQueried - s.DependenciesUnresolved; gap > 0 {
		phrases = append(phrases, fmt.Sprintf(text.scaStatusDegradedNotQueried, gap))
	}
	if list := sortedUniqueNonEmpty(s.UncoveredEcosystems); len(list) > 0 {
		phrases = append(phrases, fmt.Sprintf(text.scaUncoveredFmt, joinSanitized(list, sanitize)))
	}
	if len(phrases) == 0 {
		return fmt.Sprintf(text.scaStatusDegradedText, sanitize(s.Status))
	}
	sentence := strings.Join(phrases, "; ")
	if !strings.HasSuffix(sentence, ".") {
		sentence += "."
	}
	return strings.ToUpper(sentence[:1]) + sentence[1:]
}

// joinSanitized applies sanitize to each value and joins them with ", ".
func joinSanitized(values []string, sanitize func(string) string) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, sanitize(v))
	}
	return strings.Join(out, ", ")
}

// sortedUniqueNonEmpty returns the sorted, de-duplicated, non-empty values of in.
func sortedUniqueNonEmpty(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// skippedReasonCap is the maximum number of paths listed per reason in the
// human-readable outputs. The JSON contract keeps the complete list.
const skippedReasonCap = 10

// capPaths returns at most skippedReasonCap paths and the count of omitted ones.
func capPaths(paths []string) ([]string, int) {
	if len(paths) <= skippedReasonCap {
		return paths, 0
	}
	return paths[:skippedReasonCap], len(paths) - skippedReasonCap
}

func writeMarkdownFindings(b *strings.Builder, findings []domain.Finding, text *reportCatalog) {
	fmt.Fprintf(b, "## %s\n\n", text.markdownFindings)
	if len(findings) == 0 {
		b.WriteString(text.markdownNoFindings + "\n\n")
		return
	}
	for _, f := range findings {
		writeMarkdownFinding(b, f, text)
	}
}

func writeMarkdownFinding(b *strings.Builder, f domain.Finding, text *reportCatalog) {
	title := escapeMDInline(f.Title)
	if title == "" {
		title = text.untitledFinding
	}
	heading := fmt.Sprintf("### [%s] %s", f.Severity.String(), title)
	if cat := escapeMDInline(f.Category); cat != "" {
		heading += " (" + cat + ")"
	}
	b.WriteString(heading + "\n\n")
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownLocation, markdownLocation(f, text))
	if f.Occurrences > 1 {
		fmt.Fprintf(b, "- **%s:** %d\n", text.markdownOccurrences, f.Occurrences)
	}
	b.WriteString("\n")

	writeMarkdownSection(b, text.markdownAnalysis, f.Description, text)
	writeMarkdownSection(b, text.markdownImpact, f.Impact, text)
	writeMarkdownSection(b, text.markdownRemediation, f.Recommendation, text)
}

// markdownLocation renders the finding position as Markdown inline text.
func markdownLocation(f domain.Finding, text *reportCatalog) string {
	file := escapeMDInline(f.File)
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

// writeMarkdownSection writes a bold label followed by its escaped paragraph
// text. Empty fields keep the section visible with an explicit placeholder.
func writeMarkdownSection(b *strings.Builder, label, text string, catalog *reportCatalog) {
	body := escapeMD(text)
	if body == "" {
		body = catalog.notProvided
	}
	fmt.Fprintf(b, "**%s**\n\n%s\n\n", label, body)
}

func writeMarkdownCoverage(b *strings.Builder, c domain.Coverage, errs []domain.BatchFailure, ac *domain.AnalysisCoverage, text *reportCatalog) {
	fmt.Fprintf(b, "## %s\n\n", text.markdownCoverage)
	inScope, analyzed := coverageFileCounts(c)
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageInScope, inScope)
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageAnalyzed, analyzed)
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageContextFiles, c.ContextFiles)
	fmt.Fprintf(b, "- **%s:** %d\n", text.markdownManifests, analysisManifestCount(c, ac))
	fmt.Fprintf(b, "- **%s:** %s\n", text.markdownBatches, batchCoverageSummary(c, errs, text))
	fmt.Fprintf(b, "- **%s:** %d\n\n", text.markdownSkipped, len(c.Skipped))

	fmt.Fprintf(b, "### %s\n\n", text.markdownSkippedTitle)
	if len(c.Skipped) == 0 {
		b.WriteString(text.markdownNoSkipped + "\n\n")
	} else {
		writeMarkdownSkippedGroups(b, c.Skipped, text)
		writeMarkdownUninspectedWarning(b, c.Skipped, text)
	}

	writeMarkdownNotEvaluated(b, c.NotEvaluated, text)
	writeMarkdownFailedBatchFiles(b, c.FailedBatchFiles, text)
	writeMarkdownContextOmitted(b, c.ContextOmitted, text)

	if len(errs) > 0 {
		fmt.Fprintf(b, "### %s\n\n", text.markdownFailures)
		for _, e := range errs {
			fmt.Fprintf(b, "- %s %d [%s]: %s\n", text.markdownBatchPrefix, e.BatchIndex, inlineOrDash(e.Code), escapeMDInline(e.Message))
		}
		b.WriteString("\n")
	}

	if ac != nil {
		writeMarkdownAnalysisCoverage(b, ac, c.TotalBatches, text)
	}
}

// writeMarkdownUninspectedWarning declares that ignored or sensitive files were
// skipped without inspection and may contain secrets. It is emitted after the
// skipped groups and never reads or prints any file content.
func writeMarkdownUninspectedWarning(b *strings.Builder, skipped []domain.SkippedFile, text *reportCatalog) {
	if count, _, _ := uninspectedSkipped(skipped); count > 0 {
		b.WriteString(text.coverageUninspectedWarningFmt + "\n\n")
	}
}

// writeMarkdownNotEvaluated renders infrastructure paths left unevaluated,
// grouped by reason with the same per-reason cap as skipped files.
func writeMarkdownNotEvaluated(b *strings.Builder, notEvaluated []domain.SkippedFile, text *reportCatalog) {
	fmt.Fprintf(b, "### %s\n\n", text.coverageNotEvaluatedTitle)
	if len(notEvaluated) == 0 {
		b.WriteString(text.coverageNotEvaluatedNone + "\n\n")
		return
	}
	fmt.Fprintf(b, "**%s:** %d\n\n", text.coverageNotEvaluatedCount, len(notEvaluated))
	writeMarkdownSkippedGroups(b, notEvaluated, text)
}

// writeMarkdownFailedBatchFiles lists primary files whose batch failed, capped like skipped paths.
func writeMarkdownFailedBatchFiles(b *strings.Builder, paths []string, text *reportCatalog) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(b, "### %s\n\n", text.coverageFailedTitle)
	fmt.Fprintf(b, "**%s:** %d\n\n", text.coverageFailedCount, len(paths))
	shown, more := capPaths(paths)
	for _, p := range shown {
		fmt.Fprintf(b, "- %s\n", inlineOrDash(p))
	}
	if more > 0 {
		b.WriteString("- " + fmt.Sprintf(text.skippedMoreFmt, more) + "\n")
	}
	b.WriteString("\n")
}

// writeMarkdownContextOmitted lists context candidates omitted in at least one
// eligible batch, showing the omitted and included batch indexes per path.
func writeMarkdownContextOmitted(b *strings.Builder, omitted []domain.ContextOmission, text *reportCatalog) {
	if len(omitted) == 0 {
		return
	}
	entries := sortedContextOmissions(omitted)
	fmt.Fprintf(b, "### %s\n\n", text.coverageContextOmitTitle)
	fmt.Fprintf(b, "**%s:** %d\n\n", text.coverageContextOmitCount, len(entries))
	limit := len(entries)
	more := 0
	if limit > skippedReasonCap {
		limit = skippedReasonCap
		more = len(entries) - limit
	}
	for _, entry := range entries[:limit] {
		fmt.Fprintf(b, "- %s: %s\n", inlineOrDash(entry.Path), contextOmissionPhrase(entry, text))
	}
	if more > 0 {
		b.WriteString("- " + fmt.Sprintf(text.skippedMoreFmt, more) + "\n")
	}
	b.WriteString("\n")
}

// sortedContextOmissions returns a copy of entries sorted by path.
func sortedContextOmissions(in []domain.ContextOmission) []domain.ContextOmission {
	out := make([]domain.ContextOmission, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// contextOmissionPhrase formats the omitted/included batch sentence for one entry.
func contextOmissionPhrase(entry domain.ContextOmission, text *reportCatalog) string {
	omitted := formatBatchNumbers(entry.BatchIndexes)
	included := formatBatchNumbers(entry.IncludedBatchIndexes)
	if included == "" {
		return fmt.Sprintf(text.coverageContextOmittedOnlyFmt, omitted)
	}
	return fmt.Sprintf(text.coverageContextOmittedIncludedFmt, omitted, included)
}

// formatBatchNumbers formats sorted batch indexes as "1, 2, 5"; empty returns "".
func formatBatchNumbers(indexes []int) string {
	if len(indexes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(indexes))
	for _, index := range indexes {
		parts = append(parts, strconv.Itoa(index))
	}
	return strings.Join(parts, ", ")
}

// writeMarkdownSkippedGroups lists files grouped by reason, capping each group
// at skippedReasonCap paths followed by an "... and N more" line.
func writeMarkdownSkippedGroups(b *strings.Builder, files []domain.SkippedFile, text *reportCatalog) {
	for _, group := range groupSkipped(files) {
		shown, more := capPaths(group.paths)
		fmt.Fprintf(b, "**%s** (%d):\n\n", inlineOrDash(group.reason), len(group.paths))
		for _, p := range shown {
			fmt.Fprintf(b, "- %s\n", inlineOrDash(p))
		}
		if more > 0 {
			b.WriteString("- " + fmt.Sprintf(text.skippedMoreFmt, more) + "\n")
		}
		b.WriteString("\n")
	}
}

// writeMarkdownAnalysisCoverage renders the engine coverage block: SCA status,
// manifest/dependency counters and diagnostics. Engine knowledge telemetry is
// intentionally omitted from the report and kept only in --verbose diagnostics.
// Only counts and states are written, never content. totalBatches comes from the
// scan coverage and drives the legacy aggregation note.
func writeMarkdownAnalysisCoverage(b *strings.Builder, ac *domain.AnalysisCoverage, totalBatches int, text *reportCatalog) {
	s := ac.Sca
	fmt.Fprintf(b, "### %s\n\n", text.coverageScaTitle)
	fmt.Fprintf(b, "- **%s:** %s\n", text.coverageScaStatus, scaStatusLabel(domain.EffectiveScaStatus(s), text))
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageScaManifests, s.Manifests)
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageScaExtracted, s.DependenciesExtracted)
	fmt.Fprintf(b, "- **%s:** %d\n", text.coverageScaDependencies, s.DependenciesQueried)
	if s.DependenciesUnresolved > 0 {
		fmt.Fprintf(b, "- **%s:** %d\n", text.coverageScaUnresolved, s.DependenciesUnresolved)
	}
	if gap := s.DependenciesExtracted - s.DependenciesQueried - s.DependenciesUnresolved; gap > 0 {
		fmt.Fprintf(b, "- **%s:** %d\n", text.coverageScaNotQueried, gap)
	}
	b.WriteString("\n")
	if list := sortedUniqueNonEmpty(s.UncoveredEcosystems); len(list) > 0 {
		fmt.Fprintf(b, "%s\n\n", fmt.Sprintf(text.coverageScaUncoveredNoteFmt, joinSanitized(list, escapeMDInline)))
	}
	if len(s.ManifestCoverage) == 0 && s.Manifests > 0 && totalBatches > 1 {
		b.WriteString(text.coverageScaLegacyAggregate + "\n\n")
	}

	d := ac.Diagnostics
	if d.CandidatesDropped > 0 || d.LineRangesAdjusted > 0 {
		fmt.Fprintf(b, "### %s\n\n", text.coverageDiagnosticsTitle)
		if d.CandidatesDropped > 0 {
			b.WriteString(fmt.Sprintf(text.coverageDroppedWarnFmt, d.CandidatesDropped) + "\n\n")
		}
		if d.LineRangesAdjusted > 0 {
			b.WriteString(fmt.Sprintf(text.coverageRangeWarnFmt, d.LineRangesAdjusted) + "\n\n")
		}
	}
}

// scaStatusLabel maps an (already effective) engine SCA status onto the
// user-facing label shown in the report: Completed, Partial or Unavailable.
// Callers pass domain.EffectiveScaStatus(s) so a reported "ok" that left
// dependencies unresolved/not queried or observed an uncovered ecosystem is
// rendered as Partial. Unknown and empty statuses are reported as Unavailable
// rather than implying a conclusion.
func scaStatusLabel(status string, text *reportCatalog) string {
	switch status {
	case domain.ScaStatusOK:
		return text.coverageScaStatusDone
	case domain.ScaStatusDegraded:
		return text.coverageScaStatusPartial
	default:
		return text.coverageScaStatusUnavailable
	}
}

// analysisManifestCount aligns the coverage manifest count with the SCA block.
// When engine coverage is present, sca.manifests is authoritative; otherwise the
// scanner's own count is used so legacy reports keep their numeric value.
func analysisManifestCount(c domain.Coverage, ac *domain.AnalysisCoverage) int {
	if ac != nil {
		return ac.Sca.Manifests
	}
	return c.ManifestsScanned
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
	s = neutralizeFences(domain.SanitizeControl(redactText(s)))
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
	if strings.HasPrefix(line, "**") {
		return line
	}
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
	s = neutralizeFences(domain.SanitizeControl(redactText(s)))
	s = strings.Join(strings.Fields(s), " ")
	// Preserve bold-emphasis markers (**text**) instead of escaping each star.
	const placeholder = "\x00BOLD\x00"
	s = strings.ReplaceAll(s, "**", placeholder)
	s = mdInlineReplacer.Replace(s)
	return strings.ReplaceAll(s, placeholder, "**")
}

// inlineOrDash returns the escaped inline value, or "-" when it is empty.
func inlineOrDash(s string) string {
	if e := escapeMDInline(s); e != "" {
		return e
	}
	return "-"
}
