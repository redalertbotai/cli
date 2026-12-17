package config

import (
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "https public host", raw: "https://api.redalertbot.ai", wantErr: false},
		{name: "http localhost", raw: "http://localhost:8080", wantErr: false},
		{name: "http loopback ipv4", raw: "http://127.0.0.1:9000", wantErr: false},
		{name: "http loopback ipv6", raw: "http://[::1]:9000", wantErr: false},
		{name: "http public host rejected", raw: "http://example.com", wantErr: true},
		{name: "empty rejected", raw: "", wantErr: true},
		{name: "missing host rejected", raw: "https://", wantErr: true},
		{name: "unsupported scheme rejected", raw: "ftp://example.com", wantErr: true},
		{name: "embedded credentials rejected", raw: "https://user:pass@example.com", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateURL(tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateURL(%q) error = %v, wantErr %v", tc.raw, err, tc.wantErr)
			}
		})
	}
}

func TestValidateURLErrorIsActionable(t *testing.T) {
	err := ValidateURL("http://example.com")
	if err == nil {
		t.Fatal("expected error")
	}
	if msg := err.Error(); !strings.Contains(msg, "https://") {
		t.Fatalf("error should suggest https://, got %q", msg)
	}
}
