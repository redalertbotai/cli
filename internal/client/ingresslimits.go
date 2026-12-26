package client

import (
	"context"
	"encoding/json"
	"errors"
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
// other endpoints. HTTP 429 waits within the MaxRateWait budget and retries
// once per granted wait without consuming MaxRetries; when the budget is spent
// it returns ErrRateLimited, and quota exhaustion returns ErrQuotaExceeded.
// Other statuses return a generic error without body content.
//
// When Options.Progress is set, a non-quota 429 emits ProgressRateLimitWait
// before sleeping and ProgressRateLimitEnd after the sleep returns (success or
// cancellation). The local rate budget and the DEBUG log are unchanged. The
// batch index is zero because ingress limits are a single pre-flight call.
func (c *Client) CheckIngressLimits(ctx context.Context) (domain.IngressLimits, error) {
	budget := rateBudget{max: c.opts.MaxRateWait}
	progress := c.progress()
	for {
		limits, rl, err := c.fetchIngressLimits(ctx)
		if err != nil {
			return domain.IngressLimits{}, err
		}
		if rl == nil {
			return limits, nil
		}
		if rl.quota {
			return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", domain.ErrQuotaExceeded)
		}
		wait := rateLimitWait(rl)
		if !budget.afford(wait) {
			return domain.IngressLimits{}, fmt.Errorf("check ingress limits: %w", domain.ErrRateLimited)
		}
		c.logger().Debug("rate limited; retrying ingress limits",
			"rate_limited", true,
			"rate_limit_wait_ms", wait.Milliseconds(),
			"rate_limit_limit", rl.limit,
			"code", rl.code,
		)
		progress.emit(ProgressEvent{Kind: ProgressRateLimitWait, Wait: wait})
		sleepErr := c.opts.Sleeper.Sleep(ctx, wait)
		progress.emit(ProgressEvent{Kind: ProgressRateLimitEnd})
		if sleepErr != nil {
			return domain.IngressLimits{}, fmt.Errorf("check ingress limits: wait aborted: %w", sleepErr)
		}
		budget.spend(wait)
	}
}

// fetchIngressLimits performs one GET of the ingress limits. It returns a
// non-nil *rateLimitError when the server answered 429.
func (c *Client) fetchIngressLimits(ctx context.Context) (domain.IngressLimits, *rateLimitError, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "v1/analysis/ingress-limits", nil, "")
	if err != nil {
		return domain.IngressLimits{}, nil, fmt.Errorf("check ingress limits: %w", err)
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return domain.IngressLimits{}, nil, fmt.Errorf("check ingress limits: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr := readAPIError(resp.Body)
		rlErr := classifyRateLimit(resp, apiErr, "check ingress limits", codeSuffix(apiErr.Code), c.opts.Clock.Now())
		var rl *rateLimitError
		if errors.As(rlErr, &rl) {
			return domain.IngressLimits{}, rl, nil
		}
		return domain.IngressLimits{}, nil, fmt.Errorf("check ingress limits: %w", domain.ErrRateLimited)
	}
	limits, err := decodeIngressResponse(resp)
	return limits, nil, err
}

// decodeIngressResponse maps a non-429 response to limits or a generic error.
func decodeIngressResponse(resp *http.Response) (domain.IngressLimits, error) {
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

// codeSuffix renders the backend code as a message suffix, or "" when absent.
func codeSuffix(code string) string {
	if code == "" {
		return ""
	}
	return " code=" + code
}
