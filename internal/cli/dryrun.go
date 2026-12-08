package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// renderDryRun writes the offline inventory of result to w. Only paths and
// sizes are printed for files and manifests, so source content and secrets
// never reach the output. Every list is sorted for deterministic output.
func renderDryRun(w io.Writer, result domain.ScanResult) error {
	var b strings.Builder

	b.WriteString("Dry run: no network requests were made.\n")
	fmt.Fprintf(&b, "Scope: %s\n", result.Scope)
	fmt.Fprintf(&b, "Stacks: %s\n", formatStacks(result.Stacks))

	files := make([]domain.SourceFile, len(result.Files))
	copy(files, result.Files)
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	fmt.Fprintf(&b, "Source files: %d\n", len(files))
	for _, file := range files {
		fmt.Fprintf(&b, "  %s\t%d bytes\n", file.Path, file.SizeBytes)
	}

	manifests := make([]domain.ManifestFile, len(result.Manifests))
	copy(manifests, result.Manifests)
	sort.SliceStable(manifests, func(i, j int) bool { return manifests[i].Path < manifests[j].Path })
	fmt.Fprintf(&b, "Manifests: %d\n", len(manifests))
	for _, manifest := range manifests {
		fmt.Fprintf(&b, "  %s\t%d bytes\n", manifest.Path, manifest.SizeBytes)
	}

	writeSkipped(&b, result.Skipped)

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write dry-run report: %w", err)
	}
	return nil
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
