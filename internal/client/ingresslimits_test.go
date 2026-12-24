package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckIngressLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/analysis/ingress-limits" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer key" {
			t.Errorf("Authorization = %q, want Bearer key", got)
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want GET", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"maxDiffChars":200000,"maxPayloadChars":150000,"maxRelatedContextItems":30,"maxRelatedContextChars":60000}`))
	}))
	defer srv.Close()
	c := New(mustURL(t, srv.URL), "key", "ua", Options{HTTPDoer: srv.Client()})
	got, err := c.CheckIngressLimits(context.Background())
	if err != nil {
		t.Fatalf("CheckIngressLimits: %v", err)
	}
	if got.MaxPayloadChars != 150000 || got.MaxDiffChars != 200000 || got.MaxRelatedContextItems != 30 || got.MaxRelatedContextChars != 60000 {
		t.Fatalf("limits = %+v", got)
	}
}

func TestCheckIngressLimitsAuthErrors(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
		}))
		c := New(mustURL(t, srv.URL), "key", "ua", Options{HTTPDoer: srv.Client()})
		_, err := c.CheckIngressLimits(context.Background())
		srv.Close()
		if err == nil {
			t.Fatalf("status %d: expected error", code)
		}
	}
}

func TestCheckIngressLimitsOmitsOptionalFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"maxPayloadChars":150000}`))
	}))
	defer srv.Close()
	c := New(mustURL(t, srv.URL), "key", "ua", Options{HTTPDoer: srv.Client()})
	got, err := c.CheckIngressLimits(context.Background())
	if err != nil {
		t.Fatalf("CheckIngressLimits: %v", err)
	}
	if got.MaxDiffChars != 0 || got.MaxPayloadChars != 150000 {
		t.Fatalf("limits = %+v, want omitted maxDiffChars=0 and maxPayloadChars=150000", got)
	}
}
