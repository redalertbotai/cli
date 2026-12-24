package cli

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// renderDryRun writes the offline batch plan of a scan to w. Only paths, roles,
// languages and sizes are printed; source content and secrets never reach the
// output. Batches are ordered by Index and every list is sorted, so the output
// is deterministic for the same inputs.
func renderDryRun(w io.Writer, result domain.ScanResult, plan domain.BatchPlan, maxPayloadChars int64) error {
	var b strings.Builder

	b.WriteString("Dry run: no network requests were made.\n")
	fmt.Fprintf(&b, "Scope: %s\n", result.Scope)
	fmt.Fprintf(&b, "Stacks: %s\n", formatStacks(result.Stacks))
	writeBatches(&b, plan, maxPayloadChars)
	writeCoverage(&b, result, plan)
	writeNotEvaluated(&b, result.NotEvaluated)
	writeSkipped(&b, mergeSkipped(result.Skipped, plan.Skipped))

	if _, err := io.WriteString(w, domain.SanitizeControl(b.String())); err != nil {
		return fmt.Errorf("write dry-run report: %w", err)
	}
	return nil
}

// writeBatches appends the batch summary followed by one block per batch.
func writeBatches(b *strings.Builder, plan domain.BatchPlan, maxPayloadChars int64) {
	batches := make([]domain.AnalysisBatch, len(plan.Batches))
	copy(batches, plan.Batches)
	sort.SliceStable(batches, func(i, j int) bool { return batches[i].Index < batches[j].Index })

	fmt.Fprintf(b, "Batches: %d (budget: %d chars per batch, total chars: %d)\n",
		len(batches), maxPayloadChars, plan.TotalChars)
	for _, batch := range batches {
		total := batch.Total
		if total <= 0 {
			total = len(batches)
		}
		fmt.Fprintf(b, "Batch %d/%d: files=%d manifests=%d chars=%d/%d roles: %s\n",
			batch.Index, total, len(batch.Files), len(batch.Manifests),
			batch.TotalChars, maxPayloadChars, formatRoles(batch.Files))

		files := make([]domain.BatchFile, len(batch.Files))
		copy(files, batch.Files)
		sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		for _, file := range files {
			fmt.Fprintf(b, "  %-12s %s\t%d bytes\n", roleLabel(file.Role), file.Path, file.SizeBytes)
		}

		manifests := make([]domain.ManifestFile, len(batch.Manifests))
		copy(manifests, batch.Manifests)
		sort.SliceStable(manifests, func(i, j int) bool { return manifests[i].Path < manifests[j].Path })
		for _, manifest := range manifests {
			fmt.Fprintf(b, "  %-12s %s\t%d bytes\n", "manifest", manifest.Path, manifest.SizeBytes)
		}
	}
}

// writeCoverage reports how much of the scanned inventory made it into batches.
func writeCoverage(b *strings.Builder, result domain.ScanResult, plan domain.BatchPlan) {
	files := make(map[string]struct{})
	manifests := make(map[string]struct{})
	for _, batch := range plan.Batches {
		for _, file := range batch.Files {
			files[file.Path] = struct{}{}
		}
		for _, manifest := range batch.Manifests {
			manifests[manifest.Path] = struct{}{}
		}
	}
	fmt.Fprintf(b, "Coverage: source files %d/%d in batches; manifests %d/%d attached\n",
		len(files), len(result.Files), len(manifests), len(result.Manifests))
}

// writeNotEvaluated lists the curated infrastructure paths that were left out
// of the analysis by default, with their count. Only paths are printed.
func writeNotEvaluated(b *strings.Builder, notEvaluated []domain.SkippedFile) {
	paths := make([]string, 0, len(notEvaluated))
	for _, entry := range notEvaluated {
		paths = append(paths, entry.Path)
	}
	sort.Strings(paths)

	fmt.Fprintf(b, "Not evaluated (infrastructure, use --include-infra to analyze): %d\n", len(paths))
	for _, p := range paths {
		fmt.Fprintf(b, "    %s\n", p)
	}
}

// mergeSkipped combines scanner and slicer skip entries, removing duplicates
// by Path and Reason, and sorts the result by Path then Reason. It always
// returns a non-nil slice. It is shared by the dry-run report and the coverage
// derivation of online scans.
func mergeSkipped(scanned, planned []domain.SkippedFile) []domain.SkippedFile {
	seen := make(map[domain.SkippedFile]struct{}, len(scanned)+len(planned))
	merged := make([]domain.SkippedFile, 0, len(scanned)+len(planned))
	for _, group := range [][]domain.SkippedFile{scanned, planned} {
		for _, entry := range group {
			key := domain.SkippedFile{Path: entry.Path, Reason: entry.Reason}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			merged = append(merged, key)
		}
	}
	slices.SortFunc(merged, func(a, b domain.SkippedFile) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})
	return merged
}

// formatRoles returns the role counts of files, ordered by role precedence and
// then by name, for example "entrypoint=1 service=2".
func formatRoles(files []domain.BatchFile) string {
	counts := make(map[string]int)
	for _, file := range files {
		counts[roleLabel(file.Role)]++
	}
	if len(counts) == 0 {
		return "none"
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	sort.SliceStable(names, func(i, j int) bool {
		return domain.CompareRoles(domain.FileRole(names[i]), domain.FileRole(names[j])) < 0
	})
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[name]))
	}
	return strings.Join(parts, " ")
}

// roleLabel returns the role name, or "unknown" when the role is empty.
func roleLabel(role domain.FileRole) string {
	if role == "" {
		return "unknown"
	}
	return string(role)
}

// formatStacks returns the sorted stack names joined by commas, or "none".
func formatStacks(stacks []domain.Stack) string {
	if len(stacks) == 0 {
		return "none"
	}
	names := make([]string, 0, len(stacks))
	for _, stack := range stacks {
		names = append(names, string(stack))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// writeSkipped appends the skipped entries grouped by reason. Reasons and the
// paths within each reason are sorted.
func writeSkipped(b *strings.Builder, skipped []domain.SkippedFile) {
	groups := make(map[string][]string)
	for _, entry := range skipped {
		groups[entry.Reason] = append(groups[entry.Reason], entry.Path)
	}
	reasons := make([]string, 0, len(groups))
	for reason := range groups {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)

	fmt.Fprintf(b, "Skipped files: %d\n", len(skipped))
	for _, reason := range reasons {
		paths := groups[reason]
		sort.Strings(paths)
		fmt.Fprintf(b, "  %s (%d)\n", reason, len(paths))
		for _, p := range paths {
			fmt.Fprintf(b, "    %s\n", p)
		}
	}
}
