package cli

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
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
	writeContextOmitted(&b, plan.ContextOmitted)
	writeNotEvaluated(&b, result.NotEvaluated)
	writeSkipped(&b, mergeSkipped(result.Skipped, plan.Skipped))

	if _, err := io.WriteString(w, domain.SanitizeControl(b.String())); err != nil {
		return fmt.Errorf("write dry-run report: %w", err)
	}
	return nil
}

// writeBatches appends the batch summary followed by one block per batch.
// files= counts primary files (compatible with earlier output) and context=
// counts transversal context copies. Context copies are listed with a
// "context: true" label. Only paths, roles and sizes are printed.
func writeBatches(b *strings.Builder, plan domain.BatchPlan, maxPayloadChars int64) {
	batches := make([]domain.AnalysisBatch, len(plan.Batches))
	copy(batches, plan.Batches)
	sort.SliceStable(batches, func(i, j int) bool { return batches[i].Index < batches[j].Index })
	omittedByBatch := contextOmissionsByBatch(plan.ContextOmitted)

	fmt.Fprintf(b, "Batches: %d (budget: %d chars per batch, total chars: %d)\n",
		len(batches), maxPayloadChars, plan.TotalChars)
	for _, batch := range batches {
		total := batch.Total
		if total <= 0 {
			total = len(batches)
		}
		primary, context := splitBatchFiles(batch.Files)
		fmt.Fprintf(b, "Batch %d/%d: files=%d context=%d manifests=%d chars=%d/%d roles: %s\n",
			batch.Index, total, len(primary), len(context), len(batch.Manifests),
			batch.TotalChars, maxPayloadChars, formatRoles(primary))

		for _, file := range primary {
			fmt.Fprintf(b, "  %-12s %s\t%d bytes\n", roleLabel(file.Role), file.Path, file.SizeBytes)
		}
		for _, file := range context {
			fmt.Fprintf(b, "  %-12s %s\t%d bytes\tcontext: true\n", roleLabel(file.Role), file.Path, file.SizeBytes)
		}

		manifests := make([]domain.ManifestFile, len(batch.Manifests))
		copy(manifests, batch.Manifests)
		sort.SliceStable(manifests, func(i, j int) bool { return manifests[i].Path < manifests[j].Path })
		for _, manifest := range manifests {
			fmt.Fprintf(b, "  %-12s %s\t%d bytes\n", "manifest", manifest.Path, manifest.SizeBytes)
		}
		omitted := omittedByBatch[batch.Index]
		fmt.Fprintf(b, "  context omitted (budget): %d\n", len(omitted))
		for _, p := range omitted {
			fmt.Fprintf(b, "    %s\n", p)
		}
	}
}

// contextOmissionsByBatch maps each batch index to the sorted context paths
// omitted in that batch. It never mutates the plan.
func contextOmissionsByBatch(omitted []domain.ContextOmission) map[int][]string {
	byBatch := map[int][]string{}
	for _, entry := range omitted {
		for _, index := range entry.BatchIndexes {
			byBatch[index] = append(byBatch[index], entry.Path)
		}
	}
	for index := range byBatch {
		sort.Strings(byBatch[index])
		byBatch[index] = slices.Compact(byBatch[index])
	}
	return byBatch
}

// splitBatchFiles separates the primary files from the context copies of one
// batch, each sorted by path. The input slice is not modified.
func splitBatchFiles(files []domain.BatchFile) (primary, context []domain.BatchFile) {
	for _, file := range files {
		if file.Context {
			context = append(context, file)
		} else {
			primary = append(primary, file)
		}
	}
	byPath := func(a, b domain.BatchFile) int { return strings.Compare(a.Path, b.Path) }
	slices.SortStableFunc(primary, byPath)
	slices.SortStableFunc(context, byPath)
	return primary, context
}

// writeCoverage reports how much of the inventory made it into batches: primary
// files over the primary files in scope, distinct context paths, and manifests.
func writeCoverage(b *strings.Builder, result domain.ScanResult, plan domain.BatchPlan) {
	primaries := make(map[string]struct{})
	contexts := make(map[string]struct{})
	manifests := make(map[string]struct{})
	for _, batch := range plan.Batches {
		for _, file := range batch.Files {
			if file.Context {
				contexts[file.Path] = struct{}{}
			} else {
				primaries[file.Path] = struct{}{}
			}
		}
		for _, manifest := range batch.Manifests {
			manifests[manifest.Path] = struct{}{}
		}
	}
	inScope := 0
	for _, f := range result.Files {
		if !f.ContextOnly {
			inScope++
		}
	}
	fmt.Fprintf(b, "Coverage: primary files %d/%d in batches; context files %d distinct; manifests %d/%d attached\n",
		len(primaries), inScope, len(contexts), len(manifests), len(result.Manifests))
}

// writeContextOmitted lists context candidates left out by the context budget
// in at least one batch, with their omitted and included batch indexes. Only
// paths and indexes are printed; these are never primary files content.
func writeContextOmitted(b *strings.Builder, omitted []domain.ContextOmission) {
	entries := make([]domain.ContextOmission, len(omitted))
	copy(entries, omitted)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	fmt.Fprintf(b, "Context omitted from specific batches (budget): %d\n", len(entries))
	for _, entry := range entries {
		omittedBatches := formatBatchIndexes(entry.BatchIndexes)
		includedBatches := formatBatchIndexes(entry.IncludedBatchIndexes)
		if includedBatches == "" {
			fmt.Fprintf(b, "    %s: omitted in batches: %s; not included in any batch\n", entry.Path, omittedBatches)
			continue
		}
		fmt.Fprintf(b, "    %s: omitted in batches: %s; included in batches: %s\n", entry.Path, omittedBatches, includedBatches)
	}
}

// formatBatchIndexes formats sorted batch indexes as "1, 2, 5" and returns an
// empty string when none are present.
func formatBatchIndexes(indexes []int) string {
	if len(indexes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(indexes))
	for _, index := range indexes {
		parts = append(parts, strconv.Itoa(index))
	}
	return strings.Join(parts, ", ")
}

// writeNotEvaluated lists the curated infrastructure paths that were left out
// of the analysis by default, with their count. Only paths are printed.
func writeNotEvaluated(b *strings.Builder, notEvaluated []domain.SkippedFile) {
	paths := make([]string, 0, len(notEvaluated))
	for _, entry := range notEvaluated {
		paths = append(paths, entry.Path)
	}
	sort.Strings(paths)

	fmt.Fprintf(b, "Not evaluated (infrastructure and config not sent to analysis): %d\n", len(paths))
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
