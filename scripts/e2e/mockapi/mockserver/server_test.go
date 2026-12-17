package mockserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// testToken and testKey are synthetic values that must never appear in /_mock/requests.
const (
	testToken = "bearer-token-must-not-leak"
	testKey   = "byok-key-must-not-leak"
)

const submitBody = `{"batchIndex":2,"totalBatches":3,"files":[{"path":"a.go","content":"package a"}],` +
	`"manifests":[],"llmOverride":{"baseUrl":"https://llm.example.com","apiKey":"` + testKey + `","model":"m"}}`

func newServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	s := New()
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, s
}

func send(t *testing.T, ts *httptest.Server, method, path, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readJSON(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
}

func submit(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("submit status = %d, want 202", resp.StatusCode)
	}
	var acc acceptedResponse
	readJSON(t, resp, &acc)
	if !uuidPattern.MatchString(acc.AnalysisUUID) {
		t.Fatalf("uuid %q does not match pattern", acc.AnalysisUUID)
	}
	return acc.AnalysisUUID
}

func poll(t *testing.T, ts *httptest.Server, uuid string) analysisResponse {
	t.Helper()
	resp := send(t, ts, http.MethodGet, "/v1/cli/analyses/"+uuid, testToken, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d, want 200", resp.StatusCode)
	}
	var got analysisResponse
	readJSON(t, resp, &got)
	return got
}

func TestTransitionsQueuedProcessingCompleted(t *testing.T) {
	ts, _ := newServer(t)
	uuid := submit(t, ts)

	want := []string{"QUEUED", "PROCESSING", "COMPLETED", "COMPLETED"}
	for i, status := range want {
		got := poll(t, ts, uuid)
		if got.Status != status {
			t.Fatalf("poll %d status = %q, want %q", i+1, got.Status, status)
		}
	}

	final := poll(t, ts, uuid)
	if len(final.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(final.Items))
	}
	if final.Items[0].Severity != "CRITICAL" {
		t.Errorf("first item severity = %q, want CRITICAL", final.Items[0].Severity)
	}
	if len(final.Dependencies) != 1 {
		t.Errorf("dependencies = %d, want 1", len(final.Dependencies))
	}
}

func TestRequiresBearerToken(t *testing.T) {
	ts, _ := newServer(t)

	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", "", submitBody)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("submit without token = %d, want 401", resp.StatusCode)
	}
	resp = send(t, ts, http.MethodGet, "/v1/cli/auth/status", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("auth status without token = %d, want 401", resp.StatusCode)
	}
}

func TestAuthStatusShape(t *testing.T) {
	ts, _ := newServer(t)
	resp := send(t, ts, http.MethodGet, "/v1/cli/auth/status", testToken, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got authStatusResponse
	readJSON(t, resp, &got)
	if !got.Valid || got.TenantSlug != "acme" || got.MaxPayloadChars != 500000 {
		t.Errorf("unexpected auth status: %+v", got)
	}
}

func TestMode401IsPersistentUntilReset(t *testing.T) {
	ts, _ := newServer(t)
	if resp := send(t, ts, http.MethodPost, "/_mock/control", "", `{"mode":"401"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}
	for i := 0; i < 2; i++ {
		resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, resp.StatusCode)
		}
	}
	if resp := send(t, ts, http.MethodPost, "/_mock/reset", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d", resp.StatusCode)
	}
	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("after reset status = %d, want 202", resp.StatusCode)
	}
}

func TestMode429ThenRecovers(t *testing.T) {
	ts, _ := newServer(t)
	if resp := send(t, ts, http.MethodPost, "/_mock/control", "", `{"mode":"429","times":1,"retryAfterMs":2000}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}

	first := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if first.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("first status = %d, want 429", first.StatusCode)
	}
	if got := first.Header.Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want \"2\"", got)
	}

	second := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if second.StatusCode != http.StatusAccepted {
		t.Fatalf("second status = %d, want 202", second.StatusCode)
	}
}

func TestMode422RejectsOverrideWithoutCreatingAnalysis(t *testing.T) {
	ts, s := newServer(t)
	if resp := send(t, ts, http.MethodPost, "/_mock/control", "", `{"mode":"422"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}

	resp := send(t, ts, http.MethodPost, "/v1/cli/analyses", testToken, submitBody)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", resp.StatusCode)
	}
	var body map[string]string
	readJSON(t, resp, &body)
	if body["code"] != "LLM_OVERRIDE_REJECTED" {
		t.Errorf("code = %q, want LLM_OVERRIDE_REJECTED", body["code"])
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.analyses) != 0 {
		t.Errorf("analyses = %d, want 0 after rejection", len(s.analyses))
	}
}

func TestRequestsAreSanitized(t *testing.T) {
	ts, _ := newServer(t)
	submit(t, ts)

	resp := send(t, ts, http.MethodGet, "/_mock/requests", "", "")
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	raw := string(body)
	for _, secret := range []string{testToken, testKey, "Authorization", "package a"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("/_mock/requests leaked %q: %s", secret, raw)
		}
	}

	var entries []RequestLog
	if err := json.Unmarshal(body, &entries); err != nil {
		t.Fatalf("decode requests: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.BatchIndex != 2 || got.FilesCount != 1 || !got.LLMOverridePresent || !got.AuthorizationPresent {
		t.Errorf("unexpected metadata: %+v", got)
	}
}

func TestRejectsInvalidAndUnknownUUIDs(t *testing.T) {
	ts, _ := newServer(t)

	resp := send(t, ts, http.MethodGet, "/v1/cli/analyses/bad%20uuid", testToken, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid uuid status = %d, want 400", resp.StatusCode)
	}
	resp = send(t, ts, http.MethodGet, "/v1/cli/analyses/00000000-0000-4000-8000-999999999999", testToken, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown uuid status = %d, want 404", resp.StatusCode)
	}
}

func TestControlRejectsUnknownModeAndFields(t *testing.T) {
	ts, _ := newServer(t)
	for _, body := range []string{`{"mode":"500"}`, `{"mode":"ok","extra":1}`} {
		resp := send(t, ts, http.MethodPost, "/_mock/control", "", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("control %s status = %d, want 400", body, resp.StatusCode)
		}
	}
}

func TestSeedCompletedIsCompletedOnFirstPoll(t *testing.T) {
	ts, s := newServer(t)
	const uuid = "22222222-2222-4222-8222-222222222222"
	if err := s.SeedCompleted(uuid); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if got := poll(t, ts, uuid); got.Status != "COMPLETED" {
		t.Fatalf("status = %q, want COMPLETED", got.Status)
	}
	if err := s.SeedCompleted("bad uuid"); err == nil {
		t.Fatal("seed with invalid uuid succeeded")
	}
}
