package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// TestJSONNeverNull verifies that every collection serializes as [] and never
// as null, both for an empty report and for a fully populated one.
func TestJSONNeverNull(t *testing.T) {
	cases := map[string]domain.ConsolidatedReport{
		"empty":     {},
		"populated": fixtureReport(t),
	}

	for name, report := range cases {
		t.Run(name, func(t *testing.T) {
			r, err := NewRenderer(FormatJSON, fixedOptions())
			if err != nil {
				t.Fatalf("NewRenderer error: %v", err)
			}
			var buf bytes.Buffer
			if err := r.Render(&buf, report); err != nil {
				t.Fatalf("Render error: %v", err)
			}
			if strings.Contains(buf.String(), "null") {
				t.Fatalf("JSON output contains null:\n%s", buf.String())
			}

			var doc map[string]any
			if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
				t.Fatalf("output is not valid JSON: %v", err)
			}

			requireArray(t, doc, "dependencies")
			requireArray(t, doc, "findings")
			requireArray(t, doc, "errors")
			requireArray(t, doc["metadata"].(map[string]any), "stacks")
			requireArray(t, doc["coverage"].(map[string]any), "skipped")
		})
	}
}

func requireArray(t *testing.T, obj map[string]any, key string) {
	t.Helper()
	value, ok := obj[key]
	if !ok {
		t.Fatalf("key %q is missing", key)
	}
	if _, ok := value.([]any); !ok {
		t.Fatalf("key %q is %T, want array", key, value)
	}
}

func TestJSONContractShape(t *testing.T) {
	r, err := NewRenderer(FormatJSON, fixedOptions())
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, fixtureReport(t)); err != nil {
		t.Fatalf("Render error: %v", err)
	}

	var doc struct {
		SchemaVersion string `json:"schemaVersion"`
		GeneratedAt   string `json:"generatedAt"`
		Metadata      struct {
			Scope      string   `json:"scope"`
			Branch     string   `json:"branch"`
			CommitSHA  string   `json:"commitSha"`
			Stacks     []string `json:"stacks"`
			DurationMs int64    `json:"durationMs"`
		} `json:"metadata"`
		Summary struct {
			Critical        int    `json:"critical"`
			High            int    `json:"high"`
			Medium          int    `json:"medium"`
			Low             int    `json:"low"`
			Total           int    `json:"total"`
			HighestSeverity string `json:"highestSeverity"`
		} `json:"summary"`
		Dependencies []struct {
			CveID string `json:"cveId"`
		} `json:"dependencies"`
		Findings []struct {
			Fingerprint string `json:"fingerprint"`
			Occurrences int    `json:"occurrences"`
		} `json:"findings"`
		Coverage struct {
			FilesScanned     int `json:"filesScanned"`
			ManifestsScanned int `json:"manifestsScanned"`
			BatchesTotal     int `json:"batchesTotal"`
			BatchesCompleted int `json:"batchesCompleted"`
			BatchesFailed    int `json:"batchesFailed"`
			BatchesExecuted  int `json:"batchesExecuted"`
			Skipped          []struct {
				Path   string `json:"path"`
				Reason string `json:"reason"`
			} `json:"skipped"`
		} `json:"coverage"`
		Errors []struct {
			BatchIndex   int    `json:"batchIndex"`
			AnalysisUUID string `json:"analysisUuid"`
			Code         string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc.SchemaVersion != "1.0" {
		t.Errorf("schemaVersion = %q, want 1.0", doc.SchemaVersion)
	}
	if doc.GeneratedAt != "2026-12-08T20:30:00Z" {
		t.Errorf("generatedAt = %q, want UTC RFC3339 2026-12-08T20:30:00Z", doc.GeneratedAt)
	}
	if doc.Metadata.Scope != "full" || doc.Metadata.Branch != "main" || doc.Metadata.CommitSHA != "abc1234" {
		t.Errorf("metadata mismatch: %+v", doc.Metadata)
	}
	if doc.Metadata.DurationMs != 1500 {
		t.Errorf("durationMs = %d, want 1500", doc.Metadata.DurationMs)
	}
	if doc.Summary.Total != 5 || doc.Summary.Critical != 1 || doc.Summary.High != 2 ||
		doc.Summary.Medium != 1 || doc.Summary.Low != 1 {
		t.Errorf("summary counts mismatch: %+v", doc.Summary)
	}
	if doc.Summary.HighestSeverity != "CRITICAL" {
		t.Errorf("highestSeverity = %q, want CRITICAL", doc.Summary.HighestSeverity)
	}
	if len(doc.Dependencies) != 1 {
		t.Errorf("dependencies = %d, want 1 after dedup", len(doc.Dependencies))
	}
	if len(doc.Findings) != 4 {
		t.Errorf("findings = %d, want 4 after dedup", len(doc.Findings))
	}
	if doc.Coverage.FilesScanned != 12 || doc.Coverage.ManifestsScanned != 1 ||
		doc.Coverage.BatchesTotal != 3 || doc.Coverage.BatchesCompleted != 2 ||
		doc.Coverage.BatchesFailed != 1 || doc.Coverage.BatchesExecuted != 2 {
		t.Errorf("coverage mismatch: %+v", doc.Coverage)
	}
	if len(doc.Coverage.Skipped) != 1 || doc.Coverage.Skipped[0].Reason != "oversized" {
		t.Errorf("skipped mismatch: %+v", doc.Coverage.Skipped)
	}
	if len(doc.Errors) != 1 || doc.Errors[0].Code != "TIMEOUT" || doc.Errors[0].AnalysisUUID != "uuid-2" {
		t.Errorf("errors mismatch: %+v", doc.Errors)
	}
}
