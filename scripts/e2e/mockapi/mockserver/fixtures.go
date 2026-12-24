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
	Impact         string `json:"impact"`
	Recommendation string `json:"recommendation"`
	Status         string `json:"status"`
}

// dependency mirrors the AnalysisResponse.dependencies SCA entries. The engine
// sends the advisory text as "description" and the package ecosystem as "ecosystem".
type dependency struct {
	Manifest         string `json:"manifest"`
	PackageName      string `json:"packageName"`
	InstalledVersion string `json:"installedVersion"`
	FixedVersion     string `json:"fixedVersion"`
	CveID            string `json:"cveId"`
	Severity         string `json:"severity"`
	Description      string `json:"description"`
	Ecosystem        string `json:"ecosystem"`
}

// coverage mirrors the analysisCoverage block (camelCase, metadata only).
type coverage struct {
	Knowledge   knowledgeCoverage   `json:"knowledge"`
	Sca         scaCoverage         `json:"sca"`
	Diagnostics diagnosticsCoverage `json:"diagnostics"`
}

type knowledgeCoverage struct {
	Enabled           bool               `json:"enabled"`
	Degraded          bool               `json:"degraded"`
	Queries           int                `json:"queries"`
	Chunks            int                `json:"chunks"`
	SurfaceCategories []string           `json:"surfaceCategories"`
	Checklists        checklistsCoverage `json:"checklists"`
}

type checklistsCoverage struct {
	Contexts   int      `json:"contexts"`
	StackItems int      `json:"stackItems"`
	StackIDs   []string `json:"stackIds"`
}

type scaCoverage struct {
	Status                string   `json:"status"`
	Manifests             int      `json:"manifests"`
	DependenciesExtracted int      `json:"dependenciesExtracted"`
	DependenciesQueried   int      `json:"dependenciesQueried"`
	AdvisoryDbIngestedAt  string   `json:"advisoryDbIngestedAt"`
	CoveredEcosystems     []string `json:"coveredEcosystems"`
	ObservedEcosystems    []string `json:"observedEcosystems"`
	UncoveredEcosystems   []string `json:"uncoveredEcosystems"`
}

type diagnosticsCoverage struct {
	CandidatesParsed   int `json:"candidatesParsed"`
	CandidatesDropped  int `json:"candidatesDropped"`
	LineRangesAdjusted int `json:"lineRangesAdjusted"`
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
			Impact:         "An attacker with repository read access can reuse the credential.",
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
			Impact:         "Crafted input can reach a sensitive sink.",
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
			Impact:         "Internal details may aid reconnaissance.",
			Recommendation: "Return a generic error message.",
			Status:         "OPEN",
		},
	}
}

// fixtureDependencies returns one SCA finding for pom.xml (Maven is covered).
func fixtureDependencies() []dependency {
	return []dependency{
		{
			Manifest:         "pom.xml",
			PackageName:      "x",
			InstalledVersion: "1.0.0",
			FixedVersion:     "1.0.1",
			CveID:            "CVE-0000-0001",
			Severity:         "CRITICAL",
			Description:      "Fixture advisory for E2E scenarios.",
			Ecosystem:        "maven",
		},
	}
}

// fixtureCoverage reports the engine coverage for the Maven fixture: SCA is
// covered for maven and fully evaluated.
func fixtureCoverage() coverage {
	return coverage{
		Knowledge: knowledgeCoverage{
			Enabled:           true,
			Degraded:          false,
			Queries:           4,
			Chunks:            12,
			SurfaceCategories: []string{"auth", "input"},
			Checklists:        checklistsCoverage{Contexts: 2, StackItems: 6, StackIDs: []string{"java-spring"}},
		},
		Sca: scaCoverage{
			Status:                "ok",
			Manifests:             1,
			DependenciesExtracted: 1,
			DependenciesQueried:   1,
			AdvisoryDbIngestedAt:  "2026-12-01T00:00:00Z",
			CoveredEcosystems:     []string{"maven"},
			ObservedEcosystems:    []string{"maven"},
			UncoveredEcosystems:   []string{},
		},
		Diagnostics: diagnosticsCoverage{CandidatesParsed: 3, CandidatesDropped: 1, LineRangesAdjusted: 0},
	}
}

// fixtureGoUncoveredCoverage reports SCA status ok for a Go module whose
// ecosystem has no advisory coverage: no dependencies, uncovered "go".
func fixtureGoUncoveredCoverage() coverage {
	c := fixtureCoverage()
	c.Sca.Manifests = 1
	c.Sca.DependenciesExtracted = 0
	c.Sca.DependenciesQueried = 0
	c.Sca.CoveredEcosystems = []string{}
	c.Sca.ObservedEcosystems = []string{"go"}
	c.Sca.UncoveredEcosystems = []string{"go"}
	c.Diagnostics = diagnosticsCoverage{CandidatesParsed: 2, CandidatesDropped: 0, LineRangesAdjusted: 1}
	return c
}
