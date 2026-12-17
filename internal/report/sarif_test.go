package report

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// sarifDoc is a schema-lite view of a SARIF log, decoded independently of the
// production structs so the test checks the emitted JSON shape itself.
type sarifDoc struct {
	Schema  string `json:"$schema"`
	Version string `json:"version"`
	Runs    []struct {
		Tool struct {
			Driver struct {
				Name           string `json:"name"`
				Version        string `json:"version"`
				InformationURI string `json:"informationUri"`
				Rules          []struct {
					ID string `json:"id"`
				} `json:"rules"`
			} `json:"driver"`
		} `json:"tool"`
		Results []sarifResultDoc `json:"results"`
	} `json:"runs"`
}

type sarifResultDoc struct {
	RuleID  string `json:"ruleId"`
	Level   string `json:"level"`
	Message struct {
		Text string `json:"text"`
	} `json:"message"`
	Locations []struct {
		PhysicalLocation struct {
			ArtifactLocation struct {
				URI string `json:"uri"`
			} `json:"artifactLocation"`
			Region *struct {
				StartLine int `json:"startLine"`
				EndLine   int `json:"endLine"`
			} `json:"region"`
		} `json:"physicalLocation"`
	} `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints"`
}

func renderSARIF(t *testing.T, report domain.ConsolidatedReport) ([]byte, sarifDoc) {
	t.Helper()
	r, err := NewRenderer(FormatSARIF, fixedOptions())
	if err != nil {
		t.Fatalf("NewRenderer error: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, report); err != nil {
		t.Fatalf("Render error: %v", err)
	}
	var doc sarifDoc
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	return buf.Bytes(), doc
}

func TestSARIFValidation(t *testing.T) {
	_, doc := renderSARIF(t, fixtureReport(t))

	if doc.Schema != sarifSchema {
		t.Errorf("$schema = %q, want %q", doc.Schema, sarifSchema)
	}
	if doc.Version != "2.1.0" {
		t.Errorf("version = %q, want 2.1.0", doc.Version)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(doc.Runs))
	}

	run := doc.Runs[0]
	driver := run.Tool.Driver
	if driver.Name != "Red Alert Bot" {
		t.Errorf("driver.name = %q", driver.Name)
	}
	if driver.Version != "1.2.3" {
		t.Errorf("driver.version = %q, want 1.2.3", driver.Version)
	}
	if driver.InformationURI != "https://redalertbot.ai" {
		t.Errorf("driver.informationUri = %q", driver.InformationURI)
	}

	// Rules are deduplicated by category and include the SCA rule.
	ruleIDs := make(map[string]bool, len(driver.Rules))
	for _, rule := range driver.Rules {
		if ruleIDs[rule.ID] {
			t.Errorf("rule %q is duplicated", rule.ID)
		}
		ruleIDs[rule.ID] = true
	}
	for _, id := range []string{"CWE-89", "OWASP-A05", "CWE-502", sarifUncategorizedRuleID, sarifDependencyRuleID} {
		if !ruleIDs[id] {
			t.Errorf("rule %q missing from driver.rules", id)
		}
	}

	// 4 consolidated findings (one duplicate merged) + 1 consolidated SCA dependency.
	if len(run.Results) != 5 {
		t.Fatalf("results = %d, want 5", len(run.Results))
	}

	for i, res := range run.Results {
		if !ruleIDs[res.RuleID] {
			t.Errorf("result %d references unknown rule %q", i, res.RuleID)
		}
		switch res.Level {
		case "error", "warning", "note":
		default:
			t.Errorf("result %d has invalid level %q", i, res.Level)
		}
		if res.Message.Text == "" {
			t.Errorf("result %d has empty message.text", i)
		}
		if len(res.Locations) != 1 {
			t.Fatalf("result %d has %d locations, want 1", i, len(res.Locations))
		}
	}
}

func TestSARIFLevelMapping(t *testing.T) {
	cases := map[domain.Severity]string{
		domain.SeverityCritical: "error",
		domain.SeverityHigh:     "error",
		domain.SeverityMedium:   "warning",
		domain.SeverityLow:      "note",
		domain.SeverityNone:     "note",
	}
	for sev, want := range cases {
		if got := sarifLevel(sev); got != want {
			t.Errorf("sarifLevel(%s) = %q, want %q", sev, got, want)
		}
	}
}

func TestSARIFRegionAndFingerprints(t *testing.T) {
	_, doc := renderSARIF(t, fixtureReport(t))

	byURI := make(map[string]sarifResultDoc)
	for _, res := range doc.Runs[0].Results {
		byURI[res.Locations[0].PhysicalLocation.ArtifactLocation.URI+"|"+res.RuleID] = res
	}

	// StartLine == 0: region must be omitted entirely.
	cfg, ok := byURI["config/app.yaml|OWASP-A05"]
	if !ok {
		t.Fatal("config finding missing")
	}
	if cfg.Locations[0].PhysicalLocation.Region != nil {
		t.Error("region must be omitted when startLine is 0")
	}

	// endLine equal to startLine: only startLine is emitted.
	log := byURI["app/log.py|"+sarifUncategorizedRuleID]
	if log.Locations[0].PhysicalLocation.Region == nil {
		t.Fatal("region missing for finding with startLine 5")
	}
	if log.Locations[0].PhysicalLocation.Region.StartLine != 5 ||
		log.Locations[0].PhysicalLocation.Region.EndLine != 0 {
		t.Errorf("region = %+v, want startLine 5 and no endLine", log.Locations[0].PhysicalLocation.Region)
	}

	// endLine greater than startLine: both are emitted; uri uses forward slashes.
	sqli, ok := byURI["src/pix/PixController.java|CWE-89"]
	if !ok {
		t.Fatal("sqli finding missing")
	}
	region := sqli.Locations[0].PhysicalLocation.Region
	if region == nil || region.StartLine != 42 || region.EndLine != 48 {
		t.Errorf("region = %+v, want startLine 42 endLine 48", region)
	}
	if sqli.PartialFingerprints[sarifFingerprintKey] != "fp-sqli" {
		t.Errorf("partialFingerprints = %v, want fp-sqli", sqli.PartialFingerprints)
	}

	// Paths are emitted with forward slashes (ToSlash is a no-op on Linux).
	if _, ok := byURI["internal/win/handler.go|CWE-502"]; !ok {
		t.Error("expected uri internal/win/handler.go for CWE-502")
	}

	// SCA results point to the manifest with startLine 1 and carry a fingerprint.
	sca, ok := byURI["pom.xml|"+sarifDependencyRuleID]
	if !ok {
		t.Fatal("SCA result missing")
	}
	if sca.Locations[0].PhysicalLocation.Region == nil || sca.Locations[0].PhysicalLocation.Region.StartLine != 1 {
		t.Errorf("SCA region = %+v, want startLine 1", sca.Locations[0].PhysicalLocation.Region)
	}
	if sca.PartialFingerprints[sarifFingerprintKey] == "" {
		t.Error("SCA result has no partialFingerprints entry")
	}
}

func TestSARIFEmptyReportIsValid(t *testing.T) {
	raw, doc := renderSARIF(t, domain.ConsolidatedReport{})
	if len(doc.Runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(doc.Runs))
	}
	if doc.Runs[0].Results == nil {
		t.Errorf("results must be [], not null: %s", raw)
	}
	if doc.Runs[0].Tool.Driver.Rules == nil {
		t.Errorf("rules must be [], not null: %s", raw)
	}
}
