package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func newAuthTestClient(t *testing.T, status int, body string) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/cli/auth/status" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	c := New(mustURL(t, srv.URL), "key", "ua", Options{HTTPDoer: srv.Client()})
	return c, srv.Close
}

func TestCheckAuthStatusOK(t *testing.T) {
	c, done := newAuthTestClient(t, http.StatusOK,
		`{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`)
	defer done()

	got, err := c.CheckAuthStatus(context.Background())
	if err != nil {
		t.Fatalf("CheckAuthStatus: %v", err)
	}
	want := domain.AuthStatus{Valid: true, TenantSlug: "acme", Plan: "pro", QuotaRemaining: 42, QuotaKnown: true, MaxPayloadChars: 500000}
	if got != want {
		t.Fatalf("AuthStatus = %+v, want %+v", got, want)
	}
}

func TestCheckAuthStatusQuotaPresence(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantQuota int64
		wantKnown bool
	}{
		{
			name:      "present positive",
			body:      `{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`,
			wantQuota: 42,
			wantKnown: true,
		},
		{
			name:      "absent is unknown",
			body:      `{"valid":true,"tenantSlug":"acme","plan":"unlimited","maxPayloadChars":500000}`,
			wantQuota: 0,
			wantKnown: false,
		},
		{
			name:      "explicit zero is known",
			body:      `{"valid":true,"tenantSlug":"acme","plan":"TRIAL","quotaRemaining":0,"maxPayloadChars":500000}`,
			wantQuota: 0,
			wantKnown: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, done := newAuthTestClient(t, http.StatusOK, tt.body)
			defer done()

			got, err := c.CheckAuthStatus(context.Background())
			if err != nil {
				t.Fatalf("CheckAuthStatus: %v", err)
			}
			if got.QuotaKnown != tt.wantKnown {
				t.Fatalf("QuotaKnown = %v, want %v", got.QuotaKnown, tt.wantKnown)
			}
			if got.QuotaRemaining != tt.wantQuota {
				t.Fatalf("QuotaRemaining = %d, want %d", got.QuotaRemaining, tt.wantQuota)
			}
		})
	}
}

func TestCheckAuthStatusUnauthorized(t *testing.T) {
	c, done := newAuthTestClient(t, http.StatusUnauthorized, `{"error":"bad key"}`)
	defer done()

	_, err := c.CheckAuthStatus(context.Background())
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("error = %v, want ErrUnauthorized", err)
	}
}

func TestCheckAuthStatusForbiddenMapsToSuspended(t *testing.T) {
	c, done := newAuthTestClient(t, http.StatusForbidden, `{"error":"suspended"}`)
	defer done()

	_, err := c.CheckAuthStatus(context.Background())
	if !errors.Is(err, domain.ErrTenantSuspended) {
		t.Fatalf("error = %v, want ErrTenantSuspended", err)
	}
}

func TestCheckAuthStatusUnexpectedStatus(t *testing.T) {
	c, done := newAuthTestClient(t, http.StatusTeapot, `secret body`)
	defer done()

	_, err := c.CheckAuthStatus(context.Background())
	if err == nil {
		t.Fatal("expected error for unexpected status")
	}
	if errors.Is(err, domain.ErrUnauthorized) || errors.Is(err, domain.ErrTenantSuspended) {
		t.Fatalf("unexpected sentinel mapping: %v", err)
	}
}

func TestCheckAuthStatusMalformedJSON(t *testing.T) {
	c, done := newAuthTestClient(t, http.StatusOK, `{not json`)
	defer done()

	if _, err := c.CheckAuthStatus(context.Background()); err == nil {
		t.Fatal("expected decode error")
	}
}
