package packer_test

import (
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

func TestRouteControlEligibilityIgnoresServiceClientLiteral(t *testing.T) {
	controller := src("src/main/java/com/acme/entrypoint/BackofficeController.java", 2000)
	client := src("src/main/java/com/acme/infra/gateway/McpRuntimeConfigGatewayImpl.java", 2000)
	backoffice, backofficeMeta := contextOnly(
		"src/main/java/com/acme/web/BackofficeAccessFilter.java", "java",
		domain.ContextKindRouteControl, domain.RoleService,
	)
	backofficeMeta.RouteHints = []string{"/v1/backoffice"}
	internal, internalMeta := contextOnly(
		"src/main/java/com/acme/web/InternalBffAccessFilter.java", "java",
		domain.ContextKindRouteControl, domain.RoleService,
	)
	internalMeta.RouteHints = []string{"/internal/v1"}

	files := []domain.SourceFile{controller, client, backoffice, internal}
	metas := map[string]domain.FileMetadata{
		controller.Path: {Role: domain.RoleEntrypoint, RouteDefining: true, RouteHints: []string{"/v1/backoffice/items"}},
		client.Path:     {Role: domain.RoleService, RouteHints: []string{"/internal/v1/config"}},
		backoffice.Path: backofficeMeta,
		internal.Path:   internalMeta,
	}
	g := buildGraph(t, []domain.SourceFile{controller, client}, metas)

	primaryCosts := wireItemLen(t, controller, domain.RoleEntrypoint, false) +
		wireItemLen(t, client, domain.RoleService, false) + 1
	contextCosts := wireItemLen(t, backoffice, domain.RoleService, true) +
		wireItemLen(t, internal, domain.RoleService, true) + 1
	budget := testEnvelope + primaryCosts + contextCosts + 64
	if budget/5 < contextCosts {
		t.Fatalf("test budget %d too small for context cap %d >= %d", budget, budget/5, contextCosts)
	}

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches = %d, want 1: %+v", len(plan.Batches), plan.Batches)
	}
	batch := plan.Batches[0]
	if f, ok := findBatchFile(batch, backoffice.Path); !ok || !f.Context {
		t.Fatalf("backoffice filter must be context in controller batch: %+v", batch.Files)
	}
	if _, ok := findBatchFile(batch, internal.Path); ok {
		t.Fatalf("internal filter must not be offered because of the service client literal: %+v", batch.Files)
	}
	if len(plan.ContextOmitted) != 0 {
		t.Fatalf("non-applicable route control must not be reported as omitted: %+v", plan.ContextOmitted)
	}
}

func TestContextOmissionPerBatchIndexes(t *testing.T) {
	small := src("src/a.ts", 20)
	large := src("src/b.ts", 3000)
	ctl, ctlMeta := contextOnly("src/middleware/trace.ts", "typescript", domain.ContextKindGlobalControl, domain.RoleService)

	files := []domain.SourceFile{small, large, ctl}
	metas := map[string]domain.FileMetadata{
		small.Path: {Role: domain.RoleService},
		large.Path: {Role: domain.RoleService},
		ctl.Path:   ctlMeta,
	}
	g := buildGraph(t, []domain.SourceFile{small, large}, metas)

	largeCost := wireItemLen(t, large, domain.RoleService, false)
	ctlCost := wireItemLen(t, ctl, domain.RoleService, true)
	budget := testEnvelope + largeCost
	if ctlCost > budget/5 {
		budget = ctlCost * 5
		if budget < testEnvelope+largeCost {
			budget = testEnvelope + largeCost
		}
	}
	if smallCost := wireItemLen(t, small, domain.RoleService, false); budget < testEnvelope+smallCost {
		t.Fatalf("budget %d does not fit small primary", budget)
	}

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches = %d, want 2: %+v", len(plan.Batches), plan.Batches)
	}
	var smallBatch, largeBatch *domain.AnalysisBatch
	for i := range plan.Batches {
		if _, ok := findBatchFile(plan.Batches[i], small.Path); ok {
			smallBatch = &plan.Batches[i]
		}
		if _, ok := findBatchFile(plan.Batches[i], large.Path); ok {
			largeBatch = &plan.Batches[i]
		}
	}
	if smallBatch == nil || largeBatch == nil {
		t.Fatalf("missing primary batches: %+v", plan.Batches)
	}
	if f, ok := findBatchFile(*smallBatch, ctl.Path); !ok || !f.Context {
		t.Fatalf("control should fit in the small batch: %+v", smallBatch.Files)
	}
	if _, ok := findBatchFile(*largeBatch, ctl.Path); ok {
		t.Fatalf("control should not fit in the large batch: %+v", largeBatch.Files)
	}
	if len(plan.ContextOmitted) != 1 {
		t.Fatalf("ContextOmitted = %+v, want one entry", plan.ContextOmitted)
	}
	got := plan.ContextOmitted[0]
	if got.Path != ctl.Path || got.Reason != domain.SkipReasonContextBudget {
		t.Fatalf("omission identity = %+v", got)
	}
	if len(got.BatchIndexes) != 1 || got.BatchIndexes[0] != largeBatch.Index {
		t.Fatalf("omitted batchIndexes = %v, want [%d]", got.BatchIndexes, largeBatch.Index)
	}
	if len(got.IncludedBatchIndexes) != 1 || got.IncludedBatchIndexes[0] != smallBatch.Index {
		t.Fatalf("includedBatchIndexes = %v, want [%d]", got.IncludedBatchIndexes, smallBatch.Index)
	}
	for _, f := range plan.Batches[0].Files {
		if f.Path == large.Path && len(f.Content) != len(large.Content) {
			t.Fatalf("large primary truncated: %d != %d", len(f.Content), len(large.Content))
		}
	}
}

func TestContextOmissionAllBatchesHaveIncludedEmpty(t *testing.T) {
	a := src("src/a.ts", 5000)
	b := src("src/b.ts", 5000)
	ctl, ctlMeta := contextOnly("src/middleware/trace.ts", "typescript", domain.ContextKindGlobalControl, domain.RoleService)

	files := []domain.SourceFile{a, b, ctl}
	metas := map[string]domain.FileMetadata{
		a.Path:   {Role: domain.RoleService},
		b.Path:   {Role: domain.RoleService},
		ctl.Path: ctlMeta,
	}
	g := buildGraph(t, []domain.SourceFile{a, b}, metas)
	cost := wireItemLen(t, a, domain.RoleService, false)
	budget := testEnvelope + cost
	ctlCost := wireItemLen(t, ctl, domain.RoleService, true)
	if budget/5 < ctlCost {
		t.Fatalf("test budget %d too small for context cap %d >= %d", budget, budget/5, ctlCost)
	}

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches = %d, want 2: %+v", len(plan.Batches), plan.Batches)
	}
	if len(plan.ContextOmitted) != 1 {
		t.Fatalf("ContextOmitted = %+v, want one entry", plan.ContextOmitted)
	}
	got := plan.ContextOmitted[0]
	if len(got.BatchIndexes) != 2 || got.BatchIndexes[0] != 1 || got.BatchIndexes[1] != 2 {
		t.Fatalf("batchIndexes = %v, want [1 2]", got.BatchIndexes)
	}
	if len(got.IncludedBatchIndexes) != 0 {
		t.Fatalf("includedBatchIndexes = %v, want empty", got.IncludedBatchIndexes)
	}
}
