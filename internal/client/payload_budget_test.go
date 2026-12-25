package client

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/graph"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

func TestPackedPayloadStaysWithinBudgetAfterJSONEscaping(t *testing.T) {
	const budget = 5400
	dense := []byte(strings.Repeat("<>\"\\\n&", 100))
	files := make([]domain.SourceFile, 0, 5)
	for i := 0; i < 5; i++ {
		files = append(files, domain.SourceFile{
			Path:      fmt.Sprintf("src/file%d.ts", i),
			Language:  "typescript",
			SizeBytes: int64(len(dense)),
			Content:   dense,
		})
	}
	g := graph.Build(files, nil, graph.Options{})

	meta := testMeta()
	meta.MaxPayloadChars = budget
	envelope := RequestEnvelopeChars(meta)
	emptyRaw, err := json.Marshal(requestFrom(domain.AnalysisBatch{Index: 1, Total: 1}, meta))
	if err != nil {
		t.Fatalf("marshal empty request: %v", err)
	}
	if envelope < len(emptyRaw) {
		t.Fatalf("RequestEnvelopeChars=%d underestimates empty envelope %d", envelope, len(emptyRaw))
	}

	plan, err := packer.PackBatches(g, files, nil, nil, packer.Options{
		MaxPayloadChars: budget,
		EnvelopeChars:   envelope,
	})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) == 0 || len(plan.Batches) >= len(files) {
		t.Fatalf("batches=%d, want consolidation into fewer than %d batches without exceeding the budget", len(plan.Batches), len(files))
	}
	for _, batch := range plan.Batches {
		if batch.TotalChars > budget {
			t.Errorf("batch %d budgeted TotalChars=%d exceeds %d", batch.Index, batch.TotalChars, budget)
		}
		raw, err := json.Marshal(requestFrom(batch, meta))
		if err != nil {
			t.Fatalf("marshal batch %d: %v", batch.Index, err)
		}
		if len(raw) > budget {
			t.Errorf("batch %d serialized payload=%d exceeds budget %d", batch.Index, len(raw), budget)
		}
		if batch.TotalChars < len(raw) {
			t.Errorf("batch %d TotalChars=%d underestimates serialized payload %d", batch.Index, batch.TotalChars, len(raw))
		}
	}
}

func TestPackedPayloadWithSharedAndTransversalContextNeverExceedsBudget(t *testing.T) {
	dense := strings.Repeat("x", 200)
	files := []domain.SourceFile{
		{Path: "src/c1.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/s1.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/r1.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/c2.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/s2.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/r2.ts", Language: "typescript", Content: []byte(dense)},
		{Path: "src/shared.ts", Language: "typescript", Content: []byte(dense)},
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
	for i := 0; i < 4; i++ {
		filePath := fmt.Sprintf("src/controls/filter%d.ts", i)
		files = append(files, domain.SourceFile{Path: filePath, Language: "typescript", Content: []byte(dense)})
		metas[filePath] = domain.FileMetadata{Role: domain.RoleService, ContextKind: domain.ContextKindGlobalControl}
	}
	g := graph.Build(files, metas, graph.Options{})

	maxContextCopies := 0
	for budget := 2400; budget <= 6000; budget += 100 {
		meta := testMeta()
		meta.MaxPayloadChars = budget
		envelope := RequestEnvelopeChars(meta)
		plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{
			MaxPayloadChars: budget,
			EnvelopeChars:   envelope,
		})
		if err != nil {
			t.Fatalf("budget %d: PackBatches: %v", budget, err)
		}
		contextCopies := 0
		for _, batch := range plan.Batches {
			if batch.TotalChars > budget {
				t.Fatalf("budget %d batch %d TotalChars=%d exceeds budget", budget, batch.Index, batch.TotalChars)
			}
			raw, err := json.Marshal(requestFrom(batch, meta))
			if err != nil {
				t.Fatalf("budget %d batch %d marshal: %v", budget, batch.Index, err)
			}
			if len(raw) > budget {
				t.Fatalf("budget %d batch %d serialized payload=%d exceeds budget", budget, batch.Index, len(raw))
			}
			if len(raw) > batch.TotalChars {
				t.Fatalf("budget %d batch %d TotalChars=%d underestimates serialized payload=%d", budget, batch.Index, batch.TotalChars, len(raw))
			}
			for _, f := range batch.Files {
				if f.Context {
					contextCopies++
				}
			}
		}
		if contextCopies > maxContextCopies {
			maxContextCopies = contextCopies
		}
	}
	if maxContextCopies < 2 {
		t.Fatalf("test fixture exercised only %d context copy(ies) in a batch; need at least 2", maxContextCopies)
	}
}
