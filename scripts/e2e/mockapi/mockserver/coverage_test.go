package mockserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// completeAnalysis polls a seeded analysis (with a bearer token) until
// COMPLETED and returns the raw body of the final poll.
func completeAnalysis(t *testing.T, ts *httptest.Server, path string) []byte {
	t.Helper()
	var body []byte
	for i := 0; i < completedAfterPolls+1; i++ {
		resp := send(t, ts, http.MethodGet, path, testToken, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("poll status = %d, want 200", resp.StatusCode)
		}
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		body = b
	}
	return body
}

func TestCompletedMavenAnalysisCarriesCoverageAndSCAFields(t *testing.T) {
	ts, s := newServer(t)
	const uuid = "33333333-3333-4333-8333-333333333333"
	if err := s.SeedCompleted(uuid); err != nil {
		t.Fatalf("seed: %v", err)
	}
	raw := completeAnalysis(t, ts, "/v1/cli/analyses/"+uuid)

	var got struct {
		Items []struct {
			Impact string `json:"impact"`
		} `json:"items"`
		Dependencies []struct {
			Description string `json:"description"`
			Ecosystem   string `json:"ecosystem"`
		} `json:"dependencies"`
		AnalysisCoverage struct {
			Sca struct {
				Status              string   `json:"status"`
				CoveredEcosystems   []string `json:"coveredEcosystems"`
				UncoveredEcosystems []string `json:"uncoveredEcosystems"`
			} `json:"sca"`
		} `json:"analysisCoverage"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Items) == 0 || got.Items[0].Impact == "" {
		t.Errorf("items missing impact: %+v", got.Items)
	}
	if len(got.Dependencies) != 1 || got.Dependencies[0].Ecosystem != "maven" || got.Dependencies[0].Description == "" {
		t.Errorf("dependencies = %+v, want one maven entry with description", got.Dependencies)
	}
	if got.AnalysisCoverage.Sca.Status != "ok" {
		t.Errorf("sca status = %q, want ok", got.AnalysisCoverage.Sca.Status)
	}
	if len(got.AnalysisCoverage.Sca.CoveredEcosystems) != 1 || got.AnalysisCoverage.Sca.CoveredEcosystems[0] != "maven" {
		t.Errorf("covered = %v, want [maven]", got.AnalysisCoverage.Sca.CoveredEcosystems)
	}
}

func TestGoUncoveredVariantHasNoDependenciesAndUncoveredGo(t *testing.T) {
	ts, s := newServer(t)
	const uuid = "44444444-4444-4444-8444-444444444444"
	if err := s.SeedCompletedGoUncovered(uuid); err != nil {
		t.Fatalf("seed: %v", err)
	}
	raw := completeAnalysis(t, ts, "/v1/cli/analyses/"+uuid)

	var got struct {
		Dependencies     []json.RawMessage `json:"dependencies"`
		AnalysisCoverage struct {
			Sca struct {
				Status              string   `json:"status"`
				UncoveredEcosystems []string `json:"uncoveredEcosystems"`
			} `json:"sca"`
		} `json:"analysisCoverage"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Dependencies) != 0 {
		t.Errorf("dependencies = %d, want 0", len(got.Dependencies))
	}
	if got.AnalysisCoverage.Sca.Status != "ok" {
		t.Errorf("sca status = %q, want ok", got.AnalysisCoverage.Sca.Status)
	}
	if len(got.AnalysisCoverage.Sca.UncoveredEcosystems) != 1 || got.AnalysisCoverage.Sca.UncoveredEcosystems[0] != "go" {
		t.Errorf("uncovered = %v, want [go]", got.AnalysisCoverage.Sca.UncoveredEcosystems)
	}
}

func TestMode429CarriesHeadersAndJSONBody(t *testing.T) {
	ts, _ := newServer(t)
	if resp := send(t, ts, http.MethodPost, "/_mock/control", "", `{"mode":"429","times":1,"retryAfterMs":3000}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}
	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp.StatusCode)
	}
	for _, h := range []string{"Retry-After", "X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing header %s", h)
		}
	}
	var body rateLimitResponse
	readJSON(t, resp, &body)
	if body.Code != "RATE_LIMITED" || body.RetryAfterSeconds != 3 || body.TraceID == "" || body.Message == "" {
		t.Errorf("unexpected 429 body: %+v", body)
	}
}

func TestMode429QuotaIsTerminalWithQuotaCode(t *testing.T) {
	ts, s := newServer(t)
	if resp := send(t, ts, http.MethodPost, "/_mock/control", "", `{"mode":"429quota","times":1}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}
	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") != "" {
		t.Errorf("quota response must not carry Retry-After")
	}
	var body rateLimitResponse
	readJSON(t, resp, &body)
	if body.Code != quotaExceededCode {
		t.Errorf("code = %q, want %s", body.Code, quotaExceededCode)
	}
	s.mu.Lock()
	n := len(s.analyses)
	s.mu.Unlock()
	if n != 0 {
		t.Errorf("analyses = %d, want 0 after quota rejection", n)
	}
	// The quota is terminal per submission but the next submission succeeds once the arm is spent.
	if next := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody); next.StatusCode != http.StatusAccepted {
		t.Fatalf("after spent arm status = %d, want 202", next.StatusCode)
	}
}

func TestArmRejectsUnknownQuotaLikeModeAndSanitizedLog(t *testing.T) {
	s := New()
	if err := s.Arm("429quota", 1, 0); err != nil {
		t.Fatalf("arm quota: %v", err)
	}
	if err := s.Arm("429-other", 1, 0); err == nil {
		t.Fatal("arm accepted unknown mode")
	}
	ts, _ := newServer(t)
	submit(t, ts)
	resp := send(t, ts, http.MethodGet, "/_mock/requests", "", "")
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), testKey) || strings.Contains(string(body), "Retry-After") {
		t.Fatalf("request log leaked secret or headers: %s", body)
	}
}

func TestResetRestoresSeededAnalyses(t *testing.T) {
	ts, s := newServer(t)
	const uuid = "55555555-5555-4555-8555-555555555555"
	if err := s.SeedCompletedGoUncovered(uuid); err != nil {
		t.Fatalf("seed: %v", err)
	}
	submit(t, ts)
	if resp := send(t, ts, http.MethodPost, "/_mock/reset", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d", resp.StatusCode)
	}
	if resp := send(t, ts, http.MethodGet, "/v1/cli/analyses/"+uuid, testToken, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("seeded analysis after reset = %d, want 200", resp.StatusCode)
	}
}

func TestNewSeededServesBothCompletedAnalyses(t *testing.T) {
	srv, err := NewSeeded()
	if err != nil {
		t.Fatalf("NewSeeded: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	maven := string(completeAnalysis(t, ts, "/v1/cli/analyses/"+SeededAnalysisUUID))
	if !strings.Contains(maven, `"status":"COMPLETED"`) {
		t.Fatalf("seeded maven analysis is not COMPLETED: %s", maven)
	}
	if !strings.Contains(maven, `"ecosystem":"maven"`) {
		t.Fatalf("seeded maven analysis lacks maven ecosystem: %s", maven)
	}

	goRaw := string(completeAnalysis(t, ts, "/v1/cli/analyses/"+SeededGoUncoveredUUID))
	if !strings.Contains(goRaw, `"status":"COMPLETED"`) {
		t.Fatalf("seeded go analysis is not COMPLETED: %s", goRaw)
	}
	if strings.Contains(goRaw, `"packageName"`) {
		t.Fatalf("seeded go analysis must have no dependencies: %s", goRaw)
	}
	if !strings.Contains(goRaw, `"uncoveredEcosystems":["go"]`) {
		t.Fatalf("seeded go analysis must report go as uncovered: %s", goRaw)
	}
}
