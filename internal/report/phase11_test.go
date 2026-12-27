package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// scaReport builds a consolidated report whose engine coverage is merged from
// the given per-batch blocks, so distinct-counter behavior is exercised through
// the same path the CLI uses (MergeAnalysisCoverage inside Consolidate).
func scaReport(batches []*domain.AnalysisCoverage) domain.ConsolidatedReport {
	return domain.Consolidate(domain.RawAnalysisResult{
		AnalysisCoverage: domain.MergeAnalysisCoverage(batches),
	}, domain.ReportMetadata{Scope: "full", Branch: "main"})
}

// mavenIncompleteBatches returns three identical per-batch SCA blocks for a single
// pom.xml/maven manifest with 13 extracted, 5 queried and 8 unresolved deps.
func mavenIncompleteBatches() []*domain.AnalysisCoverage {
	const n = 3
	out := make([]*domain.AnalysisCoverage, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
			Status:                 domain.ScaStatusOK,
			Manifests:              1,
			DependenciesExtracted:  13,
			DependenciesQueried:    5,
			DependenciesUnresolved: 8,
			ManifestCoverage: []domain.ManifestCoverage{{
				Path:                   "pom.xml",
				Ecosystem:              "maven",
				DependenciesExtracted:  13,
				DependenciesQueried:    5,
				DependenciesUnresolved: 8,
			}},
		}})
	}
	return out
}

func TestReportSCADistinctCountersMarkdownTerminalJSON(t *testing.T) {
	report := scaReport(mavenIncompleteBatches())
	if report.AnalysisCoverage.Sca.Manifests != 1 || report.AnalysisCoverage.Sca.DependenciesExtracted != 13 {
		t.Fatalf("merge produced legacy sums: %+v", report.AnalysisCoverage.Sca)
	}

	md := renderMarkdown(t, RenderOptions{}, report)
	for _, want := range []string{
		"- **SCA status:** Partial",
		"- **SCA manifests:** 1",
		"- **Dependencies extracted:** 13",
		"- **Dependencies verified:** 5",
		"- **Unresolved dependencies:** 8",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	// No conclusive "no vulnerabilities" text in an effective degraded state.
	for _, forbidden := range []string{"No known vulnerabilities were found", "No dependency vulnerabilities (SCA) were found"} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("markdown claims %q while degraded:\n%s", forbidden, md)
		}
	}

	term := renderTerminal(t, RenderOptions{}, report)
	for _, want := range []string{
		"SCA status:", "Partial", "Dependencies extracted:", "Dependencies verified:", "Unresolved dependencies:",
	} {
		if !strings.Contains(term, want) {
			t.Fatalf("terminal missing %q:\n%s", want, term)
		}
	}

	var doc struct {
		AnalysisCoverage struct {
			Sca struct {
				Status                 string `json:"status"`
				Manifests              int    `json:"manifests"`
				DependenciesExtracted  int    `json:"dependenciesExtracted"`
				DependenciesQueried    int    `json:"dependenciesQueried"`
				DependenciesUnresolved int    `json:"dependenciesUnresolved"`
				ManifestCoverage       []struct {
					Path      string `json:"path"`
					Ecosystem string `json:"ecosystem"`
				} `json:"manifestCoverage"`
			} `json:"sca"`
		} `json:"analysisCoverage"`
	}
	out := renderJSONText(t, report)
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	sca := doc.AnalysisCoverage.Sca
	if sca.Status != domain.ScaStatusDegraded {
		t.Fatalf("json status = %q, want degraded", sca.Status)
	}
	if sca.Manifests != 1 || sca.DependenciesExtracted != 13 || sca.DependenciesQueried != 5 || sca.DependenciesUnresolved != 8 {
		t.Fatalf("json counters mismatch: %+v", sca)
	}
	if len(sca.ManifestCoverage) != 1 || sca.ManifestCoverage[0].Path != "pom.xml" || sca.ManifestCoverage[0].Ecosystem != "maven" {
		t.Fatalf("json manifestCoverage = %+v", sca.ManifestCoverage)
	}
}

func TestReportSCANotQueriedLine(t *testing.T) {
	// Four extracted dependencies are neither queried nor reported unresolved,
	// so the report must surface the not-queried gap.
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:                 domain.ScaStatusOK,
		Manifests:              1,
		DependenciesExtracted:  10,
		DependenciesQueried:    5,
		DependenciesUnresolved: 1,
		ManifestCoverage: []domain.ManifestCoverage{{
			Path: "go.mod", Ecosystem: "go",
			DependenciesExtracted: 10, DependenciesQueried: 5, DependenciesUnresolved: 1,
		}},
	}}
	report := scaReport([]*domain.AnalysisCoverage{ac})
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "- **Not queried dependencies:** 4") {
		t.Fatalf("markdown missing not-queried gap:\n%s", md)
	}
	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "Not queried dependencies:") {
		t.Fatalf("terminal missing not-queried gap:\n%s", term)
	}
}

func TestReportSCADegradedMessageCombinesPhrases(t *testing.T) {
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:                 domain.ScaStatusOK,
		Manifests:              2,
		DependenciesExtracted:  20,
		DependenciesQueried:    10,
		DependenciesUnresolved: 4,
		ManifestCoverage: []domain.ManifestCoverage{
			{Path: "pom.xml", Ecosystem: "maven", DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 4},
			{Path: "package.json", Ecosystem: "npm", DependenciesExtracted: 7, DependenciesQueried: 5, DependenciesUnresolved: 0},
		},
		UncoveredEcosystems: []string{"npm"},
	}}
	report := scaReport([]*domain.AnalysisCoverage{ac})
	md := renderMarkdown(t, RenderOptions{}, report)

	// unresolved + not-queried gap (20-10-4=6) + uncovered ecosystem all combined.
	for _, want := range []string{
		"4 dependencies could not be resolved and were not queried",
		"6 dependencies were not queried",
		"SCA did not evaluate npm",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("degraded message missing %q:\n%s", want, md)
		}
	}
	for _, forbidden := range []string{"No known vulnerabilities were found", "No dependency vulnerabilities (SCA) were found"} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("degraded message must not be conclusive (%q):\n%s", forbidden, md)
		}
	}

	ptMD := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, report)
	for _, want := range []string{
		"4 dependências não puderam ser resolvidas e não foram consultadas",
		"6 dependências não foram consultadas",
		"O SCA não avaliou npm",
	} {
		if !strings.Contains(ptMD, want) {
			t.Fatalf("pt-BR degraded message missing %q:\n%s", want, ptMD)
		}
	}
}

func TestReportSCADegradedFallbackMessage(t *testing.T) {
	// An engine-reported degraded status with no countable cause falls back to
	// the generic degraded text and still never claims absence of findings.
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{Status: domain.ScaStatusDegraded}}
	md := renderMarkdown(t, RenderOptions{}, coverageReport(ac, nil))
	if !strings.Contains(md, "SCA did not complete the evaluation (status: degraded)") {
		t.Fatalf("missing fallback degraded text:\n%s", md)
	}
	if strings.Contains(md, "No known vulnerabilities were found") || strings.Contains(md, "No dependency vulnerabilities (SCA) were found") {
		t.Fatalf("fallback degraded text must not be conclusive:\n%s", md)
	}
}

func TestReportSCALegacyAggregateNoteMultiBatch(t *testing.T) {
	// Legacy payload: no manifest breakdown, manifests present, more than one batch.
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:                domain.ScaStatusOK,
		Manifests:             3,
		DependenciesExtracted: 9,
		DependenciesQueried:   3,
	}}
	report := domain.Consolidate(domain.RawAnalysisResult{
		Coverage:         domain.Coverage{TotalBatches: 3, CompletedBatches: 3},
		AnalysisCoverage: ac,
	}, domain.ReportMetadata{})
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "aggregated SCA counters per batch") {
		t.Fatalf("markdown missing legacy aggregate note:\n%s", md)
	}
	term := renderTerminal(t, RenderOptions{}, report)
	if !strings.Contains(term, "aggregated SCA counters per batch") {
		t.Fatalf("terminal missing legacy aggregate note:\n%s", term)
	}

	// Single batch: the note must not appear.
	single := domain.Consolidate(domain.RawAnalysisResult{
		Coverage:         domain.Coverage{TotalBatches: 1, CompletedBatches: 1},
		AnalysisCoverage: ac,
	}, domain.ReportMetadata{})
	if strings.Contains(renderMarkdown(t, RenderOptions{}, single), "aggregated SCA counters per batch") {
		t.Fatalf("legacy note must not appear for a single batch")
	}
}

func TestReportManifestCoverageSortedAndNonNil(t *testing.T) {
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:    domain.ScaStatusOK,
		Manifests: 3,
		ManifestCoverage: []domain.ManifestCoverage{
			{Path: "web/package.json", Ecosystem: "npm", DependenciesExtracted: 4, DependenciesQueried: 4},
			{Path: "go.mod", Ecosystem: "go", DependenciesExtracted: 2, DependenciesQueried: 2},
			{Path: "api/requirements.txt", Ecosystem: "pip", DependenciesExtracted: 0, DependenciesQueried: 0},
		},
	}}
	report := scaReport([]*domain.AnalysisCoverage{ac})
	out := renderJSONText(t, report)
	var doc struct {
		AnalysisCoverage struct {
			Sca struct {
				ManifestCoverage []struct {
					Path      string `json:"path"`
					Ecosystem string `json:"ecosystem"`
				} `json:"manifestCoverage"`
			} `json:"sca"`
		} `json:"analysisCoverage"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := make([]string, 0, len(doc.AnalysisCoverage.Sca.ManifestCoverage))
	for _, m := range doc.AnalysisCoverage.Sca.ManifestCoverage {
		got = append(got, m.Path+"/"+m.Ecosystem)
	}
	want := []string{"api/requirements.txt/pip", "go.mod/go", "web/package.json/npm"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("manifestCoverage order = %v, want %v", got, want)
	}

	// Absent coverage must serialize manifestCoverage as [] and never null.
	empty := renderJSONText(t, domain.ConsolidatedReport{})
	if strings.Contains(empty, "null") {
		t.Fatalf("empty json contains null:\n%s", empty)
	}
}

func TestReportIgnoredNotInspectedWarning(t *testing.T) {
	withIgnored := domain.Consolidate(domain.RawAnalysisResult{
		Coverage: domain.Coverage{Skipped: []domain.SkippedFile{
			{Path: "deploy.sh", Reason: domain.SkipReasonIgnored},
			{Path: ".env", Reason: domain.SkipReasonSensitive},
			{Path: "big.bin", Reason: domain.SkipReasonOversized},
		}},
	}, domain.ReportMetadata{})

	md := renderMarkdown(t, RenderOptions{}, withIgnored)
	if !strings.Contains(md, "not inspected") || !strings.Contains(md, "may contain secrets") {
		t.Fatalf("markdown missing uninspected warning:\n%s", md)
	}
	term := renderTerminal(t, RenderOptions{}, withIgnored)
	if !strings.Contains(term, "not inspected") {
		t.Fatalf("terminal missing uninspected warning:\n%s", term)
	}
	doc := decodeCoverageDoc(t, renderJSONText(t, withIgnored))
	if v, ok := doc.Coverage["ignoredNotInspected"].(bool); !ok || !v {
		t.Fatalf("json ignoredNotInspected = %v, want true", doc.Coverage["ignoredNotInspected"])
	}

	ptMD := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, withIgnored)
	if !strings.Contains(ptMD, "não foram inspecionados") {
		t.Fatalf("pt-BR markdown missing uninspected warning:\n%s", ptMD)
	}

	// Only a non-sensitive skip reason: warning absent and field false.
	clean := domain.Consolidate(domain.RawAnalysisResult{
		Coverage: domain.Coverage{Skipped: []domain.SkippedFile{{Path: "big.bin", Reason: domain.SkipReasonOversized}}},
	}, domain.ReportMetadata{})
	if strings.Contains(renderMarkdown(t, RenderOptions{}, clean), "not inspected") {
		t.Fatalf("warning must be absent without ignored/sensitive files")
	}
	cleanDoc := decodeCoverageDoc(t, renderJSONText(t, clean))
	if v := cleanDoc.Coverage["ignoredNotInspected"]; v != false {
		t.Fatalf("json ignoredNotInspected = %v, want false", v)
	}
}

func TestReportWorktreeStatesMarkdownTerminalJSONSARIF(t *testing.T) {
	cases := []struct {
		name    string
		meta    domain.ReportMetadata
		state   string
		mdWant  []string
		mdAvoid []string
	}{
		{
			name:   "clean",
			meta:   domain.ReportMetadata{Scope: "full", Worktree: domain.WorktreeClean},
			state:  "clean",
			mdWant: []string{"- **Worktree:** clean"},
		},
		{
			name: "dirty",
			meta: domain.ReportMetadata{
				Scope: "full", Worktree: domain.WorktreeDirty,
				WorktreeFiles: []string{"src/b.go", "src/a.go", "src/a.go"},
			},
			state:  "dirty",
			mdWant: []string{"- **Worktree:** dirty (2 files)", "  - src/a.go", "  - src/b.go"},
		},
		{
			name:    "unknown-empty",
			meta:    domain.ReportMetadata{Scope: "full"},
			state:   "unknown",
			mdWant:  []string{"- **Worktree:** unknown (the working tree state could not be determined)"},
			mdAvoid: []string{"(0 files)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report := domain.Consolidate(domain.RawAnalysisResult{
				Coverage: domain.Coverage{FilesScanned: 1, TotalBatches: 1, CompletedBatches: 1},
			}, tc.meta)

			md := renderMarkdown(t, RenderOptions{}, report)
			for _, want := range tc.mdWant {
				if !strings.Contains(md, want) {
					t.Fatalf("markdown missing %q:\n%s", want, md)
				}
			}
			for _, avoid := range tc.mdAvoid {
				if strings.Contains(md, avoid) {
					t.Fatalf("markdown must not contain %q:\n%s", avoid, md)
				}
			}
			if !strings.Contains(renderTerminal(t, RenderOptions{}, report), "Worktree: "+tc.state) {
				t.Fatalf("terminal missing worktree state %q:\n%s", tc.state, renderTerminal(t, RenderOptions{}, report))
			}

			var jsonDoc struct {
				Metadata struct {
					Worktree      string   `json:"worktree"`
					WorktreeFiles []string `json:"worktreeFiles"`
				} `json:"metadata"`
			}
			out := renderJSONText(t, report)
			if err := json.Unmarshal([]byte(out), &jsonDoc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if jsonDoc.Metadata.Worktree != tc.state {
				t.Fatalf("json worktree = %q, want %q", jsonDoc.Metadata.Worktree, tc.state)
			}
			if strings.Contains(out, `"worktreeFiles": null`) {
				t.Fatalf("json worktreeFiles must never be null:\n%s", out)
			}

			raw, _ := renderSARIF(t, report)
			var sarifDoc struct {
				Runs []struct {
					Properties struct {
						RedalertCoverage struct {
							Worktree string `json:"worktree"`
						} `json:"redalertCoverage"`
					} `json:"properties"`
				} `json:"runs"`
			}
			if err := json.Unmarshal(raw, &sarifDoc); err != nil {
				t.Fatalf("unmarshal sarif: %v", err)
			}
			if sarifDoc.Runs[0].Properties.RedalertCoverage.Worktree != tc.state {
				t.Fatalf("sarif worktree = %q, want %q", sarifDoc.Runs[0].Properties.RedalertCoverage.Worktree, tc.state)
			}
		})
	}
}

func TestReportWorktreeFilesCappedInDisplayButFullInJSON(t *testing.T) {
	files := make([]string, 0, 15)
	for i := 0; i < 15; i++ {
		files = append(files, fmt.Sprintf("src/f%02d.go", i))
	}
	report := domain.Consolidate(domain.RawAnalysisResult{}, domain.ReportMetadata{
		Worktree: domain.WorktreeDirty, WorktreeFiles: files,
	})
	md := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(md, "(15 files)") || !strings.Contains(md, "... and 5 more") {
		t.Fatalf("markdown missing capped worktree list:\n%s", md)
	}
	if strings.Contains(md, "src/f14.go") {
		t.Fatalf("markdown must not list beyond the cap:\n%s", md)
	}

	out := renderJSONText(t, report)
	if !strings.Contains(out, "src/f14.go") {
		t.Fatalf("json must keep the full worktree file list:\n%s", out)
	}
}

func TestReportSCAUncoveredEcosystemRendersPartialLabel(t *testing.T) {
	// A reported ok status with an uncovered ecosystem must render the honest
	// Partial label in every locale, never Completed.
	ac := &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
		Status:              domain.ScaStatusOK,
		Manifests:           1,
		DependenciesQueried: 2,
		UncoveredEcosystems: []string{"go"},
	}}
	report := coverageReport(ac, nil)
	mdEN := renderMarkdown(t, RenderOptions{}, report)
	if !strings.Contains(mdEN, "- **SCA status:** Partial") {
		t.Fatalf("en markdown missing Partial label for uncovered ecosystem:\n%s", mdEN)
	}
	if strings.Contains(mdEN, "- **SCA status:** Completed") {
		t.Fatalf("en markdown must not claim Completed for uncovered ecosystem:\n%s", mdEN)
	}
	mdPT := renderMarkdown(t, RenderOptions{Lang: "pt-BR"}, report)
	if !strings.Contains(mdPT, "- **Status do SCA:** Parcial") {
		t.Fatalf("pt-BR markdown missing Parcial label for uncovered ecosystem:\n%s", mdPT)
	}
}

func TestReportRedactsWorktreeAndManifestPaths(t *testing.T) {
	const secret = "tok-WT-SECRET-999"
	in := domain.ConsolidatedReport{
		Metadata: domain.ReportMetadata{
			Worktree:      domain.WorktreeDirty,
			WorktreeFiles: []string{"src/" + secret + ".go"},
		},
		AnalysisCoverage: &domain.AnalysisCoverage{Sca: domain.ScaCoverage{
			Status: domain.ScaStatusOK,
			ManifestCoverage: []domain.ManifestCoverage{
				{Path: secret + "/pom.xml", Ecosystem: "maven", DependenciesExtracted: 1, DependenciesQueried: 1},
			},
		}},
	}
	out := redactReport(in, domain.NewRedactor(secret))
	if strings.Contains(out.Metadata.WorktreeFiles[0], secret) {
		t.Fatal("worktree file path leaked the secret")
	}
	if strings.Contains(out.AnalysisCoverage.Sca.ManifestCoverage[0].Path, secret) {
		t.Fatal("manifest coverage path leaked the secret")
	}
	// Caller input must be untouched.
	if in.Metadata.WorktreeFiles[0] != "src/"+secret+".go" {
		t.Fatal("input worktree files mutated")
	}
	if in.AnalysisCoverage.Sca.ManifestCoverage[0].Path != secret+"/pom.xml" {
		t.Fatal("input manifest coverage mutated")
	}

	for _, format := range []string{FormatJSON, FormatMarkdown, FormatTerminal, FormatSARIF} {
		r, err := NewRenderer(format, RenderOptions{Redactor: domain.NewRedactor(secret)})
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
