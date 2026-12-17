package domain

import (
	"errors"
	"strconv"
)

// Sentinel errors returned by the API client. Typed errors below wrap their
// sentinel through Unwrap, so callers can match with errors.Is and extract
// details with errors.As.
var (
	// ErrUnauthorized means the API key was rejected (HTTP 401). Not retryable.
	ErrUnauthorized = errors.New("unauthorized: API key rejected")
	// ErrTenantSuspended means the tenant is suspended or forbidden (HTTP 403). Not retryable.
	ErrTenantSuspended = errors.New("tenant suspended or forbidden")
	// ErrPayloadTooLarge means a batch exceeds the payload ceiling. Detailed in PayloadTooLargeError.
	ErrPayloadTooLarge = errors.New("payload too large")
	// ErrLLMOverrideRejected means the BYOK llmOverride was rejected by the backend.
	// Not retryable.
	ErrLLMOverrideRejected = errors.New("llm override rejected")
	// ErrBatchRejected means the backend refused a batch for a non-BYOK reason
	// (HTTP 400 or a non-BYOK 422). Not retryable.
	ErrBatchRejected = errors.New("batch rejected")
	// ErrBatchFailed means the analysis of a batch finished in the FAILED state.
	// Detailed in BatchFailedError.
	ErrBatchFailed = errors.New("batch analysis failed")
	// ErrPollTimeout means a batch did not reach a terminal state before its poll deadline.
	ErrPollTimeout = errors.New("poll timeout waiting for analysis")
)

// PayloadTooLargeError describes a payload rejected because it exceeds the
// configured ceiling. Local is true when the CLI rejected it before any network
// call, and false when the server answered HTTP 413.
type PayloadTooLargeError struct {
	Local           bool
	MaxPayloadChars int // zero when the ceiling is unknown
}

// Error implements error.
func (e *PayloadTooLargeError) Error() string {
	if e.MaxPayloadChars > 0 {
		return ErrPayloadTooLarge.Error() + ": limit is " + strconv.Itoa(e.MaxPayloadChars) + " chars"
	}
	return ErrPayloadTooLarge.Error()
}

// Unwrap returns ErrPayloadTooLarge so errors.Is matches the sentinel.
func (e *PayloadTooLargeError) Unwrap() error { return ErrPayloadTooLarge }

// BatchFailedError describes a batch whose analysis ended in the FAILED state.
// Code is the backend errorCode when available.
type BatchFailedError struct {
	Code string
}

// Error implements error.
func (e *BatchFailedError) Error() string {
	if e.Code == "" {
		return ErrBatchFailed.Error()
	}
	return ErrBatchFailed.Error() + ": " + e.Code
}

// Unwrap returns ErrBatchFailed so errors.Is matches the sentinel.
func (e *BatchFailedError) Unwrap() error { return ErrBatchFailed }
