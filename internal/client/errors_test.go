package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)
	future := now.Add(30 * time.Second).UTC().Format(http.TimeFormat)
	past := now.Add(-30 * time.Second).UTC().Format(http.TimeFormat)

	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"empty", "", 0},
		{"delta seconds", "7", 7 * time.Second},
		{"zero seconds", "0", 0},
		{"negative seconds", "-1", 0},
		{"http-date in future", future, 30 * time.Second},
		{"http-date in past", past, 0},
		{"garbage", "soon", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseRetryAfter(tt.value, now); got != tt.want {
				t.Fatalf("parseRetryAfter(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestIsRetryableIgnoresTerminalErrors(t *testing.T) {
	if retry, _ := isRetryable(domain.ErrBatchRejected); retry {
		t.Fatal("plain sentinel must not be retryable")
	}
	if retry, wait := isRetryable(&retryableError{err: errors.New("x"), retryAfter: 3 * time.Second}); !retry || wait != 3*time.Second {
		t.Fatalf("isRetryable = %v, %v; want true, 3s", retry, wait)
	}
}

func TestAnalysisStatusError(t *testing.T) {
	tests := []struct {
		name         string
		status       string
		errorCode    string
		wantSentinel error
		wantFailed   bool
		wantFailCode string
	}{
		{"queued continues", "QUEUED", "", nil, false, ""},
		{"processing continues", "PROCESSING", "", nil, false, ""},
		{"completed is not an error", "COMPLETED", "", nil, false, ""},
		{"status LLM_OVERRIDE_REJECTED is terminal", "LLM_OVERRIDE_REJECTED", "", domain.ErrLLMOverrideRejected, false, ""},
		{"FAILED carries backend code", "FAILED", "ENGINE_TIMEOUT", nil, true, "ENGINE_TIMEOUT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := analysisStatusError(analysisWire{AnalysisUUID: "u-1", Status: tt.status, ErrorCode: tt.errorCode})
			if tt.wantSentinel != nil {
				if !errors.Is(err, tt.wantSentinel) {
					t.Fatalf("error = %v, want %v", err, tt.wantSentinel)
				}
				if retry, _ := isRetryable(err); retry {
					t.Fatal("terminal analysis error must not be retryable")
				}
				return
			}
			if tt.wantFailed {
				var failed *domain.BatchFailedError
				if !errors.As(err, &failed) || failed.Code != tt.wantFailCode {
					t.Fatalf("error = %v, want BatchFailedError code %q", err, tt.wantFailCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
		})
	}
}

func TestFindingsFromWire(t *testing.T) {
	items := []analysisFindingWire{{
		Fingerprint:    "fp-1",
		Severity:       "high",
		FilePath:       "src/A.java",
		StartLine:      3,
		EndLine:        9,
		RuleID:         "sql-injection",
		Title:          "SQL injection",
		Description:    "unsafe query",
		Recommendation: "use parameters",
		Status:         "OPEN",
	}}
	got := findingsFromWire(items)
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	f := got[0]
	if f.Fingerprint != "fp-1" || f.File != "src/A.java" || f.StartLine != 3 || f.EndLine != 9 ||
		f.Category != "sql-injection" || f.Title != "SQL injection" || f.Recommendation != "use parameters" {
		t.Fatalf("finding = %+v", f)
	}
	if f.Severity != domain.SeverityHigh {
		t.Fatalf("severity = %v, want high", f.Severity)
	}
}

// captureDefaultLogger routes the default slog logger into a buffer for the
// duration of the test and restores the previous logger afterwards.
func captureDefaultLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestUnknownSeverityFallsBackToNone(t *testing.T) {
	logs := captureDefaultLogger(t)

	items := []analysisFindingWire{
		{Fingerprint: "fp-info", Severity: "INFO", RuleID: "CWE-1", Title: "t1", FilePath: "a.go", StartLine: 1},
		{Fingerprint: "fp-unknown", Severity: "UNKNOWN", RuleID: "CWE-2", Title: "t2", FilePath: "b.go", StartLine: 2},
		{Fingerprint: "fp-empty", Severity: "", RuleID: "CWE-3", Title: "t3", FilePath: "c.go", StartLine: 3},
	}
	findings := findingsFromWire(items)
	if len(findings) != len(items) {
		t.Fatalf("findings = %d, want %d (items must be preserved)", len(findings), len(items))
	}
	for i, f := range findings {
		if f.Severity != domain.SeverityNone {
			t.Fatalf("finding %d severity = %v, want none", i, f.Severity)
		}
		if f.Fingerprint != items[i].Fingerprint || f.Title != items[i].Title {
			t.Fatalf("finding %d not preserved: %+v", i, f)
		}
	}

	deps := dependenciesFromWire([]analysisDependencyWire{
		{PackageName: "left-pad", Severity: "INFO"},
	})
	if len(deps) != 1 || deps[0].Severity != domain.SeverityNone || deps[0].PackageName != "left-pad" {
		t.Fatalf("dependencies = %+v, want one preserved item with severity none", deps)
	}

	out := logs.String()
	if n := strings.Count(out, "unknown severity from backend"); n != 2 {
		t.Fatalf("warn count = %d, want one per conversion call (2)", n)
	}
	if !strings.Contains(out, unknownSeverityCode) {
		t.Fatalf("log %q lacks technical code %q", out, unknownSeverityCode)
	}
	for _, secret := range []string{"fp-unknown", "fp-info", "UNKNOWN", "INFO", "left-pad", "b.go"} {
		if strings.Contains(out, secret) {
			t.Fatalf("log leaks payload value %q: %s", secret, out)
		}
	}
}

func TestDependenciesFromWire(t *testing.T) {
	t.Run("absent or null yields empty non-nil slice", func(t *testing.T) {
		for name, in := range map[string][]analysisDependencyWire{"nil": nil, "empty": {}} {
			got := dependenciesFromWire(in)
			if got == nil || len(got) != 0 {
				t.Fatalf("%s: dependenciesFromWire() = %#v, want empty non-nil slice", name, got)
			}
		}
	})

	t.Run("maps every field", func(t *testing.T) {
		got := dependenciesFromWire([]analysisDependencyWire{{
			Manifest:         "go.mod",
			PackageName:      "golang.org/x/net",
			InstalledVersion: "v0.10.0",
			FixedVersion:     "v0.17.0",
			CveID:            "CVE-2023-44487",
			Severity:         "high",
			Description:      "HTTP/2 rapid reset",
			Ecosystem:        "go",
		}})
		want := domain.DependencyVulnerability{
			Manifest:         "go.mod",
			PackageName:      "golang.org/x/net",
			InstalledVersion: "v0.10.0",
			FixedVersion:     "v0.17.0",
			CveID:            "CVE-2023-44487",
			Severity:         domain.SeverityHigh,
			Description:      "HTTP/2 rapid reset",
			Ecosystem:        "go",
		}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("dependenciesFromWire() = %+v, want [%+v]", got, want)
		}
	})

	t.Run("decodes dependencies from analysis body and ignores extra fields", func(t *testing.T) {
		var wire analysisWire
		body := `{"status":"COMPLETED","extra":1,"dependencies":[{"manifest":"package.json","packageName":"lodash","cveId":"CVE-1","severity":"critical","unexpected":true}],"items":null}`
		if err := json.Unmarshal([]byte(body), &wire); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		got := dependenciesFromWire(wire.Dependencies)
		if len(got) != 1 || got[0].Manifest != "package.json" || got[0].PackageName != "lodash" ||
			got[0].CveID != "CVE-1" || got[0].Severity != domain.SeverityCritical {
			t.Fatalf("decoded dependencies = %+v", got)
		}
	})
}
