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
