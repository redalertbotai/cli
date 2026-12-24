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
