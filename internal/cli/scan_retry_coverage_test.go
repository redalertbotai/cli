package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// retryCoverageServer serves three analyses keyed by batchIndex. Batch 2 answers
// its first submission with 429 RATE_LIMITED (retried once, then accepted when
// rateLimitOnce is set, otherwise rejected every time with a quota error when
// quotaTerminal is set). Batches 1 and 3 complete. The poll endpoint returns
// COMPLETED for accepted UUIDs. Only httptest is used; no real network access.
func retryCoverageServer(t *testing.T, batch2 string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	batch2Posts := 0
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
			if req.BatchIndex == 2 {
				mu.Lock()
				batch2Posts++
				n := batch2Posts
				mu.Unlock()
				switch batch2 {
				case "rate-once":
					if n == 1 {
						w.Header().Set("Retry-After", "0")
						w.WriteHeader(http.StatusTooManyRequests)
						_, _ = io.WriteString(w, `{"code":"RATE_LIMITED","message":"slow down","retryAfterSeconds":1}`)
						return
					}
				case "quota":
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"code":"PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION","message":"quota"}`)
					return
				}
			}
			uuid := fmt.Sprintf("r-%d-%d", req.BatchIndex, time.Now().UnixNano())
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"QUEUED","statusUrl":"/v1/cli/analyses/%s","replayed":false,"pollAfterMs":1}`, uuid, uuid)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/cli/analyses/"):
			uuid := strings.TrimPrefix(r.URL.Path, "/v1/cli/analyses/")
			_, _ = fmt.Fprintf(w, `{"analysisUuid":%q,"status":"COMPLETED","resultAvailable":true,"durationMs":5,"items":[%s],"dependencies":[]}`,
				uuid, findingJSON("LOW", "fp-"+uuid))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// coverageJSON decodes only the coverage block of a JSON report.
type coverageJSON struct {
	FilesInScope     int      `json:"filesInScope"`
	FilesAnalyzed    int      `json:"filesAnalyzed"`
	FilesScanned     int      `json:"filesScanned"`
	BatchesTotal     int      `json:"batchesTotal"`
	BatchesCompleted int      `json:"batchesCompleted"`
	BatchesFailed    int      `json:"batchesFailed"`
	FailedBatchFiles []string `json:"failedBatchFiles"`
}

// TestScanRetrySuccessCountsAsCompleted verifies that a batch rejected with 429
// on its first submission and accepted on the retry is counted as completed,
// leaves no failed files and exits cleanly.
func TestScanRetrySuccessCountsAsCompleted(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := retryCoverageServer(t, "rate-once")
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget,
		"--retry-failed-batches", "1", "--max-rate-wait", "5s", "--fail-on", "none")
	if run.err != nil {
		t.Fatalf("scan failed after successful retry: %v\nstderr:\n%s", run.err, run.stderr)
	}
	var report struct {
		Coverage coverageJSON `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, run.stdout)
	}
	c := report.Coverage
	if c.BatchesCompleted != 3 || c.BatchesFailed != 0 {
		t.Errorf("batches completed/failed = %d/%d, want 3/0", c.BatchesCompleted, c.BatchesFailed)
	}
	if c.FilesAnalyzed != 3 || c.FilesScanned != c.FilesAnalyzed || c.FilesInScope != 3 {
		t.Errorf("scope/analyzed/scanned = %d/%d/%d, want 3/3/3", c.FilesInScope, c.FilesAnalyzed, c.FilesScanned)
	}
	if len(c.FailedBatchFiles) != 0 {
		t.Errorf("failedBatchFiles = %v, want empty after successful retry", c.FailedBatchFiles)
	}
}

// TestScanFinalFailureAfterRetryListsFiles verifies that a batch whose quota
// error survives the retry round is reported as a failed batch with its primary
// file listed, and that the partial exit is preserved.
func TestScanFinalFailureAfterRetryListsFiles(t *testing.T) {
	root := threeBatchWorkspace(t)
	srv := retryCoverageServer(t, "quota")
	deps := depsFor(t, srv, onlineAPIKey, false)

	run := execScanOnline(t, deps, "--path", root, "--format", "json", "--yes",
		"--concurrency", "1", "--max-payload-chars", onlineBatchBudget,
		"--retry-failed-batches", "1", "--max-rate-wait", "5s", "--fail-on", "none")
	if run.err == nil {
		t.Fatalf("partial scan succeeded, want error\nstdout:\n%s", run.stdout)
	}
	if !strings.Contains(run.err.Error(), "partial scan: 2/3 batches completed") {
		t.Errorf("error = %q, want partial scan 2/3", run.err.Error())
	}
	var report struct {
		Coverage coverageJSON `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, run.stdout)
	}
	c := report.Coverage
	if c.BatchesCompleted != 2 || c.BatchesFailed != 1 {
		t.Errorf("batches completed/failed = %d/%d, want 2/1", c.BatchesCompleted, c.BatchesFailed)
	}
	if c.FilesInScope != 3 || c.FilesAnalyzed != 2 {
		t.Errorf("scope/analyzed = %d/%d, want 3/2", c.FilesInScope, c.FilesAnalyzed)
	}
	if len(c.FailedBatchFiles) != 1 || !strings.HasSuffix(c.FailedBatchFiles[0], ".go") {
		t.Errorf("failedBatchFiles = %v, want one primary .go file", c.FailedBatchFiles)
	}
}
