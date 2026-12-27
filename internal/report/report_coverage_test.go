package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// coverageReport builds a consolidated report with the given engine coverage
// and dependencies, using only synthetic metadata (no code content).
func coverageReport(ac *domain.AnalysisCoverage, deps []domain.DependencyVulnerability) domain.ConsolidatedReport {
	return domain.Consolidate(domain.RawAnalysisResult{
		Dependencies:     deps,
		AnalysisCoverage: ac,
	}, domain.ReportMetadata{Scope: "full", Branch: "main", Duration: time.Second})
}

func goUncoveredCoverage() *domain.AnalysisCoverage {
	return &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{Enabled: true, Queries: 3, Chunks: 7},
		Sca: domain.ScaCoverage{
			Status:              domain.ScaStatusOK,
			Manifests:           1,
			CoveredEcosystems:   []string{"maven"},
			ObservedEcosystems:  []string{"go", "maven"},
			UncoveredEcosystems: []string{"go"},
		},
	}
}

func TestSCAMessageNeverClaimsNoVulnsForUncoveredGo(t *testing.T) {
	report := coverageReport(goUncoveredCoverage(), nil)
	for _, lang := range []string{"en", "pt-BR"} {
		opts := fixedOptions()
		opts.Lang = lang
		md := renderMarkdown(t, opts, report)
		term := renderTerminal(t, opts, report)
		for name, out := range map[string]string{"markdown": md, "terminal": term} {
			// The generic "no vulnerabilities" claim must never appear for an
			// uncovered ecosystem, and the uncovered ecosystem must be named.
			for _, forbidden := range []string{
				"No dependency vulnerabilities (SCA) were found",
				"Nenhuma vulnerabilidade de dependência (SCA) foi encontrada",
				"No known vulnerabilities were found for the covered manifests",
				"Nenhuma vulnerabilidade conhecida foi encontrada nos manifestos cobertos",
			} {
				if strings.Contains(out, forbidden) {
					t.Fatalf("%s/%s claims no vulnerabilities for uncovered go: %q\n%s", lang, name, forbidden, out)
				}
			}
			if !strings.Contains(out, "go") {
				t.Fatalf("%s/%s does not name the uncovered ecosystem:\n%s", lang, name, out)
			}
		}
	}
}

func TestSCAMessageCoveredMavenNoDepsIsConclusive(t *testing.T) {
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:            domain.ScaStatusOK,
		CoveredEcosystems: []string{"maven"},
	}}
	report := coverageReport(ac, nil)

	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "No known vulnerabilities were found for the covered manifests (maven).") {
		t.Fatalf("markdown missing conclusive covered-manifests message:\n%s", md)
	}
	opts := RenderOptions{Lang: "pt-BR"}
	ptMD := renderMarkdown(t, opts, report)
	if !strings.Contains(ptMD, "Nenhuma vulnerabilidade conhecida foi encontrada nos manifestos cobertos (maven).") {
		t.Fatalf("pt-BR markdown missing conclusive covered-manifests message:\n%s", ptMD)
	}
}

func TestSCAMessageLegacyAPIUsesGenericText(t *testing.T) {
	report := coverageReport(nil, nil)
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "No dependency vulnerabilities (SCA) were found in the scanned manifests.") {
		t.Fatalf("legacy markdown must keep the generic SCA text:\n%s", md)
	}
	if !strings.Contains(md, "## Scan Coverage & Skipped Files") {
		t.Fatalf("coverage section missing for legacy report")
	}
	if strings.Contains(md, "### Knowledge and checklists") {
		t.Fatalf("legacy report must not invent analysisCoverage sections:\n%s", md)
	}
}

func TestSCAMessageNonOKStatusIsInconclusive(t *testing.T) {
	for _, status := range []string{domain.ScaStatusDegraded, domain.ScaStatusDisabled, domain.ScaStatusSkipped} {
		t.Run(status, func(t *testing.T) {
			ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{Status: status}}
			out := renderMarkdown(t, RenderOptions{}, coverageReport(ac, nil))
			if !strings.Contains(out, "SCA did not complete the evaluation (status: "+status+")") {
				t.Fatalf("status %s not reported as inconclusive:\n%s", status, out)
			}
			if strings.Contains(out, "No known vulnerabilities") {
				t.Fatalf("status %s must not claim no vulnerabilities:\n%s", status, out)
			}
		})
	}
}

func TestDependencyDescriptionAndEcosystemRendered(t *testing.T) {
	deps := []domain.DependencyVulnerability{{
		Manifest:         "pom.xml",
		PackageName:      "jackson-databind",
		InstalledVersion: "2.9.8",
		FixedVersion:     "2.9.10.8",
		CveID:            "CVE-2019-12384",
		Severity:         domain.SeverityHigh,
		Description:      "Deserialization gadget chain.",
		Ecosystem:        "maven",
	}}
	report := coverageReport(goUncoveredCoverage(), deps)

	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "| maven |") {
		t.Fatalf("markdown SCA table missing ecosystem:\n%s", md)
	}
	if !strings.Contains(md, "Deserialization gadget chain.") {
		t.Fatalf("markdown missing SCA description:\n%s", md)
	}

	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "ecosystem: maven") || !strings.Contains(term, "Deserialization gadget chain.") {
		t.Fatalf("terminal missing ecosystem/description:\n%s", term)
	}
	if strings.Contains(term, "No known vulnerabilities") {
		t.Fatalf("terminal must not show conclusion text when dependencies exist")
	}

	sarif := renderSARIFText(t, report)
	if !strings.Contains(sarif, "(ecosystem: maven)") || !strings.Contains(sarif, "Deserialization gadget chain.") {
		t.Fatalf("sarif dependency message missing ecosystem/description:\n%s", sarif)
	}
}

func TestFindingImpactRenderedInSARIF(t *testing.T) {
	report := domain.Consolidate(domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint: "fp-impact",
			Severity:    domain.SeverityHigh,
			Category:    "CWE-89",
			Title:       "SQL Injection",
			File:        "src/q.go",
			StartLine:   3,
			Impact:      "Attackers can read the whole table.",
		}},
	}, domain.ReportMetadata{})
	sarif := renderSARIFText(t, report)
	if !strings.Contains(sarif, "Impact: Attackers can read the whole table.") {
		t.Fatalf("sarif finding message missing impact:\n%s", sarif)
	}
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "Attackers can read the whole table.") {
		t.Fatalf("markdown missing impact value:\n%s", md)
	}
}

func TestSkippedSummaryCapsPathsPerReason(t *testing.T) {
	var skipped []domain.SkippedFile
	for i := 0; i < 12; i++ {
		skipped = append(skipped, domain.SkippedFile{
			Path:   fmt.Sprintf("big/file-%02d.bin", i),
			Reason: domain.SkipReasonOversized,
		})
	}
	report := domain.Consolidate(domain.RawAnalysisResult{
		Coverage: domain.Coverage{Skipped: skipped},
	}, domain.ReportMetadata{})

	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "... and 2 more") {
		t.Fatalf("markdown missing capped suffix:\n%s", md)
	}
	if strings.Contains(md, "big/file-11.bin") {
		t.Fatalf("markdown must not list beyond the cap:\n%s", md)
	}

	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "... and 2 more") {
		t.Fatalf("terminal missing capped suffix:\n%s", term)
	}

	// JSON keeps the complete list.
	js := renderJSONText(t, report)
	if !strings.Contains(js, "big/file-11.bin") {
		t.Fatalf("json must keep the full skipped list")
	}
}

func TestNotEvaluatedRenderedAndNeverNullInJSON(t *testing.T) {
	report := domain.Consolidate(domain.RawAnalysisResult{
		Coverage: domain.Coverage{NotEvaluated: []domain.SkippedFile{
			{Path: ".github/workflows/ci.yml", Reason: domain.SkipReasonNotEvaluated},
		}},
	}, domain.ReportMetadata{})

	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "### Not evaluated (infrastructure and config not sent)") ||
		!strings.Contains(md, ".github/workflows/ci.yml") {
		t.Fatalf("markdown missing notEvaluated section:\n%s", md)
	}

	empty := renderJSONText(t, domain.ConsolidatedReport{})
	if !strings.Contains(empty, `"notEvaluated": []`) {
		t.Fatalf("json notEvaluated must be an empty array:\n%s", empty)
	}
	if strings.Contains(empty, "analysisCoverage") {
		t.Fatalf("json must omit analysisCoverage when absent")
	}
}

func TestAnalysisCoverageRenderedInJSON(t *testing.T) {
	ac := goUncoveredCoverage()
	ac.Sca.AdvisoryDBIngestedAt = "2026-12-01T00:00:00Z"
	ac.Diagnostics = domain.CoverageDiagnostics{CandidatesDropped: 2, LineRangesAdjusted: 1}
	out := renderJSONText(t, coverageReport(ac, nil))

	var doc struct {
		SchemaVersion    string `json:"schemaVersion"`
		AnalysisCoverage struct {
			Knowledge struct {
				Enabled           bool     `json:"enabled"`
				SurfaceCategories []string `json:"surfaceCategories"`
				Checklists        struct {
					StackIDs []string `json:"stackIds"`
				} `json:"checklists"`
			} `json:"knowledge"`
			Sca struct {
				Status               string   `json:"status"`
				AdvisoryDBIngestedAt string   `json:"advisoryDbIngestedAt"`
				UncoveredEcosystems  []string `json:"uncoveredEcosystems"`
			} `json:"sca"`
			Diagnostics struct {
				CandidatesDropped  int `json:"candidatesDropped"`
				LineRangesAdjusted int `json:"lineRangesAdjusted"`
			} `json:"diagnostics"`
		} `json:"analysisCoverage"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc.SchemaVersion != "1.0" {
		t.Fatalf("schemaVersion = %q, want 1.0", doc.SchemaVersion)
	}
	if !doc.AnalysisCoverage.Knowledge.Enabled {
		t.Fatal("knowledge.enabled lost")
	}
	if doc.AnalysisCoverage.Sca.Status != domain.ScaStatusDegraded ||
		doc.AnalysisCoverage.Sca.AdvisoryDBIngestedAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("sca block mismatch: %+v", doc.AnalysisCoverage.Sca)
	}
	if len(doc.AnalysisCoverage.Sca.UncoveredEcosystems) != 1 || doc.AnalysisCoverage.Sca.UncoveredEcosystems[0] != "go" {
		t.Fatalf("uncoveredEcosystems = %v", doc.AnalysisCoverage.Sca.UncoveredEcosystems)
	}
	if doc.AnalysisCoverage.Diagnostics.CandidatesDropped != 2 || doc.AnalysisCoverage.Diagnostics.LineRangesAdjusted != 1 {
		t.Fatalf("diagnostics mismatch: %+v", doc.AnalysisCoverage.Diagnostics)
	}
	if strings.Contains(out, "null") {
		t.Fatalf("json must not contain null:\n%s", out)
	}
}

func TestJSONDependencySummaryFromDescriptionAndEcosystem(t *testing.T) {
	deps := []domain.DependencyVulnerability{{
		Manifest: "go.mod", PackageName: "x", InstalledVersion: "1.0.0",
		CveID: "CVE-1", Severity: domain.SeverityLow,
		Description: "advisory text", Ecosystem: "go",
	}}
	out := renderJSONText(t, coverageReport(nil, deps))
	if !strings.Contains(out, `"summary": "advisory text"`) {
		t.Fatalf("summary must be populated from description:\n%s", out)
	}
	if !strings.Contains(out, `"ecosystem": "go"`) {
		t.Fatalf("ecosystem missing:\n%s", out)
	}
}

func TestRedactReportDoesNotMutateInputAndRedactsCoverage(t *testing.T) {
	secret := "tok-SECRET-value-123"
	redactor := domain.NewRedactor(secret)
	ac := &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{SurfaceCategories: []string{"surface " + secret}},
		Sca: domain.ScaCoverage{
			Status:               domain.ScaStatusOK,
			AdvisoryDBIngestedAt: "2026-12-01T00:00:00Z " + secret,
			UncoveredEcosystems:  []string{"go " + secret},
		},
	}
	in := domain.ConsolidatedReport{
		Dependencies: []domain.DependencyVulnerability{{
			PackageName: "p", Description: "desc " + secret, Ecosystem: "eco " + secret,
		}},
		Coverage: domain.Coverage{
			NotEvaluated: []domain.SkippedFile{{Path: "ci/" + secret, Reason: "not_evaluated"}},
		},
		AnalysisCoverage: ac,
	}

	out := redactReport(in, redactor)

	if out.Dependencies[0].Description == in.Dependencies[0].Description {
		t.Fatal("description was not redacted")
	}
	if strings.Contains(out.Dependencies[0].Description, secret) || strings.Contains(out.Dependencies[0].Ecosystem, secret) {
		t.Fatal("dependency fields leaked the secret")
	}
	if strings.Contains(out.Coverage.NotEvaluated[0].Path, secret) {
		t.Fatal("notEvaluated path leaked the secret")
	}
	if strings.Contains(out.AnalysisCoverage.Knowledge.SurfaceCategories[0], secret) ||
		strings.Contains(out.AnalysisCoverage.Sca.UncoveredEcosystems[0], secret) ||
		strings.Contains(out.AnalysisCoverage.Sca.AdvisoryDBIngestedAt, secret) {
		t.Fatal("analysisCoverage leaked the secret")
	}

	// The caller's input must be untouched.
	if in.Dependencies[0].Description != "desc "+secret {
		t.Fatal("input dependency mutated")
	}
	if in.Coverage.NotEvaluated[0].Path != "ci/"+secret {
		t.Fatal("input notEvaluated mutated")
	}
	if ac.Sca.UncoveredEcosystems[0] != "go "+secret || ac.Knowledge.SurfaceCategories[0] != "surface "+secret {
		t.Fatal("input analysisCoverage mutated")
	}
}

func TestCoverageRenderingPortugueseLabels(t *testing.T) {
	ac := goUncoveredCoverage()
	ac.Diagnostics = domain.CoverageDiagnostics{CandidatesDropped: 1}
	opts := RenderOptions{Lang: "pt-BR"}
	md := renderMarkdown(t, opts, coverageReport(ac, nil))
	for _, want := range []string{
		"### Análise de composição de software (SCA)",
		"- **Status do SCA:** Parcial",
		"- **Manifestos SCA:** 1",
		"- **Dependências verificadas:** 0",
		"Os seguintes ecossistemas detectados no repositório ainda não possuem varredura automática de advisories: go.",
		"### Diagnósticos",
		"Aviso: 1 candidato(s) foram descartados durante a análise.",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("pt-BR markdown missing %q:\n%s", want, md)
		}
	}
	for _, forbidden := range []string{
		"Knowledge and checklists", "Software composition analysis",
		"### Conhecimento e checklists", "Consultas de conhecimento",
		"Trechos de conhecimento", "Categorias de superfície",
		"Checklists (contextos", "Base de advisories ingerida em", "Ecossistemas cobertos",
	} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("pt-BR markdown contains removed telemetry %q:\n%s", forbidden, md)
		}
	}
}

// TestKnowledgeTelemetryOmittedFromDefaultReport proves the engine knowledge
// telemetry is no longer rendered in the default Markdown and terminal output.
func TestKnowledgeTelemetryOmittedFromDefaultReport(t *testing.T) {
	ac := &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{
			Enabled:           true,
			Degraded:          true,
			Queries:           9,
			Chunks:            4,
			SurfaceCategories: []string{"auth-surface"},
			Checklists: domain.ChecklistCoverage{
				Contexts: 2, StackItems: 5, StackIDs: []string{"stack-x"},
			},
		},
		Sca: domain.ScaCoverage{Status: domain.ScaStatusOK, Manifests: 1, DependenciesQueried: 3},
	}
	report := coverageReport(ac, nil)
	for _, lang := range []string{"en", "pt-BR"} {
		opts := RenderOptions{Lang: lang}
		for name, out := range map[string]string{
			"markdown": renderMarkdown(t, opts, report),
			"terminal": renderTerminal(t, opts, report),
		} {
			for _, forbidden := range []string{
				"auth-surface", "stack-x", "Knowledge and checklists",
				"Conhecimento e checklists", "Knowledge queries", "Consultas de conhecimento",
				"Surface categories", "Categorias de superfície",
			} {
				if strings.Contains(out, forbidden) {
					t.Fatalf("%s/%s leaked knowledge telemetry %q:\n%s", lang, name, forbidden, out)
				}
			}
		}
	}
}

// TestSCAFriendlyStatusLabels checks the SCA status is rendered as a friendly
// Completed / Partial / Unavailable label instead of the raw engine status.
func TestSCAFriendlyStatusLabels(t *testing.T) {
	cases := []struct{ status, en, pt string }{
		{domain.ScaStatusOK, "Completed", "Concluído"},
		{domain.ScaStatusDegraded, "Partial", "Parcial"},
		{domain.ScaStatusDisabled, "Unavailable", "Indisponível"},
		{domain.ScaStatusSkipped, "Unavailable", "Indisponível"},
		{"", "Unavailable", "Indisponível"},
	}
	for _, tc := range cases {
		ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
			Status: tc.status, Manifests: 1, DependenciesQueried: 2,
		}}
		report := coverageReport(ac, nil)
		mdEN := renderMarkdown(t, RenderOptions{}, report)
		if !strings.Contains(mdEN, "- **SCA status:** "+tc.en) {
			t.Fatalf("en markdown missing SCA label %q for status %q:\n%s", tc.en, tc.status, mdEN)
		}
		termEN := renderTerminal(t, RenderOptions{}, report)
		if !strings.Contains(termEN, "SCA status:") || !strings.Contains(termEN, tc.en) {
			t.Fatalf("en terminal missing SCA label %q for status %q:\n%s", tc.en, tc.status, termEN)
		}
		mdPT := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, report)
		if !strings.Contains(mdPT, "- **Status do SCA:** "+tc.pt) {
			t.Fatalf("pt-BR markdown missing SCA label %q for status %q:\n%s", tc.pt, tc.status, mdPT)
		}
	}
}

// TestSCAUncoveredNoteOnlyWhenPresent ensures the friendly uncovered-ecosystem
// note appears only when uncoveredEcosystems is non-empty, and that the
// advisory database timestamp and covered-ecosystem list never render.
func TestSCAUncoveredNoteOnlyWhenPresent(t *testing.T) {
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:               domain.ScaStatusOK,
		Manifests:            1,
		DependenciesQueried:  2,
		AdvisoryDBIngestedAt: "2026-12-01T00:00:00Z",
		CoveredEcosystems:    []string{"maven"},
	}}
	report := coverageReport(ac, nil)
	for name, out := range map[string]string{
		"markdown": renderMarkdown(t, RenderOptions{}, report),
		"terminal": renderTerminal(t, RenderOptions{}, report),
	} {
		for _, forbidden := range []string{
			"do not yet have automatic advisory scanning",
			"advisory scanning", "Covered ecosystems", "Ecossistemas cobertos",
			"Advisory database ingested at", "Base de advisories ingerida em",
			"2026-12-01T00:00:00Z",
		} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("%s contains unexpected SCA detail %q:\n%s", name, forbidden, out)
			}
		}
	}
}

// TestCoverageManifestCountAlignsWithSCA checks the "Cobertura da Análise"
// manifest count matches sca.manifests when engine coverage is present.
func TestCoverageManifestCountAlignsWithSCA(t *testing.T) {
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status: domain.ScaStatusOK, Manifests: 3, DependenciesQueried: 4,
	}}
	report := domain.Consolidate(domain.RawAnalysisResult{
		Coverage:         domain.Coverage{FilesScanned: 1, ManifestsScanned: 1, TotalBatches: 1, CompletedBatches: 1},
		AnalysisCoverage: ac,
	}, domain.ReportMetadata{})

	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "- **Manifests scanned:** 3") {
		t.Fatalf("markdown manifest count not aligned with sca.manifests:\n%s", md)
	}
	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "Manifests scanned: 3") {
		t.Fatalf("terminal manifest count not aligned with sca.manifests:\n%s", term)
	}
}

// renderSARIFText renders SARIF with fixedOptions and returns the raw text.
func renderSARIFText(t *testing.T, report domain.ConsolidatedReport) string {
	t.Helper()
	raw, _ := renderSARIF(t, report)
	return string(raw)
}

// renderJSONText renders JSON with fixedOptions and returns the raw text.
func renderJSONText(t *testing.T, report domain.ConsolidatedReport) string {
	t.Helper()
	r, err := NewRenderer(FormatJSON, fixedOptions())
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	var buf strings.Builder
	if err := r.Render(&buf, report); err != nil {
		t.Fatalf("Render error: %v", err)
	}
	return buf.String()
}

func TestSCAMessageUnknownStatusDoesNotClaimNoVulns(t *testing.T) {
	// A coverage block may report knowledge only, leaving the SCA status empty.
	// The report must not turn that into a "no known vulnerabilities" claim.
	ac := &domain.AnalysisCoverage{Knowledge: domain.KnowledgeCoverage{Enabled: true}}
	report := coverageReport(ac, nil)
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "SCA coverage was not reported for this scan") {
		t.Fatalf("missing unknown-status message:\n%s", md)
	}
	for _, forbidden := range []string{"No known vulnerabilities", "Nenhuma vulnerabilidade conhecida"} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("unknown status must not claim no vulnerabilities:\n%s", md)
		}
	}
	pt := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, report)
	if !strings.Contains(pt, "A cobertura do SCA não foi informada nesta análise") {
		t.Fatalf("missing pt-BR unknown-status message:\n%s", pt)
	}
}
