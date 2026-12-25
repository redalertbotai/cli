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
	// DefaultContextBudgetChars is the absolute ceiling of transversal context per batch.
	DefaultContextBudgetChars = 32768
	// ContextBudgetPercent is the share of the effective batch budget that context may use.
	ContextBudgetPercent = 20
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
	Context  bool     `json:"context,omitempty"`
}

// manifestWireSize mirrors the manifest item serialized by the API client.
type manifestWireSize struct {
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"`
	Content   string `json:"content"`
}

// fileItemCost returns the exact serialized JSON length of one file item. It
// mirrors the wire item for both variants: a primary file (Context=false) costs
// the legacy bytes, and a context copy adds the ,"context":true member.
func fileItemCost(f domain.BatchFile) int {
	raw, err := json.Marshal(fileWireSize{
		Path:     f.Path,
		Language: f.Language,
		Role:     string(f.Role),
		Content:  string(f.Content),
		Symbols:  f.Symbols,
		Imports:  f.Imports,
		Context:  f.Context,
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

// isProtectedLanguage reports whether the file language belongs to a curated
// infrastructure, configuration or documentation file. Those files are never
// truncated: a source file that is too large is cut to fit, but protected files
// must be sent whole or listed as skipped.
func isProtectedLanguage(language string) bool {
	switch language {
	case "yaml", "dockerfile", "shell", "powershell",
		"properties", "xml", "json", "toml", "markdown":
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
	if f.Context {
		return fileItemCost(f)
	}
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
	// in the scan result; only this batch item shrinks. Protected files
	// (infrastructure, configuration, documentation) are never truncated: they
	// are sent whole or listed as skipped.
	var skipped []domain.SkippedFile
	oversized := map[string]bool{}
	excludedContext := map[string]bool{}
	for _, p := range g.Paths() {
		f, ok := byPath[p]
		if !ok {
			continue
		}
		if envelope+costs.file(batchFileFrom(f, roleOf(p), metas[p])) > budget {
			if isProtectedLanguage(f.Language) {
				oversized[p] = true
				excludedContext[p] = true
				skipped = append(skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBatchBudget})
				continue
			}
			kept, fit := truncateFileToFit(batchFileFrom(f, roleOf(p), metas[p]), budget-envelope)
			if !fit {
				oversized[p] = true
				excludedContext[p] = true
				skipped = append(skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBatchBudget})
				continue
			}
			if len(kept.Content) < len(f.Content) {
				excludedContext[p] = true
			}
			f.Content = kept.Content
			f.SizeBytes = int64(len(kept.Content))
			byPath[p] = f
			costs.files[p] = fileItemCost(kept)
		}
	}

	// Context candidates are computed after truncation decisions, from the whole
	// inventory including documentation that is not part of the import graph. A
	// candidate is a non-test file with a context kind; its cost is the exact
	// cost of its context copy. Files truncated or skipped as primaries are
	// excluded: they must not be sent whole through another batch.
	contextCands := contextCandidates(files, byPath, roleOf, metas, costs, excludedContext)
	contextCap := contextCapFor(budget)
	reserve := 0
	if len(contextCands) > 0 {
		reserve = contextReserve(contextCands, contextCap)
		if budget-reserve <= envelope {
			reserve = 0
		}
	}
	primaryBudget := budget - reserve
	if reserve > 0 {
		// Reserve the comma that joins the first context copy to the primary
		// list; contextReserve accounts for the commas between context copies.
		primaryBudget--
	}
	if primaryBudget <= envelope {
		reserve = 0
		primaryBudget = budget
	}

	large := map[string]bool{}
	var seeds []string
	for _, p := range g.Paths() {
		if oversized[p] {
			continue
		}
		if reserve > 0 && envelope+costs.file(batchFileFrom(byPath[p], roleOf(p), metas[p])) > primaryBudget {
			// Large file: fits the full budget but not the reduced primary
			// budget. It gets its own group and is never truncated by context.
			large[p] = true
		}
		seeds = append(seeds, p)
	}
	slices.SortStableFunc(seeds, less)

	assigned := map[string]bool{}
	var builders []*batchBuilder
	var largeBuilders []*batchBuilder
	for _, seed := range seeds {
		if assigned[seed] {
			continue
		}
		if large[seed] {
			lb := newBatchBuilder(budget, envelope, costs, maxFiles, maxManifests)
			lb.addBatchFile(fileOf(seed))
			lb.large = true
			assigned[seed] = true
			largeBuilders = append(largeBuilders, lb)
			continue
		}
		b := newBatchBuilder(primaryBudget, envelope, costs, maxFiles, maxManifests)
		b.addBatchFile(fileOf(seed))
		assigned[seed] = true

		queue := []string{seed}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, nb := range neighbours(g, cur, less) {
				if oversized[nb] || large[nb] || b.has(nb) {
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
					nbFile.Context = true
					if b.fitsContextFile(nbFile) {
						b.addContextFile(nbFile)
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

	bins, groupSkipped := packGroupsFFD(builders, primaryBudget, envelope, costs, candidateManifests, maxFiles, maxManifests)
	skipped = append(skipped, groupSkipped...)
	// Large groups are kept out of the FFD consolidation: each is its own batch
	// with the full budget, so its primary is never reduced by context reserve.
	bins = append(bins, largeBuilders...)
	bins = attachOverflowManifests(bins, budget, envelope, costs, candidateManifests, maxFiles, maxManifests)
	for i, b := range bins {
		b.index = i + 1
	}

	omitted := injectContext(bins, contextCands, byPath, roleOf, metas, costs, budget, contextCap, reserve, maxFiles)
	return finalize(bins, skipped, omitted), nil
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
	// large marks a group built for a file that needs the full budget. Such
	// batches never receive transversal context beyond the full-budget cap.
	large         bool
	index         int // 1-based batch index, assigned before context injection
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
		Context:   false,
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

// contextFileAddCost returns the exact incremental serialized cost of adding a
// context copy (which includes the ,"context":true member), including the JSON
// array comma when the batch already has a file.
func (b *batchBuilder) contextFileAddCost(f domain.BatchFile) int {
	cost := fileItemCost(f)
	if len(b.files) > 0 {
		cost++
	}
	return cost
}

func (b *batchBuilder) fitsContextFile(f domain.BatchFile) bool {
	if len(b.files) >= b.maxFiles {
		return false
	}
	return b.chars+b.contextFileAddCost(f) <= b.budget
}

func (b *batchBuilder) addContextFile(f domain.BatchFile) {
	if b.inBatch[f.Path] {
		return
	}
	b.chars += b.contextFileAddCost(f)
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
func finalize(builders []*batchBuilder, skipped []domain.SkippedFile, omitted []domain.ContextOmission) domain.BatchPlan {
	plan := domain.BatchPlan{Skipped: skipped}
	distinct := map[string]bool{}
	for i, b := range builders {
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
			if !f.Context {
				distinct[f.Path] = true
			}
		}
		index := b.index
		if index <= 0 {
			index = i + 1
		}
		plan.Batches = append(plan.Batches, domain.AnalysisBatch{
			Index:      index,
			Files:      b.files,
			Manifests:  b.manifests,
			TotalChars: b.chars,
		})
		plan.TotalChars += b.chars
	}
	for i := range plan.Batches {
		plan.Batches[i].Total = len(plan.Batches)
	}
	plan.TotalFiles = len(distinct)
	sort.SliceStable(plan.Skipped, func(i, j int) bool { return plan.Skipped[i].Path < plan.Skipped[j].Path })
	plan.ContextOmitted = sortedContextOmissions(omitted)
	return plan
}

// sortedContextOmissions returns context omissions sorted by path with sorted,
// de-duplicated batch index lists. It preserves nil when there are no entries.
func sortedContextOmissions(in []domain.ContextOmission) []domain.ContextOmission {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	for i := range out {
		out[i].BatchIndexes = sortedUniqueInts(out[i].BatchIndexes)
		out[i].IncludedBatchIndexes = sortedUniqueInts(out[i].IncludedBatchIndexes)
	}
	return out
}

// sortedUniqueInts returns a sorted copy of values without duplicates. Empty
// and nil inputs return nil.
func sortedUniqueInts(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	out := slices.Clone(values)
	sort.Ints(out)
	dedup := out[:1]
	for _, v := range out[1:] {
		if v != dedup[len(dedup)-1] {
			dedup = append(dedup, v)
		}
	}
	return dedup
}

// contextCapFor returns the per-batch context ceiling for an effective budget:
// min(DefaultContextBudgetChars, floor(budget * ContextBudgetPercent / 100)).
func contextCapFor(budget int) int {
	pct := budget * ContextBudgetPercent / 100
	if pct > DefaultContextBudgetChars {
		return DefaultContextBudgetChars
	}
	return pct
}

// contextCandidate is a file eligible for transversal context in batches that
// contain primary files of other batches.
type contextCandidate struct {
	path string
	kind domain.ContextKind
	role domain.FileRole
	cost int // exact serialized cost of the context copy, including ,"context":true
}

// isTestPath reports whether a path is a test or fixture. Such files are never
// injected as context; they remain primary only.
func isTestPath(p string) bool {
	normalized := strings.ReplaceAll(p, `\`, "/")
	lower := strings.ToLower(normalized)
	if strings.Contains(lower, "_test.") ||
		strings.Contains(lower, ".test.") ||
		strings.Contains(lower, ".spec.") ||
		strings.HasPrefix(lower, "testdata/") ||
		strings.Contains(lower, "/testdata/") ||
		strings.HasPrefix(lower, "src/test/") ||
		strings.HasPrefix(lower, "test/") ||
		strings.HasPrefix(lower, "tests/") ||
		strings.Contains(lower, "/test/") ||
		strings.Contains(lower, "/tests/") {
		return true
	}
	base := normalized
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	stem := base
	if i := strings.LastIndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	words := splitStemWords(stem)
	if len(words) == 0 {
		return false
	}
	switch words[len(words)-1] {
	case "test", "tests", "spec":
		return true
	}
	return false
}

// splitStemWords splits a file stem on separators and camelCase boundaries,
// lowercasing each word. This avoids treating ordinary names such as "Manifest"
// as tests while still recognizing Java/Kotlin "*Test" files.
func splitStemWords(stem string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range stem {
		switch {
		case r == '-' || r == '_' || r == '.' || r == ' ' || r == '/':
			flush()
		case r >= 'A' && r <= 'Z' && prev >= 'a' && prev <= 'z':
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return words
}

// contextCandidates returns the context candidates in deterministic order:
// priority of their kind, then role precedence, then path. It walks every
// scanned file (including ContextOnly docs, which are absent from the graph) and
// skips tests, files without a context kind, and files excluded because their
// primary copy was truncated or skipped.
func contextCandidates(files []domain.SourceFile, byPath map[string]domain.SourceFile, roleOf func(string) domain.FileRole, metas map[string]domain.FileMetadata, costs *itemCosts, excluded map[string]bool) []contextCandidate {
	var out []contextCandidate
	for _, f := range files {
		p := f.Path
		if excluded[p] || isTestPath(p) {
			continue
		}
		meta, ok := metas[p]
		if !ok || !meta.ContextKind.IsContext() {
			continue
		}
		copy := batchFileFrom(byPath[p], roleOf(p), meta)
		copy.Context = true
		out = append(out, contextCandidate{
			path: p,
			kind: meta.ContextKind,
			role: roleOf(p),
			cost: fileItemCost(copy),
		})
	}
	slices.SortStableFunc(out, func(a, b contextCandidate) int {
		if c := a.kind.Priority() - b.kind.Priority(); c != 0 {
			return c
		}
		if c := domain.CompareRoles(a.role, b.role); c != 0 {
			return c
		}
		switch {
		case a.path < b.path:
			return -1
		case a.path > b.path:
			return 1
		}
		return 0
	})
	return out
}

// contextReserve returns the characters reserved for context: the sum of the
// candidate costs plus the array separators between them, capped by contextCap.
func contextReserve(cands []contextCandidate, contextCap int) int {
	total := 0
	for i, c := range cands {
		if i > 0 {
			total++
		}
		total += c.cost
	}
	if total > contextCap {
		return contextCap
	}
	return total
}

// injectContext adds context copies to every batch that holds at least one
// primary file. Candidates are visited in priority order; each copy is added only
// if the batch has room for it (maxFiles, exact cost within the batch budget and
// within the batch's context capacity). Route-specific controls are only offered
// to batches whose primary route-defining files declare a matching route hint
// (or to a batch with route definers but no extractable route hints, as a
// conservative fallback). Candidates that apply but do not fit are recorded per
// batch in the returned omitted list with SkipReasonContextBudget. Primaries are
// never modified or removed here.
func injectContext(bins []*batchBuilder, cands []contextCandidate, byPath map[string]domain.SourceFile, roleOf func(string) domain.FileRole, metas map[string]domain.FileMetadata, costs *itemCosts, budget, contextCap, reserve, maxFiles int) []domain.ContextOmission {
	if len(cands) == 0 {
		return nil
	}
	omittedBatches := map[string]map[int]bool{}
	markOmitted := func(path string, batchIndex int) {
		if omittedBatches[path] == nil {
			omittedBatches[path] = map[int]bool{}
		}
		omittedBatches[path][batchIndex] = true
	}
	for _, b := range bins {
		if !hasPrimary(b) {
			continue
		}
		capacity := reserve
		if b.large {
			capacity = contextCap
		}
		primaryRoutes, hasDefiner, hasRouteHints := batchRouteHints(b, metas)
		used := 0
		for _, c := range cands {
			if b.has(c.path) {
				continue
			}
			if !contextCandidateApplies(c, metas[c.path], primaryRoutes, hasDefiner, hasRouteHints) {
				continue
			}
			if b.budget == 0 {
				markOmitted(c.path, b.index)
				continue
			}
			room := budget - b.chars
			if room <= 0 {
				markOmitted(c.path, b.index)
				continue
			}
			addCost := c.cost
			if len(b.files) > 0 {
				addCost++
			}
			// capCost measures context bytes within the context cap: the comma
			// before the first copy belongs to the primary list and is checked
			// against the batch budget, not against the context reserve.
			capCost := c.cost
			if used > 0 {
				capCost++
			}
			// The remaining room is enforced by b.chars+addCost; comparing used
			// against room would subtract already-added context bytes twice.
			if len(b.files) >= maxFiles || b.chars+addCost > budget || used+capCost > capacity {
				markOmitted(c.path, b.index)
				continue
			}
			copy := batchFileFrom(byPath[c.path], roleOf(c.path), metas[c.path])
			copy.Context = true
			b.chars += addCost
			used += capCost
			b.files = append(b.files, copy)
			b.inBatch[c.path] = true
		}
	}
	includedBatches := map[string]map[int]bool{}
	for _, b := range bins {
		for _, f := range b.files {
			if includedBatches[f.Path] == nil {
				includedBatches[f.Path] = map[int]bool{}
			}
			includedBatches[f.Path][b.index] = true
		}
	}
	omitted := make([]domain.ContextOmission, 0, len(cands))
	for _, c := range cands {
		if len(omittedBatches[c.path]) == 0 {
			continue
		}
		omitted = append(omitted, domain.ContextOmission{
			Path:                 c.path,
			Reason:               domain.SkipReasonContextBudget,
			BatchIndexes:         sortedIntSet(omittedBatches[c.path]),
			IncludedBatchIndexes: sortedIntSet(includedBatches[c.path]),
		})
	}
	return omitted
}

// sortedIntSet converts a set of 1-based batch indexes into a sorted slice.
func sortedIntSet(set map[int]bool) []int {
	if len(set) == 0 {
		return nil
	}
	out := make([]int, 0, len(set))
	for index := range set {
		out = append(out, index)
	}
	sort.Ints(out)
	return out
}

// batchRouteHints collects the route literals declared by primary route-defining
// files of a batch and whether any primary file is a route definer. Client
// services that merely contain URL literals are ignored. hasRouteHints
// distinguishes a batch whose routes are dynamic/unrecognized (conservative
// fallback includes all route controls) from a batch with no route definer at all
// (route controls do not apply).
func batchRouteHints(b *batchBuilder, metas map[string]domain.FileMetadata) (routes []string, hasDefiner, hasRouteHints bool) {
	seen := map[string]bool{}
	for _, f := range b.files {
		if f.Context || isTestPath(f.Path) {
			continue
		}
		meta := metas[f.Path]
		if meta.Role != domain.RoleEntrypoint && !meta.RouteDefining {
			continue
		}
		hasDefiner = true
		for _, h := range meta.RouteHints {
			if h == "" || seen[h] {
				continue
			}
			seen[h] = true
			routes = append(routes, h)
		}
	}
	return routes, hasDefiner, len(routes) > 0
}

// contextCandidateApplies reports whether a candidate should be offered to a batch.
// Global controls and config/docs apply everywhere. Route-specific controls apply only to
// batches with a matching primary route hint; a batch with route definers but no extractable
// hints falls back to including all route controls, while batches without route definers
// (services, tests, utilities) do not need route-specific boundary filters.
func contextCandidateApplies(c contextCandidate, meta domain.FileMetadata, primaryRoutes []string, hasDefiner, hasRouteHints bool) bool {
	if c.kind != domain.ContextKindRouteControl {
		return true
	}
	candHints := meta.RouteHints
	if len(candHints) == 0 {
		return true
	}
	if !hasRouteHints {
		return hasDefiner
	}
	for _, ch := range candHints {
		for _, ph := range primaryRoutes {
			if routeHintMatches(ch, ph) {
				return true
			}
		}
	}
	return false
}

func routeHintMatches(controlHint, primaryHint string) bool {
	c := normalizeRouteHint(controlHint)
	if c == "/" {
		return true
	}
	p := normalizeRouteHint(primaryHint)
	if c == "" || p == "" {
		return false
	}
	if c == p {
		return true
	}
	return strings.HasPrefix(p, c+"/") || strings.HasPrefix(c, p+"/")
}

func normalizeRouteHint(hint string) string {
	h := strings.TrimSpace(hint)
	if h == "/" {
		return h
	}
	h = strings.TrimRight(h, "/*")
	if h == "" {
		return "/"
	}
	return h
}

// hasPrimary reports whether a batch holds at least one primary (non-context) file.
func hasPrimary(b *batchBuilder) bool {
	for _, f := range b.files {
		if !f.Context {
			return true
		}
	}
	return false
}
