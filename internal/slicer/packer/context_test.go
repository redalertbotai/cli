package packer_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

// wireItemLen returns the exact serialized length of one file item for the
// file's real language and the requested context variant.
func wireItemLen(t *testing.T, f domain.SourceFile, role domain.FileRole, context bool) int {
	t.Helper()
	return jsonLen(t, testFileWire{
		Path:     f.Path,
		Language: f.Language,
		Role:     string(role),
		Content:  string(f.Content),
		Context:  context,
	})
}

// contextOnly builds a file that is not part of the import graph but is offered
// as transversal context, with the given kind and role.
func contextOnly(path, language string, kind domain.ContextKind, role domain.FileRole) (domain.SourceFile, domain.FileMetadata) {
	f := domain.SourceFile{
		Path:        path,
		Language:    language,
		SizeBytes:   1,
		Content:     []byte("x"),
		ContextOnly: true,
	}
	return f, domain.FileMetadata{Role: role, ContextKind: kind}
}

func findBatchFile(b domain.AnalysisBatch, path string) (domain.BatchFile, bool) {
	for _, f := range b.Files {
		if f.Path == path {
			return f, true
		}
	}
	return domain.BatchFile{}, false
}

func TestContextInjectedIntoEveryBatchWithPrimary(t *testing.T) {
	a := src("src/a.ts", 40)
	b := src("src/b.ts", 40)
	ctl, ctlMeta := contextOnly("src/middleware/trace.ts", "typescript", domain.ContextKindGlobalControl, domain.RoleService)

	files := []domain.SourceFile{a, b, ctl}
	metas := map[string]domain.FileMetadata{
		a.Path:   {Role: domain.RoleService},
		b.Path:   {Role: domain.RoleService},
		ctl.Path: ctlMeta,
	}
	g := buildGraph(t, []domain.SourceFile{a, b}, metas)

	primaryCost := wireItemLen(t, a, domain.RoleService, false)
	contextCost := wireItemLen(t, ctl, domain.RoleService, true)
	budget := testEnvelope + primaryCost + 1 + contextCost

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches = %d, want 2 (one primary each): %+v", len(plan.Batches), plan.Batches)
	}
	if plan.TotalFiles != 2 {
		t.Fatalf("TotalFiles = %d, want 2 primaries", plan.TotalFiles)
	}
	if len(plan.ContextOmitted) != 0 || len(plan.Skipped) != 0 {
		t.Fatalf("unexpected omissions/skips: omitted=%+v skipped=%+v", plan.ContextOmitted, plan.Skipped)
	}

	for _, batch := range plan.Batches {
		if batch.TotalChars > budget {
			t.Fatalf("batch %d TotalChars=%d over budget %d", batch.Index, batch.TotalChars, budget)
		}
		raw, err := json.Marshal(requestFrom(batch))
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > batch.TotalChars {
			t.Fatalf("batch %d serialized files=%d exceed TotalChars=%d", batch.Index, len(raw), batch.TotalChars)
		}
		primaries, contexts := 0, 0
		for _, f := range batch.Files {
			if f.Path == ctl.Path {
				if !f.Context {
					t.Fatalf("batch %d has control as primary, want context copy", batch.Index)
				}
				contexts++
				continue
			}
			if f.Context {
				t.Fatalf("batch %d primary %s marked Context", batch.Index, f.Path)
			}
			primaries++
		}
		if primaries != 1 || contexts != 1 {
			t.Fatalf("batch %d primaries=%d contexts=%d, want 1/1: %+v", batch.Index, primaries, contexts, batchPaths(batch))
		}
	}

	again, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches (second run): %v", err)
	}
	if !reflect.DeepEqual(plan, again) {
		t.Fatal("PackBatches is not deterministic with context candidates")
	}
}

func TestContextDocsAreInjectedButNeverPrimary(t *testing.T) {
	primary := src("src/a.ts", 20)
	doc, docMeta := contextOnly("README.md", "markdown", domain.ContextKindDocs, domain.RoleConfig)

	files := []domain.SourceFile{primary, doc}
	metas := map[string]domain.FileMetadata{
		primary.Path: {Role: domain.RoleService},
		doc.Path:     docMeta,
	}
	g := buildGraph(t, []domain.SourceFile{primary}, metas)

	budget := testEnvelope + wireItemLen(t, primary, domain.RoleService, false) + 1 + wireItemLen(t, doc, domain.RoleConfig, true)
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(plan.Batches))
	}
	copy, ok := findBatchFile(plan.Batches[0], doc.Path)
	if !ok || !copy.Context {
		t.Fatalf("docs copy missing or not context: %+v", plan.Batches[0].Files)
	}
	if plan.TotalFiles != 1 {
		t.Fatalf("TotalFiles = %d, want 1 (docs never primary)", plan.TotalFiles)
	}
}

func TestContextPriorityAndBudgetOmission(t *testing.T) {
	primary := src("src/a.ts", 10)
	global, globalMeta := contextOnly("src/middleware/global.ts", "typescript", domain.ContextKindGlobalControl, domain.RoleService)
	route, routeMeta := contextOnly("src/middleware/route.ts", "typescript", domain.ContextKindRouteControl, domain.RoleService)
	config, configMeta := contextOnly("config/app.yaml", "yaml", domain.ContextKindConfig, domain.RoleConfig)
	docs, docsMeta := contextOnly("docs/runbook.md", "markdown", domain.ContextKindDocs, domain.RoleConfig)

	files := []domain.SourceFile{primary, global, route, config, docs}
	metas := map[string]domain.FileMetadata{
		primary.Path: {Role: domain.RoleService},
		global.Path:  globalMeta,
		route.Path:   routeMeta,
		config.Path:  configMeta,
		docs.Path:    docsMeta,
	}
	g := buildGraph(t, []domain.SourceFile{primary}, metas)

	maxCost := 0
	for _, f := range []domain.SourceFile{global, route, config, docs} {
		if c := wireItemLen(t, f, metas[f.Path].Role, true); c > maxCost {
			maxCost = c
		}
	}
	// contextCap is 20% of the budget; two copies fit in the cap and the third
	// does not, so only the two highest priorities are injected.
	contextCap := 2*maxCost + 5
	budget := contextCap * 5

	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(plan.Batches))
	}
	for _, want := range []domain.SourceFile{global, route} {
		f, ok := findBatchFile(plan.Batches[0], want.Path)
		if !ok || !f.Context {
			t.Fatalf("priority candidate %s missing as context: %+v", want.Path, plan.Batches[0].Files)
		}
	}
	omitted := map[string]bool{}
	for _, s := range plan.ContextOmitted {
		omitted[s.Path] = true
		if s.Reason != domain.SkipReasonContextBudget {
			t.Fatalf("omitted %s reason=%q, want context_budget_exceeded", s.Path, s.Reason)
		}
	}
	for _, want := range []domain.SourceFile{config, docs} {
		if !omitted[want.Path] {
			t.Fatalf("lower-priority candidate %s should be omitted, got %+v", want.Path, plan.ContextOmitted)
		}
	}
	if omitted[global.Path] || omitted[route.Path] {
		t.Fatalf("included candidates must not be omitted: %+v", plan.ContextOmitted)
	}
}

func TestContextDoesNotTruncateOrDropLargePrimary(t *testing.T) {
	primary := src("src/big.ts", 300)
	ctl, ctlMeta := contextOnly("src/middleware/trace.ts", "typescript", domain.ContextKindGlobalControl, domain.RoleService)

	files := []domain.SourceFile{primary, ctl}
	metas := map[string]domain.FileMetadata{
		primary.Path: {Role: domain.RoleService},
		ctl.Path:     ctlMeta,
	}
	g := buildGraph(t, []domain.SourceFile{primary}, metas)

	primaryCost := wireItemLen(t, primary, domain.RoleService, false)
	// The primary only fits the full budget: with the context reserve it is a
	// large file and must not be truncated or discarded because of context.
	budget := testEnvelope + primaryCost + 2
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(plan.Batches))
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("large primary must not be skipped: %+v", plan.Skipped)
	}
	f, ok := findBatchFile(plan.Batches[0], primary.Path)
	if !ok {
		t.Fatalf("primary missing: %+v", plan.Batches[0].Files)
	}
	if len(f.Content) != len(primary.Content) {
		t.Fatalf("primary truncated to %d bytes, want %d", len(f.Content), len(primary.Content))
	}
	if plan.Batches[0].TotalChars > budget {
		t.Fatalf("TotalChars=%d over budget %d", plan.Batches[0].TotalChars, budget)
	}
	if len(plan.ContextOmitted) != 1 || plan.ContextOmitted[0].Path != ctl.Path {
		t.Fatalf("context should be omitted (no room), got %+v", plan.ContextOmitted)
	}
}

func TestContextAbsentKeepsLegacyPlan(t *testing.T) {
	primary := src("src/a.ts", 20)
	files := []domain.SourceFile{primary}
	metas := map[string]domain.FileMetadata{primary.Path: {Role: domain.RoleService}}
	g := buildGraph(t, files, metas)

	item := wireItemLen(t, primary, domain.RoleService, false)
	budget := testEnvelope + item + 10
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 1 || len(plan.Batches[0].Files) != 1 {
		t.Fatalf("unexpected plan: %+v", plan.Batches)
	}
	if plan.Batches[0].Files[0].Context {
		t.Fatal("legacy plan must not mark a file as context")
	}
	if plan.Batches[0].TotalChars != testEnvelope+item {
		t.Fatalf("legacy TotalChars = %d, want %d", plan.Batches[0].TotalChars, testEnvelope+item)
	}
	if plan.ContextOmitted != nil || plan.TotalFiles != 1 {
		t.Fatalf("unexpected context fields: omitted=%+v total=%d", plan.ContextOmitted, plan.TotalFiles)
	}
}

func TestRouteSpecificContextOnlyAppliesToMatchingBatch(t *testing.T) {
	controller := src("src/main/java/com/acme/entrypoint/BackofficeController.java", 2000)
	service := src("src/main/java/com/acme/core/service/ReportService.java", 2000)
	global, globalMeta := contextOnly("src/main/java/com/acme/web/TraceFilter.java", "java", domain.ContextKindGlobalControl, domain.RoleService)
	route, routeMeta := contextOnly("src/main/java/com/acme/web/BackofficeFilter.java", "java", domain.ContextKindRouteControl, domain.RoleService)
	globalMeta.RouteHints = nil
	routeMeta.RouteHints = []string{"/v1/backoffice"}

	files := []domain.SourceFile{controller, service, global, route}
	metas := map[string]domain.FileMetadata{
		controller.Path: {Role: domain.RoleEntrypoint, RouteHints: []string{"/v1/backoffice/items"}},
		service.Path:    {Role: domain.RoleService},
		global.Path:     globalMeta,
		route.Path:      routeMeta,
	}
	g := buildGraph(t, []domain.SourceFile{controller, service}, metas)
	contextCost := wireItemLen(t, global, domain.RoleService, true) + 1 + wireItemLen(t, route, domain.RoleService, true)
	primaryCost := wireItemLen(t, controller, domain.RoleEntrypoint, false)
	if c := wireItemLen(t, service, domain.RoleService, false); c > primaryCost {
		primaryCost = c
	}
	// Room for one primary + context, but not two primaries in the same batch.
	budget := testEnvelope + primaryCost + contextCost + 8
	plan, err := packer.PackBatches(g, files, metas, nil, packer.Options{MaxPayloadChars: budget, EnvelopeChars: testEnvelope})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("batches = %d, want 2: %+v", len(plan.Batches), plan.Batches)
	}
	var controllerBatch, serviceBatch *domain.AnalysisBatch
	for i := range plan.Batches {
		if _, ok := findBatchFile(plan.Batches[i], controller.Path); ok {
			controllerBatch = &plan.Batches[i]
		}
		if _, ok := findBatchFile(plan.Batches[i], service.Path); ok {
			serviceBatch = &plan.Batches[i]
		}
	}
	if controllerBatch == nil || serviceBatch == nil {
		t.Fatalf("missing primary batches: %+v", plan.Batches)
	}
	if copy, ok := findBatchFile(*controllerBatch, route.Path); !ok || !copy.Context {
		t.Fatalf("route filter should be context in controller batch: %+v", controllerBatch.Files)
	}
	if _, ok := findBatchFile(*controllerBatch, global.Path); !ok {
		t.Fatalf("global control missing in controller batch")
	}
	if _, ok := findBatchFile(*serviceBatch, route.Path); ok {
		t.Fatalf("route filter must not be injected into unrelated service batch")
	}
	if _, ok := findBatchFile(*serviceBatch, global.Path); !ok {
		t.Fatalf("global control missing in service batch")
	}
	if len(plan.ContextOmitted) != 0 {
		t.Fatalf("unexpected context omissions: %+v", plan.ContextOmitted)
	}
}
