package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"e2emockapi/mockserver"
)

// testToken is a synthetic credential; it must never appear in /_mock/requests.
const testToken = "test-token-must-not-leak"

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	h, err := newHandler()
	if err != nil {
		t.Fatalf("newHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func authorizedGet(t *testing.T, ts *httptest.Server, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

func TestSeededAnalysisIsCompletedWithFindingsAndSCA(t *testing.T) {
	ts := newTestServer(t)

	status, body := authorizedGet(t, ts, "/v1/cli/analyses/"+mockserver.SeededAnalysisUUID)
	if status != http.StatusOK {
		t.Fatalf("status code = %d, want 200", status)
	}

	var got struct {
		Status string `json:"status"`
		Items  []struct {
			Severity string `json:"severity"`
		} `json:"items"`
		Dependencies []struct {
			CveID string `json:"cveId"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode analysis: %v", err)
	}
	if got.Status != "COMPLETED" {
		t.Fatalf("status = %q, want COMPLETED", got.Status)
	}

	seen := map[string]bool{}
	for _, item := range got.Items {
		seen[item.Severity] = true
	}
	for _, sev := range []string{"CRITICAL", "HIGH", "LOW"} {
		if !seen[sev] {
			t.Errorf("missing %s finding in items", sev)
		}
	}
	if len(got.Dependencies) != 1 || got.Dependencies[0].CveID == "" {
		t.Errorf("dependencies = %+v, want one SCA entry with a CVE id", got.Dependencies)
	}
}

func TestRequestsLogIsSanitized(t *testing.T) {
	ts := newTestServer(t)

	authorizedGet(t, ts, "/v1/cli/auth/status")

	resp, err := ts.Client().Get(ts.URL + "/_mock/requests")
	if err != nil {
		t.Fatalf("get requests: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}

	raw := string(body)
	if strings.Contains(raw, testToken) {
		t.Fatalf("/_mock/requests leaked the bearer token: %s", raw)
	}
	if strings.Contains(raw, "Authorization") {
		t.Fatalf("/_mock/requests exposed the Authorization header name: %s", raw)
	}

	var entries []map[string]any
	if err := json.Unmarshal(body, &entries); err != nil {
		t.Fatalf("decode requests: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0]["authorizationPresent"] != true {
		t.Errorf("authorizationPresent = %v, want true", entries[0]["authorizationPresent"])
	}
}
