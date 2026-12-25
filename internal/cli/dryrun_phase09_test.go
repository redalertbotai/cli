package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestRenderDryRunShowsPerBatchAndIncludedOmissions(t *testing.T) {
	const marker = "SECRET_MARKER_PHASE09"
	result := domain.ScanResult{
		Scope: domain.ScopeFull,
		Files: []domain.SourceFile{
			{Path: "src/Main.java", Content: []byte(marker)},
			{Path: "src/Filter.java", Content: []byte(marker)},
		},
	}
	plan := domain.BatchPlan{
		Batches: []domain.AnalysisBatch{
			{
				Index: 1, Total: 2, TotalChars: 100,
				Files: []domain.BatchFile{
					{Path: "src/Main.java", Role: domain.RoleEntrypoint},
					{Path: "src/Filter.java", Role: domain.RoleService, Context: true},
				},
			},
			{
				Index: 2, Total: 2, TotalChars: 100,
				Files: []domain.BatchFile{
					{Path: "src/Other.java", Role: domain.RoleService},
				},
			},
		},
		ContextOmitted: []domain.ContextOmission{
			{
				Path:                 "src/Filter.java",
				Reason:               domain.SkipReasonContextBudget,
				BatchIndexes:         []int{2},
				IncludedBatchIndexes: []int{1},
			},
			{
				Path:         "config/application.yaml",
				Reason:       domain.SkipReasonContextBudget,
				BatchIndexes: []int{1, 2},
			},
		},
	}
	var buf bytes.Buffer
	if err := renderDryRun(&buf, result, plan, 250000); err != nil {
		t.Fatalf("renderDryRun: %v", err)
	}
	out := buf.String()

	batchOne := between(t, out, "Batch 1/2:", "Batch 2/2:")
	batchTwo := between(t, out, "Batch 2/2:", "Coverage:")
	if !strings.Contains(batchOne, "  context omitted (budget): 1") ||
		!strings.Contains(batchOne, "    config/application.yaml") ||
		strings.Contains(batchOne, "    src/Filter.java\n") {
		t.Fatalf("batch 1 omission block unexpected:\n%s", batchOne)
	}
	if !strings.Contains(batchTwo, "  context omitted (budget): 2") ||
		!strings.Contains(batchTwo, "    config/application.yaml") ||
		!strings.Contains(batchTwo, "    src/Filter.java") {
		t.Fatalf("batch 2 omission block unexpected:\n%s", batchTwo)
	}
	for _, want := range []string{
		"Context omitted from specific batches (budget): 2",
		"config/application.yaml: omitted in batches: 1, 2; not included in any batch",
		"src/Filter.java: omitted in batches: 2; included in batches: 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("dry-run missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, marker) {
		t.Fatalf("dry-run leaked content marker:\n%s", out)
	}
}

func between(t *testing.T, s, start, end string) string {
	t.Helper()
	i := strings.Index(s, start)
	if i < 0 {
		t.Fatalf("missing start %q in:\n%s", start, s)
	}
	rest := s[i:]
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("missing end %q in:\n%s", end, rest)
	}
	return rest[:j]
}

func TestBuildCoverageDeepCopiesContextOmissionIndexes(t *testing.T) {
	result := domain.ScanResult{Files: []domain.SourceFile{{Path: "a.java"}}}
	plan := domain.BatchPlan{
		Batches: []domain.AnalysisBatch{{Index: 1, Total: 1, Files: []domain.BatchFile{{Path: "a.java"}}}},
		ContextOmitted: []domain.ContextOmission{{
			Path:                 "filter.java",
			Reason:               domain.SkipReasonContextBudget,
			BatchIndexes:         []int{2, 1, 2},
			IncludedBatchIndexes: []int{3},
		}},
	}
	got := buildCoverage(result, plan, []domain.BatchResult{{BatchIndex: 1, Status: batchStatusCompleted}}, nil)
	if len(got.ContextOmitted) != 1 {
		t.Fatalf("ContextOmitted = %+v", got.ContextOmitted)
	}
	entry := got.ContextOmitted[0]
	if len(entry.BatchIndexes) != 2 || entry.BatchIndexes[0] != 1 || entry.BatchIndexes[1] != 2 {
		t.Fatalf("batchIndexes = %v, want normalized [1 2]", entry.BatchIndexes)
	}
	plan.ContextOmitted[0].BatchIndexes[0] = 99
	plan.ContextOmitted[0].IncludedBatchIndexes[0] = 99
	if got.ContextOmitted[0].BatchIndexes[0] != 1 || got.ContextOmitted[0].IncludedBatchIndexes[0] != 3 {
		t.Fatalf("coverage aliases plan slices: %+v", got.ContextOmitted[0])
	}
}
