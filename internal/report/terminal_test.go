package report

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// terminalGolden is the byte-exact expected output for fixtureReport with
// fixedOptions. Any intentional layout change must update this constant.
const terminalGolden = `Red Alert Bot — Security Audit (v1.2.3)
======================================================================
Target:   full
Branch:   main (commit abc1234)
Worktree: unknown (the working tree state could not be determined)
Stacks:   java-spring
Duration: 1.5s

Severity Summary
  CRITICAL  1
  HIGH      2
  MEDIUM    1
  LOW       1
  TOTAL     5
Highest severity: CRITICAL

Dependency Vulnerabilities (SCA): 1
  HIGH     jackson-databind 2.9.8 -> 2.9.10.8  CVE-2019-12384  (pom.xml)
           Deserialization gadget chain.

Code & Architecture Findings: 4
[1] [CRITICAL] CWE-502 — Unsafe deserialization
    Location:    internal/win/handler.go:10-20
    Analysis:
      Untrusted payload is decoded without type checks.
    Remediation:
      Validate the type before decoding.

[2] [HIGH] CWE-89 — SQL Injection in PixController
    Location:    src/pix/PixController.java:42-48
    Occurrences: 2
    Analysis:
      User input is concatenated into the query. Authorization: [REDACTED]
    Remediation:
      Use prepared statements.

[3] [MEDIUM] OWASP-A05 — Debug mode enabled in configuration
    Location:    config/app.yaml
    Analysis:
      REDALERT_API_KEY=[REDACTED] is stored in plain text.
    Remediation:
      Move the value to the environment.

[4] [LOW] Verbose logging
    Location:    app/log.py:5

Scan Coverage
  Files in scope:    12
  Files analyzed:    12
  Context files:     0
  Manifests scanned: 1
  Batches:           2/3 completed (1 failed: TIMEOUT)
  Skipped files:     1
    oversized:
      - big/model.bin
  Not evaluated (infrastructure and config not sent): none
  Batch failures:
    - batch 2 [TIMEOUT]: poll deadline exceeded
`

func renderTerminal(t *testing.T, opts RenderOptions, report domain.ConsolidatedReport) string {
	t.Helper()
	r, err := NewRenderer(FormatTerminal, opts)
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, report); err != nil {
		t.Fatalf("Render error: %v", err)
	}
	return buf.String()
}

func TestNoColorWhenOut(t *testing.T) {
	report := fixtureReport(t)
	cases := map[string]RenderOptions{
		"is_out":          {Color: true, IsOut: true},
		"no_color":        {Color: true, NoColor: true},
		"no_color_is_out": {Color: true, NoColor: true, IsOut: true},
		"color_disabled":  {Color: false},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			out := renderTerminal(t, opts, report)
			if strings.Contains(out, "\x1b[") {
				t.Fatalf("terminal output contains ANSI escape sequences")
			}
		})
	}
}

func TestColorEmittedOnlyWhenAllowed(t *testing.T) {
	report := fixtureReport(t)
	out := renderTerminal(t, RenderOptions{Color: true}, report)
	if !strings.Contains(out, "\x1b[") {
		t.Fatalf("terminal output has no ANSI sequences although color is allowed")
	}
}

func TestColorizeIsNoOpWhenDisabled(t *testing.T) {
	if got := colorize(domain.SeverityCritical, "CRITICAL", false); got != "CRITICAL" {
		t.Fatalf("colorize(off) = %q, want plain text", got)
	}
	if got := colorize(domain.SeverityNone, "NONE", true); got != "NONE" {
		t.Fatalf("colorize(none) = %q, want plain text", got)
	}
}

func TestTerminalGolden(t *testing.T) {
	got := renderTerminal(t, fixedOptions(), fixtureReport(t))
	if got != terminalGolden {
		t.Fatalf("terminal output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, terminalGolden)
	}
}

func TestTerminalIsDeterministic(t *testing.T) {
	report := fixtureReport(t)
	first := renderTerminal(t, fixedOptions(), report)
	second := renderTerminal(t, fixedOptions(), report)
	if first != second {
		t.Fatalf("terminal output is not byte-identical across renders")
	}
}

func TestTerminalRedactsFreeText(t *testing.T) {
	out := renderTerminal(t, fixedOptions(), fixtureReport(t))
	for _, secret := range []string{"abcdef123456", "supersecret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("terminal output leaked secret %q", secret)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("terminal output has no redaction marker")
	}
}

func TestTerminalPortugueseBrazilLocalization(t *testing.T) {
	opts := fixedOptions()
	opts.Lang = "pt-BR"
	out := renderTerminal(t, opts, fixtureReport(t))

	for _, want := range []string{
		"Red Alert Bot — Auditoria de Segurança (v1.2.3)",
		"Alvo:",
		"Ramo:",
		"Duração:",
		"Resumo de Severidade",
		"Maior severidade: CRITICAL",
		"Vulnerabilidades de Dependências (SCA): 1",
		"Achados de Código e Arquitetura: 4",
		"Local:",
		"Ocorrências:",
		"Análise:",
		"Remediação:",
		"Cobertura da Análise",
		"Arquivos analisados:",
		"Manifestos analisados:",
		"Lotes:",
		"2/3 concluídos (1 com falha: TIMEOUT)",
		"Falhas de lotes:",
		"- lote 2 [TIMEOUT]: poll deadline exceeded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("pt-BR terminal output missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"Severity Summary", "Scan Coverage", "completed", "Batch failures"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("pt-BR terminal output still contains English %q:\n%s", forbidden, out)
		}
	}
	for _, secret := range []string{"abcdef123456", "supersecret"} {
		if strings.Contains(out, secret) {
			t.Errorf("pt-BR terminal output leaked secret %q", secret)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatal("pt-BR terminal output has no redaction marker")
	}
}

func TestTerminalStripsANSIControlSequences(t *testing.T) {
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{{
			Fingerprint:    "fp-ansi",
			Severity:       domain.SeverityHigh,
			File:           "src/evil\x1b]52;c;payload\x07.go",
			StartLine:      1,
			Title:          "title\x1b[31mred\x7f",
			Description:    "desc\x1b]0;osc\x07",
			Recommendation: "fix\x1b[0m",
		}},
		Errors: []domain.BatchFailure{{BatchIndex: 1, Code: "BAD\x1b[31m", Message: "msg\x07"}},
		Coverage: domain.Coverage{
			TotalBatches:     1,
			CompletedBatches: 0,
			FailedBatches:    1,
			Skipped:          []domain.SkippedFile{{Path: "skip\x1bpath", Reason: "binary\x7f"}},
		},
	}
	report := domain.Consolidate(raw, domain.ReportMetadata{Scope: "full\x1b"})
	out := renderTerminal(t, fixedOptions(), report)

	for _, bad := range []string{"\x1b", "\x07", "\x7f"} {
		if strings.Contains(out, bad) {
			t.Fatalf("terminal output still contains control character %q:\n%q", bad, out)
		}
	}
	for _, want := range []string{"title[31mred", "src/evil]52;c;payload.go", "desc]0;osc", "BAD[31m", "skippath"} {
		if !strings.Contains(out, want) {
			t.Errorf("sanitized terminal output missing visible text %q:\n%s", want, out)
		}
	}
}

func TestTerminalAcceptsPtAlias(t *testing.T) {
	opts := fixedOptions()
	opts.Lang = "pt"
	out := renderTerminal(t, opts, fixtureReport(t))
	if !strings.Contains(out, "Resumo de Severidade") {
		t.Fatalf("pt alias did not select the pt-BR catalog:\n%s", out)
	}
}

func TestTerminalEmptyReport(t *testing.T) {
	out := renderTerminal(t, fixedOptions(), domain.Consolidate(domain.RawAnalysisResult{}, domain.ReportMetadata{}))
	for _, want := range []string{
		"Target:   -",
		"Stacks:   none detected",
		"No dependency vulnerabilities found.",
		"No code or architecture findings.",
		"Skipped files:     0",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("empty report output missing %q", want)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestTerminalWrapsWriteError(t *testing.T) {
	r, err := NewRenderer(FormatTerminal, fixedOptions())
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	err = r.Render(failingWriter{}, fixtureReport(t))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Render error = %v, want wrapped write error", err)
	}
}
