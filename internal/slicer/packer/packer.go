// Package packer groups scanned source files into cohesive analysis batches
// under a character budget. It is pure: it consumes the import graph, the
// already-read file contents and the parsed metadata, and performs no I/O.
//
// The packer never imports the slicer facade (which would create a cycle), so
// its configuration is the local Options struct; the facade converts its
// PackOptions into Options.
package packer

import (
	"errors"
	"slices"
	"sort"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
	"github.com/redalertbotai/red-alert-bot-cli/internal/slicer/graph"
)

// DefaultMaxPayloadChars is used when Options.MaxPayloadChars is <= 0.
const DefaultMaxPayloadChars = 500000

// jsonOverheadPerItem is the fixed structural cost charged per file or manifest
// to cover JSON keys, string escapes and the path/language/role metadata.
const jsonOverheadPerItem = 128

// Options configures the packer.
type Options struct {
	// MaxPayloadChars is the per-batch budget. Values <= 0 select DefaultMaxPayloadChars.
	MaxPayloadChars int
}

// languageEcosystems maps a source language to the manifest ecosystems that
// describe its dependencies. Manifests are attached only to batches whose
// languages match their ecosystem.
var languageEcosystems = map[string][]string{
	"go":         {"go"},
	"java":       {"maven", "gradle"},
	"python":     {"pypi"},
	"typescript": {"npm"},
	"javascript": {"npm"},
}

// itemCost returns the budgeted size of one item with the given content length.
func itemCost(contentLen int) int {
	return contentLen + jsonOverheadPerItem
}

// PackBatches builds the batch plan for the graph g.
//
// files supplies the contents and languages of every node in g, metas supplies
// each node's role (missing entries default to domain.RoleShared), and manifests
// are the dependency manifests to attach to matching batches.
//
// Seeds are visited by role precedence then path. Each seed opens a batch that
// is grown by a breadth-first walk over the import graph (both directions),
// visiting neighbours by role precedence then path. A file already placed as a
// primary member of another batch is reused only when it is shared, and then
// only as context. A file whose cost alone exceeds the budget is never
// truncated: it is listed in plan.Skipped with domain.SkipReasonBatchBudget.
//
// Output is deterministic: batches are emitted in seed order, files inside a
// batch by role precedence then path, manifests by path, and Skipped by path.
func PackBatches(g *graph.Graph, files []domain.SourceFile, metas map[string]domain.FileMetadata, manifests []domain.ManifestFile, opts Options) (domain.BatchPlan, error) {
	if g == nil {
		return domain.BatchPlan{}, errors.New("packer: nil graph")
	}
	budget := opts.MaxPayloadChars
	if budget <= 0 {
		budget = DefaultMaxPayloadChars
	}

	byPath := make(map[string]domain.SourceFile, len(files))
	for _, f := range files {
		if _, ok := byPath[f.Path]; !ok {
			byPath[f.Path] = f
		}
	}
	roleOf := func(p string) domain.FileRole {
		if m, ok := metas[p]; ok && m.Role != "" {
			return m.Role
		}
		return domain.RoleShared
	}
	// less orders paths by role precedence then path; it is total because paths are unique.
	less := func(a, b string) int {
		if c := domain.CompareRoles(roleOf(a), roleOf(b)); c != 0 {
			return c
		}
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		}
		return 0
	}

	var skipped []domain.SkippedFile
	oversized := map[string]bool{}
	var seeds []string
	for _, p := range g.Paths() {
		f, ok := byPath[p]
		if !ok {
			continue
		}
		if itemCost(len(f.Content)) > budget {
			oversized[p] = true
			skipped = append(skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBatchBudget})
			continue
		}
		seeds = append(seeds, p)
	}
	slices.SortStableFunc(seeds, less)

	assigned := map[string]bool{}
	var builders []*batchBuilder
	for _, seed := range seeds {
		if assigned[seed] {
			continue
		}
		b := newBatchBuilder(budget)
		b.add(byPath[seed], roleOf(seed))
		assigned[seed] = true

		queue := []string{seed}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nb := range neighbours(g, cur, less) {
				if oversized[nb] || b.has(nb) {
					continue
				}
				if _, ok := byPath[nb]; !ok {
					continue
				}
				if assigned[nb] && roleOf(nb) != domain.RoleShared {
					continue
				}
				if !b.fits(byPath[nb]) {
					continue
				}
				b.add(byPath[nb], roleOf(nb))
				assigned[nb] = true
				queue = append(queue, nb)
			}
		}
		builders = append(builders, b)
	}

	sortedManifests := slices.Clone(manifests)
	slices.SortFunc(sortedManifests, func(a, b domain.ManifestFile) int {
		switch {
		case a.Path < b.Path:
			return -1
		case a.Path > b.Path:
			return 1
		}
		return 0
	})
	for _, m := range sortedManifests {
		cost := itemCost(len(m.Content))
		if cost > budget {
			skipped = append(skipped, domain.SkippedFile{Path: m.Path, Reason: domain.SkipReasonBatchBudget})
			continue
		}
		// A manifest whose ecosystem matches no batch is not applicable to this
		// scan and is left out silently. A matching manifest that does not fit
		// any matching batch is reported as skipped for budget reasons.
		candidates, placed := 0, false
		for _, b := range builders {
			if !b.wantsEcosystem(m.Ecosystem) {
				continue
			}
			candidates++
			if b.manifestFits(cost) {
				b.addManifest(m)
				placed = true
			}
		}
		if candidates > 0 && !placed {
			skipped = append(skipped, domain.SkippedFile{Path: m.Path, Reason: domain.SkipReasonBatchBudget})
		}
	}

	return finalize(builders, skipped), nil
}

// neighbours returns the import-graph neighbours of p (imports and importers),
// deduplicated and ordered by less.
func neighbours(g *graph.Graph, p string, less func(a, b string) int) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range append(g.Neighbors(p), g.Importers(p)...) {
		if !seen[n] && n != p {
			seen[n] = true
			out = append(out, n)
		}
	}
	slices.SortFunc(out, less)
	return out
}

type batchBuilder struct {
	budget    int
	chars     int
	files     []domain.BatchFile
	inBatch   map[string]bool
	manifests []domain.ManifestFile
	ecos      map[string]bool
	languages map[string]bool
}

func newBatchBuilder(budget int) *batchBuilder {
	return &batchBuilder{
		budget:    budget,
		inBatch:   map[string]bool{},
		ecos:      map[string]bool{},
		languages: map[string]bool{},
	}
}

func (b *batchBuilder) has(p string) bool { return b.inBatch[p] }

func (b *batchBuilder) fits(f domain.SourceFile) bool {
	return b.chars+itemCost(len(f.Content)) <= b.budget
}

func (b *batchBuilder) add(f domain.SourceFile, role domain.FileRole) {
	b.files = append(b.files, domain.BatchFile{
		Path:      f.Path,
		Language:  f.Language,
		Role:      role,
		Content:   f.Content,
		SizeBytes: int64(len(f.Content)),
	})
	b.inBatch[f.Path] = true
	b.chars += itemCost(len(f.Content))
	b.languages[f.Language] = true
	for _, eco := range languageEcosystems[f.Language] {
		b.ecos[eco] = true
	}
}

func (b *batchBuilder) wantsEcosystem(eco string) bool { return b.ecos[eco] }

func (b *batchBuilder) manifestFits(cost int) bool {
	return b.chars+cost <= b.budget
}

func (b *batchBuilder) addManifest(m domain.ManifestFile) {
	b.manifests = append(b.manifests, m)
	b.chars += itemCost(len(m.Content))
}

// finalize converts the builders into the public plan with stable ordering.
func finalize(builders []*batchBuilder, skipped []domain.SkippedFile) domain.BatchPlan {
	plan := domain.BatchPlan{Skipped: skipped}
	distinct := map[string]bool{}
	for _, b := range builders {
		slices.SortStableFunc(b.files, func(x, y domain.BatchFile) int {
			if c := domain.CompareRoles(x.Role, y.Role); c != 0 {
				return c
			}
			switch {
			case x.Path < y.Path:
				return -1
			case x.Path > y.Path:
				return 1
			}
			return 0
		})
		sort.SliceStable(b.manifests, func(i, j int) bool { return b.manifests[i].Path < b.manifests[j].Path })
		for _, f := range b.files {
			distinct[f.Path] = true
		}
		plan.Batches = append(plan.Batches, domain.AnalysisBatch{
			Files:      b.files,
			Manifests:  b.manifests,
			TotalChars: b.chars,
		})
		plan.TotalChars += b.chars
	}
	for i := range plan.Batches {
		plan.Batches[i].Index = i + 1
		plan.Batches[i].Total = len(plan.Batches)
	}
	plan.TotalFiles = len(distinct)
	sort.SliceStable(plan.Skipped, func(i, j int) bool { return plan.Skipped[i].Path < plan.Skipped[j].Path })
	return plan
}
