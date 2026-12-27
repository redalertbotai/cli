package domain

import (
	"sort"
	"strings"
	"time"
)

// ScaStatus values reported by the analysis engine for the SCA stage.
const (
	ScaStatusDegraded = "degraded"
	ScaStatusOK       = "ok"
	ScaStatusSkipped  = "skipped"
	ScaStatusDisabled = "disabled"
)

// ChecklistCoverage describes the checklist items applied to a batch.
type ChecklistCoverage struct {
	Contexts   int      `json:"contexts"`
	StackItems int      `json:"stackItems"`
	StackIDs   []string `json:"stackIds"`
}

// KnowledgeCoverage describes the retrieval-augmented knowledge used by a batch.
type KnowledgeCoverage struct {
	Enabled           bool              `json:"enabled"`
	Degraded          bool              `json:"degraded"`
	Queries           int               `json:"queries"`
	Chunks            int               `json:"chunks"`
	SurfaceCategories []string          `json:"surfaceCategories"`
	Checklists        ChecklistCoverage `json:"checklists"`
}

// ScaCoverage describes the software composition analysis stage of a batch.
type ScaCoverage struct {
	Status                 string             `json:"status"`
	Manifests              int                `json:"manifests"`
	DependenciesExtracted  int                `json:"dependenciesExtracted"`
	DependenciesQueried    int                `json:"dependenciesQueried"`
	DependenciesUnresolved int                `json:"dependenciesUnresolved"`
	ManifestCoverage       []ManifestCoverage `json:"manifestCoverage"`
	AdvisoryDBIngestedAt   string             `json:"advisoryDbIngestedAt"`
	CoveredEcosystems      []string           `json:"coveredEcosystems"`
	ObservedEcosystems     []string           `json:"observedEcosystems"`
	UncoveredEcosystems    []string           `json:"uncoveredEcosystems"`
}

// ManifestCoverage describes the SCA counters of a single dependency manifest.
// It is keyed by (Path, Ecosystem); the same manifest reported by several
// batches must be counted once. It is metadata only: it never carries source
// content or secrets.
type ManifestCoverage struct {
	Path                   string `json:"path"`
	Ecosystem              string `json:"ecosystem"`
	DependenciesExtracted  int    `json:"dependenciesExtracted"`
	DependenciesQueried    int    `json:"dependenciesQueried"`
	DependenciesUnresolved int    `json:"dependenciesUnresolved"`
}

// CoverageDiagnostics holds non-content counters about candidate handling.
type CoverageDiagnostics struct {
	CandidatesParsed   int `json:"candidatesParsed"`
	CandidatesDropped  int `json:"candidatesDropped"`
	LineRangesAdjusted int `json:"lineRangesAdjusted"`
}

// AnalysisCoverage is the per-batch coverage block returned by the analysis
// engine. It is metadata only: it never carries source code or secrets.
type AnalysisCoverage struct {
	Knowledge   KnowledgeCoverage   `json:"knowledge"`
	Sca         ScaCoverage         `json:"sca"`
	Diagnostics CoverageDiagnostics `json:"diagnostics"`
}

// MergeAnalysisCoverage aggregates per-batch coverage blocks deterministically.
// Nil entries are ignored. It returns nil when no entry carries coverage. The
// inputs are never mutated, and the result does not alias their slices. The
// output is independent of input order.
//
// SCA counters are derived from the union of per-manifest breakdowns keyed by
// (Path, Ecosystem) when every present block that reports manifests carries a
// breakdown; a manifest seen in several batches is counted once. When the
// breakdown is incomplete (legacy or mixed responses) the per-batch folded sums
// are kept and ManifestCoverage is reported as an empty, non-nil slice. The
// resulting SCA status passes through EffectiveScaStatus.
func MergeAnalysisCoverage(in []*AnalysisCoverage) *AnalysisCoverage {
	var present []*AnalysisCoverage
	for _, c := range in {
		if c != nil {
			present = append(present, c)
		}
	}
	if len(present) == 0 {
		return nil
	}

	out := &AnalysisCoverage{}
	out.Knowledge = KnowledgeCoverage{
		SurfaceCategories: []string{},
		Checklists:        ChecklistCoverage{StackIDs: []string{}},
	}
	out.Sca = ScaCoverage{
		Status:              ScaStatusDisabled,
		ManifestCoverage:    []ManifestCoverage{},
		CoveredEcosystems:   []string{},
		ObservedEcosystems:  []string{},
		UncoveredEcosystems: []string{},
	}

	var surface, stackIDs, covered, observed, uncovered []string
	statuses := make([]string, 0, len(present))
	var ingested string
	// breakdownComplete is only true when every present block that reports at
	// least one manifest also carries a per-manifest breakdown. Blocks without
	// manifests do not break the breakdown. Incomplete input (legacy or mixed)
	// falls back to the per-batch folded sums.
	breakdownComplete := true
	manifests := newManifestAccumulator()

	for _, c := range present {
		k := c.Knowledge
		out.Knowledge.Enabled = out.Knowledge.Enabled || k.Enabled
		out.Knowledge.Degraded = out.Knowledge.Degraded || k.Degraded
		out.Knowledge.Queries += k.Queries
		out.Knowledge.Chunks += k.Chunks
		surface = append(surface, k.SurfaceCategories...)
		out.Knowledge.Checklists.Contexts += k.Checklists.Contexts
		out.Knowledge.Checklists.StackItems += k.Checklists.StackItems
		stackIDs = append(stackIDs, k.Checklists.StackIDs...)

		s := c.Sca
		statuses = append(statuses, s.Status)
		out.Sca.Manifests += s.Manifests
		out.Sca.DependenciesExtracted += s.DependenciesExtracted
		out.Sca.DependenciesQueried += s.DependenciesQueried
		out.Sca.DependenciesUnresolved += s.DependenciesUnresolved
		if s.Manifests > 0 && len(s.ManifestCoverage) == 0 {
			breakdownComplete = false
		}
		manifests.add(s.ManifestCoverage)
		covered = append(covered, s.CoveredEcosystems...)
		observed = append(observed, s.ObservedEcosystems...)
		uncovered = append(uncovered, s.UncoveredEcosystems...)
		ingested = newerTimestamp(ingested, s.AdvisoryDBIngestedAt)

		d := c.Diagnostics
		out.Diagnostics.CandidatesParsed += d.CandidatesParsed
		out.Diagnostics.CandidatesDropped += d.CandidatesDropped
		out.Diagnostics.LineRangesAdjusted += d.LineRangesAdjusted
	}

	// Derive distinct counters from the per-manifest breakdown when complete;
	// otherwise keep the legacy per-batch folded sums and report an empty
	// (non-nil) breakdown so consumers can render the documented fallback.
	if breakdownComplete {
		entries := manifests.entries()
		out.Sca.Manifests = len(entries)
		out.Sca.DependenciesExtracted = 0
		out.Sca.DependenciesQueried = 0
		out.Sca.DependenciesUnresolved = 0
		for _, m := range entries {
			out.Sca.DependenciesExtracted += m.DependenciesExtracted
			out.Sca.DependenciesQueried += m.DependenciesQueried
			out.Sca.DependenciesUnresolved += m.DependenciesUnresolved
		}
		out.Sca.ManifestCoverage = entries
	} else {
		out.Sca.ManifestCoverage = []ManifestCoverage{}
	}

	out.Knowledge.SurfaceCategories = sortedUnique(surface)
	out.Knowledge.Checklists.StackIDs = sortedUnique(stackIDs)
	out.Sca.Status = mergeScaStatus(statuses)
	out.Sca.CoveredEcosystems = sortedUnique(covered)
	out.Sca.ObservedEcosystems = sortedUnique(observed)
	out.Sca.UncoveredEcosystems = sortedUnique(uncovered)
	out.Sca.AdvisoryDBIngestedAt = ingested
	out.Sca.Status = EffectiveScaStatus(out.Sca)
	return out
}

// manifestKey identifies a dependency manifest across batches. Two manifests
// collide only when both the relative path and the ecosystem match, so the
// same basename under different ecosystems (for example pom.xml/maven versus a
// hypothetical pom.xml/gradle) is never merged.
type manifestKey struct {
	Path      string
	Ecosystem string
}

// manifestAccumulator collects per-manifest coverage across batches, keeping the
// most complete entry per (Path, Ecosystem). It never aliases caller slices: the
// entries it stores are copies.
type manifestAccumulator struct {
	byKey map[manifestKey]ManifestCoverage
}

func newManifestAccumulator() *manifestAccumulator {
	return &manifestAccumulator{byKey: make(map[manifestKey]ManifestCoverage)}
}

// add records every entry, replacing the stored entry for a key only when the
// new one has a strictly greater (Extracted, Queried, Unresolved) tuple. Equal
// tuples keep the first entry seen, which makes the outcome independent of the
// input order because identical tuples are indistinguishable.
func (a *manifestAccumulator) add(entries []ManifestCoverage) {
	for _, raw := range entries {
		entry := ManifestCoverage{
			Path:                   raw.Path,
			Ecosystem:              raw.Ecosystem,
			DependenciesExtracted:  raw.DependenciesExtracted,
			DependenciesQueried:    raw.DependenciesQueried,
			DependenciesUnresolved: raw.DependenciesUnresolved,
		}
		key := manifestKey{Path: entry.Path, Ecosystem: entry.Ecosystem}
		if existing, ok := a.byKey[key]; ok && !manifestMoreComplete(entry, existing) {
			continue
		}
		a.byKey[key] = entry
	}
}

// entries returns a fresh slice ordered by Path then Ecosystem. The slice never
// aliases caller data because copies were stored by add.
func (a *manifestAccumulator) entries() []ManifestCoverage {
	out := make([]ManifestCoverage, 0, len(a.byKey))
	for _, entry := range a.byKey {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Ecosystem < out[j].Ecosystem
	})
	return out
}

// manifestMoreComplete reports whether candidate has a strictly greater
// (Extracted, Queried, Unresolved) tuple than current, compared lexicographically.
func manifestMoreComplete(candidate, current ManifestCoverage) bool {
	if candidate.DependenciesExtracted != current.DependenciesExtracted {
		return candidate.DependenciesExtracted > current.DependenciesExtracted
	}
	if candidate.DependenciesQueried != current.DependenciesQueried {
		return candidate.DependenciesQueried > current.DependenciesQueried
	}
	return candidate.DependenciesUnresolved > current.DependenciesUnresolved
}

// EffectiveScaStatus returns the honest SCA status. An "ok" status is downgraded
// to "degraded" when the SCA stage left dependencies unresolved, could not query
// every extracted dependency, or observed an ecosystem without advisory
// coverage. Any other status (already degraded, skipped or disabled) is returned
// unchanged so the engine's precedence is preserved.
func EffectiveScaStatus(s ScaCoverage) string {
	if s.Status != ScaStatusOK {
		return s.Status
	}
	if s.DependenciesUnresolved > 0 ||
		s.DependenciesQueried+s.DependenciesUnresolved < s.DependenciesExtracted ||
		len(s.UncoveredEcosystems) > 0 {
		return ScaStatusDegraded
	}
	return s.Status
}

// scaStatusRank orders statuses so a lower rank wins the precedence:
// degraded > ok > skipped > disabled.
func scaStatusRank(status string) int {
	switch status {
	case ScaStatusDegraded:
		return 0
	case ScaStatusOK:
		return 1
	case ScaStatusSkipped:
		return 2
	case ScaStatusDisabled:
		return 3
	default:
		return 4
	}
}

// mergeScaStatus picks the status with the highest precedence. Unknown statuses
// rank last. An empty input yields ScaStatusDisabled.
func mergeScaStatus(statuses []string) string {
	if len(statuses) == 0 {
		return ScaStatusDisabled
	}
	best := statuses[0]
	for _, s := range statuses[1:] {
		if scaStatusRank(s) < scaStatusRank(best) {
			best = s
		} else if scaStatusRank(s) == scaStatusRank(best) && s < best {
			best = s
		}
	}
	return best
}

// newerTimestamp returns the more recent of two advisory timestamps. Empty
// values lose to non-empty ones. When both parse as RFC3339 they are compared
// by instant; otherwise a stable lexical comparison decides. Ties on the
// instant fall back to lexical order, so the result is order-independent.
func newerTimestamp(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	if errA == nil && errB == nil {
		if !ta.Equal(tb) {
			if tb.After(ta) {
				return b
			}
			return a
		}
	}
	if b > a {
		return b
	}
	return a
}

// sortedUnique returns the sorted, de-duplicated, non-empty values as a non-nil slice.
func sortedUnique(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
