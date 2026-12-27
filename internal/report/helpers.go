package report

import "github.com/redalertbotai/cli/internal/domain"

// normalizedWorktreeMeta returns a normalized worktree status from the report
// metadata. An empty or invalid state becomes "unknown", files are kept only
// (sorted, de-duplicated) when the state is "dirty", and the file slice is
// never nil so renderers and the JSON contract always see an array. Only
// counts and paths are derived; no source content is ever read.
func normalizedWorktreeMeta(meta domain.ReportMetadata) domain.WorktreeStatus {
	return domain.NormalizeWorktreeStatus(domain.WorktreeStatus{
		State: meta.Worktree,
		Files: meta.WorktreeFiles,
	})
}

// uninspectedSkipped counts skipped files that were never inspected (ignored or
// sensitive). Those files are excluded before any read, so reporting the count
// warns that they may contain secrets without exposing any content. The two
// booleans report which reasons are present for callers that need the detail.
func uninspectedSkipped(skipped []domain.SkippedFile) (count int, ignored bool, sensitive bool) {
	for _, s := range skipped {
		switch s.Reason {
		case domain.SkipReasonIgnored:
			ignored = true
			count++
		case domain.SkipReasonSensitive:
			sensitive = true
			count++
		}
	}
	return count, ignored, sensitive
}
