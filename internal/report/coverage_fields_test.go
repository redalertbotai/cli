package report

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// fieldCoverage is a synthetic coverage with a failed batch and an omitted context entry.
func fieldCoverage() domain.Coverage {
	return domain.Coverage{
		FilesScanned:     4,
		FilesInScope:     6,
		FilesAnalyzed:    4,
		ManifestsScanned: 1,
		TotalBatches:     2,
		CompletedBatches: 1,
		FailedBatches:    1,
		FailedBatchFiles: []string{"src/fail/Alpha.java", "src/fail/Beta.java"},
		ContextFiles:     2,
		ContextOmitted: []domain.ContextOmission{
			{
				Path:                 "src/ctx/BigFilter.java",
				Reason:               domain.SkipReasonContextBudget,
				BatchIndexes:         []int{2},
				IncludedBatchIndexes: []int{1},
			},
		},
	}
}

func fieldReport(c domain.Coverage) domain.ConsolidatedReport {
	return domain.Consolidate(domain.RawAnalysisResult{Coverage: c}, domain.ReportMetadata{})
}

type jsonCoverageDoc struct {
	SchemaVersion string         `json:"schemaVersion"`
	Coverage      map[string]any `json:"coverage"`
}

func decodeCoverageDoc(t *testing.T, out string) jsonCoverageDoc {
	t.Helper()
	var doc jsonCoverageDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	return doc
}

func TestJSONCoverageNewFieldsAndSchema(t *testing.T) {
	out := renderJSONText(t, fieldReport(fieldCoverage()))
	doc := decodeCoverageDoc(t, out)

	if doc.SchemaVersion != "1.0" {
		t.Fatalf("schemaVersion = %q, want 1.0", doc.SchemaVersion)
	}
	if got := doc.Coverage["filesScanned"]; got != float64(4) {
		t.Fatalf("filesScanned = %v, want legacy analyzed 4", got)
	}
	if doc.Coverage["filesInScope"] != float64(6) || doc.Coverage["filesAnalyzed"] != float64(4) {
		t.Fatalf("scope/analyzed mismatch: %v / %v", doc.Coverage["filesInScope"], doc.Coverage["filesAnalyzed"])
	}
	if doc.Coverage["contextFiles"] != float64(2) {
		t.Fatalf("contextFiles = %v", doc.Coverage["contextFiles"])
	}
	failed, ok := doc.Coverage["failedBatchFiles"].([]any)
	if !ok || len(failed) != 2 || failed[0] != "src/fail/Alpha.java" {
		t.Fatalf("failedBatchFiles = %v", doc.Coverage["failedBatchFiles"])
	}
	omitted, ok := doc.Coverage["contextOmitted"].([]any)
	if !ok || len(omitted) != 1 {
		t.Fatalf("contextOmitted = %v", doc.Coverage["contextOmitted"])
	}
	entry := omitted[0].(map[string]any)
	if entry["path"] != "src/ctx/BigFilter.java" || entry["reason"] != "context_budget_exceeded" {
		t.Fatalf("contextOmitted entry = %v", entry)
	}
	batchIndexes, ok := entry["batchIndexes"].([]any)
	if !ok || len(batchIndexes) != 1 || batchIndexes[0] != float64(2) {
		t.Fatalf("contextOmitted batchIndexes = %v", entry["batchIndexes"])
	}
	included, ok := entry["includedBatchIndexes"].([]any)
	if !ok || len(included) != 1 || included[0] != float64(1) {
		t.Fatalf("contextOmitted includedBatchIndexes = %v", entry["includedBatchIndexes"])
	}
	// Content, symbols and imports must never appear in the coverage contract.
	for _, forbidden := range []string{"content", "symbols", "imports"} {
		if strings.Contains(out, `"`+forbidden+`"`) {
			t.Fatalf("json leaked %q", forbidden)
		}
	}
}

func TestJSONCoverageArraysNeverNull(t *testing.T) {
	for name, report := range map[string]domain.ConsolidatedReport{
		"empty":    {},
		"no-fails": fieldReport(domain.Coverage{FilesScanned: 3}),
	} {
		t.Run(name, func(t *testing.T) {
			out := renderJSONText(t, report)
			if strings.Contains(out, "null") {
				t.Fatalf("json contains null:\n%s", out)
			}
			doc := decodeCoverageDoc(t, out)
			for _, key := range []string{"failedBatchFiles", "contextOmitted", "skipped", "notEvaluated"} {
				if _, ok := doc.Coverage[key].([]any); !ok {
					t.Fatalf("%s is %T, want array", key, doc.Coverage[key])
				}
			}
			if doc.Coverage["filesInScope"] != doc.Coverage["filesScanned"] {
				t.Fatalf("legacy fallback mismatch: inScope=%v scanned=%v",
					doc.Coverage["filesInScope"], doc.Coverage["filesScanned"])
			}
		})
	}
}

func TestJSONAndSARIFContextOmissionArraysNeverNull(t *testing.T) {
	report := fieldReport(domain.Coverage{
		ContextOmitted: []domain.ContextOmission{{
			Path:   "docs/big.md",
			Reason: domain.SkipReasonContextBudget,
		}},
	})
	out := renderJSONText(t, report)
	doc := decodeCoverageDoc(t, out)
	omitted := doc.Coverage["contextOmitted"].([]any)
	entry := omitted[0].(map[string]any)
	for _, key := range []string{"batchIndexes", "includedBatchIndexes"} {
		if arr, ok := entry[key].([]any); !ok || len(arr) != 0 {
			t.Fatalf("json %s = %#v, want empty array", key, entry[key])
		}
	}

	raw, _ := renderSARIF(t, report)
	var sarifDoc struct {
		Runs []struct {
			Properties struct {
				RedalertCoverage struct {
					ContextOmitted []map[string]any `json:"contextOmitted"`
				} `json:"redalertCoverage"`
			} `json:"properties"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(raw, &sarifDoc); err != nil {
		t.Fatalf("unmarshal sarif: %v", err)
	}
	entries := sarifDoc.Runs[0].Properties.RedalertCoverage.ContextOmitted
	if len(entries) != 1 {
		t.Fatalf("sarif contextOmitted = %v", entries)
	}
	for _, key := range []string{"batchIndexes", "includedBatchIndexes"} {
		if arr, ok := entries[0][key].([]any); !ok || len(arr) != 0 {
			t.Fatalf("sarif %s = %#v, want empty array", key, entries[0][key])
		}
	}
}

func TestContextOmissionNotIncludedAnyBatchRenderedEnglishAndPortuguese(t *testing.T) {
	report := fieldReport(domain.Coverage{
		ContextOmitted: []domain.ContextOmission{{
			Path:         "docs/big.md",
			Reason:       domain.SkipReasonContextBudget,
			BatchIndexes: []int{1, 2},
		}},
	})
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "docs/big.md: omitted in batches 1, 2; not included in any batch") {
		t.Fatalf("en markdown missing no-included phrase:\n%s", md)
	}
	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "docs/big.md: omitted in batches 1, 2; not included in any batch") {
		t.Fatalf("en terminal missing no-included phrase:\n%s", term)
	}
	ptMD := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, report)
	if !strings.Contains(ptMD, "docs/big.md: omitido em lotes 1, 2; não incluído em nenhum lote") {
		t.Fatalf("pt-BR markdown missing no-included phrase:\n%s", ptMD)
	}
	ptTerm := renderTerminal(t, RenderOptions{Lang: "pt-BR"}, report)
	if !strings.Contains(ptTerm, "docs/big.md: omitido em lotes 1, 2; não incluído em nenhum lote") {
		t.Fatalf("pt-BR terminal missing no-included phrase:\n%s", ptTerm)
	}
}

func TestCoverageFailedAndContextRenderedEnglishAndPortuguese(t *testing.T) {
	report := fieldReport(fieldCoverage())

	md := renderMarkdown(t, RenderOptions{}, report)
	for _, want := range []string{
		"- **Files in scope:** 6",
		"- **Files analyzed:** 4",
		"- **Context files:** 2",
		"### Files not evaluated (batch failed)",
		"- src/fail/Alpha.java",
		"### Context omitted from specific batches (budget)",
		"- src/ctx/BigFilter.java: omitted in batches 2; included in batches 1",
		"**Files not evaluated:** 2",
		"**Context files with batch omissions:** 1",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("en markdown missing %q:\n%s", want, md)
		}
	}

	term := renderTerminal(t, RenderOptions{}, report)
	for _, want := range []string{
		"Files in scope:",
		"Files analyzed:",
		"Context files:",
		"Files not evaluated (batch failed): 2",
		"- src/fail/Beta.java",
		"Context omitted from specific batches (budget): 1",
		"- src/ctx/BigFilter.java: omitted in batches 2; included in batches 1",
	} {
		if !strings.Contains(term, want) {
			t.Fatalf("en terminal missing %q:\n%s", want, term)
		}
	}

	ptOpts := RenderOptions{Lang: "pt-BR"}
	ptMD := renderMarkdown(t, ptOpts, report)
	for _, want := range []string{
		"Arquivos no escopo",
		"Arquivos analisados",
		"Arquivos de contexto",
		"### Arquivos não avaliados (falha de lote)",
		"### Contexto não incluído em lotes específicos (orçamento)",
		"- src/ctx/BigFilter.java: omitido em lotes 2; incluído em lotes 1",
	} {
		if !strings.Contains(ptMD, want) {
			t.Fatalf("pt-BR markdown missing %q:\n%s", want, ptMD)
		}
	}
	ptTerm := renderTerminal(t, ptOpts, report)
	if !strings.Contains(ptTerm, "Arquivos não avaliados (falha de lote): 2") ||
		!strings.Contains(ptTerm, "Contexto não incluído em lotes específicos (orçamento): 1") ||
		!strings.Contains(ptTerm, "- src/ctx/BigFilter.java: omitido em lotes 2; incluído em lotes 1") {
		t.Fatalf("pt-BR terminal missing failed/context sections:\n%s", ptTerm)
	}
}

func TestCoverageNoFailureKeepsCompatibleOutput(t *testing.T) {
	report := fieldReport(domain.Coverage{FilesScanned: 3, ManifestsScanned: 1, TotalBatches: 1, CompletedBatches: 1})
	md := renderMarkdown(t, RenderOptions{}, report)
	for _, absent := range []string{"Files not evaluated (batch failed)", "Context omitted from specific batches (budget)"} {
		if strings.Contains(md, absent) {
			t.Fatalf("empty section %q must be omitted:\n%s", absent, md)
		}
	}
	if strings.Contains(md, "src/") {
		t.Fatalf("no paths expected without failures")
	}
	sarif := renderSARIFText(t, report)
	if !strings.Contains(sarif, `"redalertCoverage"`) {
		t.Fatalf("sarif must always carry redalertCoverage:\n%s", sarif)
	}
}

func TestSARIFRedalertCoveragePropertiesAdditive(t *testing.T) {
	report := domain.Consolidate(domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint: "fp-x", Severity: domain.SeverityHigh, Category: "CWE-1",
			Title: "T", File: "a.go", StartLine: 1,
		}},
		Coverage: fieldCoverage(),
	}, domain.ReportMetadata{})

	raw, _ := renderSARIF(t, report)
	var doc struct {
		Runs []struct {
			Results    []map[string]any `json:"results"`
			Properties struct {
				RedalertCoverage struct {
					FilesInScope     int      `json:"filesInScope"`
					FilesAnalyzed    int      `json:"filesAnalyzed"`
					FailedBatchFiles []string `json:"failedBatchFiles"`
					ContextFiles     int      `json:"contextFiles"`
					ContextOmitted   []struct {
						Path                 string `json:"path"`
						Reason               string `json:"reason"`
						BatchIndexes         []int  `json:"batchIndexes"`
						IncludedBatchIndexes []int  `json:"includedBatchIndexes"`
					} `json:"contextOmitted"`
				} `json:"redalertCoverage"`
			} `json:"properties"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal sarif: %v", err)
	}
	run := doc.Runs[0]
	cov := run.Properties.RedalertCoverage
	if cov.FilesInScope != 6 || cov.FilesAnalyzed != 4 || cov.ContextFiles != 2 {
		t.Fatalf("coverage counts mismatch: %+v", cov)
	}
	if len(cov.FailedBatchFiles) != 2 || len(cov.ContextOmitted) != 1 ||
		cov.ContextOmitted[0].Reason != "context_budget_exceeded" ||
		len(cov.ContextOmitted[0].BatchIndexes) != 1 || cov.ContextOmitted[0].BatchIndexes[0] != 2 ||
		len(cov.ContextOmitted[0].IncludedBatchIndexes) != 1 || cov.ContextOmitted[0].IncludedBatchIndexes[0] != 1 {
		t.Fatalf("failed/context lists mismatch: %+v", cov)
	}
	if len(run.Results) != 1 || run.Results[0]["ruleId"] != "CWE-1" {
		t.Fatalf("results must be unchanged: %v", run.Results)
	}
}

func TestRedactReportRedactsFailedBatchAndContextPaths(t *testing.T) {
	secret := "tok-SECRET-value-777"
	redactor := domain.NewRedactor(secret)
	in := domain.ConsolidatedReport{Coverage: domain.Coverage{
		FailedBatchFiles: []string{"fail/" + secret + ".java"},
		ContextOmitted: []domain.ContextOmission{
			{
				Path:                 "ctx/" + secret + ".java",
				Reason:               domain.SkipReasonContextBudget,
				BatchIndexes:         []int{2},
				IncludedBatchIndexes: []int{1},
			},
		},
	}}

	out := redactReport(in, redactor)
	if strings.Contains(out.Coverage.FailedBatchFiles[0], secret) {
		t.Fatal("failed batch path leaked the secret")
	}
	if strings.Contains(out.Coverage.ContextOmitted[0].Path, secret) {
		t.Fatal("context omitted path leaked the secret")
	}
	if !reflect.DeepEqual(out.Coverage.ContextOmitted[0].BatchIndexes, []int{2}) ||
		!reflect.DeepEqual(out.Coverage.ContextOmitted[0].IncludedBatchIndexes, []int{1}) {
		t.Fatalf("context omitted indexes changed: %+v", out.Coverage.ContextOmitted[0])
	}
	// The caller's slices must not be mutated.
	if in.Coverage.FailedBatchFiles[0] != "fail/"+secret+".java" ||
		in.Coverage.ContextOmitted[0].Path != "ctx/"+secret+".java" {
		t.Fatal("input coverage mutated")
	}
	out.Coverage.ContextOmitted[0].BatchIndexes[0] = 99
	if in.Coverage.ContextOmitted[0].BatchIndexes[0] != 2 {
		t.Fatal("input batch index slice was aliased")
	}

	for _, format := range []string{FormatJSON, FormatMarkdown, FormatTerminal, FormatSARIF} {
		r, err := NewRenderer(format, RenderOptions{Redactor: redactor})
		if err != nil {
			t.Fatalf("NewRenderer: %v", err)
		}
		var sb strings.Builder
		if err := r.Render(&sb, in); err != nil {
			t.Fatalf("%s render: %v", format, err)
		}
		if strings.Contains(sb.String(), secret) {
			t.Fatalf("%s output leaked the secret", format)
		}
	}
}
