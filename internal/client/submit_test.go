package client

import (
	"bytes"
	"compress/gzip"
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

// readRequestBody returns the decompressed request body, honouring
// Content-Encoding: gzip so handlers never assume plaintext.
func readRequestBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request body: %v", err)
		return nil
	}
	if r.Header.Get("Content-Encoding") != "gzip" {
		return raw
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Errorf("gzip reader: %v", err)
		return nil
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Errorf("gzip read: %v", err)
		return nil
	}
	return out
}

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
		if err := json.Unmarshal(readRequestBody(t, r), &seen); err != nil {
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
				_ = json.Unmarshal(readRequestBody(t, r), &seen)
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

func TestSubmitLanguagePresenceAndAbsence(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		wantLang string
		wantKey  bool
	}{
		{"absent when lang empty", "", "", false},
		{"present when lang set", "pt-BR", "pt-BR", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.Unmarshal(readRequestBody(t, r), &seen)
				writeAccepted(w, "")
			}))
			defer srv.Close()
			meta := testMeta()
			meta.Lang = tt.lang
			if _, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), meta); err != nil {
				t.Fatalf("Submit() error = %v", err)
			}
			got, ok := seen["lang"]
			if ok != tt.wantKey {
				t.Fatalf("lang present = %v, want %v", ok, tt.wantKey)
			}
			if ok && got != tt.wantLang {
				t.Fatalf("lang = %v, want %q", got, tt.wantLang)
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
		{"500 server error", http.StatusInternalServerError, "", 0},
		{"503 unavailable", http.StatusServiceUnavailable, "", 0},
		{"503 with Retry-After seconds", http.StatusServiceUnavailable, "3", 3 * time.Second},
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

func TestSubmitRateLimitIsNotRetryableInDoWithRetry(t *testing.T) {
	tests := []struct {
		name       string
		retryAfter string
		wantWait   time.Duration
	}{
		{"429 with seconds", "7", 7 * time.Second},
		{"429 without header", "", 0},
		{"429 with invalid header", "soon", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()

			_, err := newSubmitTestClient(t, srv).Submit(context.Background(), testBatch(), testMeta())
			var rl *rateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("429 must map to rateLimitError, got %v", err)
			}
			if retry, _ := isRetryable(err); retry {
				t.Fatal("429 must not be retryable by doWithRetry")
			}
			if rl.wait != tt.wantWait {
				t.Fatalf("wait = %v, want %v", rl.wait, tt.wantWait)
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

func TestSubmitGzipAboveThreshold(t *testing.T) {
	batch := largeBatch(200)
	want, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}

	var gotEncoding, gotCT string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEncoding = r.Header.Get("Content-Encoding")
		gotCT = r.Header.Get("Content-Type")
		gotBody = readRequestBody(t, r)
		writeAccepted(w, "")
	}))
	defer srv.Close()

	ack, err := newSubmitTestClient(t, srv).Submit(context.Background(), batch, testMeta())
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	if gotEncoding != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", gotEncoding)
	}
	if gotCT != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotCT)
	}
	if !bytes.Equal(gotBody, want) {
		t.Fatal("decompressed request body differs from the original JSON")
	}
	if ack.AnalysisUUID != "u-1" {
		t.Fatalf("ack = %+v", ack)
	}
}

func TestSubmitGzipByDefaultAndNoCompression(t *testing.T) {
	tests := []struct {
		name         string
		batch        domain.AnalysisBatch
		opts         Options
		wantEncoding string
	}{
		{"small payload is gzipped", testBatch(), Options{}, "gzip"},
		{"large payload is gzipped", largeBatch(200), Options{}, "gzip"},
		{"DisableCompression sends plain", largeBatch(200), Options{DisableCompression: true}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotEncoding string
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotEncoding = r.Header.Get("Content-Encoding")
				gotBody = readRequestBody(t, r)
				writeAccepted(w, "")
			}))
			defer srv.Close()

			c := New(mustURL(t, srv.URL), testAPIKey, "red-alert-bot-cli-test", Options{
				HTTPDoer:           srv.Client(),
				DisableCompression: tt.opts.DisableCompression,
			})
			if _, err := c.Submit(context.Background(), tt.batch, testMeta()); err != nil {
				t.Fatalf("Submit() error = %v", err)
			}
			if gotEncoding != tt.wantEncoding {
				t.Fatalf("Content-Encoding = %q, want %q", gotEncoding, tt.wantEncoding)
			}
			if !json.Valid(gotBody) {
				t.Fatal("decoded body is not valid JSON")
			}
		})
	}
}

func TestSubmitRetryReusesCompressedBody(t *testing.T) {
	var bodies [][]byte
	var encodings []string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		bodies = append(bodies, readRequestBodyRaw(t, r))
		encodings = append(encodings, r.Header.Get("Content-Encoding"))
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeAccepted(w, "")
	}))
	defer srv.Close()

	clk := newFakeClock()
	slp := &fakeSleeper{clock: clk}
	c := newTimedClient(t, srv.URL, srv.Client(), clk, slp, Options{})

	// Mirror runBatch: prepare once outside doWithRetry, then retry submitPrepared.
	payload, err := c.encodePayload(largeBatch(200), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	err = c.doWithRetry(context.Background(), func() error {
		_, submitErr := c.submitPrepared(context.Background(), 1, payload)
		return submitErr
	})
	if err != nil {
		t.Fatalf("doWithRetry error = %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("POST attempts = %d, want 2", n)
	}
	if !bytes.Equal(bodies[0], bodies[1]) {
		t.Fatal("retry sent different bytes: payload was re-serialized or re-compressed")
	}
	for i, enc := range encodings {
		if enc != "gzip" {
			t.Fatalf("attempt %d Content-Encoding = %q, want gzip", i+1, enc)
		}
	}
	if got := slp.recorded(); len(got) != 1 || got[0] != time.Second {
		t.Fatalf("sleeps = %v, want [1s] from Retry-After", got)
	}
}

// readRequestBodyRaw returns the body exactly as sent on the wire.
func readRequestBodyRaw(t *testing.T, r *http.Request) []byte {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read raw request body: %v", err)
	}
	return raw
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

// TestSubmitContextFlagOnlyOnContextCopies verifies the body actually sent over
// HTTP: the primary file carries no context member, and only the context copy
// carries "context":true; a batch without context stays free of the member.
func TestSubmitContextFlagOnlyOnContextCopies(t *testing.T) {
	batch := domain.AnalysisBatch{
		Index: 1, Total: 1,
		Files: []domain.BatchFile{
			{Path: "src/A.go", Language: "go", Role: domain.RoleEntrypoint, Content: []byte("package a")},
			{Path: "src/mw.go", Language: "go", Role: domain.RoleService, Content: []byte("package mw"), Context: true},
		},
	}
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readRequestBody(t, r)
		writeAccepted(w, "1500")
	}))
	defer srv.Close()

	if _, err := newSubmitTestClient(t, srv).Submit(context.Background(), batch, testMeta()); err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	var seen struct {
		Files []map[string]any `json:"files"`
	}
	if err := json.Unmarshal(body, &seen); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(seen.Files) != 2 {
		t.Fatalf("files = %d, want 2", len(seen.Files))
	}
	for _, f := range seen.Files {
		path, _ := f["path"].(string)
		_, hasCtx := f["context"]
		switch path {
		case "src/mw.go":
			if f["context"] != true {
				t.Errorf("context copy context = %v, want true", f["context"])
			}
		case "src/A.go":
			if hasCtx {
				t.Errorf("primary file must omit context, got %v", f["context"])
			}
		default:
			t.Errorf("unexpected file %q", path)
		}
	}
	if strings.Contains(string(body), `"context":false`) {
		t.Fatalf("context:false must never be serialized")
	}
}
