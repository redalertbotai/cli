package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// markdownGolden is the byte-exact expected output for fixtureReport with
// fixedOptions. It is embedded (like terminalGolden) so the test needs no
// external fixture path. Any intentional layout change must update it.
const markdownGolden = `# Red Alert Bot — Security Audit Report

- **Date (UTC):** 2026-12-08T20:30:00Z
- **Scope:** full
- **Branch:** main
- **Commit SHA:** abc1234
- **Worktree:** unknown (the working tree state could not be determined)
- **Stacks:** java-spring
- **Generator:** redalert v1.2.3

## Executive Summary

| Severity | Count |
| --- | ---: |
| CRITICAL | 1 |
| HIGH | 2 |
| MEDIUM | 1 |
| LOW | 1 |
| **TOTAL** | **5** |

**Highest severity:** CRITICAL

**Overall posture:** Critical risk. Immediate remediation is required before release. The analysis is incomplete: 1 batch(es) failed.

## Dependency Vulnerabilities (SCA)

| Manifest | Package | Current Version | Fixed Version | CVE | Severity | Ecosystem |
| --- | --- | --- | --- | --- | --- | --- |
| pom.xml | jackson-databind | 2.9.8 | 2.9.10.8 | CVE-2019-12384 | HIGH | - |

**CVE-2019-12384** (jackson-databind):

Deserialization gadget chain.

## Code & Architecture Findings

### [CRITICAL] Unsafe deserialization (CWE-502)

- **Location:** internal/win/handler.go:10-20

**Technical Analysis & Exploitation Vector**

Untrusted payload is decoded without type checks.

**Real-World Impact**

_Not provided._

**Suggested Remediation**

Validate the type before decoding.

### [HIGH] SQL Injection in PixController (CWE-89)

- **Location:** src/pix/PixController.java:42-48
- **Occurrences:** 2

**Technical Analysis & Exploitation Vector**

User input is concatenated into the query. Authorization: [REDACTED]

**Real-World Impact**

_Not provided._

**Suggested Remediation**

Use prepared statements.

### [MEDIUM] Debug mode enabled in configuration (OWASP-A05)

- **Location:** config/app.yaml

**Technical Analysis & Exploitation Vector**

REDALERT_API_KEY=[REDACTED] is stored in plain text.

**Real-World Impact**

_Not provided._

**Suggested Remediation**

Move the value to the environment.

### [LOW] Verbose logging

- **Location:** app/log.py:5

**Technical Analysis & Exploitation Vector**

_Not provided._

**Real-World Impact**

_Not provided._

**Suggested Remediation**

_Not provided._

## Scan Coverage & Skipped Files

- **Files in scope:** 12
- **Files analyzed:** 12
- **Context files:** 0
- **Manifests scanned:** 1
- **Batches:** 2/3 completed (1 failed: TIMEOUT)
- **Skipped files:** 1

### Skipped Files

**oversized** (1):

- big/model.bin

### Not evaluated (infrastructure and config not sent)

No infrastructure or configuration files were left unevaluated.

### Batch Failures

- Batch 2 [TIMEOUT]: poll deadline exceeded

`

func renderMarkdown(t *testing.T, opts RenderOptions, report domain.ConsolidatedReport) string {
	t.Helper()
	r, err := NewRenderer(FormatMarkdown, opts)
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, report); err != nil {
		t.Fatalf("Render error: %v", err)
	}
	return buf.String()
}

func TestMarkdownGolden(t *testing.T) {
	got := renderMarkdown(t, fixedOptions(), fixtureReport(t))
	if got != markdownGolden {
		t.Fatalf("markdown output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, markdownGolden)
	}
}

func TestMarkdownIsDeterministic(t *testing.T) {
	report := fixtureReport(t)
	first := renderMarkdown(t, fixedOptions(), report)
	second := renderMarkdown(t, fixedOptions(), report)
	if first != second {
		t.Fatalf("markdown output is not byte-identical across renders")
	}
}

func TestMarkdownPreservesBoldMarkers(t *testing.T) {
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint:    "fp-bold",
			Severity:       domain.SeverityHigh,
			File:           "src/app.go",
			StartLine:      1,
			Title:          "**Destaque** no título",
			Category:       "**Categoria**",
			Description:    "**Classificação:** alta\n**Validação Controlada (somente com autorização):** sim",
			Recommendation: "**Correção Recomendada:** aplicar patch",
		}},
	}
	out := renderMarkdown(t, fixedOptions(), domain.Consolidate(raw, domain.ReportMetadata{}))

	for _, want := range []string{
		"**Destaque**",
		"**Categoria**",
		"**Classificação:** alta",
		"**Validação Controlada (somente com autorização):** sim",
		"**Correção Recomendada:** aplicar patch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown output missing preserved bold marker %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `\**`) || strings.Contains(out, `\*\*`) {
		t.Fatalf("markdown output escaped bold markers:\n%s", out)
	}
}

func TestMarkdownUsesActiveRedactor(t *testing.T) {
	const secret = "byok-literal-secret-9f3c"
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint: "fp-secret",
			Severity:    domain.SeverityHigh,
			File:        "src/app.go",
			StartLine:   1,
			Title:       "leak " + secret,
			Description: "key " + secret,
		}},
	}
	opts := fixedOptions()
	opts.Redactor = domain.NewRedactor(secret)
	out := renderMarkdown(t, opts, domain.Consolidate(raw, domain.ReportMetadata{}))
	if strings.Contains(out, secret) {
		t.Fatalf("markdown output leaked active redactor secret:\n%s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatal("markdown output has no redaction marker")
	}
}

func TestMarkdownEscaping(t *testing.T) {
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint:    "fp-escape",
			Severity:       domain.SeverityHigh,
			Category:       "CWE-79",
			Title:          "Injected | title\nwith newline",
			File:           "app/view.tsx",
			StartLine:      3,
			Description:    "Before fence\n```go\nfmt.Println(1)\n```\n# Fake heading\n- injected item\n1. injected step\n     indented block",
			Impact:         "`````five backticks`````",
			Recommendation: "Use > quoting\n\n\n\n||| table | row |",
		}},
	}
	out := renderMarkdown(t, RenderOptions{}, domain.Consolidate(raw, domain.ReportMetadata{}))

	if strings.Contains(out, "```") {
		t.Fatalf("output still contains a fenced code block delimiter:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "# Fake") || strings.HasPrefix(line, "- injected") {
			t.Fatalf("free text opened a Markdown block: %q", line)
		}
		if strings.HasPrefix(line, "    ") {
			t.Fatalf("free text produced an indented code block: %q", line)
		}
	}
	for _, want := range []string{
		"\\# Fake heading",
		"\\- injected item",
		"1\\. injected step",
		"### [HIGH] Injected \\| title with newline (CWE-79)",
		"Before fence",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing escaped fragment %q:\n%s", want, out)
		}
	}
}

func TestEscapeMDNeutralizesFences(t *testing.T) {
	cases := []string{"```", "````", "`````", "``````", "```go\nx\n```"}
	for _, in := range cases {
		got := escapeMD(in)
		if strings.Contains(got, "```") {
			t.Fatalf("escapeMD(%q) = %q still contains a triple backtick", in, got)
		}
	}
	if got := escapeMD("a\n\n\n\nb"); got != "a\n\nb" {
		t.Fatalf("escapeMD did not collapse blank lines: %q", got)
	}
}

func TestMarkdownNeverEmitsANSI(t *testing.T) {
	report := fixtureReport(t)
	cases := map[string]RenderOptions{
		"color_allowed": {Color: true},
		"is_out":        {Color: true, IsOut: true},
		"no_color":      {Color: true, NoColor: true},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			out := renderMarkdown(t, opts, report)
			if strings.Contains(out, "\x1b") {
				t.Fatalf("markdown output contains ANSI escape bytes")
			}
		})
	}
}

func TestMarkdownStripsANSIControlSequences(t *testing.T) {
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint:    "fp-1",
			Severity:       domain.SeverityHigh,
			Category:       "CWE-79\x1b[31m",
			File:           "src/evil\x1b]52;c;payload\x07.go",
			StartLine:      1,
			Title:          "title\x1b[31mred\x7f",
			Description:    "desc\x1b]0;osc\x07",
			Impact:         "impact\x1b[2J",
			Recommendation: "fix\x1b[0m",
		}},
		Dependencies: []domain.DependencyVulnerability{{
			Manifest:         "pom\x1b.xml",
			PackageName:      "pkg\x07",
			CveID:            "CVE-1\x1b[31m",
			Severity:         domain.SeverityMedium,
			InstalledVersion: "1.0\x7f",
		}},
		Errors: []domain.BatchFailure{{BatchIndex: 1, Code: "BAD\x1b[31m", Message: "msg\x07"}},
		Coverage: domain.Coverage{
			FilesScanned: 1,
			TotalBatches: 1,
			Skipped:      []domain.SkippedFile{{Path: "skip\x1bpath", Reason: "binary\x7f"}},
		},
	}
	report := domain.Consolidate(raw, domain.ReportMetadata{
		Scope: "full\x1b", Branch: "main\x07", CommitSHA: "abc\x1b[31m", Stacks: []string{"go\x1b"},
	})
	out := renderMarkdown(t, fixedOptions(), report)
	for _, bad := range []string{"\x1b", "\x07", "\x7f"} {
		if strings.Contains(out, bad) {
			t.Fatalf("markdown output still contains control character %q:\n%q", bad, out)
		}
	}
	for _, want := range []string{"title", "desc", "src/evil", "CVE-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("sanitized markdown output missing visible text %q:\n%s", want, out)
		}
	}
}

func TestMarkdownRedactsFreeText(t *testing.T) {
	out := renderMarkdown(t, fixedOptions(), fixtureReport(t))
	for _, secret := range []string{"abcdef123456", "supersecret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("markdown output leaked secret %q", secret)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("markdown output has no redaction marker")
	}
}

func TestMarkdownPortugueseBrazilLocalization(t *testing.T) {
	opts := fixedOptions()
	opts.Lang = "pt-BR"
	out := renderMarkdown(t, opts, fixtureReport(t))

	for _, want := range []string{
		"# Red Alert Bot — Relatório de Auditoria de Segurança",
		"- **Data (UTC):**",
		"- **Escopo:** full",
		"- **Ramo:** main",
		"- **Gerador:** redalert v1.2.3",
		"## Resumo Executivo",
		"| Severidade | Quantidade |",
		"**Maior severidade:** CRITICAL",
		"**Postura geral:** Risco crítico. A remediação imediata é necessária antes do release. A análise está incompleta: 1 lote(s) falharam.",
		"## Vulnerabilidades de Dependências (SCA)",
		"| Manifesto | Pacote | Versão Atual | Versão Corrigida | CVE | Severidade |",
		"## Achados de Código e Arquitetura",
		"- **Local:** internal/win/handler.go:10-20",
		"- **Ocorrências:** 2",
		"**Análise Técnica e Vetor de Exploração**",
		"**Impacto no Mundo Real**",
		"**Remediação Sugerida**",
		"## Cobertura da Análise e Arquivos Ignorados",
		"- **Arquivos analisados:** 12",
		"- **Manifestos analisados:** 1",
		"- **Lotes:** 2/3 concluídos (1 com falha: TIMEOUT)",
		"### Arquivos Ignorados",
		"### Falhas de Lotes",
		"- Lote 2 [TIMEOUT]: poll deadline exceeded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("pt-BR markdown output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"Executive Summary", "Scan Coverage", "completed", "Batch Failures"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("pt-BR markdown output still contains English %q:\n%s", forbidden, out)
		}
	}
	for _, secret := range []string{"abcdef123456", "supersecret"} {
		if strings.Contains(out, secret) {
			t.Errorf("pt-BR markdown output leaked secret %q", secret)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatal("pt-BR markdown output has no redaction marker")
	}
}

func TestMarkdownEmptyReport(t *testing.T) {
	out := renderMarkdown(t, RenderOptions{}, domain.ConsolidatedReport{})
	for _, want := range []string{
		"No dependency vulnerabilities (SCA) were found",
		"No code or architecture findings were identified.",
		"No files were skipped.",
		"No dependency vulnerabilities or code findings were identified in this scan.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("empty report missing %q:\n%s", want, out)
		}
	}
}

func TestMarkdownWrapsWriteError(t *testing.T) {
	r, err := NewRenderer(FormatMarkdown, fixedOptions())
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	err = r.Render(failingWriter{}, fixtureReport(t))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Render error = %v, want wrapped write error", err)
	}
}
