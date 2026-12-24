package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
)

func TestConsolidateDeduplicatesByFingerprint(t *testing.T) {
	short := Finding{
		Fingerprint:    "  fp-1  ",
		Severity:       SeverityHigh,
		Title:          "SQL injection",
		File:           "app/db.go",
		StartLine:      10,
		Description:    "short",
		Recommendation: "fix",
	}
	full := short
	full.Fingerprint = "fp-1"
	full.Description = "user input is concatenated into a query string"
	full.Recommendation = "use parameterized queries"

	raw := RawAnalysisResult{
		Findings: []Finding{short, full},
		Dependencies: []DependencyVulnerability{
			{Manifest: "go.mod", PackageName: "x", InstalledVersion: "1.0.0", CveID: "CVE-1", Severity: SeverityHigh, Description: "a"},
			{Manifest: "go.mod", PackageName: "x", InstalledVersion: "1.0.0", CveID: "CVE-1", Severity: SeverityHigh, Description: "a much longer advisory text", FixedVersion: "1.0.1", Ecosystem: "go"},
		},
	}

	got := Consolidate(raw, ReportMetadata{})

	if len(got.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(got.Findings))
	}
	f := got.Findings[0]
	if f.Occurrences != 2 {
		t.Errorf("Occurrences = %d, want 2", f.Occurrences)
	}
	if f.Fingerprint != "fp-1" {
		t.Errorf("Fingerprint = %q, want normalized %q", f.Fingerprint, "fp-1")
	}
	if f.Description != full.Description {
		t.Errorf("Description = %q, want the most complete instance", f.Description)
	}
	if len(got.Dependencies) != 1 {
		t.Fatalf("dependencies = %d, want 1", len(got.Dependencies))
	}
	if got.Dependencies[0].FixedVersion != "1.0.1" {
		t.Errorf("dependency kept %+v, want the most complete instance", got.Dependencies[0])
	}
}

func TestConsolidateFallbackFingerprint(t *testing.T) {
	f := Finding{
		Severity:  SeverityMedium,
		Category:  "CWE-79",
		Title:     "Reflected XSS",
		File:      "web/render.ts",
		StartLine: 42,
	}
	sum := sha256.Sum256([]byte("CWE-79|web/render.ts|42|Reflected XSS"))
	want := hex.EncodeToString(sum[:])

	first := Consolidate(RawAnalysisResult{Findings: []Finding{f}}, ReportMetadata{})
	second := Consolidate(RawAnalysisResult{Findings: []Finding{f}}, ReportMetadata{})

	if len(first.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(first.Findings))
	}
	if got := first.Findings[0].Fingerprint; got != want {
		t.Errorf("fallback fingerprint = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("fallback fingerprint is not stable across calls")
	}

	// Blank fingerprint (whitespace only) must use the same fallback.
	blank := f
	blank.Fingerprint = "   "
	got := Consolidate(RawAnalysisResult{Findings: []Finding{blank}}, ReportMetadata{})
	if got.Findings[0].Fingerprint != want {
		t.Errorf("whitespace fingerprint fallback = %q, want %q", got.Findings[0].Fingerprint, want)
	}

	// Different title must yield a different fallback key, not a collision.
	other := f
	other.Title = "Stored XSS"
	both := Consolidate(RawAnalysisResult{Findings: []Finding{f, other}}, ReportMetadata{})
	if len(both.Findings) != 2 {
		t.Errorf("findings = %d, want 2 distinct entries", len(both.Findings))
	}
}

func TestConsolidateOrderAndHighest(t *testing.T) {
	raw := RawAnalysisResult{
		Findings: []Finding{
			{Fingerprint: "c", Severity: SeverityLow, File: "a.go", StartLine: 1},
			{Fingerprint: "d", Severity: SeverityCritical, File: "z.go", StartLine: 5},
			{Fingerprint: "e", Severity: SeverityCritical, File: "b.go", StartLine: 9},
			{Fingerprint: "f", Severity: SeverityCritical, File: "b.go", StartLine: 2},
			{Fingerprint: "g", Severity: SeverityMedium, File: "b.go", StartLine: 2},
		},
		Dependencies: []DependencyVulnerability{
			{Manifest: "package.json", PackageName: "lodash", InstalledVersion: "4.17.0", CveID: "CVE-2", Severity: SeverityHigh},
			{Manifest: "go.mod", PackageName: "zlib", InstalledVersion: "1", CveID: "CVE-9", Severity: SeverityHigh},
			{Manifest: "go.mod", PackageName: "zlib", InstalledVersion: "1", CveID: "CVE-3", Severity: SeverityHigh},
		},
		Errors: []BatchFailure{
			{BatchIndex: 2, Code: "B"},
			{BatchIndex: 0, Code: "A"},
		},
	}

	got := Consolidate(raw, ReportMetadata{Scope: "full"})

	wantFindings := []string{"f", "e", "d", "g", "c"}
	gotFindings := make([]string, 0, len(got.Findings))
	for _, f := range got.Findings {
		gotFindings = append(gotFindings, f.Fingerprint)
	}
	if !reflect.DeepEqual(gotFindings, wantFindings) {
		t.Errorf("finding order = %v, want %v", gotFindings, wantFindings)
	}

	wantDeps := []string{"go.mod|zlib|1|CVE-3", "go.mod|zlib|1|CVE-9", "package.json|lodash|4.17.0|CVE-2"}
	gotDeps := make([]string, 0, len(got.Dependencies))
	for _, d := range got.Dependencies {
		gotDeps = append(gotDeps, dependencyKey(d))
	}
	if !reflect.DeepEqual(gotDeps, wantDeps) {
		t.Errorf("dependency order = %v, want %v", gotDeps, wantDeps)
	}

	if got.Errors[0].BatchIndex != 0 || got.Errors[1].BatchIndex != 2 {
		t.Errorf("errors not ordered by batch index: %+v", got.Errors)
	}

	s := got.Summary
	if s.HighestSeverity != SeverityCritical {
		t.Errorf("HighestSeverity = %v, want CRITICAL", s.HighestSeverity)
	}
	if s.Critical != 3 || s.High != 3 || s.Medium != 1 || s.Low != 1 || s.Total != 8 {
		t.Errorf("summary = %+v, want critical=3 high=3 medium=1 low=1 total=8", s)
	}

	// Determinism: shuffled input order must not change the result.
	shuffled := RawAnalysisResult{
		Findings:     []Finding{raw.Findings[4], raw.Findings[2], raw.Findings[0], raw.Findings[3], raw.Findings[1]},
		Dependencies: []DependencyVulnerability{raw.Dependencies[2], raw.Dependencies[0], raw.Dependencies[1]},
		Errors:       raw.Errors,
	}
	again := Consolidate(shuffled, ReportMetadata{Scope: "full"})
	if !reflect.DeepEqual(got, again) {
		t.Error("Consolidate is not deterministic under input reordering")
	}

	// Only SCA with LOW severity: highest must reflect dependencies.
	low := Consolidate(RawAnalysisResult{Dependencies: []DependencyVulnerability{
		{Manifest: "m", PackageName: "p", CveID: "C", Severity: SeverityLow},
	}}, ReportMetadata{})
	if low.Summary.HighestSeverity != SeverityLow || low.Summary.Low != 1 || low.Summary.Total != 1 {
		t.Errorf("SCA-only summary = %+v", low.Summary)
	}

	// Empty input: no nil slices, highest is NONE.
	empty := Consolidate(RawAnalysisResult{}, ReportMetadata{})
	if empty.Findings == nil || empty.Dependencies == nil || empty.Errors == nil {
		t.Error("empty input must yield non-nil slices")
	}
	if empty.Summary.HighestSeverity != SeverityNone || empty.Summary.Total != 0 {
		t.Errorf("empty summary = %+v", empty.Summary)
	}
}

func TestConsolidateNormalizesPartialCoverage(t *testing.T) {
	raw := RawAnalysisResult{
		Findings: []Finding{{Fingerprint: "fp-1", Severity: SeverityHigh, File: "a.go", StartLine: 1}},
		Dependencies: []DependencyVulnerability{
			{Manifest: "go.mod", PackageName: "x", InstalledVersion: "1", CveID: "CVE-1", Severity: SeverityMedium},
		},
		Errors:   []BatchFailure{{BatchIndex: 2, AnalysisUUID: "u-2", Code: "MCP_REJECTED", Message: "failed"}},
		Coverage: Coverage{TotalBatches: 3, CompletedBatches: 2},
	}

	got := Consolidate(raw, ReportMetadata{})

	if got.Coverage.FailedBatches != 1 {
		t.Errorf("FailedBatches = %d, want 1 derived from Errors", got.Coverage.FailedBatches)
	}
	if got.Coverage.CompletedBatches != 2 || got.Coverage.TotalBatches != 3 {
		t.Errorf("Coverage = %+v, want 2/3 completed", got.Coverage)
	}
	if len(got.Findings) != 1 || len(got.Dependencies) != 1 || len(got.Errors) != 1 {
		t.Errorf("partial results were not preserved: %+v", got)
	}
	if got.Summary.Total != 2 || got.Summary.HighestSeverity != SeverityHigh {
		t.Errorf("summary = %+v, want both completed-batch findings summarized", got.Summary)
	}

	noTotal := Consolidate(RawAnalysisResult{
		Errors:   []BatchFailure{{BatchIndex: 1, Code: "MCP_TIMEOUT"}},
		Coverage: Coverage{CompletedBatches: 2},
	}, ReportMetadata{})
	if noTotal.Coverage.TotalBatches != 3 || noTotal.Coverage.FailedBatches != 1 {
		t.Errorf("derived coverage = %+v, want total=3 failed=1", noTotal.Coverage)
	}
}

func TestDecimal(t *testing.T) {
	tests := map[int]string{0: "0", 7: "7", 1024: "1024", -33: "-33"}
	for n, want := range tests {
		if got := decimal(n); got != want {
			t.Errorf("decimal(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestConsolidatePreservesAnalysisCoverageWithoutMutatingInput(t *testing.T) {
	cov := &AnalysisCoverage{
		Knowledge: KnowledgeCoverage{Enabled: true, Queries: 1},
		Sca:       ScaCoverage{Status: ScaStatusOK, UncoveredEcosystems: []string{"go"}},
	}
	raw := RawAnalysisResult{AnalysisCoverage: cov}
	before := *cov

	rep := Consolidate(raw, ReportMetadata{})
	if rep.AnalysisCoverage != cov {
		t.Fatal("ConsolidatedReport.AnalysisCoverage must carry the raw coverage")
	}
	if !reflect.DeepEqual(*cov, before) {
		t.Fatalf("input coverage mutated: %+v", *cov)
	}
}

func TestConsolidateNilAnalysisCoverageStaysNil(t *testing.T) {
	rep := Consolidate(RawAnalysisResult{}, ReportMetadata{})
	if rep.AnalysisCoverage != nil {
		t.Fatalf("AnalysisCoverage = %+v, want nil", rep.AnalysisCoverage)
	}
}

func TestConsolidateSortsNotEvaluatedWithoutMutatingInput(t *testing.T) {
	in := []SkippedFile{
		{Path: "scripts/install.sh", Reason: SkipReasonNotEvaluated},
		{Path: "Dockerfile", Reason: SkipReasonNotEvaluated},
		{Path: ".github/workflows/ci.yml", Reason: SkipReasonNotEvaluated},
	}
	raw := RawAnalysisResult{Coverage: Coverage{NotEvaluated: in}}
	rep := Consolidate(raw, ReportMetadata{})

	wantOrder := []string{".github/workflows/ci.yml", "Dockerfile", "scripts/install.sh"}
	for i, f := range rep.Coverage.NotEvaluated {
		if f.Path != wantOrder[i] {
			t.Fatalf("NotEvaluated[%d] = %q, want %q", i, f.Path, wantOrder[i])
		}
	}
	if in[0].Path != "scripts/install.sh" {
		t.Fatal("input NotEvaluated was reordered in place")
	}
}

func TestConsolidateNotEvaluatedNilWhenEmpty(t *testing.T) {
	rep := Consolidate(RawAnalysisResult{}, ReportMetadata{})
	if rep.Coverage.NotEvaluated != nil {
		t.Fatalf("NotEvaluated = %v, want nil", rep.Coverage.NotEvaluated)
	}
}
