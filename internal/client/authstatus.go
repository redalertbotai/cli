package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/redalertbotai/cli/internal/domain"
)

// authStatusWire is the JSON body of GET /v1/cli/auth/status.
type authStatusWire struct {
	Valid           bool   `json:"valid"`
	TenantSlug      string `json:"tenantSlug"`
	Plan            string `json:"plan"`
	QuotaRemaining  *int64 `json:"quotaRemaining"`
	MaxPayloadChars int    `json:"maxPayloadChars"`
}

// CheckAuthStatus calls GET /v1/cli/auth/status and returns the tenant state.
// HTTP 401 maps to domain.ErrUnauthorized and HTTP 403 maps to
// domain.ErrTenantSuspended; both are terminal. Other statuses return a generic
// error that does not include the response body or the API key.
func (c *Client) CheckAuthStatus(ctx context.Context) (domain.AuthStatus, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "v1/cli/auth/status", nil, "")
	if err != nil {
		return domain.AuthStatus{}, fmt.Errorf("check auth status: %w", err)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return domain.AuthStatus{}, fmt.Errorf("check auth status: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()

	switch resp.StatusCode {
	case http.StatusOK:
		var wire authStatusWire
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&wire); err != nil {
			return domain.AuthStatus{}, fmt.Errorf("check auth status: decode response: %w", err)
		}
		status := domain.AuthStatus{
			Valid:           wire.Valid,
			TenantSlug:      wire.TenantSlug,
			Plan:            wire.Plan,
			MaxPayloadChars: wire.MaxPayloadChars,
		}
		// A missing quotaRemaining is "unknown", distinct from an explicit 0.
		if wire.QuotaRemaining != nil {
			status.QuotaRemaining = *wire.QuotaRemaining
			status.QuotaKnown = true
		}
		return status, nil
	case http.StatusUnauthorized:
		return domain.AuthStatus{}, fmt.Errorf("check auth status: %w", domain.ErrUnauthorized)
	case http.StatusForbidden:
		return domain.AuthStatus{}, fmt.Errorf("check auth status: %w", domain.ErrTenantSuspended)
	default:
		return domain.AuthStatus{}, fmt.Errorf("check auth status: unexpected HTTP status %d", resp.StatusCode)
	}
}
