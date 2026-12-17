package mockserver

// finding mirrors the AnalysisFindingResponse DTO consumed by the CLI.
// Fixtures carry rule identifiers and titles only, never source code.
type finding struct {
	Fingerprint    string `json:"fingerprint"`
	Severity       string `json:"severity"`
	FilePath       string `json:"filePath"`
	StartLine      int    `json:"startLine"`
	EndLine        int    `json:"endLine"`
	RuleID         string `json:"ruleId"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	Recommendation string `json:"recommendation"`
	Status         string `json:"status"`
}

// dependency mirrors the AnalysisResponse.dependencies SCA entries.
type dependency struct {
	Manifest         string `json:"manifest"`
	PackageName      string `json:"packageName"`
	InstalledVersion string `json:"installedVersion"`
	FixedVersion     string `json:"fixedVersion"`
	CveID            string `json:"cveId"`
	Severity         string `json:"severity"`
	Summary          string `json:"summary"`
}

// fixtureFindings returns one finding per severity. The CRITICAL finding is the
// deterministic target of the --fail-on scenario.
func fixtureFindings() []finding {
	return []finding{
		{
			Fingerprint:    "fp-critical-0001",
			Severity:       "CRITICAL",
			FilePath:       "src/A.java",
			StartLine:      3,
			EndLine:        5,
			RuleID:         "R1",
			Title:          "Hardcoded credential",
			Description:    "Fixture finding for E2E scenarios.",
			Recommendation: "Move the secret to a secret manager.",
			Status:         "OPEN",
		},
		{
			Fingerprint:    "fp-high-0002",
			Severity:       "HIGH",
			FilePath:       "src/B.java",
			StartLine:      10,
			EndLine:        12,
			RuleID:         "R2",
			Title:          "Unvalidated input",
			Description:    "Fixture finding for E2E scenarios.",
			Recommendation: "Validate input before use.",
			Status:         "OPEN",
		},
		{
			Fingerprint:    "fp-low-0003",
			Severity:       "LOW",
			FilePath:       "src/C.java",
			StartLine:      7,
			EndLine:        7,
			RuleID:         "R3",
			Title:          "Verbose error message",
			Description:    "Fixture finding for E2E scenarios.",
			Recommendation: "Return a generic error message.",
			Status:         "OPEN",
		},
	}
}

// fixtureDependencies returns one SCA finding for pom.xml.
func fixtureDependencies() []dependency {
	return []dependency{
		{
			Manifest:         "pom.xml",
			PackageName:      "x",
			InstalledVersion: "1.0.0",
			FixedVersion:     "1.0.1",
			CveID:            "CVE-0000-0001",
			Severity:         "CRITICAL",
			Summary:          "Fixture advisory for E2E scenarios.",
		},
	}
}
