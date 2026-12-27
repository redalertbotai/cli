package domain

import (
	"context"
	"testing"
	"time"
)

func TestRawAnalysisResultZeroValueIsEmpty(t *testing.T) {
	var r RawAnalysisResult
	if len(r.Findings) != 0 || len(r.Dependencies) != 0 || len(r.Errors) != 0 {
		t.Fatalf("zero RawAnalysisResult should have no findings, dependencies or errors: %+v", r)
	}
	if r.Coverage.TotalBatches != 0 || r.Coverage.CompletedBatches != 0 || len(r.Coverage.Skipped) != 0 {
		t.Fatalf("zero Coverage should be empty: %+v", r.Coverage)
	}
}

func TestBatchResultCarriesFindingsAndDependencies(t *testing.T) {
	br := BatchResult{
		BatchIndex:   2,
		AnalysisUUID: "uuid-2",
		Status:       "COMPLETED",
		Duration:     1200 * time.Millisecond,
		Findings: []Finding{{
			Fingerprint: "fp-1",
			Severity:    SeverityHigh,
			File:        "src/A.java",
			StartLine:   10,
			EndLine:     12,
		}},
		Dependencies: []DependencyVulnerability{{
			Manifest:    "pom.xml",
			PackageName: "log4j",
			CveID:       "CVE-2021-44228",
			Severity:    SeverityCritical,
		}},
	}
	if br.Findings[0].Severity.String() != "HIGH" {
		t.Fatalf("finding severity = %s, want HIGH", br.Findings[0].Severity)
	}
	if br.Dependencies[0].Severity != SeverityCritical {
		t.Fatalf("dependency severity = %v, want critical", br.Dependencies[0].Severity)
	}
	if br.Duration != 1200*time.Millisecond {
		t.Fatalf("duration = %v", br.Duration)
	}
}

func TestSubmissionAckAndAuthStatusFields(t *testing.T) {
	ack := SubmissionAck{AnalysisUUID: "u", Status: "QUEUED", StatusURL: "/v1/cli/analyses/u", Replayed: true, PollAfter: 2 * time.Second}
	if ack.PollAfter != 2*time.Second || !ack.Replayed {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	st := AuthStatus{Valid: true, TenantSlug: "acme", Plan: "pro", QuotaRemaining: 42, QuotaKnown: true, MaxPayloadChars: 500000}
	if st.QuotaRemaining != 42 || !st.QuotaKnown || st.MaxPayloadChars != 500000 {
		t.Fatalf("unexpected auth status: %+v", st)
	}
}

// fakeGit satisfies GitClient so the interface contract is checked at compile time.
type fakeGit struct{}

func (fakeGit) ChangedFiles(context.Context, string, GitOpts) ([]string, error) { return nil, nil }
func (fakeGit) CurrentBranch(context.Context, string) string                    { return "" }
func (fakeGit) HeadSHA(context.Context, string) string                          { return "" }
func (fakeGit) WorktreeStatus(context.Context, string) WorktreeStatus {
	return WorktreeStatus{State: WorktreeUnknown, Files: []string{}}
}

var _ GitClient = fakeGit{}

// fakeSleeper satisfies Sleeper and honours cancellation.
type fakeSleeper struct{}

func (fakeSleeper) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

var _ Sleeper = fakeSleeper{}

func TestSleeperReturnsContextErrorWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (fakeSleeper{}).Sleep(ctx, time.Second); err != context.Canceled {
		t.Fatalf("Sleep on cancelled ctx = %v, want context.Canceled", err)
	}
}

func TestGitClientBestEffortMetadataReturnsEmptyStrings(t *testing.T) {
	var g GitClient = fakeGit{}
	if g.CurrentBranch(context.Background(), t.TempDir()) != "" || g.HeadSHA(context.Background(), t.TempDir()) != "" {
		t.Fatal("best-effort metadata should be empty for a non-repository fake")
	}
}

func TestAnalysisCoverageFieldsAreCarriedByResults(t *testing.T) {
	cov := &AnalysisCoverage{Sca: ScaCoverage{Status: ScaStatusOK, UncoveredEcosystems: []string{"go"}}}
	br := BatchResult{BatchIndex: 1, AnalysisCoverage: cov}
	raw := RawAnalysisResult{AnalysisCoverage: cov}
	if br.AnalysisCoverage != cov || raw.AnalysisCoverage != cov {
		t.Fatal("coverage pointers must be carried by BatchResult and RawAnalysisResult")
	}
}

func TestDependencyVulnerabilityCarriesDescriptionAndEcosystem(t *testing.T) {
	d := DependencyVulnerability{Description: "remote code execution", Ecosystem: "maven"}
	if d.Description == "" || d.Ecosystem != "maven" {
		t.Fatalf("unexpected dependency: %+v", d)
	}
}

func TestCoverageNotEvaluatedZeroValueIsEmpty(t *testing.T) {
	var c Coverage
	if len(c.NotEvaluated) != 0 {
		t.Fatalf("zero Coverage.NotEvaluated = %v, want empty", c.NotEvaluated)
	}
}

func TestCoverageZeroValues(t *testing.T) {
	var c Coverage
	if c.FilesScanned != 0 || c.FilesInScope != 0 || c.FilesAnalyzed != 0 || c.ContextFiles != 0 {
		t.Fatalf("zero Coverage counters must be 0: %+v", c)
	}
	if c.FailedBatchFiles != nil || c.ContextOmitted != nil {
		t.Fatalf("zero Coverage slices must be nil: %+v", c)
	}
}

func TestBatchFailureStageAndRetryable(t *testing.T) {
	var legacy BatchFailure
	if legacy.Stage != "" || legacy.Retryable {
		t.Fatalf("legacy BatchFailure must have empty stage and not retryable: %+v", legacy)
	}
	f := BatchFailure{Stage: "submit", Retryable: true}
	if f.Stage != "submit" || !f.Retryable {
		t.Fatalf("stage/retryable not kept: %+v", f)
	}
}
