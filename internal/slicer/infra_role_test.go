package slicer

import (
	"context"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

type recordingParser struct {
	calls map[string]int
}

func (p *recordingParser) Extract(rel string, _ []byte) (domain.FileMetadata, error) {
	p.calls[rel]++
	return domain.FileMetadata{Role: domain.RoleService, Symbols: []string{"Parsed"}}, nil
}

func TestBuildInfraFilesAreConfigWithoutParsing(t *testing.T) {
	res := domain.ScanResult{Files: []domain.SourceFile{
		{Path: ".github/workflows/ci.yml", Language: "yaml", Content: []byte("name: ci\n")},
		{Path: "Dockerfile", Language: "dockerfile", Content: []byte("FROM scratch\n")},
		{Path: "scripts/install.sh", Language: "shell", Content: []byte("#!/bin/sh\n")},
		{Path: "scripts/install.ps1", Language: "powershell", Content: []byte("Write-Host hi\n")},
		{Path: "src/app.ts", Language: "typescript", Content: []byte("export const a = 1;\n")},
	}}
	parser := &recordingParser{calls: map[string]int{}}
	sl, err := Build(context.Background(), res, PackOptions{Parser: parser})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, p := range []string{".github/workflows/ci.yml", "Dockerfile", "scripts/install.sh", "scripts/install.ps1"} {
		if parser.calls[p] != 0 {
			t.Errorf("parser invoked for infra file %s", p)
		}
		meta := sl.metas[p]
		if meta.Role != domain.RoleConfig {
			t.Errorf("%s role=%q, want config", p, meta.Role)
		}
		if len(meta.Symbols) != 0 || len(meta.InternalImportHints) != 0 {
			t.Errorf("%s has metadata %+v, want empty", p, meta)
		}
	}
	if parser.calls["src/app.ts"] != 1 {
		t.Errorf("source file parser calls=%d, want 1", parser.calls["src/app.ts"])
	}
}
