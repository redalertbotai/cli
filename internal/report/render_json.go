package report

import (
	"sort"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// buildJSONReport maps a (already redacted) domain report onto the JSON contract.
// It never returns nil slices: empty collections are make([]T, 0, 0).
func buildJSONReport(r domain.ConsolidatedReport, opts RenderOptions) jsonReport {
	stacks := make([]string, 0, len(r.Metadata.Stacks))
	stacks = append(stacks, r.Metadata.Stacks...)

	deps := make([]jsonDependency, 0, len(r.Dependencies))
	for _, d := range r.Dependencies {
		deps = append(deps, jsonDependency{
			Manifest:         d.Manifest,
			PackageName:      d.PackageName,
			InstalledVersion: d.InstalledVersion,
			FixedVersion:     d.FixedVersion,
			CveID:            d.CveID,
			Severity:         d.Severity.String(),
			Summary:          d.Description,
			Ecosystem:        d.Ecosystem,
		})
	}

	findings := make([]jsonFinding, 0, len(r.Findings))
	for _, f := range r.Findings {
		findings = append(findings, jsonFinding{
			Fingerprint:    f.Fingerprint,
			Severity:       f.Severity.String(),
			Category:       f.Category,
			Title:          f.Title,
			File:           f.File,
			StartLine:      f.StartLine,
			EndLine:        f.EndLine,
			Description:    f.Description,
			Impact:         f.Impact,
			Recommendation: f.Recommendation,
			Occurrences:    f.Occurrences,
		})
	}

	skipped := make([]jsonSkipped, 0, len(r.Coverage.Skipped))
	for _, s := range r.Coverage.Skipped {
		skipped = append(skipped, jsonSkipped{Path: s.Path, Reason: s.Reason})
	}

	notEvaluated := make([]jsonSkipped, 0, len(r.Coverage.NotEvaluated))
	for _, s := range r.Coverage.NotEvaluated {
		notEvaluated = append(notEvaluated, jsonSkipped{Path: s.Path, Reason: s.Reason})
	}

	contextOmitted := make([]jsonContextOmission, 0, len(r.Coverage.ContextOmitted))
	for _, s := range r.Coverage.ContextOmitted {
		contextOmitted = append(contextOmitted, jsonContextOmission{
			Path:                 s.Path,
			Reason:               s.Reason,
			BatchIndexes:         nonNilInts(s.BatchIndexes),
			IncludedBatchIndexes: nonNilInts(s.IncludedBatchIndexes),
		})
	}

	inScope, analyzed := coverageFileCounts(r.Coverage)

	errs := make([]jsonError, 0, len(r.Errors))
	for _, e := range r.Errors {
		errs = append(errs, jsonError{
			BatchIndex:   e.BatchIndex,
			AnalysisUUID: e.AnalysisUUID,
			Code:         e.Code,
			Message:      e.Message,
		})
	}

	wt := normalizedWorktreeMeta(r.Metadata)
	uninspected, _, _ := uninspectedSkipped(r.Coverage.Skipped)

	return jsonReport{
		SchemaVersion:    jsonSchemaVersion,
		AnalysisCoverage: buildJSONAnalysisCoverage(r.AnalysisCoverage),
		GeneratedAt:      opts.GeneratedAt.UTC().Format(time.RFC3339),
		Metadata: jsonMetadata{
			Scope:         r.Metadata.Scope,
			Branch:        r.Metadata.Branch,
			CommitSHA:     r.Metadata.CommitSHA,
			Stacks:        stacks,
			Worktree:      string(wt.State),
			WorktreeFiles: nonNilStrings(wt.Files),
			DurationMs:    r.Metadata.Duration.Milliseconds(),
		},
		Summary: jsonSummary{
			Critical:        r.Summary.Critical,
			High:            r.Summary.High,
			Medium:          r.Summary.Medium,
			Low:             r.Summary.Low,
			Total:           r.Summary.Total,
			HighestSeverity: r.Summary.HighestSeverity.String(),
		},
		Dependencies: deps,
		Findings:     findings,
		Coverage: jsonCoverage{
			FilesScanned:        analyzed,
			FilesInScope:        inScope,
			FilesAnalyzed:       analyzed,
			ManifestsScanned:    r.Coverage.ManifestsScanned,
			BatchesTotal:        r.Coverage.TotalBatches,
			BatchesCompleted:    r.Coverage.CompletedBatches,
			BatchesFailed:       r.Coverage.FailedBatches,
			BatchesExecuted:     r.Coverage.CompletedBatches,
			FailedBatchFiles:    nonNilStrings(r.Coverage.FailedBatchFiles),
			ContextFiles:        r.Coverage.ContextFiles,
			Skipped:             skipped,
			NotEvaluated:        notEvaluated,
			ContextOmitted:      contextOmitted,
			IgnoredNotInspected: uninspected > 0,
		},
		Errors: errs,
	}
}

// buildJSONAnalysisCoverage maps the engine coverage block onto its JSON
// contract. It returns nil when coverage is absent so the key is omitted, and
// every list it emits is non-nil.
func buildJSONAnalysisCoverage(c *domain.AnalysisCoverage) *jsonAnalysisCoverage {
	if c == nil {
		return nil
	}
	return &jsonAnalysisCoverage{
		Knowledge: jsonKnowledgeCoverage{
			Enabled:           c.Knowledge.Enabled,
			Degraded:          c.Knowledge.Degraded,
			Queries:           c.Knowledge.Queries,
			Chunks:            c.Knowledge.Chunks,
			SurfaceCategories: nonNilStrings(c.Knowledge.SurfaceCategories),
			Checklists: jsonChecklistCoverage{
				Contexts:   c.Knowledge.Checklists.Contexts,
				StackItems: c.Knowledge.Checklists.StackItems,
				StackIDs:   nonNilStrings(c.Knowledge.Checklists.StackIDs),
			},
		},
		Sca: jsonScaCoverage{
			Status:                 domain.EffectiveScaStatus(c.Sca),
			Manifests:              c.Sca.Manifests,
			DependenciesExtracted:  c.Sca.DependenciesExtracted,
			DependenciesQueried:    c.Sca.DependenciesQueried,
			DependenciesUnresolved: c.Sca.DependenciesUnresolved,
			ManifestCoverage:       jsonManifestCoverageList(c.Sca.ManifestCoverage),
			AdvisoryDBIngestedAt:   c.Sca.AdvisoryDBIngestedAt,
			CoveredEcosystems:      nonNilStrings(c.Sca.CoveredEcosystems),
			ObservedEcosystems:     nonNilStrings(c.Sca.ObservedEcosystems),
			UncoveredEcosystems:    nonNilStrings(c.Sca.UncoveredEcosystems),
		},
		Diagnostics: jsonDiagnostics{
			CandidatesParsed:   c.Diagnostics.CandidatesParsed,
			CandidatesDropped:  c.Diagnostics.CandidatesDropped,
			LineRangesAdjusted: c.Diagnostics.LineRangesAdjusted,
		},
	}
}

// jsonManifestCoverageList returns the per-manifest breakdown sorted by
// (path, ecosystem) as a non-nil slice, so the JSON contract never emits null.
func jsonManifestCoverageList(in []domain.ManifestCoverage) []jsonManifestCoverage {
	entries := make([]domain.ManifestCoverage, len(in))
	copy(entries, in)
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Path != entries[j].Path {
			return entries[i].Path < entries[j].Path
		}
		return entries[i].Ecosystem < entries[j].Ecosystem
	})
	out := make([]jsonManifestCoverage, 0, len(entries))
	for _, m := range entries {
		out = append(out, jsonManifestCoverage{
			Path:                   m.Path,
			Ecosystem:              m.Ecosystem,
			DependenciesExtracted:  m.DependenciesExtracted,
			DependenciesQueried:    m.DependenciesQueried,
			DependenciesUnresolved: m.DependenciesUnresolved,
		})
	}
	return out
}

// nonNilStrings returns in unchanged, or an empty non-nil slice when in is nil.
func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// nonNilInts returns a copy of in, or an empty non-nil slice when in is nil.
func nonNilInts(in []int) []int {
	if in == nil {
		return []int{}
	}
	out := make([]int, len(in))
	copy(out, in)
	return out
}
