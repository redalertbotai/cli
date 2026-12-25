package cli

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// TestAggregateBatchResultsMergesAnalysisCoverage verifies that per-batch
// analysisCoverage blocks are merged by domain.MergeAnalysisCoverage: counters
// summed, ecosystems unioned and ordered, and a degraded SCA status winning.
func TestAggregateBatchResultsMergesAnalysisCoverage(t *testing.T) {
	results := []domain.BatchResult{
		{
			BatchIndex: 0,
			Status:     batchStatusCompleted,
			AnalysisCoverage: &domain.AnalysisCoverage{
				Knowledge: domain.KnowledgeCoverage{Enabled: true, Queries: 2, Chunks: 3},
				Sca: domain.ScaCoverage{
					Status:                domain.ScaStatusOK,
					Manifests:             1,
					DependenciesExtracted: 4,
					DependenciesQueried:   4,
					CoveredEcosystems:     []string{"maven"},
					ObservedEcosystems:    []string{"maven"},
				},
			},
		},
		{
			BatchIndex: 1,
			Status:     batchStatusCompleted,
			AnalysisCoverage: &domain.AnalysisCoverage{
				Knowledge: domain.KnowledgeCoverage{Enabled: true, Degraded: true, Queries: 1, Chunks: 5},
				Sca: domain.ScaCoverage{
					Status:              domain.ScaStatusDegraded,
					Manifests:           1,
					CoveredEcosystems:   []string{"maven"},
					ObservedEcosystems:  []string{"go", "maven"},
					UncoveredEcosystems: []string{"go"},
				},
			},
		},
	}

	raw := aggregateBatchResults(results)
	got := raw.AnalysisCoverage
	if got == nil {
		t.Fatal("AnalysisCoverage = nil, want merged block")
	}
	if got.Knowledge.Queries != 3 || got.Knowledge.Chunks != 8 {
		t.Errorf("knowledge queries/chunks = %d/%d, want 3/8", got.Knowledge.Queries, got.Knowledge.Chunks)
	}
	if !got.Knowledge.Degraded {
		t.Error("knowledge.degraded = false, want true (OR across batches)")
	}
	if got.Sca.Status != domain.ScaStatusDegraded {
		t.Errorf("sca.status = %q, want %q", got.Sca.Status, domain.ScaStatusDegraded)
	}
	if got.Sca.Manifests != 2 || got.Sca.DependenciesExtracted != 4 {
		t.Errorf("sca manifests/extracted = %d/%d, want 2/4", got.Sca.Manifests, got.Sca.DependenciesExtracted)
	}
	if want := []string{"go", "maven"}; !reflect.DeepEqual(got.Sca.ObservedEcosystems, want) {
		t.Errorf("observedEcosystems = %v, want %v", got.Sca.ObservedEcosystems, want)
	}
	if want := []string{"go"}; !reflect.DeepEqual(got.Sca.UncoveredEcosystems, want) {
		t.Errorf("uncoveredEcosystems = %v, want %v", got.Sca.UncoveredEcosystems, want)
	}
}

// TestAggregateBatchResultsNoCoverageIsNil ensures no batch reporting coverage
// (or zero batches) yields a nil AnalysisCoverage.
func TestAggregateBatchResultsNoCoverageIsNil(t *testing.T) {
	if got := aggregateBatchResults(nil).AnalysisCoverage; got != nil {
		t.Errorf("zero batches: AnalysisCoverage = %#v, want nil", got)
	}
	results := []domain.BatchResult{{Status: batchStatusCompleted}, {Status: batchStatusCompleted}}
	if got := aggregateBatchResults(results).AnalysisCoverage; got != nil {
		t.Errorf("no batch coverage: AnalysisCoverage = %#v, want nil", got)
	}
}

// TestBuildCoverageNotEvaluatedSortedAndSeparateFromSkipped verifies that
// NotEvaluated is ordered by path and never mixed into Skipped.
func TestBuildCoverageNotEvaluatedSortedAndSeparateFromSkipped(t *testing.T) {
	result := domain.ScanResult{
		NotEvaluated: []domain.SkippedFile{
			{Path: "scripts/install.sh", Reason: domain.SkipReasonNotEvaluated},
			{Path: "Dockerfile", Reason: domain.SkipReasonNotEvaluated},
			{Path: ".github/workflows/ci.yml", Reason: domain.SkipReasonNotEvaluated},
		},
		Skipped: []domain.SkippedFile{{Path: "big.bin", Reason: domain.SkipReasonOversized}},
	}
	got := buildCoverage(result, domain.BatchPlan{}, nil, nil)

	wantNotEvaluated := []domain.SkippedFile{
		{Path: ".github/workflows/ci.yml", Reason: domain.SkipReasonNotEvaluated},
		{Path: "Dockerfile", Reason: domain.SkipReasonNotEvaluated},
		{Path: "scripts/install.sh", Reason: domain.SkipReasonNotEvaluated},
	}
	if !reflect.DeepEqual(got.NotEvaluated, wantNotEvaluated) {
		t.Errorf("NotEvaluated = %+v, want %+v", got.NotEvaluated, wantNotEvaluated)
	}
	wantSkipped := []domain.SkippedFile{{Path: "big.bin", Reason: domain.SkipReasonOversized}}
	if !reflect.DeepEqual(got.Skipped, wantSkipped) {
		t.Errorf("Skipped = %+v, want %+v (must not include NotEvaluated)", got.Skipped, wantSkipped)
	}
}

// TestBuildCoverageNotEvaluatedEmptyIsNonNil keeps NotEvaluated non-nil so the
// JSON report always renders an array.
func TestBuildCoverageNotEvaluatedEmptyIsNonNil(t *testing.T) {
	got := buildCoverage(domain.ScanResult{}, domain.BatchPlan{}, nil, nil)
	if got.NotEvaluated == nil || len(got.NotEvaluated) != 0 {
		t.Fatalf("NotEvaluated = %#v, want empty non-nil slice", got.NotEvaluated)
	}
}

// TestConsolidatePreservesAnalysisCoverage validates that the merged coverage
// reaches the ConsolidatedReport through the aggregation path.
func TestConsolidatePreservesAnalysisCoverage(t *testing.T) {
	raw := aggregateBatchResults([]domain.BatchResult{{
		Status:           batchStatusCompleted,
		AnalysisCoverage: &domain.AnalysisCoverage{Knowledge: domain.KnowledgeCoverage{Enabled: true, Chunks: 7}},
	}})
	report := domain.Consolidate(raw, domain.ReportMetadata{})
	if report.AnalysisCoverage == nil || report.AnalysisCoverage.Knowledge.Chunks != 7 {
		t.Fatalf("ConsolidatedReport.AnalysisCoverage = %#v, want chunks=7", report.AnalysisCoverage)
	}
}

// coverageBatchServer serves analyses keyed by 1-based batch index: batches 1
// and 2 complete with distinct analysisCoverage blocks, and batch 3 completes
// without coverage (or fails when failThird is set). It only
// talks to httptest and never reaches the real API.
func coverageBatchServer(t *testing.T, failThird bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/cli/auth/status":
			_, _ = io.WriteString(w, onlineAuthStatusBody)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/cli/analyses":
			var body io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				body = gzipReaderOrFail(t, w, r.Body)
				if body == nil {
					return
				}
			}
			var req struct {
				BatchIndex int `json:"batchIndex"`
			}
			if err := json.NewDecoder(body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uuid := fmt.Sprintf("c-%d", req.BatchIndex)
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"/v1/cli/analyses/%s","replayed":false,"pollAfterMs":1}`, uuid, uuid)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/cli/analyses/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/cli/analyses/")
			switch uuid {
			case "c-1":
				_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[%s],"dependencies":[],"analysisCoverage":{"knowledge":{"enabled":true,"degraded":false,"queries":2,"chunks":3,"surfaceCategories":["auth"],"checklists":{"contexts":1,"stackItems":2,"stackIds":["java-spring"]}},"sca":{"status":"ok","manifests":1,"dependenciesExtracted":2,"dependenciesQueried":2,"advisoryDbIngestedAt":"2026-01-01T00:00:00Z","coveredEcosystems":["maven"],"observedEcosystems":["maven"],"uncoveredEcosystems":[]},"diagnostics":{"candidatesParsed":5,"candidatesDropped":1,"lineRangesAdjusted":0}}}`,
					uuid, findingJSON("HIGH", "fp-c0"))
			case "c-2":
				_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[%s],"dependencies":[],"analysisCoverage":{"knowledge":{"enabled":true,"degraded":true,"queries":1,"chunks":4,"surfaceCategories":["crypto","auth"],"checklists":{"contexts":2,"stackItems":1,"stackIds":["go"]}},"sca":{"status":"degraded","manifests":1,"dependenciesExtracted":1,"dependenciesQueried":1,"advisoryDbIngestedAt":"2026-02-01T00:00:00Z","coveredEcosystems":["maven"],"observedEcosystems":["go","maven"],"uncoveredEcosystems":["go"]},"diagnostics":{"candidatesParsed":3,"candidatesDropped":0,"lineRangesAdjusted":2}}}`,
					uuid, findingJSON("MEDIUM", "fp-c1"))
			case "c-3":
				if failThird {
					_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"FAILED","errorCode":"MCP_REJECTED","resultAvailable":false,"durationMs":10}`, uuid)
					return
				}
				// A third completed batch without analysisCoverage must not change the merge.
				_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":10,"items":[],"dependencies":[]}`, uuid)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// gzipReaderOrFail wraps a gzip request body, answering 400 on malformed input.
func gzipReaderOrFail(t *testing.T, w http.ResponseWriter, body io.Reader) io.Reader {
	t.Helper()
	gz, err := gzip.NewReader(body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}
	return gz
}

// TestScanOnlineAggregatesAnalysisCoverageAcrossBatches runs two completed
// batches with distinct analysisCoverage blocks and checks the JSON report
// carries the summed counters, unioned ecosystems and degraded SCA status.
func TestScanOnlineAggregatesAnalysisCoverageAcrossBatches(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := coverageBatchServer(t, false)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "critical")
	if run.err != nil {
		t.Fatalf("scan failed: %v\nstderr:\n%s", run.err, run.stderr)
	}
	var report struct {
		AnalysisCoverage *struct {
			Knowledge struct {
				Enabled           bool     `json:"enabled"`
				Degraded          bool     `json:"degraded"`
				Queries           int      `json:"queries"`
				Chunks            int      `json:"chunks"`
				SurfaceCategories []string `json:"surfaceCategories"`
			} `json:"knowledge"`
			Sca struct {
				Status              string   `json:"status"`
				Manifests           int      `json:"manifests"`
				ObservedEcosystems  []string `json:"observedEcosystems"`
				UncoveredEcosystems []string `json:"uncoveredEcosystems"`
			} `json:"sca"`
			Diagnostics struct {
				CandidatesParsed   int `json:"candidatesParsed"`
				CandidatesDropped  int `json:"candidatesDropped"`
				LineRangesAdjusted int `json:"lineRangesAdjusted"`
			} `json:"diagnostics"`
		} `json:"analysisCoverage"`
		Coverage struct {
			NotEvaluated []any `json:"notEvaluated"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, run.stdout)
	}
	got := report.AnalysisCoverage
	if got == nil {
		t.Fatalf("analysisCoverage missing from report:\n%s", run.stdout)
	}
	if got.Knowledge.Queries != 3 || got.Knowledge.Chunks != 7 {
		t.Errorf("knowledge queries/chunks = %d/%d, want 3/7", got.Knowledge.Queries, got.Knowledge.Chunks)
	}
	if !got.Knowledge.Degraded || !got.Knowledge.Enabled {
		t.Errorf("knowledge enabled/degraded = %v/%v, want true/true", got.Knowledge.Enabled, got.Knowledge.Degraded)
	}
	if want := []string{"auth", "crypto"}; !reflect.DeepEqual(got.Knowledge.SurfaceCategories, want) {
		t.Errorf("surfaceCategories = %v, want %v", got.Knowledge.SurfaceCategories, want)
	}
	if got.Sca.Status != domain.ScaStatusDegraded {
		t.Errorf("sca.status = %q, want degraded", got.Sca.Status)
	}
	if got.Sca.Manifests != 2 {
		t.Errorf("sca.manifests = %d, want 2", got.Sca.Manifests)
	}
	if want := []string{"go", "maven"}; !reflect.DeepEqual(got.Sca.ObservedEcosystems, want) {
		t.Errorf("observedEcosystems = %v, want %v", got.Sca.ObservedEcosystems, want)
	}
	if want := []string{"go"}; !reflect.DeepEqual(got.Sca.UncoveredEcosystems, want) {
		t.Errorf("uncoveredEcosystems = %v, want %v", got.Sca.UncoveredEcosystems, want)
	}
	if got.Diagnostics.CandidatesParsed != 8 || got.Diagnostics.CandidatesDropped != 1 || got.Diagnostics.LineRangesAdjusted != 2 {
		t.Errorf("diagnostics = %+v, want parsed=8 dropped=1 adjusted=2", got.Diagnostics)
	}
	if report.Coverage.NotEvaluated == nil {
		t.Error("coverage.notEvaluated is null, want []")
	}
	if strings.Contains(run.stderr, "chunks") || strings.Contains(run.stderr, onlineAPIKey) {
		t.Errorf("stderr leaked coverage content or secret:\n%s", run.stderr)
	}
}

// TestScanOnlinePartialRunAggregatesCompletedBatchesOnly checks that a failed
// batch does not contribute analysisCoverage: only completed batches are merged.
func TestScanOnlinePartialRunAggregatesCompletedBatchesOnly(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := coverageBatchServer(t, true)
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget, "--fail-on", "critical")
	if run.err == nil {
		t.Fatalf("partial scan succeeded, want error\nstdout:\n%s", run.stdout)
	}
	var report struct {
		AnalysisCoverage *struct {
			Knowledge struct {
				Queries int `json:"queries"`
			} `json:"knowledge"`
		} `json:"analysisCoverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("decode partial report: %v\n%s", err, run.stdout)
	}
	if report.AnalysisCoverage == nil {
		t.Fatalf("analysisCoverage missing for partial run:\n%s", run.stdout)
	}
	// Only c-1 (queries=2) and c-2 (queries=1) carry coverage; the failed c-3 adds nothing.
	if report.AnalysisCoverage.Knowledge.Queries != 3 {
		t.Errorf("partial queries = %d, want 3 (completed batches only)", report.AnalysisCoverage.Knowledge.Queries)
	}
}
