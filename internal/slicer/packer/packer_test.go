package packer_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
	"github.com/redalertbotai/red-alert-bot-cli/internal/slicer/graph"
	"github.com/redalertbotai/red-alert-bot-cli/internal/slicer/packer"
)

const overhead = 128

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

func TestPackBatchesDiscardsOversizedFileWithoutTruncation(t *testing.T) {
	huge := src("src/huge.ts", 10000)
	small := src("src/small.ts", 100)
	files := []domain.SourceFile{huge, small}
	g := buildGraph(t, files, nil)

	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: 5000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Path != "src/huge.ts" || plan.Skipped[0].Reason != domain.SkipReasonBatchBudget {
		t.Fatalf("Skipped=%+v, want single huge.ts with %s", plan.Skipped, domain.SkipReasonBatchBudget)
	}
	for _, b := range plan.Batches {
		for _, f := range b.Files {
			if f.Path == "src/huge.ts" {
				t.Fatalf("oversized file must not be placed in a batch")
			}
			if f.Path == "src/small.ts" && len(f.Content) != 100 {
				t.Errorf("small.ts content length=%d, want 100 (no truncation)", len(f.Content))
			}
		}
	}
	if plan.TotalFiles != 1 {
		t.Errorf("TotalFiles=%d, want 1", plan.TotalFiles)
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
	budget := 3*(200+overhead) + 1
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
	opts := packer.Options{MaxPayloadChars: 2*(300+overhead) + 1}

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
	want := 100 + overhead
	if plan.Batches[0].TotalChars != want {
		t.Errorf("batch TotalChars=%d, want %d", plan.Batches[0].TotalChars, want)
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
