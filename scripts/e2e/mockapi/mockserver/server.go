// Package mockserver implements a stateful, offline stand-in for the Red Alert
// Bot CLI API. It is used by black-box E2E tests and depends only on the
// standard library. Request metadata is recorded without headers or bodies, so
// credentials and source code are never exposed through /_mock/requests.
package mockserver

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// Scenario modes armed through Arm or POST /_mock/control.
const (
	ModeOK  = "ok"
	Mode401 = "401"
	Mode429 = "429"
	Mode422 = "422"
	// ModeQuota429 answers 429 with the terminal quota code; it is not retryable.
	ModeQuota429 = "429quota"
)

// quotaExceededCode is the 429 error code of a terminal analysis quota.
const quotaExceededCode = "PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION"

// Analysis variants selecting the fixture payload served on completion.
const (
	variantMaven = "maven"
	variantGo    = "go-uncovered"
)

const (
	defaultTimes         = 1
	defaultRetryAfterMs  = 1000
	maxRetryAfterMs      = 60000
	completedAfterPolls  = 3
	maxLogEntries        = 10000
	maxBodyBytes         = 64 << 20
	maxDecompressedBytes = 2_000_000
	maxControlBytes      = 4 << 10
	maxPathChars         = 256
	reportedDurationMs   = 1200
)

var uuidPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)

// RequestLog is the sanitized metadata of one API request, exposed by
// GET /_mock/requests. It deliberately has no header or body fields.
type RequestLog struct {
	Method               string `json:"method"`
	Path                 string `json:"path"`
	AuthorizationPresent bool   `json:"authorizationPresent"`
	BatchIndex           int    `json:"batchIndex"`
	LLMOverridePresent   bool   `json:"llmOverridePresent"`
	FilesCount           int    `json:"filesCount"`
}

// analysis tracks how many times an analysis has been polled. The state
// machine is driven by poll count, so transitions do not depend on wall time.
type analysis struct {
	polls   int
	variant string
}

// Server holds the in-memory mock state. The zero value is not usable; call New.
type Server struct {
	mu           sync.Mutex
	mode         string
	times        int
	retryAfterMs int
	nextID       int
	analyses     map[string]*analysis
	seeds        map[string]string // seeded uuid -> variant, restored by reset
	requests     []RequestLog
}

// New returns a Server in ModeOK with no analyses.
func New() *Server {
	return &Server{
		mode:     ModeOK,
		analyses: make(map[string]*analysis),
		seeds:    make(map[string]string),
		requests: []RequestLog{},
	}
}

// Deterministic analysis identifiers seeded in the E2E mock. They live outside
// the 00000000-... range used for submitted batches so the mock can serve them
// before any scan runs.
const (
	SeededAnalysisUUID    = "11111111-1111-4111-8111-111111111111"
	SeededGoUncoveredUUID = "22222222-2222-4222-8222-222222222223"
)

// NewSeeded returns a Server with the deterministic E2E analyses already
// COMPLETED on their first poll: one Maven analysis with SCA coverage, and one
// Go-uncovered analysis with no dependencies. Both the Docker mock and the
// local harness use it so CI and local E2E share the same seed state.
func NewSeeded() (*Server, error) {
	s := New()
	if err := s.SeedCompleted(SeededAnalysisUUID); err != nil {
		return nil, fmt.Errorf("seed %s: %w", SeededAnalysisUUID, err)
	}
	if err := s.SeedCompletedGoUncovered(SeededGoUncoveredUUID); err != nil {
		return nil, fmt.Errorf("seed %s: %w", SeededGoUncoveredUUID, err)
	}
	return s, nil
}

// Arm sets the scenario mode. For 429 and 422, times is the number of
// submissions affected (default 1). Mode 401 applies to every /v1 request until
// the server is reset or re-armed.
func (s *Server) Arm(mode string, times, retryAfterMs int) error {
	switch mode {
	case ModeOK, Mode401, Mode429, ModeQuota429, Mode422:
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
	if times <= 0 {
		times = defaultTimes
	}
	if retryAfterMs <= 0 {
		retryAfterMs = defaultRetryAfterMs
	}
	if retryAfterMs > maxRetryAfterMs {
		return fmt.Errorf("retryAfterMs %d exceeds %d", retryAfterMs, maxRetryAfterMs)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = mode
	s.times = times
	s.retryAfterMs = retryAfterMs
	return nil
}

// SeedCompleted registers an analysis that is already COMPLETED on its first poll.
func (s *Server) SeedCompleted(uuid string) error {
	return s.seed(uuid, variantMaven)
}

// SeedCompletedGoUncovered registers an analysis whose SCA observed the Go
// ecosystem but has no advisory coverage for it: no dependencies, and the
// analysisCoverage block lists "go" as uncovered.
func (s *Server) SeedCompletedGoUncovered(uuid string) error {
	return s.seed(uuid, variantGo)
}

func (s *Server) seed(uuid, variant string) error {
	if !uuidPattern.MatchString(uuid) {
		return fmt.Errorf("seed analysis: invalid uuid format")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.analyses[uuid] = &analysis{polls: completedAfterPolls, variant: variant}
	s.seeds[uuid] = variant
	return nil
}

// Handler returns the HTTP handler exposing the API and control routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/cli/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /v1/cli/analyses", s.handleSubmit)
	mux.HandleFunc("GET /v1/cli/analyses/{uuid}", s.handlePoll)
	mux.HandleFunc("GET /_mock/requests", s.handleRequests)
	mux.HandleFunc("POST /_mock/control", s.handleControl)
	mux.HandleFunc("POST /_mock/reset", s.handleReset)
	return mux
}

type authStatusResponse struct {
	Valid           bool   `json:"valid"`
	TenantSlug      string `json:"tenantSlug"`
	Plan            string `json:"plan"`
	QuotaRemaining  int64  `json:"quotaRemaining"`
	MaxPayloadChars int    `json:"maxPayloadChars"`
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	s.record(RequestLog{Method: r.Method, Path: r.URL.Path, AuthorizationPresent: present(r)})
	if s.unauthorized(r) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	writeJSON(w, http.StatusOK, authStatusResponse{
		Valid:           true,
		TenantSlug:      "acme",
		Plan:            "pro",
		QuotaRemaining:  42,
		MaxPayloadChars: 500000,
	})
}

type submitRequest struct {
	BatchIndex  int               `json:"batchIndex"`
	Files       []json.RawMessage `json:"files"`
	LLMOverride json.RawMessage   `json:"llmOverride"`
}

type acceptedResponse struct {
	AnalysisUUID string `json:"analysisUuid"`
	Status       string `json:"status"`
	StatusURL    string `json:"statusUrl"`
	Replayed     bool   `json:"replayed"`
	PollAfterMs  int    `json:"pollAfterMs"`
}

var errDecompressedTooLarge = errors.New("decompressed body exceeds limit")

// readSubmitBody returns the decoded submission JSON. Gzip bodies are inflated
// through a reader capped at maxDecompressedBytes, so an oversized or invalid
// stream fails fast without buffering the whole expansion.
func readSubmitBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	switch r.Header.Get("Content-Encoding") {
	case "":
		return io.ReadAll(body)
	case "gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, fmt.Errorf("open gzip stream: %w", err)
		}
		defer zr.Close()
		limited := io.LimitReader(zr, maxDecompressedBytes+1)
		raw, err := io.ReadAll(limited)
		if err != nil {
			return nil, fmt.Errorf("read gzip stream: %w", err)
		}
		if len(raw) > maxDecompressedBytes {
			return nil, errDecompressedTooLarge
		}
		return raw, nil
	default:
		return nil, fmt.Errorf("unsupported content encoding")
	}
}

func (s *Server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	entry := RequestLog{Method: r.Method, Path: r.URL.Path, AuthorizationPresent: present(r)}

	raw, err := readSubmitBody(w, r)
	if err != nil {
		s.record(entry)
		if errors.Is(err, errDecompressedTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_BODY")
		return
	}

	var req submitRequest
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&req); err != nil {
		s.record(entry)
		writeError(w, http.StatusBadRequest, "INVALID_BODY")
		return
	}
	entry.BatchIndex = req.BatchIndex
	entry.FilesCount = len(req.Files)
	entry.LLMOverridePresent = len(req.LLMOverride) > 0 && string(req.LLMOverride) != "null"
	s.record(entry)

	if s.unauthorized(r) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}

	s.mu.Lock()
	retryAfterMs, rateLimited := s.consumeLocked(Mode429)
	quotaHit := false
	if !rateLimited {
		_, quotaHit = s.consumeLocked(ModeQuota429)
	}
	if !rateLimited && !quotaHit {
		_, rejected := s.consumeLocked(Mode422)
		if rejected {
			s.mu.Unlock()
			writeError(w, http.StatusUnprocessableEntity, "LLM_OVERRIDE_REJECTED")
			return
		}
	}
	if quotaHit {
		s.mu.Unlock()
		writeRateLimit(w, rateLimitResponse{
			Code:    quotaExceededCode,
			Message: "Analysis quota exceeded for this plan.",
			TraceID: "e2e-trace-quota",
		}, 0)
		return
	}
	if rateLimited {
		s.mu.Unlock()
		writeRateLimit(w, rateLimitResponse{
			Code:    "RATE_LIMITED",
			Message: "Too many requests. Retry after the indicated delay.",
			TraceID: "e2e-trace-rate",
		}, retryAfterMs)
		return
	}
	s.nextID++
	uuid := fmt.Sprintf("00000000-0000-4000-8000-%012d", s.nextID)
	s.analyses[uuid] = &analysis{variant: variantMaven}
	s.mu.Unlock()

	writeJSON(w, http.StatusAccepted, acceptedResponse{
		AnalysisUUID: uuid,
		Status:       "QUEUED",
		StatusURL:    "/v1/cli/analyses/" + uuid,
		Replayed:     false,
		PollAfterMs:  pollAfterMs,
	})
}

type analysisResponse struct {
	AnalysisUUID     string       `json:"analysisUuid"`
	Status           string       `json:"status"`
	ResultAvailable  bool         `json:"resultAvailable"`
	DurationMs       int64        `json:"durationMs"`
	Items            []finding    `json:"items,omitempty"`
	Dependencies     []dependency `json:"dependencies,omitempty"`
	AnalysisCoverage *coverage    `json:"analysisCoverage,omitempty"`
}

// variantOf returns the stored analysis variant, defaulting to the Maven fixture.
func variantOf(s *Server, uuid string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.analyses[uuid]; ok && a.variant != "" {
		return a.variant
	}
	return variantMaven
}

// completedResponse builds the COMPLETED payload for a variant. The Go variant
// has no dependencies and reports the uncovered "go" ecosystem.
func completedResponse(uuid, variant string) analysisResponse {
	resp := analysisResponse{
		AnalysisUUID:    uuid,
		Status:          "COMPLETED",
		ResultAvailable: true,
		DurationMs:      reportedDurationMs,
		Items:           fixtureFindings(),
	}
	if variant == variantGo {
		c := fixtureGoUncoveredCoverage()
		resp.AnalysisCoverage = &c
		return resp
	}
	c := fixtureCoverage()
	resp.Dependencies = fixtureDependencies()
	resp.AnalysisCoverage = &c
	return resp
}

// rateLimitResponse is the body of a 429 response: the code, a human message,
// the retry delay in seconds and the trace identifier. It carries no secrets.
type rateLimitResponse struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	RetryAfterSeconds int    `json:"retryAfterSeconds"`
	TraceID           string `json:"traceId"`
}

// writeRateLimit writes a 429 with the rate-limit headers and a JSON body. A
// retryMs of zero marks a terminal response (quota) with no retry hint.
func writeRateLimit(w http.ResponseWriter, body rateLimitResponse, retryMs int) {
	const rateLimitTotal = 10
	w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", rateLimitTotal))
	w.Header().Set("X-RateLimit-Remaining", "0")
	w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", 1767225600))
	if retryMs > 0 {
		secs := retryAfterSecondsInt(retryMs)
		body.RetryAfterSeconds = secs
		w.Header().Set("Retry-After", fmt.Sprintf("%d", secs))
	}
	writeJSON(w, http.StatusTooManyRequests, body)
}

// retryAfterSecondsInt rounds a millisecond delay up to whole seconds (minimum 1).
func retryAfterSecondsInt(ms int) int {
	secs := (ms + 999) / 1000
	if secs < 1 {
		secs = 1
	}
	return secs
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	uuid := r.PathValue("uuid")
	s.record(RequestLog{Method: r.Method, Path: r.URL.Path, AuthorizationPresent: present(r)})
	if s.unauthorized(r) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED")
		return
	}
	if !uuidPattern.MatchString(uuid) {
		writeError(w, http.StatusBadRequest, "INVALID_UUID")
		return
	}

	s.mu.Lock()
	a, ok := s.analyses[uuid]
	polls := 0
	if ok {
		a.polls++
		polls = a.polls
	}
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND")
		return
	}

	switch {
	case polls == 1:
		writeJSON(w, http.StatusOK, analysisResponse{AnalysisUUID: uuid, Status: "QUEUED"})
	case polls == 2:
		writeJSON(w, http.StatusOK, analysisResponse{AnalysisUUID: uuid, Status: "PROCESSING"})
	default:
		writeJSON(w, http.StatusOK, completedResponse(uuid, variantOf(s, uuid)))
	}
}

func (s *Server) handleRequests(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := make([]RequestLog, len(s.requests))
	copy(out, s.requests)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

type controlRequest struct {
	Mode         string `json:"mode"`
	Times        int    `json:"times"`
	RetryAfterMs int    `json:"retryAfterMs"`
}

func (s *Server) handleControl(w http.ResponseWriter, r *http.Request) {
	var req controlRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_CONTROL")
		return
	}
	if err := s.Arm(req.Mode, req.Times, req.RetryAfterMs); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_MODE")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"mode": req.Mode})
}

func (s *Server) handleReset(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.mode = ModeOK
	s.times = 0
	s.retryAfterMs = 0
	s.analyses = make(map[string]*analysis)
	// Seeded analyses are harness fixtures: reset restores them instead of dropping them.
	for uuid, variant := range s.seeds {
		s.analyses[uuid] = &analysis{polls: completedAfterPolls, variant: variant}
	}
	s.requests = []RequestLog{}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
}

// consumeLocked reports whether mode is armed for the current request and, for
// counted modes, spends one use. The caller must hold s.mu.
func (s *Server) consumeLocked(mode string) (int, bool) {
	if s.mode != mode {
		return 0, false
	}
	if mode == Mode401 {
		return 0, true
	}
	s.times--
	if s.times <= 0 {
		s.mode = ModeOK
	}
	return s.retryAfterMs, true
}

// unauthorized reports whether the request must receive HTTP 401.
func (s *Server) unauthorized(r *http.Request) bool {
	s.mu.Lock()
	armed := s.mode == Mode401
	s.mu.Unlock()
	return armed || !hasBearer(r)
}

// record appends sanitized metadata, dropping the oldest entries beyond the cap.
func (s *Server) record(entry RequestLog) {
	entry.Path = truncate(entry.Path, maxPathChars)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, entry)
	if n := len(s.requests); n > maxLogEntries {
		s.requests = append([]RequestLog(nil), s.requests[n-maxLogEntries:]...)
	}
}

// pollAfterMs is the poll hint returned on submission. It stays minimal so E2E runs are not slowed.
const pollAfterMs = 1

func present(r *http.Request) bool {
	return r.Header.Get("Authorization") != ""
}

func hasBearer(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && strings.TrimSpace(token) != ""
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}
