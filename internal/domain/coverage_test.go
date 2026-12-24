package domain

import (
	"reflect"
	"testing"
)

func TestMergeAnalysisCoverageNilAndEmpty(t *testing.T) {
	tests := []struct {
		name string
		in   []*AnalysisCoverage
	}{
		{name: "nil slice", in: nil},
		{name: "empty slice", in: []*AnalysisCoverage{}},
		{name: "only nil entries", in: []*AnalysisCoverage{nil, nil}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MergeAnalysisCoverage(tc.in); got != nil {
				t.Fatalf("MergeAnalysisCoverage = %+v, want nil", got)
			}
		})
	}
}

func TestMergeAnalysisCoverageSingleBlockKeepsCounters(t *testing.T) {
	in := &AnalysisCoverage{
		Knowledge:   KnowledgeCoverage{Enabled: true, Queries: 2, Chunks: 5},
		Sca:         ScaCoverage{Status: ScaStatusOK, Manifests: 1},
		Diagnostics: CoverageDiagnostics{CandidatesParsed: 3},
	}
	got := MergeAnalysisCoverage([]*AnalysisCoverage{in})
	if got == nil {
		t.Fatal("expected non-nil merge for a block with coverage")
	}
	if !got.Knowledge.Enabled || got.Knowledge.Queries != 2 || got.Knowledge.Chunks != 5 {
		t.Errorf("knowledge = %+v", got.Knowledge)
	}
	if got.Sca.Status != ScaStatusOK || got.Sca.Manifests != 1 {
		t.Errorf("sca = %+v", got.Sca)
	}
	if got.Diagnostics.CandidatesParsed != 3 {
		t.Errorf("diagnostics = %+v", got.Diagnostics)
	}
}

func TestMergeAnalysisCoverageNilSlicesAreNonNil(t *testing.T) {
	got := MergeAnalysisCoverage([]*AnalysisCoverage{{}})
	if got == nil {
		t.Fatal("expected non-nil merge for an empty block")
	}
	if got.Knowledge.SurfaceCategories == nil || got.Knowledge.Checklists.StackIDs == nil ||
		got.Sca.CoveredEcosystems == nil || got.Sca.ObservedEcosystems == nil || got.Sca.UncoveredEcosystems == nil {
		t.Fatalf("list fields must be non-nil slices: %+v", got)
	}
}

func TestMergeScaStatusPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		statuses []string
		want     string
	}{
		{"degraded beats ok", []string{ScaStatusOK, ScaStatusDegraded}, ScaStatusDegraded},
		{"ok beats skipped", []string{ScaStatusSkipped, ScaStatusOK}, ScaStatusOK},
		{"skipped beats disabled", []string{ScaStatusDisabled, ScaStatusSkipped}, ScaStatusSkipped},
		{"disabled alone", []string{ScaStatusDisabled}, ScaStatusDisabled},
		{"degraded beats everything", []string{ScaStatusDisabled, ScaStatusSkipped, ScaStatusOK, ScaStatusDegraded}, ScaStatusDegraded},
		{"empty input", nil, ScaStatusDisabled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeScaStatus(tc.statuses); got != tc.want {
				t.Fatalf("mergeScaStatus(%v) = %q, want %q", tc.statuses, got, tc.want)
			}
		})
	}
}

func TestMergeAnalysisCoverageSumsAndUnions(t *testing.T) {
	a := &AnalysisCoverage{
		Knowledge: KnowledgeCoverage{
			Enabled:           true,
			Queries:           2,
			Chunks:            4,
			SurfaceCategories: []string{"http", "db"},
			Checklists:        ChecklistCoverage{Contexts: 1, StackItems: 3, StackIDs: []string{"go", "maven"}},
		},
		Sca: ScaCoverage{
			Status:                ScaStatusOK,
			Manifests:             1,
			DependenciesExtracted: 2,
			DependenciesQueried:   2,
			AdvisoryDBIngestedAt:  "2026-01-01T00:00:00Z",
			CoveredEcosystems:     []string{"maven"},
			ObservedEcosystems:    []string{"maven", "go"},
			UncoveredEcosystems:   []string{"go"},
		},
		Diagnostics: CoverageDiagnostics{CandidatesParsed: 10, CandidatesDropped: 1, LineRangesAdjusted: 2},
	}
	b := &AnalysisCoverage{
		Knowledge: KnowledgeCoverage{
			Degraded:          true,
			Queries:           3,
			Chunks:            1,
			SurfaceCategories: []string{"db", "crypto"},
			Checklists:        ChecklistCoverage{Contexts: 2, StackItems: 1, StackIDs: []string{"go", "node"}},
		},
		Sca: ScaCoverage{
			Status:                ScaStatusDegraded,
			Manifests:             2,
			DependenciesExtracted: 5,
			DependenciesQueried:   4,
			AdvisoryDBIngestedAt:  "2026-02-01T00:00:00Z",
			CoveredEcosystems:     []string{"npm", "maven"},
			ObservedEcosystems:    []string{"npm"},
			UncoveredEcosystems:   []string{"npm"},
		},
		Diagnostics: CoverageDiagnostics{CandidatesParsed: 5, CandidatesDropped: 2, LineRangesAdjusted: 1},
	}

	got := MergeAnalysisCoverage([]*AnalysisCoverage{a, b})
	if got == nil {
		t.Fatal("expected merged coverage")
	}
	if !got.Knowledge.Enabled || !got.Knowledge.Degraded {
		t.Errorf("knowledge flags = enabled %v degraded %v, want both true", got.Knowledge.Enabled, got.Knowledge.Degraded)
	}
	if got.Knowledge.Queries != 5 || got.Knowledge.Chunks != 5 {
		t.Errorf("knowledge counters = queries %d chunks %d, want 5/5", got.Knowledge.Queries, got.Knowledge.Chunks)
	}
	if want := []string{"crypto", "db", "http"}; !reflect.DeepEqual(got.Knowledge.SurfaceCategories, want) {
		t.Errorf("surfaceCategories = %v, want %v", got.Knowledge.SurfaceCategories, want)
	}
	if got.Knowledge.Checklists.Contexts != 3 || got.Knowledge.Checklists.StackItems != 4 {
		t.Errorf("checklist counters = %+v", got.Knowledge.Checklists)
	}
	if want := []string{"go", "maven", "node"}; !reflect.DeepEqual(got.Knowledge.Checklists.StackIDs, want) {
		t.Errorf("stackIds = %v, want %v", got.Knowledge.Checklists.StackIDs, want)
	}
	if got.Sca.Status != ScaStatusDegraded {
		t.Errorf("sca status = %q, want degraded", got.Sca.Status)
	}
	if got.Sca.Manifests != 3 || got.Sca.DependenciesExtracted != 7 || got.Sca.DependenciesQueried != 6 {
		t.Errorf("sca counters = %+v", got.Sca)
	}
	if want := []string{"maven", "npm"}; !reflect.DeepEqual(got.Sca.CoveredEcosystems, want) {
		t.Errorf("covered = %v, want %v", got.Sca.CoveredEcosystems, want)
	}
	if want := []string{"go", "maven", "npm"}; !reflect.DeepEqual(got.Sca.ObservedEcosystems, want) {
		t.Errorf("observed = %v, want %v", got.Sca.ObservedEcosystems, want)
	}
	if want := []string{"go", "npm"}; !reflect.DeepEqual(got.Sca.UncoveredEcosystems, want) {
		t.Errorf("uncovered = %v, want %v", got.Sca.UncoveredEcosystems, want)
	}
	if got.Sca.AdvisoryDBIngestedAt != "2026-02-01T00:00:00Z" {
		t.Errorf("advisoryDbIngestedAt = %q, want the most recent", got.Sca.AdvisoryDBIngestedAt)
	}
	if got.Diagnostics.CandidatesParsed != 15 || got.Diagnostics.CandidatesDropped != 3 || got.Diagnostics.LineRangesAdjusted != 3 {
		t.Errorf("diagnostics = %+v", got.Diagnostics)
	}
}

func TestMergeAnalysisCoverageDoesNotMutateInputs(t *testing.T) {
	a := &AnalysisCoverage{Knowledge: KnowledgeCoverage{SurfaceCategories: []string{"zeta", "alpha"}}}
	b := &AnalysisCoverage{Knowledge: KnowledgeCoverage{SurfaceCategories: []string{"mid"}}}
	beforeA := append([]string(nil), a.Knowledge.SurfaceCategories...)
	beforeB := append([]string(nil), b.Knowledge.SurfaceCategories...)

	got := MergeAnalysisCoverage([]*AnalysisCoverage{a, b})
	if !reflect.DeepEqual(a.Knowledge.SurfaceCategories, beforeA) || !reflect.DeepEqual(b.Knowledge.SurfaceCategories, beforeB) {
		t.Fatalf("inputs mutated: a=%v b=%v", a.Knowledge.SurfaceCategories, b.Knowledge.SurfaceCategories)
	}
	got.Knowledge.SurfaceCategories[0] = "changed"
	if a.Knowledge.SurfaceCategories[0] != "zeta" {
		t.Fatal("result aliases input slice")
	}
}

func TestMergeAnalysisCoverageOrderIndependentAndRepeatable(t *testing.T) {
	blocks := []*AnalysisCoverage{
		{Sca: ScaCoverage{Status: ScaStatusOK, AdvisoryDBIngestedAt: "2026-03-01T10:00:00Z", ObservedEcosystems: []string{"go"}}},
		{Sca: ScaCoverage{Status: ScaStatusSkipped, AdvisoryDBIngestedAt: "2026-01-01T00:00:00Z", ObservedEcosystems: []string{"maven"}}},
		{Sca: ScaCoverage{Status: ScaStatusDegraded, AdvisoryDBIngestedAt: "2026-02-01T00:00:00+01:00", ObservedEcosystems: []string{"go"}}},
	}
	perms := [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}, {2, 0, 1}}
	var first *AnalysisCoverage
	for i, p := range perms {
		in := make([]*AnalysisCoverage, 0, len(p))
		for _, idx := range p {
			in = append(in, blocks[idx])
		}
		got := MergeAnalysisCoverage(in)
		if i == 0 {
			first = got
			continue
		}
		if !reflect.DeepEqual(first, got) {
			t.Fatalf("permutation %v differs:\nfirst=%+v\ngot  =%+v", p, first, got)
		}
	}
	again := MergeAnalysisCoverage(blocks)
	if !reflect.DeepEqual(first, again) {
		t.Fatal("repeated merge is not deterministic")
	}
}

func TestNewerTimestamp(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want string
	}{
		{"empty left", "", "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"empty right", "2026-01-01T00:00:00Z", "", "2026-01-01T00:00:00Z"},
		{"both empty", "", "", ""},
		// 12:00+02:00 is 10:00Z, which is older than 11:00Z despite the larger wall-clock digits.
		{"rfc3339 compares by instant across offsets", "2026-01-01T12:00:00+02:00", "2026-01-01T11:00:00Z", "2026-01-01T11:00:00Z"},
		{"later instant wins", "2026-01-01T00:00:00Z", "2026-06-01T00:00:00Z", "2026-06-01T00:00:00Z"},
		{"lexical fallback when unparseable", "not-a-date-b", "not-a-date-a", "not-a-date-b"},
		{"lexical fallback when one unparseable", "2026-01-01T00:00:00Z", "zzz", "zzz"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := newerTimestamp(tc.a, tc.b); got != tc.want {
				t.Fatalf("newerTimestamp(%q,%q) = %q, want %q", tc.a, tc.b, got, tc.want)
			}
			if got := newerTimestamp(tc.b, tc.a); got != tc.want {
				t.Fatalf("newerTimestamp(%q,%q) = %q, want %q (symmetry)", tc.b, tc.a, got, tc.want)
			}
		})
	}
}

func TestSortedUniqueDropsEmptyAndDuplicates(t *testing.T) {
	got := sortedUnique([]string{"b", "", "a", "b", "a"})
	if want := []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sortedUnique = %v, want %v", got, want)
	}
	if got := sortedUnique(nil); got == nil || len(got) != 0 {
		t.Fatalf("sortedUnique(nil) = %v, want non-nil empty", got)
	}
}
