package domain

import (
	"regexp"
	"sort"
	"strings"
)

// redactedMarker replaces every masked value.
const redactedMarker = "[REDACTED]"

// sensitiveNames lists the configuration keys whose values must never appear
// in logs or errors. Matching is case-insensitive.
var sensitiveNames = `REDALERT_API_KEY|SAAS_API_KEY|llm-api-key|LLM_API_KEY|REDALERT_LLM_API_KEY`

var (
	// authorizationPattern masks the value of an Authorization header,
	// keeping the header name. Example: "Authorization: Bearer abc" -> "Authorization: [REDACTED]".
	authorizationPattern = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)[^\r\n]+`)

	// keyAssignmentPattern masks values assigned to sensitive names, in either
	// "NAME=value", "NAME: value" or quoted YAML forms.
	keyAssignmentPattern = regexp.MustCompile(`(?i)((?:` + sensitiveNames + `)\s*[:=]\s*["']?)[^\s"'\r\n]+`)
)

// Redactor masks credentials and known secret values in text that may reach
// logs, errors or reports. The zero value redacts header and key patterns only.
type Redactor struct {
	secrets []string
}

// NewRedactor returns a Redactor that also masks every non-empty value in
// knownSecrets wherever it appears verbatim.
func NewRedactor(knownSecrets ...string) *Redactor {
	cleaned := make([]string, 0, len(knownSecrets))
	for _, s := range knownSecrets {
		if s != "" {
			cleaned = append(cleaned, s)
		}
	}
	// Longest first so that overlapping secrets are masked completely.
	sort.SliceStable(cleaned, func(i, j int) bool { return len(cleaned[i]) > len(cleaned[j]) })
	return &Redactor{secrets: cleaned}
}

// Redact returns in with Authorization values, sensitive key assignments and
// every known secret value masked. The input is not modified.
func (r *Redactor) Redact(in string) string {
	out := authorizationPattern.ReplaceAllString(in, "${1}"+redactedMarker)
	out = keyAssignmentPattern.ReplaceAllString(out, "${1}"+redactedMarker)
	if r == nil {
		return out
	}
	for _, s := range r.secrets {
		out = strings.ReplaceAll(out, s, redactedMarker)
	}
	return out
}
