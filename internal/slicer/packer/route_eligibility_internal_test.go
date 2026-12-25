package packer

import (
	"reflect"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestBatchRouteHintsIgnoresServiceClientLiterals(t *testing.T) {
	b := &batchBuilder{files: []domain.BatchFile{
		{Path: "src/main/java/com/acme/entrypoint/BackofficeController.java", Role: domain.RoleEntrypoint},
		{Path: "src/main/java/com/acme/infra/gateway/McpRuntimeConfigGatewayImpl.java", Role: domain.RoleService},
	}}
	metas := map[string]domain.FileMetadata{
		"src/main/java/com/acme/entrypoint/BackofficeController.java": {
			Role:          domain.RoleEntrypoint,
			RouteHints:    []string{"/v1/backoffice/items"},
			RouteDefining: true,
		},
		"src/main/java/com/acme/infra/gateway/McpRuntimeConfigGatewayImpl.java": {
			Role:       domain.RoleService,
			RouteHints: []string{"/internal/v1/config"},
		},
	}

	routes, hasDefiner, hasHints := batchRouteHints(b, metas)
	if !hasDefiner || !hasHints {
		t.Fatalf("hasDefiner=%t hasHints=%t, want true/true", hasDefiner, hasHints)
	}
	if !reflect.DeepEqual(routes, []string{"/v1/backoffice/items"}) {
		t.Fatalf("routes = %v, want only the controller route", routes)
	}
}

func TestBatchRouteHintsEdgeCases(t *testing.T) {
	t.Run("service client only is not a definer", func(t *testing.T) {
		b := &batchBuilder{files: []domain.BatchFile{{Path: "client.java", Role: domain.RoleService}}}
		metas := map[string]domain.FileMetadata{
			"client.java": {Role: domain.RoleService, RouteHints: []string{"/internal/v1/config"}},
		}
		routes, hasDefiner, hasHints := batchRouteHints(b, metas)
		if hasDefiner || hasHints || len(routes) != 0 {
			t.Fatalf("routes=%v hasDefiner=%t hasHints=%t, want no route hints", routes, hasDefiner, hasHints)
		}
	})
	t.Run("explicit AST route definer in a config file counts", func(t *testing.T) {
		b := &batchBuilder{files: []domain.BatchFile{{Path: "routes.ts", Role: domain.RoleConfig}}}
		metas := map[string]domain.FileMetadata{
			"routes.ts": {Role: domain.RoleConfig, RouteDefining: true, RouteHints: []string{"/v1/backoffice"}},
		}
		routes, hasDefiner, hasHints := batchRouteHints(b, metas)
		if !hasDefiner || !hasHints || !reflect.DeepEqual(routes, []string{"/v1/backoffice"}) {
			t.Fatalf("routes=%v hasDefiner=%t hasHints=%t", routes, hasDefiner, hasHints)
		}
	})
	t.Run("entrypoint without hints falls back as definer", func(t *testing.T) {
		b := &batchBuilder{files: []domain.BatchFile{{Path: "handler.go", Role: domain.RoleEntrypoint}}}
		metas := map[string]domain.FileMetadata{"handler.go": {Role: domain.RoleEntrypoint}}
		routes, hasDefiner, hasHints := batchRouteHints(b, metas)
		if !hasDefiner || hasHints || len(routes) != 0 {
			t.Fatalf("routes=%v hasDefiner=%t hasHints=%t, want definer without hints", routes, hasDefiner, hasHints)
		}
	})
	t.Run("context files and tests do not define routes", func(t *testing.T) {
		b := &batchBuilder{files: []domain.BatchFile{
			{Path: "BackofficeController.java", Context: true},
			{Path: "src/test/RouteTest.java", Role: domain.RoleEntrypoint},
		}}
		metas := map[string]domain.FileMetadata{
			"BackofficeController.java": {Role: domain.RoleEntrypoint, RouteDefining: true, RouteHints: []string{"/v1/backoffice"}},
			"src/test/RouteTest.java":   {Role: domain.RoleEntrypoint, RouteDefining: true, RouteHints: []string{"/v1/test"}},
		}
		routes, hasDefiner, hasHints := batchRouteHints(b, metas)
		if hasDefiner || hasHints || len(routes) != 0 {
			t.Fatalf("routes=%v hasDefiner=%t hasHints=%t, want ignored", routes, hasDefiner, hasHints)
		}
	})
}

func TestContextCandidateAppliesRouteRules(t *testing.T) {
	routeCandidate := contextCandidate{path: "filter.java", kind: domain.ContextKindRouteControl}
	noHintsMeta := domain.FileMetadata{Role: domain.RoleService}
	internalMeta := domain.FileMetadata{Role: domain.RoleService, RouteHints: []string{"/internal/v1"}}

	if !contextCandidateApplies(routeCandidate, noHintsMeta, nil, false, false) {
		t.Fatal("candidate without route hints must apply defensively")
	}
	if contextCandidateApplies(routeCandidate, internalMeta, []string{"/v1/backoffice/items"}, true, true) {
		t.Fatal("non-matching route control must not apply")
	}
	if !contextCandidateApplies(routeCandidate, internalMeta, []string{"/internal/v1/config"}, true, true) {
		t.Fatal("matching route control must apply")
	}
	if !contextCandidateApplies(routeCandidate, internalMeta, nil, true, false) {
		t.Fatal("route control must apply to definer batch without extractable hints")
	}
	if contextCandidateApplies(routeCandidate, internalMeta, nil, false, false) {
		t.Fatal("route control must not apply to batch without route definer")
	}
}

func TestInjectContextOmissionBatchAndIncludedIndexes(t *testing.T) {
	ctlFile := domain.SourceFile{Path: "src/filter.ts", Language: "typescript", Content: []byte("x")}
	ctlMeta := domain.FileMetadata{Role: domain.RoleService, ContextKind: domain.ContextKindGlobalControl}
	primaryOne := domain.SourceFile{Path: "src/a.ts", Language: "typescript", Content: []byte("a")}
	primaryTwo := domain.SourceFile{Path: "src/b.ts", Language: "typescript", Content: []byte("b")}

	byPath := map[string]domain.SourceFile{
		ctlFile.Path:    ctlFile,
		primaryOne.Path: primaryOne,
		primaryTwo.Path: primaryTwo,
	}
	roleOf := func(string) domain.FileRole { return domain.RoleService }
	metas := map[string]domain.FileMetadata{ctlFile.Path: ctlMeta}
	costs := newItemCosts(byPath, roleOf, metas, nil)
	ctlCopy := batchFileFrom(ctlFile, roleOf(ctlFile.Path), ctlMeta)
	ctlCopy.Context = true
	cands := []contextCandidate{{
		path: ctlFile.Path,
		kind: domain.ContextKindGlobalControl,
		role: roleOf(ctlFile.Path),
		cost: fileItemCost(ctlCopy),
	}}

	newBin := func(index int, primary domain.SourceFile) *batchBuilder {
		b := newBatchBuilder(0, 0, costs, 10, 10)
		b.index = index
		b.budget = 1000
		b.chars = 0
		b.addBatchFile(batchFileFrom(primary, roleOf(primary.Path), metas[primary.Path]))
		// addBatchFile sets chars to the primary cost; the injection room uses
		// the global budget passed below, so keep chars at the passed budget fill.
		return b
	}

	// Batch 1 has room for the candidate, batch 2 has no room, batch 3 has the
	// candidate as its primary. The entry must report omitted=[2] and
	// included=[1,3] (context + primary).
	b1 := newBin(1, primaryOne)
	b1.chars = 0
	b2 := newBin(2, primaryTwo)
	b2.chars = 1000
	b3 := newBin(3, ctlFile)
	b3.chars = 0

	omitted := injectContext([]*batchBuilder{b1, b2, b3}, cands, byPath, roleOf, metas, costs, 1000, 1000, cands[0].cost+10, 10)
	if len(omitted) != 1 {
		t.Fatalf("omitted = %+v, want one entry", omitted)
	}
	got := omitted[0]
	want := domain.ContextOmission{
		Path:                 ctlFile.Path,
		Reason:               domain.SkipReasonContextBudget,
		BatchIndexes:         []int{2},
		IncludedBatchIndexes: []int{1, 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("omission = %+v, want %+v", got, want)
	}
}

func TestInjectContextOmissionAllBatchesIncludedEmpty(t *testing.T) {
	ctlFile := domain.SourceFile{Path: "src/filter.ts", Language: "typescript", Content: []byte("x")}
	ctlMeta := domain.FileMetadata{Role: domain.RoleService, ContextKind: domain.ContextKindGlobalControl}
	primaryOne := domain.SourceFile{Path: "src/a.ts", Language: "typescript", Content: []byte("a")}
	primaryTwo := domain.SourceFile{Path: "src/b.ts", Language: "typescript", Content: []byte("b")}
	byPath := map[string]domain.SourceFile{
		ctlFile.Path:    ctlFile,
		primaryOne.Path: primaryOne,
		primaryTwo.Path: primaryTwo,
	}
	roleOf := func(string) domain.FileRole { return domain.RoleService }
	metas := map[string]domain.FileMetadata{ctlFile.Path: ctlMeta}
	costs := newItemCosts(byPath, roleOf, metas, nil)
	ctlCopy := batchFileFrom(ctlFile, roleOf(ctlFile.Path), ctlMeta)
	ctlCopy.Context = true
	cands := []contextCandidate{{
		path: ctlFile.Path,
		kind: domain.ContextKindGlobalControl,
		role: roleOf(ctlFile.Path),
		cost: fileItemCost(ctlCopy),
	}}
	newBlockedBin := func(index int, primary domain.SourceFile) *batchBuilder {
		b := newBatchBuilder(0, 0, costs, 10, 10)
		b.index = index
		b.budget = 1000
		b.addBatchFile(batchFileFrom(primary, roleOf(primary.Path), metas[primary.Path]))
		b.chars = 1000 // no room for any context
		return b
	}

	omitted := injectContext([]*batchBuilder{newBlockedBin(1, primaryOne), newBlockedBin(2, primaryTwo)}, cands, byPath, roleOf, metas, costs, 1000, 1000, cands[0].cost+10, 10)
	if len(omitted) != 1 {
		t.Fatalf("omitted = %+v, want one entry", omitted)
	}
	got := omitted[0]
	want := domain.ContextOmission{
		Path:                 ctlFile.Path,
		Reason:               domain.SkipReasonContextBudget,
		BatchIndexes:         []int{1, 2},
		IncludedBatchIndexes: nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("omission = %+v, want %+v", got, want)
	}
}
