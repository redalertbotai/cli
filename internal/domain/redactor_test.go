package domain

import (
	"strings"
	"testing"
)

func TestRedactor(t *testing.T) {
	tests := []struct {
		name    string
		secrets []string
		input   string
		want    string
	}{
		{
			name:  "authorization bearer header",
			input: "Authorization: Bearer abc123",
			want:  "Authorization: [REDACTED]",
		},
		{
			name:  "authorization quoted value keeps closing quote",
			input: `Authorization: "Bearer abc123"`,
			want:  `Authorization: "[REDACTED]"`,
		},
		{
			name:  "authorization backtick value keeps backticks",
			input: "Authorization: `Bearer abc123`",
			want:  "Authorization: `[REDACTED]`",
		},
		{
			name:  "llm api key backtick value keeps backticks",
			input: "llm-api-key=`my-llm-key`",
			want:  "llm-api-key=`[REDACTED]`",
		},
		{
			name:  "json apiKey value keeps quotes",
			input: `{"apiKey":"sk-json-secret"}`,
			want:  `{"apiKey":"[REDACTED]"}`,
		},
		{
			name:  "api_key single quoted value keeps quote",
			input: `api_key: 'secret-value'`,
			want:  `api_key: '[REDACTED]'`,
		},
		{
			name:  "authorization lower case",
			input: "authorization=token xyz",
			want:  "authorization=[REDACTED]",
		},
		{
			name:  "redalert api key env assignment",
			input: "REDALERT_API_KEY=sk-live-999",
			want:  "REDALERT_API_KEY=[REDACTED]",
		},
		{
			name:  "saas api key assignment",
			input: "SAAS_API_KEY: secret-value",
			want:  "SAAS_API_KEY: [REDACTED]",
		},
		{
			name:  "llm-api-key quoted",
			input: `llm-api-key: "my-llm-key"`,
			want:  `llm-api-key: "[REDACTED]"`,
		},
		{
			name:    "known secret value verbatim",
			secrets: []string{"tok_ABC_123"},
			input:   "request failed for tok_ABC_123 at retry 2",
			want:    "request failed for [REDACTED] at retry 2",
		},
		{
			name:    "overlapping secrets fully masked",
			secrets: []string{"abc", "abcdef"},
			input:   "value=abcdef",
			want:    "value=[REDACTED]",
		},
		{
			name:  "unrelated text untouched",
			input: "scanning 42 files in 3 batches",
			want:  "scanning 42 files in 3 batches",
		},
		{
			name:    "empty secret ignored",
			secrets: []string{""},
			input:   "plain text",
			want:    "plain text",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewRedactor(tt.secrets...).Redact(tt.input)
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRedactorNilReceiverStillMasksPatterns(t *testing.T) {
	var r *Redactor
	got := r.Redact("Authorization: Bearer leak")
	if strings.Contains(got, "leak") {
		t.Fatalf("secret leaked: %q", got)
	}
}

func TestRedactorAddSecrets(t *testing.T) {
	r := NewRedactor("first-secret")
	r.AddSecrets("second-secret-123", "", "first-secret")

	if got := r.Redact("first-secret and second-secret-123"); got != "[REDACTED] and [REDACTED]" {
		t.Fatalf("Redact after AddSecrets = %q", got)
	}
	var nilRedactor *Redactor
	nilRedactor.AddSecrets("ignored")
}

func TestRedactorDoesNotLeakKnownSecret(t *testing.T) {
	const secret = "super-secret-value-42"
	r := NewRedactor(secret)
	inputs := []string{
		"plain " + secret,
		"REDALERT_API_KEY=" + secret,
		"Authorization: Bearer " + secret,
	}
	for _, in := range inputs {
		if got := r.Redact(in); strings.Contains(got, secret) {
			t.Fatalf("secret leaked in %q", got)
		}
	}
}
