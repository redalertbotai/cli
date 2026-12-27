package domain

import (
	"reflect"
	"testing"
)

// scaBlock builds a single-batch coverage block carrying only SCA data.
func scaBlock(s ScaCoverage) *AnalysisCoverage {
	return &AnalysisCoverage{Sca: s}
}

// identicalPomBatches returns n identical SCA blocks for one pom.xml/maven
// manifest with 13 extracted, 5 queried and 8 unresolved dependencies reported
// by every batch.
func identicalPomBatches(n int) []*AnalysisCoverage {
	pom := ManifestCoverage{
		Path:                   "pom.xml",
		Ecosystem:              "maven",
		DependenciesExtracted:  13,
		DependenciesQueried:    5,
		DependenciesUnresolved: 8,
	}
	blocks := make([]*AnalysisCoverage, 0, n)
	for i := 0; i < n; i++ {
		blocks = append(blocks, scaBlock(ScaCoverage{
			Status:                 ScaStatusOK,
			Manifests:              1,
			DependenciesExtracted:  13,
			DependenciesQueried:    5,
			DependenciesUnresolved: 8,
			ManifestCoverage:       []ManifestCoverage{pom},
			CoveredEcosystems:      []string{"maven"},
			ObservedEcosystems:     []string{"maven"},
		}))
	}
	return blocks
}

func TestMergeAnalysisCoverageDistinctThreeBatches(t *testing.T) {
	blocks := identicalPomBatches(3)
	got := MergeAnalysisCoverage(blocks)
	if got == nil {
		t.Fatal("expected merged coverage")
	}
	if got.Sca.Manifests != 1 {
		t.Errorf("manifests = %d, want 1 (distinct across batches)", got.Sca.Manifests)
	}
	if got.Sca.DependenciesExtracted != 13 {
		t.Errorf("dependenciesExtracted = %d, want 13", got.Sca.DependenciesExtracted)
	}
	if got.Sca.DependenciesQueried != 5 {
		t.Errorf("dependenciesQueried = %d, want 5", got.Sca.DependenciesQueried)
	}
	if got.Sca.DependenciesUnresolved != 8 {
		t.Errorf("dependenciesUnresolved = %d, want 8", got.Sca.DependenciesUnresolved)
	}
	if got.Sca.Status != ScaStatusDegraded {
		t.Errorf("status = %q, want %q", got.Sca.Status, ScaStatusDegraded)
	}
	want := []ManifestCoverage{{
		Path:                   "pom.xml",
		Ecosystem:              "maven",
		DependenciesExtracted:  13,
		DependenciesQueried:    5,
		DependenciesUnresolved: 8,
	}}
	if !reflect.DeepEqual(got.Sca.ManifestCoverage, want) {
		t.Errorf("manifestCoverage = %+v, want %+v", got.Sca.ManifestCoverage, want)
	}
}

func TestMergeAnalysisCoveragePermutationsAndImmutability(t *testing.T) {
	blocks := identicalPomBatches(3)
	// Snapshot the inputs to prove the merge neither mutates nor aliases them.
	before := make([]ScaCoverage, len(blocks))
	for i, b := range blocks {
		before[i] = b.Sca
		before[i].ManifestCoverage = append([]ManifestCoverage(nil), b.Sca.ManifestCoverage...)
	}

	perms := [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}, {2, 0, 1}, {1, 2, 0}, {0, 2, 1}}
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

	for i, b := range blocks {
		if !reflect.DeepEqual(b.Sca, before[i]) {
			t.Fatalf("input block %d mutated:\n got %+v\nwant %+v", i, b.Sca, before[i])
		}
	}

	// Mutating the result must not leak into the input slices.
	first.Sca.ManifestCoverage[0].Path = "changed.xml"
	if blocks[0].Sca.ManifestCoverage[0].Path != "pom.xml" {
		t.Fatal("result aliases input ManifestCoverage slice")
	}
}

func TestMergeAnalysisCoverageMultiManifestMultiEcosystem(t *testing.T) {
	pomBlock := scaBlock(ScaCoverage{
		Status:    ScaStatusOK,
		Manifests: 1,
		ManifestCoverage: []ManifestCoverage{{
			Path: "pom.xml", Ecosystem: "maven",
			DependenciesExtracted: 13, DependenciesQueried: 13, DependenciesUnresolved: 0,
		}},
		ObservedEcosystems: []string{"maven"},
		CoveredEcosystems:  []string{"maven"},
	})
	npmBlock := scaBlock(ScaCoverage{
		Status:    ScaStatusOK,
		Manifests: 1,
		ManifestCoverage: []ManifestCoverage{{
			Path: "package.json", Ecosystem: "npm",
			DependenciesExtracted: 4, DependenciesQueried: 4, DependenciesUnresolved: 0,
		}},
		ObservedEcosystems: []string{"npm"},
		CoveredEcosystems:  []string{"npm"},
	})
	pipBlock := scaBlock(ScaCoverage{
		Status:    ScaStatusOK,
		Manifests: 1,
		ManifestCoverage: []ManifestCoverage{{
			Path: "requirements.txt", Ecosystem: "pip",
			DependenciesExtracted: 6, DependenciesQueried: 5, DependenciesUnresolved: 1,
		}},
		ObservedEcosystems: []string{"pip"},
		CoveredEcosystems:  []string{"pip"},
	})
	goBlock := scaBlock(ScaCoverage{
		Status:    ScaStatusOK,
		Manifests: 1,
		ManifestCoverage: []ManifestCoverage{{
			// A manifest with all-zero counters must still be retained.
			Path: "go.mod", Ecosystem: "go",
		}},
		ObservedEcosystems: []string{"go"},
		CoveredEcosystems:  []string{"go"},
	})

	got := MergeAnalysisCoverage([]*AnalysisCoverage{goBlock, pipBlock, npmBlock, pomBlock})
	if got == nil {
		t.Fatal("expected merged coverage")
	}
	if got.Sca.Manifests != 4 {
		t.Errorf("manifests = %d, want 4", got.Sca.Manifests)
	}
	if got.Sca.DependenciesExtracted != 23 {
		t.Errorf("dependenciesExtracted = %d, want 23", got.Sca.DependenciesExtracted)
	}
	if got.Sca.DependenciesQueried != 22 {
		t.Errorf("dependenciesQueried = %d, want 22", got.Sca.DependenciesQueried)
	}
	if got.Sca.DependenciesUnresolved != 1 {
		t.Errorf("dependenciesUnresolved = %d, want 1", got.Sca.DependenciesUnresolved)
	}
	// Entries ordered by Path then Ecosystem; go.mod zero counters preserved.
	order := make([]string, 0, len(got.Sca.ManifestCoverage))
	for _, m := range got.Sca.ManifestCoverage {
		order = append(order, m.Path+"/"+m.Ecosystem)
	}
	want := []string{"go.mod/go", "package.json/npm", "pom.xml/maven", "requirements.txt/pip"}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("manifestCoverage order = %v, want %v", order, want)
	}
}

func TestMergeAnalysisCoverageSelectsMostCompleteEntry(t *testing.T) {
	// The same (path, ecosystem) reported with different counters across batches
	// reduces to the single most complete tuple regardless of input order.
	partial := ManifestCoverage{
		Path: "pom.xml", Ecosystem: "maven",
		DependenciesExtracted: 13, DependenciesQueried: 2, DependenciesUnresolved: 11,
	}
	complete := ManifestCoverage{
		Path: "pom.xml", Ecosystem: "maven",
		DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8,
	}
	partialBlock := scaBlock(ScaCoverage{
		Status: ScaStatusOK, Manifests: 1,
		ManifestCoverage: []ManifestCoverage{partial},
	})
	completeBlock := scaBlock(ScaCoverage{
		Status: ScaStatusOK, Manifests: 1,
		ManifestCoverage: []ManifestCoverage{complete},
	})

	for _, in := range [][]*AnalysisCoverage{
		{partialBlock, completeBlock},
		{completeBlock, partialBlock},
	} {
		got := MergeAnalysisCoverage(in)
		if got.Sca.Manifests != 1 {
			t.Fatalf("manifests = %d, want 1", got.Sca.Manifests)
		}
		want := []ManifestCoverage{complete}
		if !reflect.DeepEqual(got.Sca.ManifestCoverage, want) {
			t.Fatalf("manifestCoverage = %+v, want the most complete entry %+v", got.Sca.ManifestCoverage, want)
		}
		if got.Sca.DependenciesQueried != 5 || got.Sca.DependenciesUnresolved != 8 {
			t.Errorf("aggregated counters = queried %d unresolved %d, want 5/8", got.Sca.DependenciesQueried, got.Sca.DependenciesUnresolved)
		}
	}
}

func TestMergeAnalysisCoverageLegacyFallbackKeepsSums(t *testing.T) {
	legacy := func() *AnalysisCoverage {
		return scaBlock(ScaCoverage{
			Status:                 ScaStatusOK,
			Manifests:              1,
			DependenciesExtracted:  13,
			DependenciesQueried:    5,
			DependenciesUnresolved: 8,
		})
	}
	got := MergeAnalysisCoverage([]*AnalysisCoverage{legacy(), legacy(), legacy()})
	if got == nil {
		t.Fatal("expected merged coverage")
	}
	// Legacy fallback keeps the per-batch folded sums.
	if got.Sca.Manifests != 3 || got.Sca.DependenciesExtracted != 39 || got.Sca.DependenciesQueried != 15 || got.Sca.DependenciesUnresolved != 24 {
		t.Errorf("legacy sums = %+v, want manifests 3 extracted 39 queried 15 unresolved 24", got.Sca)
	}
	if got.Sca.ManifestCoverage == nil {
		t.Fatal("manifestCoverage must be a non-nil empty slice in the fallback")
	}
	if len(got.Sca.ManifestCoverage) != 0 {
		t.Errorf("manifestCoverage = %+v, want empty in the fallback", got.Sca.ManifestCoverage)
	}
	// Unresolved > 0 forces degraded even though every batch reported ok.
	if got.Sca.Status != ScaStatusDegraded {
		t.Errorf("status = %q, want %q", got.Sca.Status, ScaStatusDegraded)
	}
}

func TestMergeAnalysisCoverageMixedFallsBackToSums(t *testing.T) {
	// One batch carries a breakdown, another does not: the breakdown is
	// incomplete, so the merge conservatively falls back to the folded sums.
	withBreakdown := scaBlock(ScaCoverage{
		Status:                 ScaStatusOK,
		Manifests:              1,
		DependenciesExtracted:  13,
		DependenciesQueried:    5,
		DependenciesUnresolved: 8,
		ManifestCoverage: []ManifestCoverage{{
			Path: "pom.xml", Ecosystem: "maven",
			DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8,
		}},
	})
	legacy := scaBlock(ScaCoverage{
		Status:                 ScaStatusOK,
		Manifests:              1,
		DependenciesExtracted:  13,
		DependenciesQueried:    5,
		DependenciesUnresolved: 8,
	})

	got := MergeAnalysisCoverage([]*AnalysisCoverage{withBreakdown, legacy})
	if got == nil {
		t.Fatal("expected merged coverage")
	}
	if got.Sca.Manifests != 2 || got.Sca.DependenciesExtracted != 26 || got.Sca.DependenciesQueried != 10 || got.Sca.DependenciesUnresolved != 16 {
		t.Errorf("mixed merge = %+v, want folded sums manifests 2 extracted 26 queried 10 unresolved 16", got.Sca)
	}
	if got.Sca.ManifestCoverage == nil || len(got.Sca.ManifestCoverage) != 0 {
		t.Errorf("manifestCoverage = %+v, want non-nil empty slice in the fallback", got.Sca.ManifestCoverage)
	}
}

func TestMergeAnalysisCoverageEmptyManifestBlockDoesNotBreakdown(t *testing.T) {
	// A block with Manifests == 0 carries no breakdown requirement, so a
	// complete breakdown elsewhere still drives the distinct counters.
	breakdown := scaBlock(ScaCoverage{
		Status:    ScaStatusOK,
		Manifests: 1,
		ManifestCoverage: []ManifestCoverage{{
			Path: "go.mod", Ecosystem: "go",
			DependenciesExtracted: 3, DependenciesQueried: 3,
		}},
	})
	emptyBlock := scaBlock(ScaCoverage{Status: ScaStatusOK})

	got := MergeAnalysisCoverage([]*AnalysisCoverage{emptyBlock, breakdown})
	if got.Sca.Manifests != 1 || got.Sca.DependenciesExtracted != 3 || got.Sca.DependenciesQueried != 3 {
		t.Errorf("distinct counters = %+v, want manifests 1 extracted 3 queried 3", got.Sca)
	}
	if len(got.Sca.ManifestCoverage) != 1 {
		t.Errorf("manifestCoverage = %+v, want the single breakdown entry", got.Sca.ManifestCoverage)
	}
}

func TestMergeAnalysisCoverageForcesDegradedWhenUnresolved(t *testing.T) {
	// Input already reports ok while unresolved > 0; the merge must force
	// degraded based on the honest EffectiveScaStatus rule.
	block := scaBlock(ScaCoverage{
		Status:                 ScaStatusOK,
		Manifests:              1,
		DependenciesExtracted:  13,
		DependenciesQueried:    5,
		DependenciesUnresolved: 8,
		ManifestCoverage: []ManifestCoverage{{
			Path: "pom.xml", Ecosystem: "maven",
			DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8,
		}},
	})
	got := MergeAnalysisCoverage([]*AnalysisCoverage{block})
	if got.Sca.Status != ScaStatusDegraded {
		t.Errorf("status = %q, want %q", got.Sca.Status, ScaStatusDegraded)
	}
}

func TestEffectiveScaStatus(t *testing.T) {
	tests := []struct {
		name string
		in   ScaCoverage
		want string
	}{
		{
			name: "ok with unresolved downgrades",
			in:   ScaCoverage{Status: ScaStatusOK, DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8},
			want: ScaStatusDegraded,
		},
		{
			name: "ok with queried gap downgrades",
			in:   ScaCoverage{Status: ScaStatusOK, DependenciesExtracted: 10, DependenciesQueried: 7},
			want: ScaStatusDegraded,
		},
		{
			name: "ok with unresolved ecosystems downgrades",
			in:   ScaCoverage{Status: ScaStatusOK, DependenciesExtracted: 5, DependenciesQueried: 5, UncoveredEcosystems: []string{"go"}},
			want: ScaStatusDegraded,
		},
		{
			name: "ok consistent stays ok",
			in:   ScaCoverage{Status: ScaStatusOK, DependenciesExtracted: 5, DependenciesQueried: 5},
			want: ScaStatusOK,
		},
		{
			name: "ok queried plus unresolved covers extracted",
			in:   ScaCoverage{Status: ScaStatusOK, DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8},
			want: ScaStatusDegraded,
		},
		{
			name: "degraded stays degraded",
			in:   ScaCoverage{Status: ScaStatusDegraded, DependenciesExtracted: 5, DependenciesQueried: 5},
			want: ScaStatusDegraded,
		},
		{
			name: "disabled stays disabled",
			in:   ScaCoverage{Status: ScaStatusDisabled, DependenciesUnresolved: 8},
			want: ScaStatusDisabled,
		},
		{
			name: "skipped stays skipped",
			in:   ScaCoverage{Status: ScaStatusSkipped, UncoveredEcosystems: []string{"go"}},
			want: ScaStatusSkipped,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveScaStatus(tc.in); got != tc.want {
				t.Fatalf("EffectiveScaStatus(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
