package domain

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSentinelsMatchThroughWrapping(t *testing.T) {
	sentinels := []error{
		ErrUnauthorized,
		ErrTenantSuspended,
		ErrPayloadTooLarge,
		ErrLLMOverrideRejected,
		ErrBatchRejected,
		ErrBatchFailed,
		ErrPollTimeout,
	}
	for _, s := range sentinels {
		wrapped := fmt.Errorf("submit batch 1: %w", s)
		if !errors.Is(wrapped, s) {
			t.Errorf("errors.Is(wrapped, %v) = false, want true", s)
		}
	}
}

func TestSentinelsAreDistinct(t *testing.T) {
	if errors.Is(ErrUnauthorized, ErrTenantSuspended) {
		t.Fatal("ErrUnauthorized must not match ErrTenantSuspended")
	}
	if errors.Is(ErrBatchFailed, ErrPayloadTooLarge) {
		t.Fatal("ErrBatchFailed must not match ErrPayloadTooLarge")
	}
}

func TestPayloadTooLargeErrorExtractsDetails(t *testing.T) {
	local := &PayloadTooLargeError{Local: true, MaxPayloadChars: 500000}
	wrapped := fmt.Errorf("batch 3: %w", local)

	if !errors.Is(wrapped, ErrPayloadTooLarge) {
		t.Fatal("errors.Is should match ErrPayloadTooLarge through PayloadTooLargeError")
	}
	var got *PayloadTooLargeError
	if !errors.As(wrapped, &got) {
		t.Fatal("errors.As should extract *PayloadTooLargeError")
	}
	if !got.Local || got.MaxPayloadChars != 500000 {
		t.Fatalf("extracted details = %+v, want Local=true MaxPayloadChars=500000", got)
	}
	if !strings.Contains(local.Error(), "500000") {
		t.Fatalf("Error() = %q, want it to mention the limit", local.Error())
	}
}

func TestPayloadTooLargeErrorWithoutKnownLimit(t *testing.T) {
	err := &PayloadTooLargeError{}
	if err.Error() != ErrPayloadTooLarge.Error() {
		t.Fatalf("Error() = %q, want sentinel message when limit unknown", err.Error())
	}
}

func TestBatchFailedErrorExtractsCode(t *testing.T) {
	wrapped := fmt.Errorf("poll batch 2: %w", &BatchFailedError{Code: "MODEL_TIMEOUT"})

	if !errors.Is(wrapped, ErrBatchFailed) {
		t.Fatal("errors.Is should match ErrBatchFailed through BatchFailedError")
	}
	var got *BatchFailedError
	if !errors.As(wrapped, &got) {
		t.Fatal("errors.As should extract *BatchFailedError")
	}
	if got.Code != "MODEL_TIMEOUT" {
		t.Fatalf("Code = %q, want MODEL_TIMEOUT", got.Code)
	}
	if !strings.Contains(wrapped.Error(), "MODEL_TIMEOUT") {
		t.Fatalf("Error() = %q, want it to include the code", wrapped.Error())
	}
}

func TestBatchFailedErrorWithoutCode(t *testing.T) {
	err := &BatchFailedError{}
	if err.Error() != ErrBatchFailed.Error() {
		t.Fatalf("Error() = %q, want sentinel message when code empty", err.Error())
	}
}

func TestRateLimitAndQuotaSentinelsAreTerminalAndDistinct(t *testing.T) {
	for _, s := range []error{ErrRateLimited, ErrQuotaExceeded} {
		wrapped := fmt.Errorf("submit batch 1: %w", s)
		if !errors.Is(wrapped, s) {
			t.Errorf("errors.Is(wrapped, %v) = false, want true", s)
		}
	}
	if errors.Is(ErrRateLimited, ErrQuotaExceeded) || errors.Is(ErrQuotaExceeded, ErrRateLimited) {
		t.Fatal("ErrRateLimited and ErrQuotaExceeded must be distinct")
	}
	if errors.Is(ErrRateLimited, ErrPollTimeout) || errors.Is(ErrQuotaExceeded, ErrBatchFailed) {
		t.Fatal("rate/quota sentinels must not alias other sentinels")
	}
}
