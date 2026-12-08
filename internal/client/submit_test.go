package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

const testAPIKey = "test-api-key-value"

// newSubmitTestClient returns a Client wired to srv through its own HTTP client.
// srv is an httptest server on loopback, so the endpoint policy accepts http://.
func newSubmitTestClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	return New(mustURL(t, srv.URL), testAPIKey, "red-alert-bot-cli-test", Options{HTTPDoer: srv.Client()})
}

func testBatch() domain.AnalysisBatch {
	return domain.AnalysisBatch{
		Index: 1,
		Total: 1,
		Files: []domain.BatchFile{{
			Path:     "src/A.java",
			Language: "java",
			Role:     domain.RoleEntrypoint,
			Content:  []byte("class A {}"),
		}},
		Manifests: []domain.ManifestFile{{
			Path:      "pom.xml",
			Ecosystem: "maven",
			Content:   []byte("<project/>"),
		}},
	}
}

func testMeta() RequestMeta {
	return RequestMeta{
		ClientVersion:  "1.0.0",
		ScanMode:       "full",
		Branch:         "main",
		CommitSHA:      "abc123",
		DetectedStacks: []string{"java-spring"},
	}
}

// writeAccepted answers 202 with the given raw pollAfterMs JSON value ("" omits the field).
func writeAccepted(w http.ResponseWriter, pollAfterRaw string) {
	extra := ""
	if pollAfterRaw != "" {
		extra = `,"pollAfterMs":` + pollAfterRaw
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, `{"analysisUuid":"u-1","status":"QUEUED","statusUrl":"/v1/cli/analyses/u-1","replayed":false`+extra+`}`)
}

func TestSubmitAcceptedReturnsAckAndSendsContract(t *testing.T) {
	var seen map[string]any
	var gotAuth, gotRequestID, gotMethod, gotPath, gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotRequestID = r.Header.Get("X-Request-Id")
		gotCT = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		writeAccepted(w, "1500")
	}))
	defer srv.Close()

	ack, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/cli/analyses" {
		t.Fatalf("request = %s %s, want POST /v1/cli/analyses", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+testAPIKey {
		t.Fatalf("Authorization header not set as Bearer token")
	}
	if gotRequestID == "" || gotCT != "application/json" {
		t.Fatalf("missing X-Request-Id or Content-Type: id=%q ct=%q", gotRequestID, gotCT)
	}

	wantTop := map[string]any{
		"clientVersion": "1.0.0", "scanMode": "full", "branch": "main", "commitSha": "abc123",
		"batchIndex": float64(1), "totalBatches": float64(1),
	}
	for k, v := range wantTop {
		if seen[k] != v {
			t.Errorf("body[%q] = %v, want %v", k, seen[k], v)
		}
	}
	if _, ok := seen["llmOverride"]; ok {
		t.Error("llmOverride present without BYOK settings")
	}
	files := seen["files"].([]any)
	file := files[0].(map[string]any)
	if file["content"] != "class A {}" || file["role"] != "entrypoint" || file["language"] != "java" {
		t.Errorf("file wire = %v", file)
	}
	manifests := seen["manifests"].([]any)
	manifest := manifests[0].(map[string]any)
	if manifest["ecosystem"] != "maven" || manifest["content"] != "<project/>" {
		t.Errorf("manifest wire = %v", manifest)
	}

	if ack.AnalysisUUID != "u-1" || ack.StatusURL != "/v1/cli/analyses/u-1" || ack.Status != "QUEUED" {
		t.Errorf("ack = %+v", ack)
	}
	if ack.PollAfter != 1500*time.Millisecond {
		t.Errorf("PollAfter = %v, want 1.5s", ack.PollAfter)
	}
}

func TestSubmitPollAfterFallbacks(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"absent falls back to 2s", "", 2 * time.Second},
		{"zero falls back to 2s", "0", 2 * time.Second},
		{"negative falls back to 2s", "-5", 2 * time.Second},
		{"string is invalid, falls back to 2s", `"soon"`, 2 * time.Second},
		{"null falls back to 2s", "null", 2 * time.Second},
		{"below floor is raised to 500ms", "100", 500 * time.Millisecond},
		{"valid value is used", "4000", 4 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeAccepted(w, tt.raw)
			}))
			defer srv.Close()
			ack, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
			if err != nil {
				t.Fatalf("Submit() error = %v", err)
			}
			if ack.PollAfter != tt.want {
				t.Fatalf("PollAfter = %v, want %v", ack.PollAfter, tt.want)
			}
		})
	}
}

func TestSubmitAcceptedWithoutUUIDIsTerminal(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"status":"QUEUED"}`)
	}))
	defer srv.Close()
	_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
	if err == nil {
		t.Fatal("expected error for accepted response without analysisUuid")
	}
	if retry, _ := isRetryable(err); retry {
		t.Fatal("missing analysisUuid must not be retryable")
	}
}

func TestSubmitLLMOverridePresenceAndAbsence(t *testing.T) {
	tests := []struct {
		name     string
		llm      config.LLMOverride
		wantKeys bool
	}{
		{"absent when BYOK unset", config.LLMOverride{}, false},
		{"present when BYOK set", config.LLMOverride{BaseURL: "https://llm.example", APIKey: "sk-byok-secret", Model: "gpt-x"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&seen)
				writeAccepted(w, "")
			}))
			defer srv.Close()
			meta := testMeta()
			meta.LLM = tt.llm
			if _, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), meta); err != nil {
				t.Fatalf("Submit() error = %v", err)
			}
			override, ok := seen["llmOverride"].(map[string]any)
			if ok != tt.wantKeys {
				t.Fatalf("llmOverride present = %v, want %v", ok, tt.wantKeys)
			}
			if ok && (override["baseUrl"] != "https://llm.example" || override["apiKey"] != "sk-byok-secret" || override["model"] != "gpt-x") {
				t.Fatalf("llmOverride = %v", override)
			}
		})
	}
}

func TestSubmitLocalPayloadTooLargeSkipsNetwork(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeAccepted(w, "")
	}))
	defer srv.Close()

	meta := testMeta()
	meta.MaxPayloadChars = 10
	_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), meta)
	if !errors.Is(err, domain.ErrPayloadTooLarge) {
		t.Fatalf("error = %v, want ErrPayloadTooLarge", err)
	}
	var tooLarge *domain.PayloadTooLargeError
	if !errors.As(err, &tooLarge) || !tooLarge.Local || tooLarge.MaxPayloadChars != 10 {
		t.Fatalf("PayloadTooLargeError = %+v, want Local with limit 10", tooLarge)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("server received %d requests, want 0", n)
	}
}

func TestSubmitTerminalStatuses(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantSentinel error
		wantNotLocal bool
		wantLimit    int
	}{
		{"400 batch rejected", http.StatusBadRequest, `{"code":"VALIDATION"}`, domain.ErrBatchRejected, false, 0},
		{"401 unauthorized", http.StatusUnauthorized, `{"code":"UNAUTHORIZED"}`, domain.ErrUnauthorized, false, 0},
		{"403 tenant suspended", http.StatusForbidden, `{"code":"FORBIDDEN"}`, domain.ErrTenantSuspended, false, 0},
		{"413 with details limit", http.StatusRequestEntityTooLarge,
			`{"code":"PAYLOAD_TOO_LARGE","details":[{"field":"maxPayloadChars","message":"1000"}]}`,
			domain.ErrPayloadTooLarge, true, 1000},
		{"413 without details", http.StatusRequestEntityTooLarge, `{"code":"PAYLOAD_TOO_LARGE"}`,
			domain.ErrPayloadTooLarge, true, 0},
		{"422 BYOK rejected", http.StatusUnprocessableEntity, `{"code":"LLM_OVERRIDE_REJECTED"}`,
			domain.ErrLLMOverrideRejected, false, 0},
		{"422 other code is batch rejected", http.StatusUnprocessableEntity, `{"code":"INVALID_BATCH"}`,
			domain.ErrBatchRejected, false, 0},
		{"422 with malformed body is batch rejected", http.StatusUnprocessableEntity, `not json`,
			domain.ErrBatchRejected, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()

			_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
			if !errors.Is(err, tt.wantSentinel) {
				t.Fatalf("error = %v, want %v", err, tt.wantSentinel)
			}
			if retry, _ := isRetryable(err); retry {
				t.Fatal("terminal status must not be retryable")
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("server received %d requests, want exactly 1 (no retry in Submit)", n)
			}
			if tt.wantSentinel == domain.ErrPayloadTooLarge {
				var tooLarge *domain.PayloadTooLargeError
				if !errors.As(err, &tooLarge) || tooLarge.Local != !tt.wantNotLocal || tooLarge.MaxPayloadChars != tt.wantLimit {
					t.Fatalf("PayloadTooLargeError = %+v, want Local=%v limit=%d", tooLarge, !tt.wantNotLocal, tt.wantLimit)
				}
			}
		})
	}
}

func TestSubmitRetryableStatuses(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		retryAfter string
		wantWait   time.Duration
	}{
		{"429 with seconds", http.StatusTooManyRequests, "7", 7 * time.Second},
		{"429 without header", http.StatusTooManyRequests, "", 0},
		{"429 with invalid header", http.StatusTooManyRequests, "soon", 0},
		{"500 server error", http.StatusInternalServerError, "", 0},
		{"503 unavailable", http.StatusServiceUnavailable, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
			if err == nil {
				t.Fatal("expected error")
			}
			retry, wait := isRetryable(err)
			if !retry {
				t.Fatalf("status %d must be retryable, got %v", tt.status, err)
			}
			if wait != tt.wantWait {
				t.Fatalf("Retry-After = %v, want %v", wait, tt.wantWait)
			}
		})
	}
}

func TestSubmitTransportFailureIsRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // closed listener: connection refused

	_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
	if err == nil {
		t.Fatal("expected transport error")
	}
	if retry, _ := isRetryable(err); !retry {
		t.Fatalf("transport failure must be retryable, got %v", err)
	}
}

func TestSubmitCancelledContextIsNotRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAccepted(w, "")
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newSubmitTestClient(t, srv).Submit(ctx, testBatch(), testMeta())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if retry, _ := isRetryable(err); retry {
		t.Fatal("cancellation must not be retryable")
	}
}

func TestSubmitErrorDoesNotLeakSecretsOrContent(t *testing.T) {
	const leakedContent = "SECRET_SOURCE_LINE"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":"VALIDATION","message":"echoed `+leakedContent+`"}`)
	}))
	defer srv.Close()

	batch := testBatch()
	batch.Files[0].Content = []byte(leakedContent)
	_, err := newSubmitTestClient(t, srv).Submit(context.Background(), batch, testMeta())
	if err == nil {
		t.Fatal("expected error")
	}
	for _, forbidden := range []string{testAPIKey, leakedContent, "Bearer"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error leaks %q: %v", forbidden, err)
		}
	}
}

func TestRequestWireStringMasksContentAndKey(t *testing.T) {
	meta := testMeta()
	meta.LLM = config.LLMOverride{BaseURL: "https://llm.example", APIKey: "sk-byok-secret", Model: "gpt-x"}
	batch := testBatch()
	batch.Files[0].Content = []byte("UNIQUE_SOURCE_MARKER")

	req := requestFrom(batch, meta)
	out := req.String()
	if strings.Contains(out, "UNIQUE_SOURCE_MARKER") || strings.Contains(out, "sk-byok-secret") {
		t.Fatalf("String() leaks content or key: %s", out)
	}
	if req.LLMOverride == nil || strings.Contains(req.LLMOverride.String(), "sk-byok-secret") {
		t.Fatalf("llmOverride String() must mask the API key")
	}
}
