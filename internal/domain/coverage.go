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
	Status                string   `json:"status"`
	Manifests             int      `json:"manifests"`
	DependenciesExtracted int      `json:"dependenciesExtracted"`
	DependenciesQueried   int      `json:"dependenciesQueried"`
	AdvisoryDBIngestedAt  string   `json:"advisoryDbIngestedAt"`
	CoveredEcosystems     []string `json:"coveredEcosystems"`
	ObservedEcosystems    []string `json:"observedEcosystems"`
	UncoveredEcosystems   []string `json:"uncoveredEcosystems"`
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
		CoveredEcosystems:   []string{},
		ObservedEcosystems:  []string{},
		UncoveredEcosystems: []string{},
	}

	var surface, stackIDs, covered, observed, uncovered []string
	statuses := make([]string, 0, len(present))
	var ingested string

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
		covered = append(covered, s.CoveredEcosystems...)
		observed = append(observed, s.ObservedEcosystems...)
		uncovered = append(uncovered, s.UncoveredEcosystems...)
		ingested = newerTimestamp(ingested, s.AdvisoryDBIngestedAt)

		d := c.Diagnostics
		out.Diagnostics.CandidatesParsed += d.CandidatesParsed
		out.Diagnostics.CandidatesDropped += d.CandidatesDropped
		out.Diagnostics.LineRangesAdjusted += d.LineRangesAdjusted
	}

	out.Knowledge.SurfaceCategories = sortedUnique(surface)
	out.Knowledge.Checklists.StackIDs = sortedUnique(stackIDs)
	out.Sca.Status = mergeScaStatus(statuses)
	out.Sca.CoveredEcosystems = sortedUnique(covered)
	out.Sca.ObservedEcosystems = sortedUnique(observed)
	out.Sca.UncoveredEcosystems = sortedUnique(uncovered)
	out.Sca.AdvisoryDBIngestedAt = ingested
	return out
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
