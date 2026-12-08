package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// scanSummary is the consolidated result of every completed batch.
type scanSummary struct {
	batches      int
	findings     []domain.Finding
	dependencies []domain.DependencyVulnerability
	highest      domain.Severity
}

// summarizeResults merges batch results. Findings and dependency
// vulnerabilities are deduplicated across batches, so a shared helper included
// in several batches is reported once. Duplicates are identified by fingerprint
// (findings) or manifest, package, installed version and CVE (dependencies).
// Output is sorted by severity (highest first), then by location, so the summary
// is deterministic for the same results.
func summarizeResults(results []domain.BatchResult) scanSummary {
	s := scanSummary{batches: len(results), highest: domain.SeverityNone}
	seenFindings := make(map[string]struct{})
	seenDeps := make(map[string]struct{})

	for _, result := range results {
		for _, finding := range result.Findings {
			key := finding.Fingerprint
			if key == "" {
				key = fmt.Sprintf("%s|%s|%d|%s", finding.File, finding.Category, finding.StartLine, finding.Title)
			}
			if _, ok := seenFindings[key]; ok {
				continue
			}
			seenFindings[key] = struct{}{}
			s.findings = append(s.findings, finding)
			s.highest = maxSeverity(s.highest, finding.Severity)
		}
		for _, dep := range result.Dependencies {
			key := strings.Join([]string{dep.Manifest, dep.PackageName, dep.InstalledVersion, dep.CveID}, "|")
			if _, ok := seenDeps[key]; ok {
				continue
			}
			seenDeps[key] = struct{}{}
			s.dependencies = append(s.dependencies, dep)
			s.highest = maxSeverity(s.highest, dep.Severity)
		}
	}

	sort.SliceStable(s.findings, func(i, j int) bool {
		a, b := s.findings[i], s.findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.StartLine != b.StartLine {
			return a.StartLine < b.StartLine
		}
		return a.Title < b.Title
	})
	sort.SliceStable(s.dependencies, func(i, j int) bool {
		a, b := s.dependencies[i], s.dependencies[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Manifest != b.Manifest {
			return a.Manifest < b.Manifest
		}
		return a.PackageName < b.PackageName
	})
	return s
}

// maxSeverity returns the more severe of a and b.
func maxSeverity(a, b domain.Severity) domain.Severity {
	if b > a {
		return b
	}
	return a
}

// renderSummary writes the terminal summary to w. It prints titles and
// locations only; descriptions and source content are never printed.
func renderSummary(w io.Writer, scope domain.ScanScope, s scanSummary) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Scan complete: scope=%s batches=%d findings=%d dependency vulnerabilities=%d\n",
		scope, s.batches, len(s.findings), len(s.dependencies))
	fmt.Fprintf(&b, "Highest severity: %s\n", s.highest)
	for _, finding := range s.findings {
		fmt.Fprintf(&b, "  [%s] %s:%d %s\n", finding.Severity, finding.File, finding.StartLine, finding.Title)
	}
	for _, dep := range s.dependencies {
		fmt.Fprintf(&b, "  [%s] %s %s@%s %s\n", dep.Severity, dep.Manifest, dep.PackageName, dep.InstalledVersion, dep.CveID)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write scan summary: %w", err)
	}
	return nil
}
