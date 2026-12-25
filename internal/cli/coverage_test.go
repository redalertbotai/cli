package cli

import (
	"reflect"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// TestCoverageDerivation checks the coverage counts and the skipped-file merge
// derived from a controlled ScanResult, BatchPlan and batch outcome set.
func TestCoverageDerivation(t *testing.T) {
	result := domain.ScanResult{
		Files: []domain.SourceFile{{Path: "a.go"}, {Path: "b.go"}, {Path: "c.go"}},
		Manifests: []domain.ManifestFile{
			{Path: "go.mod"},
		},
		Skipped: []domain.SkippedFile{
			{Path: "secret.pem", Reason: domain.SkipReasonSensitive},
			{Path: "big.bin", Reason: domain.SkipReasonOversized},
			{Path: "secret.pem", Reason: domain.SkipReasonSensitive}, // duplicate within scanner
		},
	}
	plan := domain.BatchPlan{
		Batches: []domain.AnalysisBatch{{Index: 0}, {Index: 1}},
		Skipped: []domain.SkippedFile{
			{Path: "huge.go", Reason: domain.SkipReasonBatchBudget},
			{Path: "big.bin", Reason: domain.SkipReasonOversized}, // duplicate across scanner and plan
		},
	}
	results := []domain.BatchResult{
		{BatchIndex: 0, Status: batchStatusCompleted},
		{BatchIndex: 1, Status: batchStatusCompleted},
	}

	got := buildCoverage(result, plan, results, nil)

	// Three primary files are in scope, but the batches carry no files, so none is analyzed.
	if got.FilesInScope != 3 {
		t.Errorf("FilesInScope = %d, want 3", got.FilesInScope)
	}
	if got.FilesAnalyzed != 0 || got.FilesScanned != got.FilesAnalyzed {
		t.Errorf("FilesAnalyzed/FilesScanned = %d/%d, want 0/0", got.FilesAnalyzed, got.FilesScanned)
	}
	if got.ManifestsScanned != 1 {
		t.Errorf("ManifestsScanned = %d, want 1", got.ManifestsScanned)
	}
	if got.TotalBatches != 2 || got.CompletedBatches != 2 || got.FailedBatches != 0 {
		t.Errorf("batches total/completed/failed = %d/%d/%d, want 2/2/0",
			got.TotalBatches, got.CompletedBatches, got.FailedBatches)
	}

	want := []domain.SkippedFile{
		{Path: "big.bin", Reason: domain.SkipReasonOversized},
		{Path: "huge.go", Reason: domain.SkipReasonBatchBudget},
		{Path: "secret.pem", Reason: domain.SkipReasonSensitive},
	}
	if !reflect.DeepEqual(got.Skipped, want) {
		t.Errorf("Skipped = %+v, want %+v", got.Skipped, want)
	}
	if domain.SkipReasonBatchBudget != "batch_budget_exceeded" {
		t.Errorf("SkipReasonBatchBudget = %q, want batch_budget_exceeded", domain.SkipReasonBatchBudget)
	}
}

// TestMergeSkippedEmptyIsNonNil ensures an empty merge never yields nil.
func TestMergeSkippedEmptyIsNonNil(t *testing.T) {
	got := mergeSkipped(nil, nil)
	if got == nil || len(got) != 0 {
		t.Fatalf("mergeSkipped(nil, nil) = %#v, want empty non-nil slice", got)
	}
}

// TestCountFailedCountsNonCompletedTerminal verifies countFailed ignores empty
// entries and counts terminal statuses other than COMPLETED.
func TestCountFailedCountsNonCompletedTerminal(t *testing.T) {
	results := []domain.BatchResult{
		{Status: batchStatusCompleted},
		{},
		{Status: "FAILED"},
	}
	if got := countFailed(results); got != 1 {
		t.Errorf("countFailed = %d, want 1", got)
	}
	if got := countCompleted(results); got != 1 {
		t.Errorf("countCompleted = %d, want 1", got)
	}
}

// TestValidateAllowsOnlineMarkdownSARIFAndOut verifies that online scans accept
// markdown and sarif and --out, while dry-run stays terminal-only.
func TestValidateAllowsOnlineMarkdownSARIFAndOut(t *testing.T) {
	base := scanFlags{failOn: defaultFailOn, format: formatTerminal, lang: domain.DefaultLanguage, maxPayloadChars: defaultMaxPayloadChars, concurrency: defaultConcurrency, pollTimeout: defaultPollTimeout, maxRateWait: defaultMaxRateWait}
	for _, format := range []string{formatMarkdown, formatSARIF, formatJSON} {
		f := base
		f.format = format
		f.out = "report.out"
		if err := f.validate(); err != nil {
			t.Errorf("validate(format=%s, out) = %v, want nil", format, err)
		}
	}
	dry := base
	dry.dryRun = true
	dry.format = formatSARIF
	if err := dry.validate(); err == nil {
		t.Error("validate(dry-run, sarif) = nil, want error")
	}
	for _, lang := range []string{"en", "pt", "pt-BR"} {
		f := base
		f.lang = lang
		if err := f.validate(); err != nil {
			t.Errorf("validate(lang=%s) = %v, want nil", lang, err)
		}
	}
	// Unsupported values are accepted here and fall back to English during
	// language resolution.
	fallback := base
	fallback.lang = "fr"
	if err := fallback.validate(); err != nil {
		t.Errorf("validate(lang=fr) = %v, want nil (fallback to en)", err)
	}
}
