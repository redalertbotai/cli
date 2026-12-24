package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
)

// codeLLMOverrideRejected is the ApiErrorResponse.code and AnalysisResponse.status
// value that signals a rejected BYOK llmOverride.
const codeLLMOverrideRejected = "LLM_OVERRIDE_REJECTED"

// retryableError marks a failure the caller may retry: HTTP 429, HTTP 5xx and
// transport errors. retryAfter carries the Retry-After hint of a 429 response,
// or zero when the server sent none. The caller applies its own wait cap.
type retryableError struct {
	err        error
	retryAfter time.Duration
}

// Error implements error.
func (e *retryableError) Error() string { return e.err.Error() }

// Unwrap returns the underlying error.
func (e *retryableError) Unwrap() error { return e.err }

// isRetryable reports whether err is classified as retryable and returns its
// Retry-After hint. Terminal errors, including 400, 401, 403, 413 and 422, are
// never retryable.
func isRetryable(err error) (bool, time.Duration) {
	var re *retryableError
	if errors.As(err, &re) {
		return true, re.retryAfter
	}
	return false, 0
}

// apiErrorWire is the ApiErrorResponse body returned for error statuses.
// Only code and details are used. The backend message is never surfaced, since
// it may echo request content.
type apiErrorWire struct {
	Code    string               `json:"code"`
	Details []apiErrorDetailWire `json:"details"`
}

// apiErrorDetailWire is one ApiErrorDetail entry (field, message).
type apiErrorDetailWire struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// readAPIError decodes the error body. A missing or malformed body yields a
// zero value so that status-based classification still applies.
func readAPIError(body io.Reader) apiErrorWire {
	var apiErr apiErrorWire
	if err := json.NewDecoder(io.LimitReader(body, maxResponseBytes)).Decode(&apiErr); err != nil {
		return apiErrorWire{}
	}
	return apiErr
}

// classifyStatus maps a non-202 response of POST /v1/cli/analyses to an error.
// op prefixes the message. now is used to resolve an HTTP-date Retry-After.
// Messages carry the status and the backend code only, never the request
// body, the Authorization header or the API key.
func classifyStatus(resp *http.Response, op string, now time.Time) error {
	apiErr := readAPIError(resp.Body)
	code := ""
	if apiErr.Code != "" {
		code = " code=" + apiErr.Code
	}

	switch resp.StatusCode {
	case http.StatusBadRequest:
		return fmt.Errorf("%s: HTTP 400%s: %w", op, code, domain.ErrBatchRejected)
	case http.StatusUnauthorized:
		return fmt.Errorf("%s: HTTP 401: %w", op, domain.ErrUnauthorized)
	case http.StatusForbidden:
		return fmt.Errorf("%s: HTTP 403: %w", op, domain.ErrTenantSuspended)
	case http.StatusRequestEntityTooLarge:
		return fmt.Errorf("%s: HTTP 413: %w", op, &domain.PayloadTooLargeError{
			Local:           false,
			MaxPayloadChars: maxPayloadFromDetails(apiErr.Details),
		})
	case http.StatusUnprocessableEntity:
		if apiErr.Code == codeLLMOverrideRejected {
			return fmt.Errorf("%s: HTTP 422: %w", op, domain.ErrLLMOverrideRejected)
		}
		return fmt.Errorf("%s: HTTP 422 unprocessable batch%s: %w", op, code, domain.ErrBatchRejected)
	case http.StatusTooManyRequests:
		return &retryableError{
			err:        fmt.Errorf("%s: HTTP 429 rate limited%s", op, code),
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), now),
		}
	case http.StatusServiceUnavailable:
		return &retryableError{
			err:        fmt.Errorf("%s: HTTP 503 unavailable%s", op, code),
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), now),
		}
	}

	if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		return &retryableError{err: fmt.Errorf("%s: HTTP %d%s", op, resp.StatusCode, code)}
	}
	return fmt.Errorf("%s: unexpected HTTP status %d%s", op, resp.StatusCode, code)
}

// maxPayloadFromDetails returns the integer value of the "maxPayloadChars"
// detail, or zero when the detail is absent or not an integer.
func maxPayloadFromDetails(details []apiErrorDetailWire) int {
	for _, d := range details {
		if d.Field != "maxPayloadChars" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(d.Message))
		if err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// parseRetryAfter parses a Retry-After header, which may be delta-seconds or an
// HTTP-date. It returns zero when the value is empty, invalid or in the past.
// The result is not capped here.
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if secs, err := strconv.Atoi(value); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	t, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	if d := t.Sub(now); d > 0 {
		return d
	}
	return 0
}

// analysisStatusError maps a terminal AnalysisResponse status to an error. It
// returns nil for QUEUED, PROCESSING and COMPLETED. A rejected BYOK override
// and a FAILED analysis are terminal and not retryable.
func analysisStatusError(a analysisWire) error {
	switch a.Status {
	case codeLLMOverrideRejected:
		return fmt.Errorf("analysis %s: %w", a.AnalysisUUID, domain.ErrLLMOverrideRejected)
	case "FAILED":
		return &domain.BatchFailedError{Code: a.ErrorCode}
	default:
		return nil
	}
}

// unknownSeverityCode is the fixed technical code logged when the backend sends a
// severity outside the domain scale. No payload value is ever logged with it.
const unknownSeverityCode = "unknown_severity"

// normalizeSeverity maps a backend severity onto the domain scale. An
// unrecognized value (INFO, UNKNOWN, empty, ...) falls back to
// domain.SeverityNone and reports unknown=true, so the item is kept rather than
// dropped or treated as an error.
func normalizeSeverity(raw string) (sev domain.Severity, unknown bool) {
	sev, err := domain.ParseSeverity(raw)
	if err != nil {
		return domain.SeverityNone, true
	}
	return sev, false
}

// findingsFromWire converts AnalysisResponse.items into domain findings. An
// unknown severity does not fail the batch: the finding is preserved with
// domain.SeverityNone, and one technical warning is logged per call.
func findingsFromWire(items []analysisFindingWire) []domain.Finding {
	out := make([]domain.Finding, 0, len(items))
	unknown := false
	for _, it := range items {
		sev, isUnknown := normalizeSeverity(it.Severity)
		unknown = unknown || isUnknown
		out = append(out, domain.Finding{
			Fingerprint:    it.Fingerprint,
			Severity:       sev,
			Category:       it.RuleID,
			Title:          it.Title,
			File:           it.FilePath,
			StartLine:      it.StartLine,
			EndLine:        it.EndLine,
			Description:    it.Description,
			Recommendation: it.Recommendation,
		})
	}
	if unknown {
		slog.Warn("unknown severity from backend", "code", unknownSeverityCode)
	}
	return out
}

// dependenciesFromWire converts AnalysisResponse.dependencies into domain SCA
// vulnerabilities. A missing or null list yields an empty, non-nil slice so the
// JSON output is always []. Unknown severities follow the same fallback as
// findingsFromWire.
func dependenciesFromWire(deps []analysisDependencyWire) []domain.DependencyVulnerability {
	out := make([]domain.DependencyVulnerability, 0, len(deps))
	unknown := false
	for _, d := range deps {
		sev, isUnknown := normalizeSeverity(d.Severity)
		unknown = unknown || isUnknown
		out = append(out, domain.DependencyVulnerability{
			Manifest:         d.Manifest,
			PackageName:      d.PackageName,
			InstalledVersion: d.InstalledVersion,
			FixedVersion:     d.FixedVersion,
			CveID:            d.CveID,
			Severity:         sev,
			Summary:          d.Summary,
		})
	}
	if unknown {
		slog.Warn("unknown severity from backend", "code", unknownSeverityCode)
	}
	return out
}
