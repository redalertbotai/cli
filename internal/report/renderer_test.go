package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// fixtureReport builds a realistic consolidated report: a finding duplicated
// across two batches, a finding without a category or with zero start line,
// an SCA vulnerability duplicated across batches, and a leaked credential in
// free text that the renderers must mask.
func fixtureReport(t *testing.T) domain.ConsolidatedReport {
	t.Helper()
	raw := domain.RawAnalysisResult{
		Findings: []domain.Finding{
			{
				Fingerprint:    "fp-sqli",
				Severity:       domain.SeverityHigh,
				Category:       "CWE-89",
				Title:          "SQL Injection in PixController",
				File:           "src/pix/PixController.java",
				StartLine:      42,
				EndLine:        48,
				Description:    "User input is concatenated into the query. Authorization: Bearer abcdef123456",
				Recommendation: "Use prepared statements.",
			},
			{
				Fingerprint: "fp-sqli",
				Severity:    domain.SeverityHigh,
				Category:    "CWE-89",
				Title:       "SQL Injection in PixController",
				File:        "src/pix/PixController.java",
				StartLine:   42,
				EndLine:     48,
			},
			{
				Fingerprint:    "fp-config",
				Severity:       domain.SeverityMedium,
				Category:       "OWASP-A05",
				Title:          "Debug mode enabled in configuration",
				File:           "config/app.yaml",
				StartLine:      0,
				Description:    "REDALERT_API_KEY=supersecret is stored in plain text.",
				Recommendation: "Move the value to the environment.",
			},
			{
				Fingerprint: "fp-log",
				Severity:    domain.SeverityLow,
				Title:       "Verbose logging",
				File:        "app/log.py",
				StartLine:   5,
				EndLine:     5,
			},
			{
				Fingerprint:    "fp-deser",
				Severity:       domain.SeverityCritical,
				Category:       "CWE-502",
				Title:          "Unsafe deserialization",
				File:           "internal/win/handler.go",
				StartLine:      10,
				EndLine:        20,
				Description:    "Untrusted payload is decoded without type checks.",
				Recommendation: "Validate the type before decoding.",
			},
		},
		Dependencies: []domain.DependencyVulnerability{
			{
				Manifest:         "pom.xml",
				PackageName:      "jackson-databind",
				InstalledVersion: "2.9.8",
				FixedVersion:     "2.9.10.8",
				CveID:            "CVE-2019-12384",
				Severity:         domain.SeverityHigh,
				Summary:          "Deserialization gadget chain.",
			},
			{
				Manifest:         "pom.xml",
				PackageName:      "jackson-databind",
				InstalledVersion: "2.9.8",
				FixedVersion:     "2.9.10.8",
				CveID:            "CVE-2019-12384",
				Severity:         domain.SeverityHigh,
			},
		},
		Errors: []domain.BatchFailure{
			{BatchIndex: 2, AnalysisUUID: "uuid-2", Code: "TIMEOUT", Message: "poll deadline exceeded"},
		},
		Coverage: domain.Coverage{
			FilesScanned:     12,
			ManifestsScanned: 1,
			TotalBatches:     3,
			CompletedBatches: 2,
			FailedBatches:    1,
			Skipped:          []domain.SkippedFile{{Path: "big/model.bin", Reason: "oversized"}},
		},
	}
	meta := domain.ReportMetadata{
		Scope:     "full",
		Branch:    "main",
		CommitSHA: "abc1234",
		Stacks:    []string{"java-spring"},
		Duration:  1500 * time.Millisecond,
	}
	return domain.Consolidate(raw, meta)
}

func fixedOptions() RenderOptions {
	return RenderOptions{
		Version:     "1.2.3",
		GeneratedAt: time.Date(2026, 12, 8, 17, 30, 0, 0, time.FixedZone("BRT", -3*60*60)),
	}
}

func TestRenderRejectsUnknownFormat(t *testing.T) {
	for _, format := range []string{"", "xml", "JSON", "html", "csv"} {
		t.Run(format, func(t *testing.T) {
			r, err := NewRenderer(format, fixedOptions())
			if err == nil {
				t.Fatalf("NewRenderer(%q) returned nil error, want error", format)
			}
			if r != nil {
				t.Fatalf("NewRenderer(%q) returned a renderer alongside the error", format)
			}
		})
	}
}

func TestRenderFactoryAcceptsKnownFormats(t *testing.T) {
	for _, format := range []string{FormatTerminal, FormatMarkdown, FormatJSON, FormatSARIF} {
		t.Run(format, func(t *testing.T) {
			r, err := NewRenderer(format, fixedOptions())
			if err != nil {
				t.Fatalf("NewRenderer(%q) error: %v", format, err)
			}
			if r == nil {
				t.Fatalf("NewRenderer(%q) returned nil renderer", format)
			}
		})
	}
}

func TestRenderRedactsFreeText(t *testing.T) {
	report := fixtureReport(t)
	secrets := []string{"abcdef123456", "supersecret"}

	for _, format := range []string{FormatJSON, FormatSARIF} {
		t.Run(format, func(t *testing.T) {
			r, err := NewRenderer(format, fixedOptions())
			if err != nil {
				t.Fatalf("NewRenderer error: %v", err)
			}
			var buf bytes.Buffer
			if err := r.Render(&buf, report); err != nil {
				t.Fatalf("Render error: %v", err)
			}
			for _, secret := range secrets {
				if strings.Contains(buf.String(), secret) {
					t.Fatalf("%s output leaked secret %q", format, secret)
				}
			}
			if !strings.Contains(buf.String(), "[REDACTED]") {
				t.Fatalf("%s output has no redaction marker", format)
			}
		})
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	report := fixtureReport(t)
	for _, format := range []string{FormatJSON, FormatSARIF} {
		t.Run(format, func(t *testing.T) {
			r, err := NewRenderer(format, fixedOptions())
			if err != nil {
				t.Fatalf("NewRenderer error: %v", err)
			}
			var first, second bytes.Buffer
			if err := r.Render(&first, report); err != nil {
				t.Fatalf("first Render error: %v", err)
			}
			if err := r.Render(&second, report); err != nil {
				t.Fatalf("second Render error: %v", err)
			}
			if !bytes.Equal(first.Bytes(), second.Bytes()) {
				t.Fatalf("%s output is not byte-identical across renders", format)
			}
		})
	}
}

func TestRenderNeverEmitsANSIWhenOutputIsFile(t *testing.T) {
	report := fixtureReport(t)
	opts := fixedOptions()
	opts.Color = true
	opts.IsOut = true
	for _, format := range []string{FormatJSON, FormatSARIF} {
		r, err := NewRenderer(format, opts)
		if err != nil {
			t.Fatalf("NewRenderer error: %v", err)
		}
		var buf bytes.Buffer
		if err := r.Render(&buf, report); err != nil {
			t.Fatalf("Render error: %v", err)
		}
		if strings.Contains(buf.String(), "\x1b[") {
			t.Fatalf("%s output contains ANSI escape sequences", format)
		}
	}
}
