package client

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// loadAPIFixture reads a golden response body from testdata/fixtures/api.
func loadAPIFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "api", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return raw
}

// decodeAnalysisFixture decodes a fixture exactly as getAnalysis does.
func decodeAnalysisFixture(t *testing.T, name string) analysisWire {
	t.Helper()
	var wire analysisWire
	dec := json.NewDecoder(bytes.NewReader(loadAPIFixture(t, name)))
	if err := dec.Decode(&wire); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return wire
}

// fixtureKeys returns every JSON object key of the fixture, at any depth.
// It lets the contract test detect a renamed or removed wire tag.
func fixtureKeys(t *testing.T, raw []byte) map[string]bool {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	keys := map[string]bool{}
	var walk func(any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			for k, val := range x {
				keys[k] = true
				walk(val)
			}
		case []any:
			for _, val := range x {
				walk(val)
			}
		}
	}
	walk(v)
	return keys
}

func TestWireGoldenCompleteFixtureDecodesWithoutLoss(t *testing.T) {
	raw := loadAPIFixture(t, "analysis_complete.json")
	keys := fixtureKeys(t, raw)
	for _, k := range []string{"impact", "description", "ecosystem", "analysisCoverage", "knowledge", "sca", "diagnostics"} {
		if !keys[k] {
			t.Fatalf("complete fixture missing key %q: golden contract is broken", k)
		}
	}

	wire := decodeAnalysisFixture(t, "analysis_complete.json")
	findings := findingsFromWire(wire.Items, discardTestLogger())
	if len(findings) != 1 || findings[0].Impact != "permite bypass de autorização" {
		t.Fatalf("impact not preserved: %+v", findings)
	}

	deps := dependenciesFromWire(wire.Dependencies, discardTestLogger())
	if len(deps) != 1 {
		t.Fatalf("dependencies = %d, want 1", len(deps))
	}
	if deps[0].Description != "Synthetic advisory description for contract tests." {
		t.Errorf("Description = %q", deps[0].Description)
	}
	if deps[0].Ecosystem != "maven" {
		t.Errorf("Ecosystem = %q, want maven", deps[0].Ecosystem)
	}

	cov := coverageFromWire(wire.AnalysisCoverage)
	if cov == nil {
		t.Fatal("AnalysisCoverage = nil, want the coverage block")
	}
	want := &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{
			Enabled:           true,
			Queries:           3,
			Chunks:            12,
			SurfaceCategories: []string{"http"},
			Checklists:        domain.ChecklistCoverage{Contexts: 2, StackItems: 4, StackIDs: []string{"go"}},
		},
		Sca: domain.ScaCoverage{
			Status:                domain.ScaStatusOK,
			Manifests:             1,
			DependenciesExtracted: 10,
			DependenciesQueried:   10,
			AdvisoryDBIngestedAt:  "2026-12-01T00:00:00Z",
			CoveredEcosystems:     []string{"maven"},
			ObservedEcosystems:    []string{"maven"},
			UncoveredEcosystems:   []string{},
		},
		Diagnostics: domain.CoverageDiagnostics{CandidatesParsed: 8, CandidatesDropped: 1},
	}
	if !reflect.DeepEqual(cov, want) {
		t.Errorf("coverage mismatch:\n got %+v\nwant %+v", cov, want)
	}
}

func TestWireGoldenLegacyFixtureHasNoCoverageAndKeepsEmptyLists(t *testing.T) {
	wire := decodeAnalysisFixture(t, "analysis_legacy.json")
	if cov := coverageFromWire(wire.AnalysisCoverage); cov != nil {
		t.Fatalf("legacy AnalysisCoverage = %+v, want nil", cov)
	}

	findings := findingsFromWire(wire.Items, discardTestLogger())
	if len(findings) != 1 || findings[0].Impact != "" {
		t.Fatalf("legacy finding impact = %q, want empty", findings[0].Impact)
	}

	deps := dependenciesFromWire(wire.Dependencies, discardTestLogger())
	if len(deps) != 1 {
		t.Fatalf("legacy dependencies = %d, want 1", len(deps))
	}
	if deps[0].Ecosystem != "" || deps[0].Description != "" {
		t.Errorf("legacy dep mapped ecosystem/description = %q/%q, want empty", deps[0].Ecosystem, deps[0].Description)
	}

	// A legacy batch without metadata must encode identically to the old payload.
	req := requestFrom(domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{{Path: "a.go", Language: "go", Role: domain.RoleShared, Content: []byte("x")}},
	}, testMeta())
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"symbols"`) || strings.Contains(string(raw), `"imports"`) {
		t.Fatalf("legacy request must omit empty symbols/imports: %s", raw)
	}
}

func TestWireGoldenScaUncoveredFixtureKeepsGoUncovered(t *testing.T) {
	wire := decodeAnalysisFixture(t, "analysis_sca_uncovered.json")
	if deps := dependenciesFromWire(wire.Dependencies, discardTestLogger()); len(deps) != 0 || deps == nil {
		t.Fatalf("dependencies = %+v, want empty non-nil slice", deps)
	}

	cov := coverageFromWire(wire.AnalysisCoverage)
	if cov == nil {
		t.Fatal("AnalysisCoverage = nil, want the coverage block")
	}
	if cov.Sca.Status != domain.ScaStatusOK {
		t.Errorf("Sca.Status = %q, want ok", cov.Sca.Status)
	}
	if !reflect.DeepEqual(cov.Sca.UncoveredEcosystems, []string{"go"}) {
		t.Errorf("UncoveredEcosystems = %v, want [go]", cov.Sca.UncoveredEcosystems)
	}
	if cov.Sca.CoveredEcosystems == nil || len(cov.Sca.CoveredEcosystems) != 0 {
		t.Errorf("CoveredEcosystems = %v, want empty non-nil", cov.Sca.CoveredEcosystems)
	}
	if !cov.Knowledge.Degraded || cov.Knowledge.SurfaceCategories == nil {
		t.Errorf("knowledge = %+v, want degraded with non-nil surface list", cov.Knowledge)
	}
}

// TestWireGoldenRemovedTagFailsContract proves the golden check is sensitive to
// a renamed wire tag: decoding a payload that lacks the expected key must
// yield a zero value that the field assertions reject.
func TestWireGoldenRenamedTagIsDetected(t *testing.T) {
	raw := loadAPIFixture(t, "analysis_complete.json")
	renamed := bytes.Replace(raw, []byte(`"impact"`), []byte(`"impactX"`), 1)
	renamed = bytes.Replace(renamed, []byte(`"ecosystem"`), []byte(`"ecosystemX"`), 1)
	var wire analysisWire
	if err := json.Unmarshal(renamed, &wire); err != nil {
		t.Fatalf("decode renamed: %v", err)
	}
	if findings := findingsFromWire(wire.Items, discardTestLogger()); findings[0].Impact != "" {
		t.Fatal("impact survived a renamed key: the wire tag is not json:\"impact\"")
	}
	if deps := dependenciesFromWire(wire.Dependencies, discardTestLogger()); deps[0].Ecosystem != "" {
		t.Fatal("ecosystem survived a renamed key: the wire tag is not json:\"ecosystem\"")
	}
}

// TestWireGoldenContextFlagSerializedOnlyWhenTrue proves that files[].context
// is omitted for primary files and legacy payloads, and appears as
// "context":true only on context copies, in the documented field order.
func TestWireGoldenContextFlagSerializedOnlyWhenTrue(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{
			{Path: "src/a.go", Language: "go", Role: domain.RoleService, Content: []byte("A"), Symbols: []string{"A"}, Imports: []string{"x"}},
			{Path: "src/mw.go", Language: "go", Role: domain.RoleService, Content: []byte("M"), Symbols: []string{"M"}, Imports: []string{"x"}, Context: true},
		},
	}
	raw, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if got := strings.Count(body, `"context":true`); got != 1 {
		t.Fatalf("context:true occurrences = %d, want 1 (only the context copy): %s", got, body)
	}
	if strings.Contains(body, `"context":false`) {
		t.Fatalf("context:false must be omitted: %s", body)
	}
	wantCopy := `{"path":"src/mw.go","language":"go","role":"service","content":"M","symbols":["M"],"imports":["x"],"context":true}`
	if !strings.Contains(body, wantCopy) {
		t.Fatalf("context copy JSON = %s, want substring %s", body, wantCopy)
	}
	wantPrimary := `{"path":"src/a.go","language":"go","role":"service","content":"A","symbols":["A"],"imports":["x"]}`
	if !strings.Contains(body, wantPrimary) {
		t.Fatalf("primary JSON changed = %s, want substring %s", body, wantPrimary)
	}
}

// TestWireGoldenWithoutContextIsByteIdenticalToLegacy proves a batch with no
// context copies marshals to the exact bytes of the pre-context wire struct.
func TestWireGoldenWithoutContextIsByteIdenticalToLegacy(t *testing.T) {
	type legacyFileWire struct {
		Path     string   `json:"path"`
		Language string   `json:"language"`
		Role     string   `json:"role"`
		Content  string   `json:"content"`
		Symbols  []string `json:"symbols,omitempty"`
		Imports  []string `json:"imports,omitempty"`
	}
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{
			{Path: "src/a.go", Language: "go", Role: domain.RoleEntrypoint, Content: []byte("A"), Symbols: []string{"A"}, Imports: []string{"x"}},
		},
	}
	got, err := json.Marshal(requestFrom(batch, testMeta()).Files)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal([]legacyFileWire{{
		Path: "src/a.go", Language: "go", Role: "entrypoint", Content: "A",
		Symbols: []string{"A"}, Imports: []string{"x"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("payload without context is not byte-identical to legacy:\n got %s\nwant %s", got, want)
	}
}

// TestWireMetadataStringExcludesContextContent proves String() reports counts
// only, never context content, symbols, imports or the context flag.
func TestWireMetadataStringExcludesContextContent(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{
			{Path: "src/mw.go", Language: "go", Role: domain.RoleService, Content: []byte("CONTEXT_SECRET_MARKER"), Symbols: []string{"SYM_MARKER"}, Imports: []string{"IMP_MARKER"}, Context: true},
		},
	}
	out := requestFrom(batch, testMeta()).String()
	for _, marker := range []string{"CONTEXT_SECRET_MARKER", "SYM_MARKER", "IMP_MARKER", "context"} {
		if strings.Contains(out, marker) {
			t.Fatalf("String() leaks %q: %s", marker, out)
		}
	}
}
