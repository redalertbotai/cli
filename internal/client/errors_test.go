package client

import (
	"errors"
	"net/http"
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
	got, err := findingsFromWire(items)
	if err != nil {
		t.Fatalf("findingsFromWire() error = %v", err)
	}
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

func TestFindingsFromWireRejectsUnknownSeverity(t *testing.T) {
	_, err := findingsFromWire([]analysisFindingWire{{Fingerprint: "fp-2", Severity: "catastrophic"}})
	if err == nil {
		t.Fatal("expected error for unknown severity")
	}
}
