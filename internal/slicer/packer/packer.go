// Package packer groups scanned source files into cohesive analysis batches
// under a character budget. It is pure: it consumes the import graph, the
// already-read file contents and the parsed metadata, and performs no I/O.
//
// The packer never imports the slicer facade (which would create a cycle), so
// its configuration is the local Options struct; the facade converts its
// PackOptions into Options.
package packer

import (
	"encoding/json"
	"errors"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/graph"
)

const (
	// DefaultMaxPayloadChars is used when Options.MaxPayloadChars is <= 0.
	DefaultMaxPayloadChars = 500000
	// DefaultEnvelopeChars is a conservative allowance for the serialized
	// request envelope and standard run metadata when Options.EnvelopeChars is
	// <= 0. Callers that know the request metadata should pass its serialized
	// cost through Options.EnvelopeChars.
	DefaultEnvelopeChars = 512
)

// Options configures the packer.
type Options struct {
	// MaxPayloadChars is the per-batch budget. Values <= 0 select DefaultMaxPayloadChars.
	MaxPayloadChars int
	// EnvelopeChars is the serialized character cost of the root request
	// envelope around the files and manifests arrays (request metadata and
	// per-batch counters). Values <= 0 select DefaultEnvelopeChars.
	EnvelopeChars int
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

// fileWireSize mirrors the file item serialized by the API client. Keeping the
// exact JSON tags and field order makes its marshaled length equal to the item
// written inside the request's files array, including encoding/json's escaping
// of <, >, & and control characters.
type fileWireSize struct {
	Path     string `json:"path"`
	Language string `json:"language"`
	Role     string `json:"role"`
	Content  string `json:"content"`
}

// manifestWireSize mirrors the manifest item serialized by the API client.
type manifestWireSize struct {
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"`
	Content   string `json:"content"`
}

// fileItemCost returns the exact serialized JSON length of one file item.
func fileItemCost(f domain.BatchFile) int {
	raw, err := json.Marshal(fileWireSize{
		Path:     f.Path,
		Language: f.Language,
		Role:     string(f.Role),
		Content:  string(f.Content),
	})
	if err != nil {
		return jsonUpperBound(f.Path) + jsonUpperBound(f.Language) +
			jsonUpperBound(string(f.Role)) + jsonUpperBound(string(f.Content)) + 64
	}
	return len(raw)
}

// manifestItemCost returns the exact serialized JSON length of one manifest item.
func manifestItemCost(m domain.ManifestFile) int {
	raw, err := json.Marshal(manifestWireSize{
		Path:      m.Path,
		Ecosystem: m.Ecosystem,
		Content:   string(m.Content),
	})
	if err != nil {
		return jsonUpperBound(m.Path) + jsonUpperBound(m.Ecosystem) +
			jsonUpperBound(string(m.Content)) + 48
	}
	return len(raw)
}

// jsonUpperBound bounds the encoded length of a JSON string: every byte can
// expand to at most six characters (\u00XX), plus the surrounding quotes.
func jsonUpperBound(s string) int {
	return 6*len(s) + 2
}

// itemCosts caches the exact JSON item cost per path so each body is marshaled
// once per PackBatches call.
type itemCosts struct {
	files     map[string]int
	manifests map[string]int
}

func newItemCosts(byPath map[string]domain.SourceFile, roleOf func(string) domain.FileRole, manifests []domain.ManifestFile) *itemCosts {
	c := &itemCosts{
		files:     make(map[string]int, len(byPath)),
		manifests: make(map[string]int, len(manifests)),
	}
	for p, f := range byPath {
		c.files[p] = fileItemCost(domain.BatchFile{
			Path:     f.Path,
			Language: f.Language,
			Role:     roleOf(p),
			Content:  f.Content,
		})
	}
	for _, m := range manifests {
		if _, ok := c.manifests[m.Path]; !ok {
			c.manifests[m.Path] = manifestItemCost(m)
		}
	}
	return c
}

func (c *itemCosts) file(f domain.BatchFile) int {
	if cost, ok := c.files[f.Path]; ok {
		return cost
	}
	return fileItemCost(f)
}

func (c *itemCosts) manifest(m domain.ManifestFile) int {
	if cost, ok := c.manifests[m.Path]; ok {
		return cost
	}
	return manifestItemCost(m)
}

// PackBatches builds the batch plan for the graph g.
//
// First, seeds are visited by role precedence then path. Each seed opens a
// cohesive group that is grown by a breadth-first walk over the import graph
// (both directions), visiting neighbours by role precedence then path. A file
// already placed as a primary member of another group is reused only when it
// is shared, and then only as context. A group whose files alone exceed the
// budget is never truncated: its files are listed in plan.Skipped with
// domain.SkipReasonBatchBudget.
//
// Second, the cohesive groups are consolidated by First-Fit Decreasing
// bin-packing: larger groups are considered first and placed into the first
// batch whose effective cost, including deduplicated manifests and their JSON
// item costs, fits the budget. Ties in group size are broken by the
// lexicographically smallest path in the group, and then by the full sorted
// path list, so the output is deterministic.
//
// Manifests are deduplicated per batch and attached only when their ecosystem
// matches the batch and they are the manifest of an ancestor directory of a
// matching file (or a root manifest). Closer ancestor manifests are considered
// first, while root manifests are kept whenever budget allows.
//
// Output is deterministic: batches are emitted in bin order, files inside a
// batch by role precedence then path, manifests by path, and Skipped by path.
//
// A batch's budgeted size is the serialized JSON cost of the root request
// envelope (Options.EnvelopeChars) plus each file/manifest item marshaled with
// the same fields and tags as the API client, including JSON string escaping
// and the commas separating array elements.
func PackBatches(g *graph.Graph, files []domain.SourceFile, metas map[string]domain.FileMetadata, manifests []domain.ManifestFile, opts Options) (domain.BatchPlan, error) {
	if g == nil {
		return domain.BatchPlan{}, errors.New("packer: nil graph")
	}
	budget := opts.MaxPayloadChars
	if budget <= 0 {
		budget = DefaultMaxPayloadChars
	}
	envelope := opts.EnvelopeChars
	if envelope <= 0 {
		envelope = DefaultEnvelopeChars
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

	allManifests := uniqueManifests(manifests)
	costs := newItemCosts(byPath, roleOf, allManifests)

	var skipped []domain.SkippedFile
	oversized := map[string]bool{}
	var seeds []string
	for _, p := range g.Paths() {
		f, ok := byPath[p]
		if !ok {
			continue
		}
		bf := batchFileFrom(f, roleOf(p))
		if envelope+costs.file(bf) > budget {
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
		b := newBatchBuilder(budget, envelope, costs)
		b.addBatchFile(batchFileFrom(byPath[seed], roleOf(seed)))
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
				nbFile := batchFileFrom(byPath[nb], roleOf(nb))
				if !b.fits(nbFile) {
					continue
				}
				b.addBatchFile(nbFile)
				assigned[nb] = true
				queue = append(queue, nb)
			}
		}
		builders = append(builders, b)
	}

	candidateManifests := make([]domain.ManifestFile, 0, len(allManifests))
	for _, m := range allManifests {
		if envelope+costs.manifest(m) > budget {
			skipped = append(skipped, domain.SkippedFile{Path: m.Path, Reason: domain.SkipReasonBatchBudget})
			continue
		}
		candidateManifests = append(candidateManifests, m)
	}

	bins, groupSkipped := packGroupsFFD(builders, budget, envelope, costs, candidateManifests)
	skipped = append(skipped, groupSkipped...)

	attached := map[string]bool{}
	for _, b := range bins {
		for _, m := range b.manifests {
			attached[m.Path] = true
		}
	}
	for _, m := range candidateManifests {
		if attached[m.Path] {
			continue
		}
		for _, b := range bins {
			if manifestAppliesToBatch(b, m) {
				skipped = append(skipped, domain.SkippedFile{Path: m.Path, Reason: domain.SkipReasonBatchBudget})
				break
			}
		}
	}

	return finalize(bins, skipped), nil
}

// uniqueManifests collapses manifests with the same path, preserving the first
// one seen after sorting by path for deterministic input handling.
func uniqueManifests(manifests []domain.ManifestFile) []domain.ManifestFile {
	sorted := slices.Clone(manifests)
	slices.SortStableFunc(sorted, func(a, b domain.ManifestFile) int {
		switch {
		case a.Path < b.Path:
			return -1
		case a.Path > b.Path:
			return 1
		}
		return 0
	})
	out := make([]domain.ManifestFile, 0, len(sorted))
	seen := map[string]bool{}
	for _, m := range sorted {
		if seen[m.Path] {
			continue
		}
		seen[m.Path] = true
		out = append(out, m)
	}
	return out
}

// packGroup is one atomic cohesive group produced by the first pass.
type packGroup struct {
	// standalone is the batch built from this group's files alone, including
	// the manifests that fit when it is not merged with other groups.
	standalone *batchBuilder
	// minPath is the lexicographically smallest file path in the group.
	minPath string
	// paths is the sorted list of file paths, used as a total tie-breaker.
	paths []string
}

// packGroupsFFD runs the First-Fit Decreasing consolidation over the cohesive
// groups. Groups are ordered by effective standalone cost descending, then by
// their smallest path, then by their full sorted path list.
func packGroupsFFD(builders []*batchBuilder, budget, envelope int, costs *itemCosts, manifests []domain.ManifestFile) ([]*batchBuilder, []domain.SkippedFile) {
	var skipped []domain.SkippedFile
	groups := make([]packGroup, 0, len(builders))
	for _, b := range builders {
		standalone := evaluateUnion(budget, envelope, costs, [][]domain.BatchFile{b.files}, manifests, false)
		if standalone == nil {
			for _, f := range b.files {
				skipped = append(skipped, domain.SkippedFile{Path: f.Path, Reason: domain.SkipReasonBatchBudget})
			}
			continue
		}
		paths := make([]string, 0, len(b.files))
		for _, f := range b.files {
			paths = append(paths, f.Path)
		}
		sort.Strings(paths)
		groups = append(groups, packGroup{
			standalone: standalone,
			minPath:    paths[0],
			paths:      paths,
		})
	}

	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].standalone.chars != groups[j].standalone.chars {
			return groups[i].standalone.chars > groups[j].standalone.chars
		}
		if groups[i].minPath != groups[j].minPath {
			return groups[i].minPath < groups[j].minPath
		}
		return slices.Compare(groups[i].paths, groups[j].paths) < 0
	})

	bins := make([]*batchBuilder, 0, len(groups))
	for _, grp := range groups {
		placed := false
		for i, bin := range bins {
			candidate := evaluateUnion(budget, envelope, costs, [][]domain.BatchFile{bin.files, grp.standalone.files}, manifests, true)
			if candidate == nil {
				continue
			}
			bins[i] = candidate
			placed = true
			break
		}
		if !placed {
			bins = append(bins, grp.standalone)
		}
	}
	return bins, skipped
}

// evaluateUnion builds a batch from the deduplicated union of the given file
// sets. It returns nil when the files alone exceed the budget, or when
// requireAllManifests is true and the relevant manifests do not fit with them.
// When requireAllManifests is false, relevant manifests are attached in
// priority order while they fit the remaining budget.
func evaluateUnion(budget, envelope int, costs *itemCosts, fileSets [][]domain.BatchFile, manifests []domain.ManifestFile, requireAllManifests bool) *batchBuilder {
	b := newBatchBuilder(budget, envelope, costs)
	for _, set := range fileSets {
		for _, f := range set {
			b.addBatchFile(f)
		}
	}
	if b.chars > budget {
		return nil
	}
	relevant := relevantManifests(b.files, manifests)
	if requireAllManifests {
		total := b.chars
		for i, m := range relevant {
			if i > 0 {
				total++
			}
			total += costs.manifest(m)
		}
		if total > budget {
			return nil
		}
		for _, m := range relevant {
			b.addManifest(m)
		}
		return b
	}
	for _, m := range relevant {
		if b.manifestFits(costs.manifest(m)) {
			b.addManifest(m)
		}
	}
	return b
}

// relevantManifests returns the manifests applicable to files, ordered by
// proximity (deeper ancestor directories first) and then by path. Manifests
// with a matching ecosystem are included only when they are at the root or in
// an ancestor directory of a file that uses that ecosystem.
func relevantManifests(files []domain.BatchFile, manifests []domain.ManifestFile) []domain.ManifestFile {
	type rankedManifest struct {
		manifest domain.ManifestFile
		depth    int
	}
	neededEcosystems := map[string]bool{}
	for _, f := range files {
		for _, eco := range languageEcosystems[f.Language] {
			neededEcosystems[eco] = true
		}
	}
	ranked := make([]rankedManifest, 0, len(manifests))
	for _, m := range manifests {
		if !neededEcosystems[m.Ecosystem] {
			continue
		}
		dir := manifestDir(m.Path)
		if dir != "." && !hasFileUnderWithEcosystem(files, dir, m.Ecosystem) {
			continue
		}
		ranked = append(ranked, rankedManifest{manifest: m, depth: pathDepth(dir)})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].depth != ranked[j].depth {
			return ranked[i].depth > ranked[j].depth
		}
		return ranked[i].manifest.Path < ranked[j].manifest.Path
	})
	out := make([]domain.ManifestFile, 0, len(ranked))
	for _, r := range ranked {
		out = append(out, r.manifest)
	}
	return out
}

// manifestAppliesToBatch reports whether m is relevant to an already built
// batch, considering both ecosystems and directory ancestry.
func manifestAppliesToBatch(b *batchBuilder, m domain.ManifestFile) bool {
	if !b.wantsEcosystem(m.Ecosystem) {
		return false
	}
	dir := manifestDir(m.Path)
	if dir == "." {
		return true
	}
	return hasFileUnderWithEcosystem(b.files, dir, m.Ecosystem)
}

// hasFileUnderWithEcosystem reports whether any file lies beneath dir and uses
// the manifest ecosystem.
func hasFileUnderWithEcosystem(files []domain.BatchFile, dir, ecosystem string) bool {
	prefix := dir + "/"
	for _, f := range files {
		if !languageUsesEcosystem(f.Language, ecosystem) {
			continue
		}
		if strings.HasPrefix(f.Path, prefix) {
			return true
		}
	}
	return false
}

// languageUsesEcosystem reports whether language maps to ecosystem.
func languageUsesEcosystem(language, ecosystem string) bool {
	for _, eco := range languageEcosystems[language] {
		if eco == ecosystem {
			return true
		}
	}
	return false
}

// manifestDir returns the cleaned slash-separated directory of a manifest path.
func manifestDir(p string) string {
	clean := strings.Trim(path.Clean(strings.ReplaceAll(p, "\\", "/")), "/")
	dir := path.Dir(clean)
	if dir == "" || dir == "." {
		return "."
	}
	return dir
}

// pathDepth returns the number of directory segments in a manifest directory.
func pathDepth(dir string) int {
	if dir == "." || dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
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
	budget        int
	chars         int
	costs         *itemCosts
	files         []domain.BatchFile
	inBatch       map[string]bool
	manifests     []domain.ManifestFile
	manifestPaths map[string]bool
	ecos          map[string]bool
	languages     map[string]bool
}

func newBatchBuilder(budget, envelope int, costs *itemCosts) *batchBuilder {
	return &batchBuilder{
		budget:        budget,
		chars:         envelope,
		costs:         costs,
		inBatch:       map[string]bool{},
		manifestPaths: map[string]bool{},
		ecos:          map[string]bool{},
		languages:     map[string]bool{},
	}
}

func (b *batchBuilder) has(p string) bool { return b.inBatch[p] }

// batchFileFrom converts a scanned source file into a batch item.
func batchFileFrom(f domain.SourceFile, role domain.FileRole) domain.BatchFile {
	return domain.BatchFile{
		Path:      f.Path,
		Language:  f.Language,
		Role:      role,
		Content:   f.Content,
		SizeBytes: int64(len(f.Content)),
	}
}

// fileAddCost returns the incremental serialized cost of adding f, including
// the comma that separates it from the previous file in the JSON array.
func (b *batchBuilder) fileAddCost(f domain.BatchFile) int {
	cost := b.costs.file(f)
	if len(b.files) > 0 {
		cost++
	}
	return cost
}

func (b *batchBuilder) fits(f domain.BatchFile) bool {
	return b.chars+b.fileAddCost(f) <= b.budget
}

func (b *batchBuilder) addBatchFile(f domain.BatchFile) {
	if b.inBatch[f.Path] {
		return
	}
	b.chars += b.fileAddCost(f)
	b.files = append(b.files, f)
	b.inBatch[f.Path] = true
	b.languages[f.Language] = true
	for _, eco := range languageEcosystems[f.Language] {
		b.ecos[eco] = true
	}
}

func (b *batchBuilder) wantsEcosystem(eco string) bool { return b.ecos[eco] }

func (b *batchBuilder) manifestFits(itemCost int) bool {
	return b.manifestAddCost(itemCost) <= b.budget-b.chars
}

// manifestAddCost returns the incremental serialized cost of adding a manifest
// with the given item cost, including the JSON array comma when needed.
func (b *batchBuilder) manifestAddCost(itemCost int) int {
	if len(b.manifests) > 0 {
		return itemCost + 1
	}
	return itemCost
}

func (b *batchBuilder) addManifest(m domain.ManifestFile) {
	if b.manifestPaths[m.Path] {
		return
	}
	b.chars += b.manifestAddCost(b.costs.manifest(m))
	b.manifests = append(b.manifests, m)
	b.manifestPaths[m.Path] = true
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
