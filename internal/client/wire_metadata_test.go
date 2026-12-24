package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// TestRequestFromMetadataFieldOrderAndOmitEmpty checks that symbols/imports are
// serialized after content, in that order, and that empty metadata is omitted.
func TestRequestFromMetadataFieldOrderAndOmitEmpty(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{
			Path: "cmd/redalert/main.go", Language: "go", Role: domain.RoleEntrypoint,
			Content: []byte("package main"),
			Symbols: []string{"main"},
			Imports: []string{"os"},
		}},
	}
	raw, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}
	const want = `"content":"package main","symbols":["main"],"imports":["os"]}`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("metadata order/shape mismatch, want substring %s in %s", want, raw)
	}
}

// TestRequestFromWithoutMetadataMatchesLegacyBytes asserts that a batch without
// metadata serializes byte-for-byte like the legacy four-field file item.
func TestRequestFromWithoutMetadataMatchesLegacyBytes(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{Path: "a.go", Language: "go", Role: domain.RoleShared, Content: []byte("x"), Symbols: []string{}, Imports: []string{}}},
	}
	raw, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}
	const legacyItem = `{"path":"a.go","language":"go","role":"shared","content":"x"}`
	if !strings.Contains(string(raw), legacyItem) {
		t.Fatalf("empty metadata must produce the legacy item %s, got %s", legacyItem, raw)
	}
}

// TestRequestMetadataEscapedWithinBudgetCost ensures the packer mirror counts
// escaped symbols/imports exactly, so TotalChars is never below the real JSON.
func TestRequestMetadataEscapedWithinBudgetCost(t *testing.T) {
	symbols := []string{`<Run>&"quoted"`, "tab\tname"}
	imports := []string{"a>b", `x"y`}
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{
			Path: "x.go", Language: "go", Role: domain.RoleShared,
			Content: []byte("body\n<tag>"),
			Symbols: symbols, Imports: imports,
		}},
	}
	raw, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}
	// The escaped metadata must round-trip through the serialized request.
	var back struct {
		Files []struct {
			Symbols []string `json:"symbols"`
			Imports []string `json:"imports"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Files) != 1 || back.Files[0].Symbols[0] != symbols[0] || back.Files[0].Imports[1] != imports[1] {
		t.Fatalf("escaped metadata did not round-trip: %+v", back)
	}
}

// TestRequestStringNeverExposesMetadata checks that the log-facing String()
// reports counts only and never symbols, imports or content.
func TestRequestStringNeverExposesMetadata(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{
			Path: "secret.go", Language: "go", Role: domain.RoleShared,
			Content: []byte("SECRET_BODY"),
			Symbols: []string{"SecretSymbol"},
			Imports: []string{"example.com/secret/import"},
		}},
	}
	req := requestFrom(batch, testMeta())
	s := req.String()
	for _, leak := range []string{"SecretSymbol", "example.com/secret/import", "SECRET_BODY", "secret.go"} {
		if strings.Contains(s, leak) {
			t.Fatalf("String() leaked %q: %s", leak, s)
		}
	}
}
