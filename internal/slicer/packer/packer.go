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
	DefaultMaxPayloadChars = 250000
	// DefaultEnvelopeChars is a conservative allowance for the serialized
	// request envelope and standard run metadata when Options.EnvelopeChars is
	// <= 0. Callers that know the request metadata should pass its serialized
	// cost through Options.EnvelopeChars.
	DefaultEnvelopeChars = 512
	// DefaultMaxFilesPerBatch is the API guard ceiling for files per batch.
	DefaultMaxFilesPerBatch = 200
	// DefaultMaxManifestsPerBatch is the API guard ceiling for manifests per batch.
	DefaultMaxManifestsPerBatch = 50
)

// Options configures the packer.
type Options struct {
	// MaxPayloadChars is the per-batch budget. Values <= 0 select DefaultMaxPayloadChars.
	MaxPayloadChars int
	// EnvelopeChars is the serialized character cost of the root request
	// envelope around the files and manifests arrays (request metadata and
	// per-batch counters). Values <= 0 select DefaultEnvelopeChars.
	EnvelopeChars int
	// MaxFiles caps files per batch. Values <= 0 select DefaultMaxFilesPerBatch.
	MaxFiles int
	// MaxManifests caps manifests per batch. Values <= 0 select DefaultMaxManifestsPerBatch.
	MaxManifests int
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
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Role     string   `json:"role"`
	Content  string   `json:"content"`
	Symbols  []string `json:"symbols,omitempty"`
	Imports  []string `json:"imports,omitempty"`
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
		Symbols:  f.Symbols,
		Imports:  f.Imports,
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

// isInfraLanguage reports whether the file language belongs to a curated
// infrastructure file. Those files are never truncated: a source file that is
// too large is cut to fit, but infrastructure must be sent whole or skipped.
func isInfraLanguage(language string) bool {
	switch language {
	case "yaml", "dockerfile", "shell", "powershell":
		return true
	default:
		return false
	}
}

// truncateFileToFit returns a copy of f whose content is the longest prefix
// that keeps the serialized item cost within remaining. It reports false when
// even an empty file item does not fit. Truncation is byte-based; JSON
// marshaling still produces a valid string for any byte prefix.
func truncateFileToFit(f domain.BatchFile, remaining int) (domain.BatchFile, bool) {
	costAt := func(n int) int {
		candidate := f
		candidate.Content = f.Content[:n]
		candidate.SizeBytes = int64(n)
		return fileItemCost(candidate)
	}
	if remaining < 0 || costAt(0) > remaining {
		return f, false
	}
	lo, hi := 0, len(f.Content)
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if costAt(mid) <= remaining {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	out := f
	out.Content = f.Content[:lo]
	out.SizeBytes = int64(lo)
	return out, true
}

// itemCosts caches the exact JSON item cost per path so each body is marshaled
// once per PackBatches call.
type itemCosts struct {
	files     map[string]int
	manifests map[string]int
}

func newItemCosts(byPath map[string]domain.SourceFile, roleOf func(string) domain.FileRole, metas map[string]domain.FileMetadata, manifests []domain.ManifestFile) *itemCosts {
	c := &itemCosts{
		files:     make(map[string]int, len(byPath)),
		manifests: make(map[string]int, len(manifests)),
	}
	for p, f := range byPath {
		c.files[p] = fileItemCost(batchFileFrom(f, roleOf(p), metas[p]))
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
// is shared, and then only as context. A source file whose own item cost plus
// the envelope exceeds the budget is truncated to fit the remaining budget and
// logged by the slicer; a curated infrastructure file in that position is
// listed in plan.Skipped with domain.SkipReasonBatchBudget and excluded from
// every group, because infrastructure is never truncated.
//
// Per-batch guard ceilings (DefaultMaxFilesPerBatch files and
// DefaultMaxManifestsPerBatch manifests) are always enforced, and manifests
// that overflow a capped batch are placed in manifest-only batches.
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
// metas carries the per-file AST metadata whose normalized symbols and imports
// are sent with each batch file; a missing entry means no metadata.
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
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFilesPerBatch
	}
	maxManifests := opts.MaxManifests
	if maxManifests <= 0 {
		maxManifests = DefaultMaxManifestsPerBatch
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
	fileOf := func(p string) domain.BatchFile {
		return batchFileFrom(byPath[p], roleOf(p), metas[p])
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
	costs := newItemCosts(byPath, roleOf, metas, allManifests)

	// A source file that cannot fit is truncated to the remaining budget
	// instead of being silently discarded. The original content stays untouched
	// in the scan result; only this batch item shrinks. Curated infrastructure
	// files are never truncated: they are sent whole or listed as skipped.
	var skipped []domain.SkippedFile
	oversized := map[string]bool{}
	var seeds []string
	for _, p := range g.Paths() {
		f, ok := byPath[p]
		if !ok {
			continue
		}
		if envelope+costs.file(batchFileFrom(f, roleOf(p), metas[p])) > budget {
			if isInfraLanguage(f.Language) {
				oversized[p] = true
				skipped = append(skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBatchBudget})
				continue
			}
			kept, fit := truncateFileToFit(batchFileFrom(f, roleOf(p), metas[p]), budget-envelope)
			if !fit {
				oversized[p] = true
				skipped = append(skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBatchBudget})
				continue
			}
			f.Content = kept.Content
			f.SizeBytes = int64(len(kept.Content))
			byPath[p] = f
			costs.files[p] = fileItemCost(kept)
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
		b := newBatchBuilder(budget, envelope, costs, maxFiles, maxManifests)
		b.addBatchFile(fileOf(seed))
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
				if assigned[nb] {
					// Reuse an already assigned shared helper only as direct
					// context, and never enqueue it again: traversing through it
					// would bridge unrelated components and duplicate most of
					// the repository across every batch. Helpers imported by a
					// single file belong to that file's group only.
					if roleOf(nb) != domain.RoleShared || g.ImportedBy(nb) < 2 {
						continue
					}
					nbFile := fileOf(nb)
					if b.fits(nbFile) {
						b.addBatchFile(nbFile)
					}
					continue
				}
				nbFile := fileOf(nb)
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

	bins, groupSkipped := packGroupsFFD(builders, budget, envelope, costs, candidateManifests, maxFiles, maxManifests)
	skipped = append(skipped, groupSkipped...)
	bins = attachOverflowManifests(bins, budget, envelope, costs, candidateManifests, maxFiles, maxManifests)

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
func packGroupsFFD(builders []*batchBuilder, budget, envelope int, costs *itemCosts, manifests []domain.ManifestFile, maxFiles, maxManifests int) ([]*batchBuilder, []domain.SkippedFile) {
	var skipped []domain.SkippedFile
	groups := make([]packGroup, 0, len(builders))
	for _, b := range builders {
		standalone := evaluateUnion(budget, envelope, costs, [][]domain.BatchFile{b.files}, manifests, false, maxFiles, maxManifests)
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
			candidate := evaluateUnion(budget, envelope, costs, [][]domain.BatchFile{bin.files, grp.standalone.files}, manifests, true, maxFiles, maxManifests)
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
func evaluateUnion(budget, envelope int, costs *itemCosts, fileSets [][]domain.BatchFile, manifests []domain.ManifestFile, requireAllManifests bool, maxFiles, maxManifests int) *batchBuilder {
	b := newBatchBuilder(budget, envelope, costs, maxFiles, maxManifests)
	for _, set := range fileSets {
		for _, f := range set {
			if b.has(f.Path) {
				continue
			}
			if len(b.files) >= maxFiles {
				return nil
			}
			b.addBatchFile(f)
		}
	}
	if b.chars > budget {
		return nil
	}
	relevant := relevantManifests(b.files, manifests)
	if requireAllManifests {
		if len(relevant) > maxManifests {
			return nil
		}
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
		if len(b.manifests) >= maxManifests {
			break
		}
		if b.manifestFits(costs.manifest(m)) {
			b.addManifest(m)
		}
	}
	return b
}

// attachOverflowManifests places manifests that did not fit their applicable
// batches because of the per-batch manifest cap or budget. They are pooled into
// manifest-only batches up to maxManifests and the character budget, so the API
// guard ceilings are always respected without dropping valid manifests.
func attachOverflowManifests(bins []*batchBuilder, budget, envelope int, costs *itemCosts, manifests []domain.ManifestFile, maxFiles, maxManifests int) []*batchBuilder {
	for _, m := range manifests {
		for _, b := range bins {
			if b.manifestPaths[m.Path] || !manifestAppliesToBatch(b, m) {
				continue
			}
			if b.manifestFits(costs.manifest(m)) {
				b.addManifest(m)
			}
		}
	}
	for _, m := range manifests {
		attached := false
		applies := false
		for _, b := range bins {
			if b.manifestPaths[m.Path] {
				attached = true
				break
			}
			if manifestAppliesToBatch(b, m) {
				applies = true
			}
		}
		if attached || !applies {
			continue
		}
		placed := false
		for _, b := range bins {
			if len(b.files) == 0 && b.manifestFits(costs.manifest(m)) {
				b.addManifest(m)
				placed = true
				break
			}
		}
		if placed {
			continue
		}
		b := newBatchBuilder(budget, envelope, costs, maxFiles, maxManifests)
		b.addManifest(m)
		bins = append(bins, b)
	}
	return bins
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
	maxFiles      int
	maxManifests  int
	costs         *itemCosts
	files         []domain.BatchFile
	inBatch       map[string]bool
	manifests     []domain.ManifestFile
	manifestPaths map[string]bool
	ecos          map[string]bool
	languages     map[string]bool
}

func newBatchBuilder(budget, envelope int, costs *itemCosts, maxFiles, maxManifests int) *batchBuilder {
	return &batchBuilder{
		budget:        budget,
		chars:         envelope,
		maxFiles:      maxFiles,
		maxManifests:  maxManifests,
		costs:         costs,
		inBatch:       map[string]bool{},
		manifestPaths: map[string]bool{},
		ecos:          map[string]bool{},
		languages:     map[string]bool{},
	}
}

func (b *batchBuilder) has(p string) bool { return b.inBatch[p] }

// batchFileFrom converts a scanned source file into a batch item. Symbols and
// imports come from the already computed metadata and are normalized by
// domain.NormalizeBatchMetadata, the single source of caps and ordering.
func batchFileFrom(f domain.SourceFile, role domain.FileRole, meta domain.FileMetadata) domain.BatchFile {
	symbols, imports := domain.NormalizeBatchMetadata(meta.Symbols, meta.InternalImportHints)
	return domain.BatchFile{
		Path:      f.Path,
		Language:  f.Language,
		Role:      role,
		Content:   f.Content,
		SizeBytes: int64(len(f.Content)),
		Symbols:   symbols,
		Imports:   imports,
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
	if len(b.files) >= b.maxFiles {
		return false
	}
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
	if len(b.manifests) >= b.maxManifests {
		return false
	}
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
	if b.manifestPaths[m.Path] || len(b.manifests) >= b.maxManifests {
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
