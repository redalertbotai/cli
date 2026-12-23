package report

import (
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
			Summary:          d.Summary,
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

	errs := make([]jsonError, 0, len(r.Errors))
	for _, e := range r.Errors {
		errs = append(errs, jsonError{
			BatchIndex:   e.BatchIndex,
			AnalysisUUID: e.AnalysisUUID,
			Code:         e.Code,
			Message:      e.Message,
		})
	}

	return jsonReport{
		SchemaVersion: jsonSchemaVersion,
		GeneratedAt:   opts.GeneratedAt.UTC().Format(time.RFC3339),
		Metadata: jsonMetadata{
			Scope:      r.Metadata.Scope,
			Branch:     r.Metadata.Branch,
			CommitSHA:  r.Metadata.CommitSHA,
			Stacks:     stacks,
			DurationMs: r.Metadata.Duration.Milliseconds(),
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
			FilesScanned:     r.Coverage.FilesScanned,
			ManifestsScanned: r.Coverage.ManifestsScanned,
			BatchesTotal:     r.Coverage.TotalBatches,
			BatchesCompleted: r.Coverage.CompletedBatches,
			BatchesFailed:    r.Coverage.FailedBatches,
			BatchesExecuted:  r.Coverage.CompletedBatches,
			Skipped:          skipped,
		},
		Errors: errs,
	}
}
