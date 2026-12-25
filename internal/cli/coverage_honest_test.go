package cli

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// honestCoverageFixture builds a 12-batch plan: batch 12 holds 58 primary files
// (the failed batch of the real run) and batch 1 holds a shared guard as context.
// The scan has 656 primary files in scope plus one documentation file.
func honestCoverageFixture() (domain.ScanResult, domain.BatchPlan) {
	var files []domain.SourceFile
	for i := 0; i < 656; i++ {
		files = append(files, domain.SourceFile{Path: fmt.Sprintf("src/f%03d.java", i)})
	}
	files = append(files, domain.SourceFile{Path: "README.md", ContextOnly: true})
	result := domain.ScanResult{Files: files, Manifests: []domain.ManifestFile{{Path: "pom.xml"}}}

	// Batches 1..11 hold 598 primaries (54 each, then the 4 leftovers in batch 1);
	// batch 12 holds the 58 primaries that failed.
	sizes := make([]int, 12)
	for i := 0; i < 11; i++ {
		sizes[i] = 54
	}
	sizes[0] += 598 - 54*11
	sizes[11] = 58
	var batches []domain.AnalysisBatch
	next := 0
	for idx := 1; idx <= 12; idx++ {
		b := domain.AnalysisBatch{Index: idx, Total: 12}
		for k := 0; k < sizes[idx-1]; k++ {
			b.Files = append(b.Files, domain.BatchFile{Path: fmt.Sprintf("src/f%03d.java", next)})
			next++
		}
		batches = append(batches, b)
	}
	// Context copy of a guard in batch 1 (a primary of another batch is not a context copy).
	batches[0].Files = append(batches[0].Files, domain.BatchFile{Path: "src/guard/Filter.java", Context: true})
	return result, domain.BatchPlan{Batches: batches, TotalFiles: 656}
}

// TestBuildCoverageSeparatesScopeFromAnalyzed checks filesInScope × filesAnalyzed
// × filesScanned with one failed batch holding 58 primary files.
func TestBuildCoverageSeparatesScopeFromAnalyzed(t *testing.T) {
	result, plan := honestCoverageFixture()
	var results []domain.BatchResult
	for idx := 1; idx <= 11; idx++ {
		results = append(results, domain.BatchResult{BatchIndex: idx, Status: batchStatusCompleted})
	}
	failures := []domain.BatchFailure{{BatchIndex: 12, Code: "RATE_LIMITED", Message: "rate limited"}}

	got := buildCoverage(result, plan, results, failures)

	if got.FilesInScope != 656 {
		t.Errorf("FilesInScope = %d, want 656", got.FilesInScope)
	}
	if got.FilesAnalyzed != 598 || got.FilesScanned != got.FilesAnalyzed {
		t.Errorf("FilesAnalyzed/FilesScanned = %d/%d, want 598/598", got.FilesAnalyzed, got.FilesScanned)
	}
	if len(got.FailedBatchFiles) != 58 {
		t.Fatalf("len(FailedBatchFiles) = %d, want 58", len(got.FailedBatchFiles))
	}
	if !sortedStrictly(got.FailedBatchFiles) {
		t.Errorf("FailedBatchFiles not sorted/unique: %v", got.FailedBatchFiles)
	}
	if got.FailedBatches != 1 || got.CompletedBatches != 11 {
		t.Errorf("failed/completed = %d/%d, want 1/11", got.FailedBatches, got.CompletedBatches)
	}
}

// TestBuildCoverageContextCountsAndOmitted verifies ContextFiles counts distinct
// paths of completed batches and ContextOmitted is copied from the plan.
func TestBuildCoverageContextCountsAndOmitted(t *testing.T) {
	result, plan := honestCoverageFixture()
	plan.Batches[1].Files = append(plan.Batches[1].Files, domain.BatchFile{Path: "src/guard/Filter.java", Context: true})
	plan.ContextOmitted = []domain.ContextOmission{
		{Path: "docs/zz.md", Reason: domain.SkipReasonContextBudget, BatchIndexes: []int{12}, IncludedBatchIndexes: []int{1}},
		{Path: "config/a.yaml", Reason: domain.SkipReasonContextBudget, BatchIndexes: []int{3}},
	}
	var results []domain.BatchResult
	for idx := 1; idx <= 12; idx++ {
		results = append(results, domain.BatchResult{BatchIndex: idx, Status: batchStatusCompleted})
	}

	got := buildCoverage(result, plan, results, nil)

	if got.ContextFiles != 1 {
		t.Errorf("ContextFiles = %d, want 1 (distinct paths, not copies)", got.ContextFiles)
	}
	want := []domain.ContextOmission{
		{Path: "config/a.yaml", Reason: domain.SkipReasonContextBudget, BatchIndexes: []int{3}},
		{Path: "docs/zz.md", Reason: domain.SkipReasonContextBudget, BatchIndexes: []int{12}, IncludedBatchIndexes: []int{1}},
	}
	if !reflect.DeepEqual(got.ContextOmitted, want) {
		t.Errorf("ContextOmitted = %+v, want %+v", got.ContextOmitted, want)
	}
	if got.FailedBatches != 0 || len(got.FailedBatchFiles) != 0 || got.FailedBatchFiles == nil {
		t.Errorf("no failures expected: failed=%d files=%v", got.FailedBatches, got.FailedBatchFiles)
	}
}

// TestBuildCoverageContextOfFailedBatchNotCounted ensures a context copy inside a
// failed batch is not listed as a failed primary and does not count as sent.
func TestBuildCoverageContextOfFailedBatchNotCounted(t *testing.T) {
	result := domain.ScanResult{Files: []domain.SourceFile{{Path: "a.java"}}}
	plan := domain.BatchPlan{Batches: []domain.AnalysisBatch{{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{Path: "a.java"}, {Path: "guard.java", Context: true}},
	}}}
	got := buildCoverage(result, plan, nil, []domain.BatchFailure{{BatchIndex: 1, Code: "QUOTA_EXCEEDED"}})

	if !reflect.DeepEqual(got.FailedBatchFiles, []string{"a.java"}) {
		t.Errorf("FailedBatchFiles = %v, want [a.java]", got.FailedBatchFiles)
	}
	if got.ContextFiles != 0 {
		t.Errorf("ContextFiles = %d, want 0 for a failed batch", got.ContextFiles)
	}
	if got.FilesAnalyzed != 0 {
		t.Errorf("FilesAnalyzed = %d, want 0", got.FilesAnalyzed)
	}
}

// TestBuildCoverageFailureWithoutPlanIndexIsIgnored verifies that a failure whose
// index is absent from the plan yields no failed files and does not panic.
func TestBuildCoverageFailureWithoutPlanIndexIsIgnored(t *testing.T) {
	result := domain.ScanResult{Files: []domain.SourceFile{{Path: "a.go"}}}
	plan := domain.BatchPlan{Batches: []domain.AnalysisBatch{{Index: 1, Total: 1, Files: []domain.BatchFile{{Path: "a.go"}}}}}
	got := buildCoverage(result, plan, nil, []domain.BatchFailure{{BatchIndex: 9, Code: "ERROR"}})

	if len(got.FailedBatchFiles) != 0 {
		t.Errorf("FailedBatchFiles = %v, want empty", got.FailedBatchFiles)
	}
	if got.FailedBatches != 1 {
		t.Errorf("FailedBatches = %d, want 1 (failure still counted)", got.FailedBatches)
	}
}

// TestBuildCoverageEmptyFailedFilesIsNonNil keeps FailedBatchFiles non-nil.
func TestBuildCoverageEmptyFailedFilesIsNonNil(t *testing.T) {
	got := buildCoverage(domain.ScanResult{}, domain.BatchPlan{}, nil, nil)
	if got.FailedBatchFiles == nil || len(got.FailedBatchFiles) != 0 {
		t.Fatalf("FailedBatchFiles = %#v, want empty non-nil", got.FailedBatchFiles)
	}
}

// TestRenderDryRunShowsContextAndOmitted verifies the batch line, context labels,
// coverage line and omission section, without leaking any content.
func TestRenderDryRunShowsContextAndOmitted(t *testing.T) {
	const marker = "SECRET_BODY_MARKER"
	result := domain.ScanResult{
		Scope: domain.ScopeFull,
		Files: []domain.SourceFile{
			{Path: "src/Controller.java", Content: []byte(marker)},
			{Path: "src/Filter.java", Content: []byte(marker)},
		},
	}
	plan := domain.BatchPlan{
		TotalChars: 900,
		Batches: []domain.AnalysisBatch{{
			Index: 1, Total: 1, TotalChars: 900,
			Files: []domain.BatchFile{
				{Path: "src/Controller.java", Role: domain.RoleEntrypoint, SizeBytes: 10,
					Symbols: []string{"symbolMarker"}, Imports: []string{"importMarker"}},
				{Path: "src/Filter.java", Role: domain.RoleService, SizeBytes: 20, Context: true},
			},
		}},
		ContextOmitted: []domain.ContextOmission{{
			Path:         "docs/big.md",
			Reason:       domain.SkipReasonContextBudget,
			BatchIndexes: []int{1},
		}},
	}
	var buf bytes.Buffer
	if err := renderDryRun(&buf, result, plan, 250000); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Batch 1/1: files=1 context=1 manifests=0 chars=900/250000",
		"context: true",
		"Coverage: primary files 1/2 in batches; context files 1 distinct; manifests 0/0 attached",
		"  context omitted (budget): 1",
		"Context omitted from specific batches (budget): 1",
		"docs/big.md: omitted in batches: 1; not included in any batch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run missing %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{marker, "symbolMarker", "importMarker"} {
		if strings.Contains(out, bad) {
			t.Errorf("dry-run leaked %q:\n%s", bad, out)
		}
	}
}

// TestRenderDryRunLegacyPlanWithoutContext keeps the legacy shape: no context
// copies means context=0 and an empty omission section.
func TestRenderDryRunLegacyPlanWithoutContext(t *testing.T) {
	plan := domain.BatchPlan{Batches: []domain.AnalysisBatch{{
		Index: 1, Total: 1, TotalChars: 10,
		Files: []domain.BatchFile{{Path: "a.go", Role: domain.RoleShared}},
	}}}
	var buf bytes.Buffer
	if err := renderDryRun(&buf, domain.ScanResult{}, plan, 250000); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Batch 1/1: files=1 context=0 manifests=0") {
		t.Errorf("legacy batch line changed:\n%s", out)
	}
	if !strings.Contains(out, "  context omitted (budget): 0") {
		t.Errorf("missing empty per-batch omission line:\n%s", out)
	}
	if !strings.Contains(out, "Context omitted from specific batches (budget): 0") {
		t.Errorf("missing empty omission section:\n%s", out)
	}
}

func sortedStrictly(in []string) bool {
	for i := 1; i < len(in); i++ {
		if in[i-1] >= in[i] {
			return false
		}
	}
	return true
}
