package slicer

import (
	"context"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestBuildClassifiesContextAndKeepsDocsOutOfGraph(t *testing.T) {
	res := domain.ScanResult{Files: []domain.SourceFile{
		{Path: "src/a.ts", Language: "typescript", Content: []byte("export const a = 1;\n")},
		{Path: "src/auth_middleware.ts", Language: "typescript", Content: []byte("import express from \"express\";\nexport function authMiddleware() {}\n")},
		{Path: "config/app.yaml", Language: "yaml", Content: []byte("name: app\n"), ContextConfig: true},
		{Path: "README.md", Language: "markdown", Content: []byte("# readme\n"), ContextOnly: true},
	}}

	sl, err := Build(context.Background(), res, PackOptions{})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if meta := sl.metas["README.md"]; meta.Role != domain.RoleConfig || meta.ContextKind != domain.ContextKindDocs {
		t.Fatalf("README meta = %+v, want config/docs", meta)
	}
	if meta := sl.metas["config/app.yaml"]; meta.Role != domain.RoleConfig || meta.ContextKind != domain.ContextKindConfig {
		t.Fatalf("config meta = %+v, want config/config", meta)
	}
	if meta := sl.metas["src/auth_middleware.ts"]; meta.ContextKind != domain.ContextKindGlobalControl {
		t.Fatalf("middleware kind = %q, want global_control", meta.ContextKind)
	}

	for _, p := range sl.graph.Paths() {
		if p == "README.md" {
			t.Fatal("docs must not enter the import graph")
		}
	}

	plan, err := PackBatches(sl, nil, PackOptions{MaxPayloadChars: 100000})
	if err != nil {
		t.Fatalf("PackBatches: %v", err)
	}
	if plan.TotalFiles != 3 {
		t.Fatalf("TotalFiles = %d, want 3 primaries (docs excluded)", plan.TotalFiles)
	}
	found := false
	for _, batch := range plan.Batches {
		for _, f := range batch.Files {
			if f.Path == "README.md" {
				if !f.Context {
					t.Fatal("README must be injected only as context")
				}
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("README context copy missing: %+v", plan.Batches)
	}
}
