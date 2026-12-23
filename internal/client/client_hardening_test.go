package client

import (
	"net/http"
	"strings"
	"testing"
)

func TestNewDoerSetsTimeouts(t *testing.T) {
	hc := NewDoer(Options{Concurrency: 2})
	if hc.Timeout != defaultHTTPTimeout {
		t.Fatalf("Timeout = %v, want %v", hc.Timeout, defaultHTTPTimeout)
	}
	tr, ok := hc.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T", hc.Transport)
	}
	if tr.ResponseHeaderTimeout != defaultResponseHeaderTimeout {
		t.Fatalf("ResponseHeaderTimeout = %v, want %v", tr.ResponseHeaderTimeout, defaultResponseHeaderTimeout)
	}
}

func TestNewDoerRedirectPolicy(t *testing.T) {
	hc := NewDoer(Options{})
	original := &http.Request{URL: mustURL(t, "https://api.redalertbot.ai/v1/cli/analyses")}
	via := []*http.Request{original}

	tests := []struct {
		name    string
		target  string
		via     []*http.Request
		wantErr string
	}{
		{name: "same https host allowed", target: "https://api.redalertbot.ai/v2/x", via: via},
		{name: "https downgrade rejected", target: "http://api.redalertbot.ai/v1/x", via: via, wantErr: "non-HTTPS"},
		{name: "cross host rejected", target: "https://evil.example.com/v1/x", via: via, wantErr: "cross-host"},
		{name: "too many redirects", target: "https://api.redalertbot.ai/v1/x", via: []*http.Request{original, original, original}, wantErr: "too many"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &http.Request{URL: mustURL(t, tt.target)}
			err := hc.CheckRedirect(req, tt.via)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("CheckRedirect() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("CheckRedirect() error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
	if err := hc.CheckRedirect(&http.Request{URL: mustURL(t, "https://api.redalertbot.ai/x")}, nil); err != nil {
		t.Fatalf("CheckRedirect with empty via = %v, want nil", err)
	}
}
