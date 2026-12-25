package packer_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

// requestItemsFromBatch builds the exact JSON request shape the client sends
// for the batch files, so budget assertions measure the real serialized size.
type requestFilesWire struct {
	Files []testFileWire `json:"files"`
}

func requestFrom(b domain.AnalysisBatch) requestFilesWire {
	out := requestFilesWire{Files: make([]testFileWire, 0, len(b.Files))}
	for _, f := range b.Files {
		out.Files = append(out.Files, testFileWire{
			Path:     f.Path,
			Language: f.Language,
			Role:     string(f.Role),
			Content:  string(f.Content),
			Symbols:  f.Symbols,
			Imports:  f.Imports,
			Context:  f.Context,
		})
	}
	return out
}

func TestPackBatchesCarriesNormalizedMetadata(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 50)}
	metas := map[string]domain.FileMetadata{
		"src/a.ts": {
			Role:                domain.RoleShared,
			Symbols:             []string{"Zeta", "Alpha", "Alpha", "  ", "Beta\x07"},
			InternalImportHints: []string{"./z", "./a", "./a"},
		},
	}
	g := buildGraph(t, files, metas)
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: 10000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 || len(plan.Batches[0].Files) != 1 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	f := plan.Batches[0].Files[0]
	if want := []string{"Alpha", "Zeta"}; !reflect.DeepEqual(f.Symbols, want) {
		t.Errorf("Symbols=%v, want %v (sorted, deduplicated, control/empty dropped)", f.Symbols, want)
	}
	if want := []string{"./a", "./z"}; !reflect.DeepEqual(f.Imports, want) {
		t.Errorf("Imports=%v, want %v", f.Imports, want)
	}
}

func TestPackBatchesMetadataCapsAreEnforced(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 10)}
	var symbols, imports []string
	for i := 0; i < 30; i++ {
		symbols = append(symbols, fmt.Sprintf("Sym%02d", i))
	}
	for i := 0; i < 60; i++ {
		imports = append(imports, fmt.Sprintf("./imp%02d", i))
	}
	long := strings.Repeat("x", domain.MaxBatchSymbolLen+1)
	symbols = append(symbols, long)
	metas := map[string]domain.FileMetadata{"src/a.ts": {Role: domain.RoleShared, Symbols: symbols, InternalImportHints: imports}}
	g := buildGraph(t, files, metas)
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: 100000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	f := plan.Batches[0].Files[0]
	if len(f.Symbols) != domain.MaxBatchSymbols {
		t.Errorf("len(Symbols)=%d, want %d", len(f.Symbols), domain.MaxBatchSymbols)
	}
	if len(f.Imports) != domain.MaxBatchImports {
		t.Errorf("len(Imports)=%d, want %d", len(f.Imports), domain.MaxBatchImports)
	}
	for _, s := range f.Symbols {
		if s == long {
			t.Errorf("over-long symbol was kept: %d runes", len(s))
		}
	}
}

func TestPackBatchesMetadataPlanIsDeterministic(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 80), src("src/b.ts", 80), src("src/c.ts", 80)}
	metas := map[string]domain.FileMetadata{
		"src/a.ts": {Role: domain.RoleEntrypoint, Symbols: []string{"B", "A"}, InternalImportHints: []string{"./c"}},
		"src/b.ts": {Role: domain.RoleService, Symbols: []string{"C"}, InternalImportHints: []string{"./a"}},
		"src/c.ts": {Role: domain.RoleShared, Symbols: []string{"D"}},
	}
	g := buildGraph(t, files, metas)
	opts := packer.Options{MaxPayloadChars: 100000}
	a, err := packer.PackBatches(g, files, metas, nil, opts)
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	b, err := packer.PackBatches(g, files, metas, nil, opts)
	if err != nil {
		t.Fatalf("PackBatches second run: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("same inputs produced different batch plans")
	}
}

func TestPackBatchesMetadataCostMatchesSerializedRequest(t *testing.T) {
	// Symbols and imports contain characters JSON escapes: <, >, &, quotes and
	// backslashes. The cost model must count their escaped form exactly.
	files := []domain.SourceFile{src("src/a.ts", 120)}
	metas := map[string]domain.FileMetadata{
		"src/a.ts": {
			Role:                domain.RoleShared,
			Symbols:             []string{`A<B>&"C"\D`, "Plain"},
			InternalImportHints: []string{`./x<y>&z`, `./q"r`},
		},
	}
	g := buildGraph(t, files, metas)
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: 100000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	batch := plan.Batches[0]
	raw, err := json.Marshal(requestFrom(batch))
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if batch.TotalChars < len(raw) {
		t.Fatalf("TotalChars=%d < serialized files payload %d; metadata cost not counted", batch.TotalChars, len(raw))
	}
}

func TestPackBatchesWithoutMetadataIsUnchangedFromLegacyCost(t *testing.T) {
	files := []domain.SourceFile{src("src/a.ts", 90)}
	g := buildGraph(t, files, nil)
	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{MaxPayloadChars: 100000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	f := plan.Batches[0].Files[0]
	if f.Symbols != nil || f.Imports != nil {
		t.Fatalf("expected no metadata, got symbols=%v imports=%v", f.Symbols, f.Imports)
	}
	raw, err := json.Marshal(testFileWire{Path: f.Path, Language: f.Language, Role: string(f.Role), Content: string(f.Content)})
	if err != nil {
		t.Fatalf("marshal legacy item: %v", err)
	}
	want := packer.DefaultEnvelopeChars + len(raw)
	if plan.Batches[0].TotalChars != want {
		t.Fatalf("TotalChars=%d, want legacy %d", plan.Batches[0].TotalChars, want)
	}
}
