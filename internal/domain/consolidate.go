package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"time"
)

// ReportMetadata describes the scan that produced a consolidated report.
// Duration is supplied by the caller; domain code never reads the clock.
type ReportMetadata struct {
	Scope     string
	Branch    string
	CommitSHA string
	Stacks    []string
	Duration  time.Duration
	// Worktree is the working tree state (clean, dirty or unknown).
	Worktree WorktreeState
	// WorktreeFiles lists changed or untracked paths when Worktree is dirty.
	WorktreeFiles []string
}

// ReportSummary holds per-severity counts across code findings and SCA
// dependency vulnerabilities. Total counts every consolidated item.
type ReportSummary struct {
	Critical        int
	High            int
	Medium          int
	Low             int
	Total           int
	HighestSeverity Severity
}

// ConsolidatedReport is the deterministic, deduplicated view of a scan that
// every report renderer consumes.
type ConsolidatedReport struct {
	Metadata     ReportMetadata
	Summary      ReportSummary
	Findings     []Finding
	Dependencies []DependencyVulnerability
	Coverage     Coverage
	Errors       []BatchFailure
	// AnalysisCoverage is the merged engine coverage, nil when no batch reported it.
	AnalysisCoverage *AnalysisCoverage
}

// Consolidate deduplicates findings and SCA dependencies across batches,
// orders them deterministically, and computes the summary. The input is not
// mutated and the function is pure: the same input always yields the same output.
func Consolidate(raw RawAnalysisResult, meta ReportMetadata) ConsolidatedReport {
	findings := dedupFindings(raw.Findings)
	deps := dedupDependencies(raw.Dependencies)

	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.StartLine != b.StartLine {
			return a.StartLine < b.StartLine
		}
		return a.Fingerprint < b.Fingerprint
	})

	sort.SliceStable(deps, func(i, j int) bool {
		a, b := deps[i], deps[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.Manifest != b.Manifest {
			return a.Manifest < b.Manifest
		}
		if a.PackageName != b.PackageName {
			return a.PackageName < b.PackageName
		}
		return a.CveID < b.CveID
	})

	errs := make([]BatchFailure, 0, len(raw.Errors))
	errs = append(errs, raw.Errors...)
	sort.SliceStable(errs, func(i, j int) bool {
		return errs[i].BatchIndex < errs[j].BatchIndex
	})

	coverage := raw.Coverage
	coverage.NotEvaluated = sortedSkipped(raw.Coverage.NotEvaluated)
	// Keep partial-run coverage consistent with the recorded batch failures.
	if coverage.FailedBatches < len(errs) {
		coverage.FailedBatches = len(errs)
	}
	if coverage.TotalBatches == 0 {
		coverage.TotalBatches = coverage.CompletedBatches + coverage.FailedBatches
	}

	return ConsolidatedReport{
		Metadata:         meta,
		Summary:          summarize(findings, deps),
		Findings:         findings,
		Dependencies:     deps,
		Coverage:         coverage,
		Errors:           errs,
		AnalysisCoverage: raw.AnalysisCoverage,
	}
}

// sortedSkipped returns a sorted copy of in by Path (stable), or nil for an empty input.
// The input slice is never mutated.
func sortedSkipped(in []SkippedFile) []SkippedFile {
	if len(in) == 0 {
		return nil
	}
	out := make([]SkippedFile, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// dedupFindings collapses findings sharing a fingerprint. The most complete
// instance (largest Description+Recommendation) wins; Occurrences counts entries.
func dedupFindings(in []Finding) []Finding {
	index := make(map[string]int, len(in))
	out := make([]Finding, 0, len(in))
	for _, f := range in {
		key := findingFingerprint(f)
		f.Fingerprint = key
		if i, ok := index[key]; ok {
			occurrences := out[i].Occurrences + 1
			if findingCompleteness(f) > findingCompleteness(out[i]) {
				out[i] = f
			}
			out[i].Occurrences = occurrences
			continue
		}
		f.Occurrences = 1
		index[key] = len(out)
		out = append(out, f)
	}
	return out
}

// dedupDependencies collapses SCA entries sharing the composite key. The most
// complete instance (largest Summary+FixedVersion) wins; ties keep the first.
func dedupDependencies(in []DependencyVulnerability) []DependencyVulnerability {
	index := make(map[string]int, len(in))
	out := make([]DependencyVulnerability, 0, len(in))
	for _, d := range in {
		key := dependencyKey(d)
		if i, ok := index[key]; ok {
			if dependencyCompleteness(d) > dependencyCompleteness(out[i]) {
				out[i] = d
			}
			continue
		}
		index[key] = len(out)
		out = append(out, d)
	}
	return out
}

func findingFingerprint(f Finding) string {
	if fp := strings.TrimSpace(f.Fingerprint); fp != "" {
		return fp
	}
	material := strings.Join([]string{
		f.Category,
		f.File,
		decimal(f.StartLine),
		f.Title,
	}, "|")
	sum := sha256.Sum256([]byte(material))
	return hex.EncodeToString(sum[:])
}

func findingCompleteness(f Finding) int {
	return len(f.Description) + len(f.Recommendation)
}

func dependencyKey(d DependencyVulnerability) string {
	return strings.Join([]string{
		d.Manifest,
		d.PackageName,
		d.InstalledVersion,
		d.CveID,
	}, "|")
}

func dependencyCompleteness(d DependencyVulnerability) int {
	return len(d.Description) + len(d.FixedVersion) + len(d.Ecosystem)
}

func summarize(findings []Finding, deps []DependencyVulnerability) ReportSummary {
	var s ReportSummary
	count := func(sev Severity) {
		s.Total++
		s.HighestSeverity = maxSeverity(s.HighestSeverity, sev)
		switch sev {
		case SeverityCritical:
			s.Critical++
		case SeverityHigh:
			s.High++
		case SeverityMedium:
			s.Medium++
		case SeverityLow:
			s.Low++
		}
	}
	for _, f := range findings {
		count(f.Severity)
	}
	for _, d := range deps {
		count(d.Severity)
	}
	return s
}

func maxSeverity(a, b Severity) Severity {
	if a >= b {
		return a
	}
	return b
}

// decimal renders a signed integer in base 10 without importing strconv or fmt.
func decimal(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	buf := make([]byte, 0, 20)
	for n != 0 {
		digit := n % 10
		if digit < 0 {
			digit = -digit
		}
		buf = append(buf, byte('0'+digit))
		n /= 10
	}
	if neg {
		buf = append(buf, '-')
	}
	for i, j := 0, len(buf)-1; i < j; i, j = i+1, j-1 {
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf)
}
