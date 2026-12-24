package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/redalertbotai/cli/internal/domain"
)

type ingressLimitsWire struct {
	MaxDiffChars           int `json:"maxDiffChars"`
	MaxPayloadChars        int `json:"maxPayloadChars"`
	MaxRelatedContextItems int `json:"maxRelatedContextItems"`
	MaxRelatedContextChars int `json:"maxRelatedContextChars"`
}

// CheckIngressLimits calls GET /v1/analysis/ingress-limits and returns the
// effective runtime limits. HTTP 401/403 map to the same auth sentinels as the
// other endpoints; other statuses return a generic error without body content.
func (c *Client) CheckIngressLimits(ctx context.Context) (domain.IngressLimits, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "v1/analysis/ingress-limits", nil, "")
	if err != nil {
		return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", err)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()
	switch resp.StatusCode {
	case http.StatusOK:
		var wire ingressLimitsWire
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&wire); err != nil {
			return domain.IngressLimits{}, fmt.Errorf("check ingress limits: decode response: %w", err)
		}
		return domain.IngressLimits{
			MaxDiffChars:           wire.MaxDiffChars,
			MaxPayloadChars:        wire.MaxPayloadChars,
			MaxRelatedContextItems: wire.MaxRelatedContextItems,
			MaxRelatedContextChars: wire.MaxRelatedContextChars,
		}, nil
	case http.StatusUnauthorized:
		return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", domain.ErrUnauthorized)
	case http.StatusForbidden:
		return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", domain.ErrTenantSuspended)
	default:
		return domain.IngressLimits{}, fmt.Errorf("check ingress limits: unexpected HTTP status %d", resp.StatusCode)
	}
}
