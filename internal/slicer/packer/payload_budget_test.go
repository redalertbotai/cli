package packer_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

// TestPackBatchesLongEscapedMetadataStaysWithinBudget packs files carrying
// long, escaped metadata and verifies the request payload never exceeds the
// budget, while TotalChars is an upper bound of the real serialized files.
func TestPackBatchesLongEscapedMetadataStaysWithinBudget(t *testing.T) {
	const budget = 40000
	var files []domain.SourceFile
	metas := map[string]domain.FileMetadata{}
	for i := 0; i < 8; i++ {
		p := fmt.Sprintf("src/f%d.ts", i)
		files = append(files, src(p, 200))
		var syms, imps []string
		for j := 0; j < domain.MaxBatchSymbols; j++ {
			syms = append(syms, strings.Repeat(`<&">`, 12)+fmt.Sprintf("%02d", j))
		}
		for j := 0; j < domain.MaxBatchImports; j++ {
			imps = append(imps, strings.Repeat(`./a<b>"c`, 25)+fmt.Sprintf("%02d", j))
		}
		metas[p] = domain.FileMetadata{Role: domain.RoleService, Symbols: syms, InternalImportHints: imps}
	}
	g := buildGraph(t, files, metas)
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) == 0 {
		t.Fatalf("expected at least one batch; skipped=%d", len(plan.Skipped))
	}
	var withMeta int
	for _, b := range plan.Batches {
		for _, f := range b.Files {
			if len(f.Symbols) > 0 || len(f.Imports) > 0 {
				withMeta++
			}
		}
	}
	if withMeta == 0 {
		t.Fatal("expected long metadata to be carried into batch files")
	}
	for _, b := range plan.Batches {
		if b.TotalChars > budget {
			t.Errorf("batch %d TotalChars=%d exceeds budget %d", b.Index, b.TotalChars, budget)
		}
		raw, err := json.Marshal(requestFrom(b))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if len(raw) > budget {
			t.Errorf("batch %d serialized files=%d exceeds budget %d", b.Index, len(raw), budget)
		}
		if b.TotalChars < len(raw) {
			t.Errorf("batch %d TotalChars=%d below serialized files=%d", b.Index, b.TotalChars, len(raw))
		}
	}
}

// testFileWireWithContext mirrors the client wire item including the optional
// context flag, in the same field order as the request JSON.
type testFileWireWithContext struct {
	Path     string   `json:"path"`
	Language string   `json:"language"`
	Role     string   `json:"role"`
	Content  string   `json:"content"`
	Symbols  []string `json:"symbols,omitempty"`
	Imports  []string `json:"imports,omitempty"`
	Context  bool     `json:"context,omitempty"`
}

// TestFileItemCostMatchesWireForPrimaryAndContextVariants proves the packer
// accounts exactly for both variants: a primary item costs the legacy JSON
// length, and a context copy costs the same plus the ,"context":true member.
// The packer's TotalChars is checked against the marshaled request for a batch
// whose primary file is the only item, so the primary variant is exact end to end.
func TestFileItemCostMatchesWireForPrimaryAndContextVariants(t *testing.T) {
	content := []byte(strings.Repeat("<>\"&\n", 30))
	primary := testFileWireWithContext{
		Path: "src/a.ts", Language: "typescript", Role: string(domain.RoleService),
		Content: string(content), Symbols: []string{"A"}, Imports: []string{"./b"},
	}
	ctxCopy := primary
	ctxCopy.Context = true

	primaryRaw, err := json.Marshal(primary)
	if err != nil {
		t.Fatal(err)
	}
	ctxRaw, err := json.Marshal(ctxCopy)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctxRaw) <= len(primaryRaw) {
		t.Fatalf("context variant len=%d must be strictly larger than primary len=%d", len(ctxRaw), len(primaryRaw))
	}
	if want := len(`,"context":true`); len(ctxRaw)-len(primaryRaw) != want {
		t.Fatalf("context delta = %d, want %d (,\"context\":true)", len(ctxRaw)-len(primaryRaw), want)
	}

	files := []domain.SourceFile{{Path: "src/a.ts", Language: "typescript", SizeBytes: int64(len(content)), Content: content}}
	metas := map[string]domain.FileMetadata{"src/a.ts": {Role: domain.RoleService, Symbols: []string{"A"}, InternalImportHints: []string{"./b"}}}
	g := buildGraph(t, files, metas)
	const budget = 100000
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(plan.Batches))
	}
	batch := plan.Batches[0]
	raw, err := json.Marshal(requestFrom(batch))
	if err != nil {
		t.Fatal(err)
	}
	// The envelope is accounted by EnvelopeChars; the file item must be exact.
	itemRaw := fileItemLenMeta(t, "src/a.ts", domain.RoleService, content, []string{"A"}, []string{"./b"})
	if got, want := batch.TotalChars-testEnvelope, itemRaw; got != want {
		t.Fatalf("primary item cost = %d, want exact wire length %d", got, want)
	}
	if batch.TotalChars < len(raw) {
		t.Fatalf("TotalChars=%d below serialized files=%d", batch.TotalChars, len(raw))
	}
}
