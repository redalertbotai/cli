package packer_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/graph"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

const testEnvelope = packer.DefaultEnvelopeChars

type testFileWire struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Role     string   `json:"role"`
	Content  string   `json:"content"`
	Symbols  []string `json:"symbols,omitempty"`
	Imports  []string `json:"imports,omitempty"`
	Context  bool     `json:"context,omitempty"`
}

type testManifestWire struct {
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"`
	Content   string `json:"content"`
}

func jsonLen(t *testing.T, v any) int {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return len(raw)
}

func fileItemLen(t *testing.T, path string, role domain.FileRole, content []byte) int {
	t.Helper()
	return fileItemLenMeta(t, path, role, content, nil, nil)
}

// fileItemLenMeta mirrors the wire item including the optional, already
// normalized symbols and imports the packer sends with the file.
func fileItemLenMeta(t *testing.T, path string, role domain.FileRole, content []byte, symbols, imports []string) int {
	t.Helper()
	return fileItemLenMetaCtx(t, path, role, content, symbols, imports, false)
}

// fileItemLenMetaCtx is fileItemLenMeta with the optional context flag, which
// adds the ,"context":true member to the serialized item.
func fileItemLenMetaCtx(t *testing.T, path string, role domain.FileRole, content []byte, symbols, imports []string, context bool) int {
	t.Helper()
	return jsonLen(t, testFileWire{
		Path:     path,
		Language: "typescript",
		Role:     string(role),
		Content:  string(content),
		Symbols:  symbols,
		Imports:  imports,
		Context:  context,
	})
}

// metaItemLen returns the serialized length of a file item as the packer emits
// it for meta: symbols and imports are normalized by the domain before costing.
func metaItemLen(t *testing.T, path string, role domain.FileRole, content []byte, meta domain.FileMetadata) int {
	t.Helper()
	sym, imp := domain.NormalizeBatchMetadata(meta.Symbols, meta.InternalImportHints)
	return fileItemLenMeta(t, path, role, content, sym, imp)
}

func manifestItemLen(t *testing.T, m domain.ManifestFile) int {
	t.Helper()
	return jsonLen(t, testManifestWire{
		Path:      m.Path,
		Ecosystem: m.Ecosystem,
		Content:   string(m.Content),
	})
}

func batchCost(t *testing.T, b domain.AnalysisBatch) int {
	t.Helper()
	total := testEnvelope
	for i, f := range b.Files {
		if i > 0 {
			total++
		}
		total += fileItemLenMetaCtx(t, f.Path, f.Role, f.Content, f.Symbols, f.Imports, f.Context)
	}
	for i, m := range b.Manifests {
		if i > 0 {
			total++
		}
		total += manifestItemLen(t, m)
	}
	return total
}

func src(path string, size int) domain.SourceFile {
	return domain.SourceFile{
		Path:      path,
		Language:  "typescript",
		SizeBytes: int64(size),
		Content:   []byte(strings.Repeat("x", size)),
	}
}

func buildGraph(t *testing.T, files []domain.SourceFile, metas map[string]domain.FileMetadata) *graph.Graph {
	t.Helper()
	return graph.Build(files, metas, graph.Options{})
}

func batchPaths(b domain.AnalysisBatch) []string {
	out := make([]string, 0, len(b.Files))
	for _, f := range b.Files {
		out = append(out, f.Path)
	}
	return out
}

func TestDefaultMaxPayloadCharsIsQuarterMegabyte(t *testing.T) {
	if packer.DefaultMaxPayloadChars != 250000 {
		t.Fatalf("DefaultMaxPayloadChars = %d, want 250000", packer.DefaultMaxPayloadChars)
	}
}

func TestPackBatchesRespectsBudget(t *testing.T) {
	var files []domain.SourceFile
	for _, p := range []string{"src/a.ts", "src/b.ts", "src/c.ts", "src/d.ts", "src/e.ts", "src/f.ts"} {
		files = append(files, src(p, 1000))
	}
	g := buildGraph(t, files, nil)
	budget := 3000

	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("expected no skipped files, got %+v", plan.Skipped)
	}
	if len(plan.Batches) < 2 {
		t.Fatalf("expected multiple batches under budget %d, got %d", budget, len(plan.Batches))
	}
	for _, b := range plan.Batches {
		if b.TotalChars > budget {
			t.Errorf("batch %d TotalChars=%d exceeds budget %d", b.Index, b.TotalChars, budget)
		}
	}
	if plan.TotalFiles != len(files) {
		t.Errorf("TotalFiles=%d, want %d", plan.TotalFiles, len(files))
	}
}

func TestPackBatchesTruncatesOversizedSourceFile(t *testing.T) {
	huge := src("src/huge.ts", 10000)
	small := src("src/small.ts", 100)
	files := []domain.SourceFile{huge, small}
	g := buildGraph(t, files, nil)

	const budget = 5000
	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("Skipped=%+v, want none: an oversized source file must be truncated, not discarded", plan.Skipped)
	}
	if plan.TotalFiles != 2 {
		t.Errorf("TotalFiles=%d, want 2", plan.TotalFiles)
	}
	var hugePlaced bool
	for _, b := range plan.Batches {
		for _, f := range b.Files {
			if f.Path == "src/huge.ts" {
				hugePlaced = true
				if len(f.Content) >= 10000 || len(f.Content) == 0 {
					t.Fatalf("huge.ts content length=%d, want truncated non-empty content", len(f.Content))
				}
			}
			if f.Path == "src/small.ts" && len(f.Content) != 100 {
				t.Errorf("small.ts content length=%d, want 100 (no truncation)", len(f.Content))
			}
		}
		if b.TotalChars > budget {
			t.Errorf("batch %d TotalChars=%d exceeds budget %d", b.Index, b.TotalChars, budget)
		}
	}
	if !hugePlaced {
		t.Fatal("truncated huge.ts was not placed in any batch")
	}
}

func TestPackBatchesSkipsOversizedInfraFileWithoutTruncation(t *testing.T) {
	huge := src("deploy/Dockerfile", 10000)
	huge.Language = "dockerfile"
	files := []domain.SourceFile{huge}
	metas := map[string]domain.FileMetadata{"deploy/Dockerfile": {Role: domain.RoleConfig}}
	g := buildGraph(t, files, metas)

	const budget = 5000
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Path != "deploy/Dockerfile" || plan.Skipped[0].Reason != domain.SkipReasonBatchBudget {
		t.Fatalf("Skipped=%+v, want deploy/Dockerfile with %q", plan.Skipped, domain.SkipReasonBatchBudget)
	}
	if plan.TotalFiles != 0 {
		t.Errorf("TotalFiles=%d, want 0: infrastructure is never truncated", plan.TotalFiles)
	}
	for _, b := range plan.Batches {
		for _, f := range b.Files {
			if f.Path == "deploy/Dockerfile" {
				t.Fatalf("oversized infra file was placed in a batch (len=%d)", len(f.Content))
			}
		}
	}
}

func TestPackBatchesKeepsEntrypointWithService(t *testing.T) {
	files := []domain.SourceFile{
		src("src/entry.ts", 200),
		src("src/svc.ts", 200),
		src("src/repo.ts", 200),
		src("src/unrelated.ts", 200),
	}
	metas := map[string]domain.FileMetadata{
		"src/entry.ts":     {Role: domain.RoleEntrypoint, InternalImportHints: []string{"./svc"}},
		"src/svc.ts":       {Role: domain.RoleService, InternalImportHints: []string{"./repo"}},
		"src/repo.ts":      {Role: domain.RoleRepository},
		"src/unrelated.ts": {Role: domain.RoleShared},
	}
	g := buildGraph(t, files, metas)
	if !slices.Contains(g.Neighbors("src/entry.ts"), "src/svc.ts") {
		t.Fatalf("precondition failed: entry.ts must import svc.ts in graph, neighbours=%v", g.Neighbors("src/entry.ts"))
	}

	// Budget fits the whole cohesive chain but not the unrelated file as well.
	budget := testEnvelope +
		metaItemLen(t, "src/entry.ts", domain.RoleEntrypoint, files[0].Content, metas["src/entry.ts"]) +
		metaItemLen(t, "src/svc.ts", domain.RoleService, files[1].Content, metas["src/svc.ts"]) +
		metaItemLen(t, "src/repo.ts", domain.RoleRepository, files[2].Content, metas["src/repo.ts"]) + 2
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	var entryBatch *domain.AnalysisBatch
	for i := range plan.Batches {
		for _, p := range batchPaths(plan.Batches[i]) {
			if p == "src/entry.ts" {
				entryBatch = &plan.Batches[i]
			}
		}
	}
	if entryBatch == nil {
		t.Fatal("entry.ts not placed in any batch")
	}
	for _, want := range []string{"src/entry.ts", "src/svc.ts", "src/repo.ts"} {
		if !slices.Contains(batchPaths(*entryBatch), want) {
			t.Errorf("entry batch %v missing %s", batchPaths(*entryBatch), want)
		}
	}
}

func TestPackBatchesIsDeterministic(t *testing.T) {
	files := []domain.SourceFile{
		src("src/a.ts", 300), src("src/b.ts", 300), src("src/c.ts", 300), src("src/d.ts", 300),
	}
	metas := map[string]domain.FileMetadata{
		"src/a.ts": {Role: domain.RoleService, InternalImportHints: []string{"./c"}},
		"src/c.ts": {Role: domain.RoleEntrypoint},
	}
	g := buildGraph(t, files, metas)
	item := fileItemLen(t, "src/a.ts", domain.RoleService, files[0].Content)
	opts := packer.Options{MaxPayloadChars: testEnvelope + 2*item + 20}

	first, err := packer.PackBatches(g, files, metas, nil, opts)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	for i := 0; i < 5; i++ {
		again, err := packer.PackBatches(g, files, metas, nil, opts)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d produced a different plan", i)
		}
	}
}

func TestPackBatchesTotalCharsIncludesOverhead(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 100)}
	g := buildGraph(t, files, nil)

	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1", len(plan.Batches))
	}
	want := testEnvelope + fileItemLen(t, "src/a.ts", domain.RoleShared, files[0].Content)
	if plan.Batches[0].TotalChars != want {
		t.Errorf("batch TotalChars=%d, want %d", plan.Batches[0].TotalChars, want)
	}
	if got := batchCost(t, plan.Batches[0]); got != want {
		t.Errorf("serialized budget=%d, want %d", got, want)
	}
	if plan.TotalChars != want {
		t.Errorf("plan TotalChars=%d, want %d", plan.TotalChars, want)
	}
	if plan.Batches[0].Index != 1 || plan.Batches[0].Total != 1 {
		t.Errorf("Index/Total=%d/%d, want 1/1", plan.Batches[0].Index, plan.Batches[0].Total)
	}
}

func TestPackBatchesAttachesMatchingManifest(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 100)}
	g := buildGraph(t, files, nil)
	manifests := []domain.ManifestFile{
		{Path: "package.json", Ecosystem: "npm", Content: []byte(`{}`)},
		{Path: "go.mod", Ecosystem: "go", Content: []byte("module x")},
	}

	plan, err := packer.PackBatches(g, files, nil, manifests, packer.Options{})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1", len(plan.Batches))
	}
	got := plan.Batches[0].Manifests
	if len(got) != 1 || got[0].Path != "package.json" {
		t.Errorf("manifests=%+v, want only package.json", got)
	}
	if len(plan.Skipped) != 0 {
		t.Errorf("Skipped=%+v, want none", plan.Skipped)
	}
}

func TestPackBatchesRejectsNilGraph(t *testing.T) {
	if _, err := packer.PackBatches(nil, nil, nil, nil, packer.Options{}); err == nil {
		t.Fatal("expected error for nil graph")
	}
}

func TestPackBatchesConsolidatesDisconnectedGroups(t *testing.T) {
	files := []domain.SourceFile{
		src("src/entry.ts", 100),
		src("src/service.ts", 100),
		src("src/repository.ts", 100),
		src("src/shared.ts", 100),
	}
	metas := map[string]domain.FileMetadata{
		"src/entry.ts":      {Role: domain.RoleEntrypoint},
		"src/service.ts":    {Role: domain.RoleService},
		"src/repository.ts": {Role: domain.RoleRepository},
		"src/shared.ts":     {Role: domain.RoleShared},
	}
	g := buildGraph(t, files, metas)
	budget := testEnvelope + 3
	for _, f := range files {
		budget += fileItemLen(t, f.Path, metas[f.Path].Role, f.Content)
	}
	budget += 50

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1 consolidated batch with paths %v", len(plan.Batches), filePathsOfPlan(plan))
	}
	got := batchPaths(plan.Batches[0])
	want := []string{"src/entry.ts", "src/repository.ts", "src/service.ts", "src/shared.ts"}
	if !slices.Equal(got, want) {
		t.Errorf("batch paths = %v, want %v", got, want)
	}
	if plan.Batches[0].TotalChars > budget {
		t.Errorf("TotalChars=%d exceeds budget %d", plan.Batches[0].TotalChars, budget)
	}
}

func filePathsOfPlan(plan domain.BatchPlan) [][]string {
	out := make([][]string, 0, len(plan.Batches))
	for _, b := range plan.Batches {
		out = append(out, batchPaths(b))
	}
	return out
}

func TestPackBatchesExactBudgetWithDeduplicatedManifests(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 100), src("src/b.ts", 100)}
	g := buildGraph(t, files, nil)
	manifest := domain.ManifestFile{Path: "package.json", Ecosystem: "npm", Content: []byte(strings.Repeat("m", 50))}
	manifests := []domain.ManifestFile{manifest, manifest}

	fileCost := testEnvelope +
		fileItemLen(t, "src/a.ts", domain.RoleShared, files[0].Content) + 1 +
		fileItemLen(t, "src/b.ts", domain.RoleShared, files[1].Content)
	manifestCost := manifestItemLen(t, manifest)
	budget := fileCost + manifestCost

	plan, err := packer.PackBatches(g, files, nil, manifests, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1 at exact deduplicated budget %d", len(plan.Batches), budget)
	}
	b := plan.Batches[0]
	if b.TotalChars != budget {
		t.Errorf("TotalChars=%d, want exact %d", b.TotalChars, budget)
	}
	if len(b.Manifests) != 1 || b.Manifests[0].Path != "package.json" {
		t.Errorf("Manifests=%+v, want package.json exactly once", b.Manifests)
	}

	// One character below the true combined cost must not merge the groups.
	tight, err := packer.PackBatches(g, files, nil, manifests, packer.Options{MaxPayloadChars: budget - 1})
	if err != nil {
		t.Fatalf("PackBatches tight: %v", err)
	}
	if len(tight.Batches) != 2 {
		t.Fatalf("tight batches=%d, want 2", len(tight.Batches))
	}
	for _, batch := range tight.Batches {
		if batch.TotalChars > budget-1 {
			t.Errorf("tight batch %d TotalChars=%d exceeds budget %d", batch.Index, batch.TotalChars, budget-1)
		}
		if len(batch.Manifests) != 1 || batch.Manifests[0].Path != "package.json" {
			t.Errorf("tight batch manifests=%+v, want package.json once", batch.Manifests)
		}
	}
}

func TestPackBatchesConsolidationIsDeterministic(t *testing.T) {
	files := []domain.SourceFile{
		src("src/e.ts", 300),
		src("src/d.ts", 300),
		src("src/c.ts", 300),
		src("src/a.ts", 300),
		src("src/b.ts", 300),
		src("src/f.ts", 100),
	}
	g := buildGraph(t, files, nil)
	manifests := []domain.ManifestFile{
		{Path: "package.json", Ecosystem: "npm", Content: []byte(strings.Repeat("m", 80))},
	}
	item := fileItemLen(t, "src/a.ts", domain.RoleShared, src("src/a.ts", 300).Content)
	opts := packer.Options{MaxPayloadChars: testEnvelope + 2*item + 1 + manifestItemLen(t, manifests[0]) + 10}

	first, err := packer.PackBatches(g, files, nil, manifests, opts)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	for i := 0; i < 5; i++ {
		again, err := packer.PackBatches(g, files, nil, manifests, opts)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d produced a different consolidated plan", i)
		}
	}
}

func TestPackBatchesDeduplicatesAndSelectsNearestManifests(t *testing.T) {
	files := []domain.SourceFile{
		src("web/src/a.ts", 100),
		src("src/b.ts", 100),
	}
	g := buildGraph(t, files, nil)
	manifests := []domain.ManifestFile{
		{Path: "package.json", Ecosystem: "npm", Content: []byte(`{"root":true}`)},
		{Path: "package.json", Ecosystem: "npm", Content: []byte(`{"root":true}`)},
		{Path: "web/package.json", Ecosystem: "npm", Content: []byte(`{"web":true}`)},
		{Path: "testdata/fixtures/package.json", Ecosystem: "npm", Content: []byte(`{"fixture":true}`)},
	}

	plan, err := packer.PackBatches(g, files, nil, manifests, packer.Options{MaxPayloadChars: 5000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1", len(plan.Batches))
	}
	var got []string
	for _, m := range plan.Batches[0].Manifests {
		got = append(got, m.Path)
	}
	want := []string{"package.json", "web/package.json"}
	if !slices.Equal(got, want) {
		t.Errorf("manifests=%v, want %v (root and nearest ancestor, deduplicated, no fixture)", got, want)
	}
}

func TestPackBatchesReportsManifestBudgetSkip(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 100)}
	g := buildGraph(t, files, nil)
	manifests := []domain.ManifestFile{
		{Path: "package.json", Ecosystem: "npm", Content: []byte(strings.Repeat("m", 600))},
	}
	fileItem := fileItemLen(t, "src/a.ts", domain.RoleShared, files[0].Content)
	budget := testEnvelope + fileItem + 50
	if testEnvelope+manifestItemLen(t, manifests[0]) <= budget {
		t.Fatalf("precondition failed: manifest alone must exceed budget")
	}

	plan, err := packer.PackBatches(g, files, nil, manifests, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 || len(plan.Batches[0].Files) != 1 {
		t.Fatalf("batches=%+v, want one batch with the source file", plan.Batches)
	}
	if plan.Batches[0].TotalChars > budget {
		t.Errorf("TotalChars=%d exceeds budget %d", plan.Batches[0].TotalChars, budget)
	}
	if len(plan.Batches[0].Manifests) != 0 {
		t.Errorf("Manifests=%+v, want none (manifest did not fit)", plan.Batches[0].Manifests)
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Path != "package.json" || plan.Skipped[0].Reason != domain.SkipReasonBatchBudget {
		t.Errorf("Skipped=%+v, want package.json with %s", plan.Skipped, domain.SkipReasonBatchBudget)
	}
}

func TestPackBatchesBudgetsJSONEscapingExactly(t *testing.T) {
	dense := []byte(strings.Repeat("<>\"\\\n&", 60))
	files := []domain.SourceFile{
		{Path: "src/a.ts", Language: "typescript", SizeBytes: int64(len(dense)), Content: dense},
		{Path: "src/b.ts", Language: "typescript", SizeBytes: int64(len(dense)), Content: dense},
	}
	g := buildGraph(t, files, nil)
	item := fileItemLen(t, "src/a.ts", domain.RoleShared, dense)
	if item <= 2*len(dense) {
		t.Fatalf("precondition failed: serialized item %d is not larger than raw content %d", item, len(dense))
	}
	one := testEnvelope + item
	two := testEnvelope + item + 1 + item

	tight, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: two - 1})
	if err != nil {
		t.Fatalf("PackBatches tight: %v", err)
	}
	if len(tight.Batches) != 2 {
		t.Fatalf("tight batches=%d, want 2 with paths %v", len(tight.Batches), filePathsOfPlan(tight))
	}
	for _, b := range tight.Batches {
		if b.TotalChars > two-1 {
			t.Errorf("tight batch %d TotalChars=%d exceeds budget %d", b.Index, b.TotalChars, two-1)
		}
		if want := one; b.TotalChars != want {
			t.Errorf("tight batch %d TotalChars=%d, want %d", b.Index, b.TotalChars, want)
		}
		if got := batchCost(t, b); got != b.TotalChars {
			t.Errorf("tight batch %d serialized budget=%d, want %d", b.Index, got, b.TotalChars)
		}
	}

	exact, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: two})
	if err != nil {
		t.Fatalf("PackBatches exact: %v", err)
	}
	if len(exact.Batches) != 1 {
		t.Fatalf("exact batches=%d, want 1", len(exact.Batches))
	}
	if exact.Batches[0].TotalChars != two {
		t.Errorf("exact TotalChars=%d, want %d", exact.Batches[0].TotalChars, two)
	}
	if got := batchCost(t, exact.Batches[0]); got != two {
		t.Errorf("exact serialized budget=%d, want %d", got, two)
	}
}

func TestPackBatchesHonorsEnvelopeChars(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 20)}
	g := buildGraph(t, files, nil)
	item := fileItemLen(t, "src/a.ts", domain.RoleShared, files[0].Content)

	skipped, err := packer.PackBatches(g, files, nil, nil, packer.Options{
		MaxPayloadChars: 100,
		EnvelopeChars:   120,
	})
	if err != nil {
		t.Fatalf("PackBatches skipped: %v", err)
	}
	if len(skipped.Batches) != 0 {
		t.Fatalf("batches=%d, want 0 when envelope exceeds budget", len(skipped.Batches))
	}
	if len(skipped.Skipped) != 1 || skipped.Skipped[0].Path != "src/a.ts" {
		t.Fatalf("Skipped=%+v, want src/a.ts", skipped.Skipped)
	}

	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{
		MaxPayloadChars: 120 + item + 1,
		EnvelopeChars:   120,
	})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 || plan.Batches[0].TotalChars != 120+item {
		t.Fatalf("Batches=%+v, want one batch with TotalChars=%d", plan.Batches, 120+item)
	}
}

func TestPackBatchesHonorsFileAndManifestGuardCaps(t *testing.T) {
	if packer.DefaultMaxFilesPerBatch != 200 || packer.DefaultMaxManifestsPerBatch != 50 {
		t.Fatalf("guard defaults = %d files / %d manifests, want 200 / 50",
			packer.DefaultMaxFilesPerBatch, packer.DefaultMaxManifestsPerBatch)
	}

	t.Run("splits more than 200 files", func(t *testing.T) {
		files := make([]domain.SourceFile, 0, 205)
		for i := 0; i < 205; i++ {
			files = append(files, src(fmt.Sprintf("src/f%03d.ts", i), 50))
		}
		g := buildGraph(t, files, nil)
		plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: 10_000_000})
		if err != nil {
			t.Fatalf("PackBatches: %v", err)
		}
		if len(plan.Batches) < 2 {
			t.Fatalf("batches=%d, want >= 2 under the 200-file guard", len(plan.Batches))
		}
		total := 0
		for _, b := range plan.Batches {
			if len(b.Files) > 200 {
				t.Errorf("batch %d has %d files, want <= 200", b.Index, len(b.Files))
			}
			total += len(b.Files)
		}
		if total != len(files) {
			t.Errorf("placed files=%d, want %d", total, len(files))
		}
	})

	t.Run("splits more than 50 manifests", func(t *testing.T) {
		files := make([]domain.SourceFile, 0, 60)
		manifests := make([]domain.ManifestFile, 0, 60)
		for i := 0; i < 60; i++ {
			dir := fmt.Sprintf("pkg%02d", i)
			files = append(files, domain.SourceFile{
				Path:     dir + "/a.ts",
				Language: "typescript",
				Content:  []byte("const x = 1;"),
			})
			manifests = append(manifests, domain.ManifestFile{
				Path:      dir + "/package.json",
				Ecosystem: "npm",
				Content:   []byte(`{"name":"x"}`),
			})
		}
		g := buildGraph(t, files, nil)
		plan, err := packer.PackBatches(g, files, nil, manifests, packer.Options{MaxPayloadChars: 10_000_000})
		if err != nil {
			t.Fatalf("PackBatches: %v", err)
		}
		if len(plan.Batches) < 2 {
			t.Fatalf("batches=%d, want >= 2 under the 50-manifest guard", len(plan.Batches))
		}
		attached := map[string]bool{}
		for _, b := range plan.Batches {
			if len(b.Manifests) > 50 {
				t.Errorf("batch %d has %d manifests, want <= 50", b.Index, len(b.Manifests))
			}
			for _, m := range b.Manifests {
				attached[m.Path] = true
			}
		}
		if len(attached) != len(manifests) {
			t.Errorf("attached manifests=%d, want all %d", len(attached), len(manifests))
		}
	})
}

func TestPackBatchesPreservesChainWithoutSharedContextExplosion(t *testing.T) {
	files := []domain.SourceFile{
		src("src/controller.ts", 100),
		src("src/service.ts", 100),
		src("src/repository.ts", 100),
		src("src/helper.ts", 100),
	}
	metas := map[string]domain.FileMetadata{
		"src/controller.ts": {Role: domain.RoleEntrypoint, InternalImportHints: []string{"./service"}},
		"src/service.ts":    {Role: domain.RoleService, InternalImportHints: []string{"./repository"}},
		"src/repository.ts": {Role: domain.RoleRepository, InternalImportHints: []string{"./helper"}},
		"src/helper.ts":     {Role: domain.RoleShared},
	}
	g := buildGraph(t, files, metas)
	item := metaItemLen(t, "src/controller.ts", domain.RoleEntrypoint, files[0].Content, metas["src/controller.ts"])
	budget := testEnvelope + 4*item + 3 + 10

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches=%d, want 1 cohesive Controller->Service->Repository batch", len(plan.Batches))
	}
	want := []string{"src/controller.ts", "src/repository.ts", "src/service.ts", "src/helper.ts"}
	if got := batchPaths(plan.Batches[0]); !slices.Equal(got, want) {
		t.Fatalf("batch paths = %v, want %v", got, want)
	}
}

func TestPackBatchesDoesNotTraverseThroughReusedSharedContext(t *testing.T) {
	files := []domain.SourceFile{
		src("src/a.ts", 100),
		src("src/b.ts", 100),
		src("src/c.ts", 100),
		src("src/d.ts", 100),
	}
	metas := map[string]domain.FileMetadata{
		"src/a.ts": {Role: domain.RoleShared, InternalImportHints: []string{"./b"}},
		"src/b.ts": {Role: domain.RoleShared, InternalImportHints: []string{"./c"}},
		"src/c.ts": {Role: domain.RoleShared, InternalImportHints: []string{"./d"}},
		"src/d.ts": {Role: domain.RoleShared},
	}
	g := buildGraph(t, files, metas)
	item := fileItemLen(t, "src/a.ts", domain.RoleShared, files[0].Content)
	// Fits three files, so the fourth seed reuses an adjacent shared file as
	// context; it must not walk backwards through that context into a, b.
	budget := testEnvelope + 3*item + 2 + 1

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	totalOccurrences := 0
	for _, b := range plan.Batches {
		totalOccurrences += len(b.Files)
		if b.TotalChars > budget {
			t.Errorf("batch %d TotalChars=%d exceeds %d", b.Index, b.TotalChars, budget)
		}
	}
	if totalOccurrences != len(files) {
		t.Fatalf("file occurrences=%d, want %d (no transitive duplicate context): batches=%v",
			totalOccurrences, len(files), filePathsOfPlan(plan))
	}
}

func TestPackBatchesReusesSharedHelperAsDirectContext(t *testing.T) {
	files := []domain.SourceFile{
		src("src/c1.ts", 100),
		src("src/s1.ts", 100),
		src("src/r1.ts", 100),
		src("src/c2.ts", 100),
		src("src/s2.ts", 100),
		src("src/r2.ts", 100),
		src("src/shared.ts", 100),
	}
	metas := map[string]domain.FileMetadata{
		"src/c1.ts":     {Role: domain.RoleEntrypoint, InternalImportHints: []string{"./s1"}},
		"src/s1.ts":     {Role: domain.RoleService, InternalImportHints: []string{"./r1"}},
		"src/r1.ts":     {Role: domain.RoleRepository, InternalImportHints: []string{"./shared"}},
		"src/c2.ts":     {Role: domain.RoleEntrypoint, InternalImportHints: []string{"./s2"}},
		"src/s2.ts":     {Role: domain.RoleService, InternalImportHints: []string{"./r2"}},
		"src/r2.ts":     {Role: domain.RoleRepository, InternalImportHints: []string{"./shared"}},
		"src/shared.ts": {Role: domain.RoleShared},
	}
	g := buildGraph(t, files, metas)
	item := metaItemLen(t, "src/c1.ts", domain.RoleEntrypoint, files[0].Content, metas["src/c1.ts"])
	budget := testEnvelope + 4*item + 3 + 20

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches=%d, want 2 (one per chain)", len(plan.Batches))
	}
	primaryOccurrences := 0
	contextOccurrences := 0
	for _, b := range plan.Batches {
		paths := batchPaths(b)
		if !slices.Contains(paths, "src/shared.ts") {
			t.Errorf("batch %d missing shared context helper: %v", b.Index, paths)
		}
		for _, f := range b.Files {
			if f.Path != "src/shared.ts" {
				continue
			}
			if f.Context {
				contextOccurrences++
			} else {
				primaryOccurrences++
			}
		}
	}
	if primaryOccurrences != 1 || contextOccurrences != 1 {
		t.Fatalf("shared helper occurrences primary=%d context=%d, want 1/1", primaryOccurrences, contextOccurrences)
	}
}
