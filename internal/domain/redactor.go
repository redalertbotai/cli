package domain

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// redactedMarker replaces every masked value.
const redactedMarker = "[REDACTED]"

// sensitiveNames lists the configuration keys whose values must never appear
// in logs or errors. Matching is case-insensitive.
var sensitiveNames = `REDALERT_API_KEY|SAAS_API_KEY|REDALERT_LLM_API_KEY|LLM_API_KEY|llm-api-key|apiKey|api_key|api-key`

var (
	// authorizationPattern masks the value of an Authorization header while
	// preserving closing quotes/backticks when the value is delimited.
	authorizationPattern = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|` + "`[^`\r\n]*`" + `|[^\r\n]+)`)

	// keyAssignmentPattern masks values assigned to sensitive names in
	// NAME=value, quoted YAML/JSON forms and backtick-delimited forms.
	keyAssignmentPattern = regexp.MustCompile(`(?i)((?:` + sensitiveNames + `)["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|` + "`[^`\r\n]*`" + `|[^\s"'\r\n` + "`" + `]+)`)
)

// Redactor masks credentials and known secret values in text that may reach
// logs, errors or reports. The zero value redacts header and key patterns only.
type Redactor struct {
	mu      sync.RWMutex
	secrets []string
}

// NewRedactor returns a Redactor that also masks every non-empty value in
// knownSecrets wherever it appears verbatim.
func NewRedactor(knownSecrets ...string) *Redactor {
	r := &Redactor{}
	r.AddSecrets(knownSecrets...)
	return r
}

// AddSecrets registers additional non-empty literal secrets to mask. It is
// safe to call concurrently with Redact and from multiple goroutines.
func (r *Redactor) AddSecrets(knownSecrets ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	merged := make([]string, 0, len(r.secrets)+len(knownSecrets))
	seen := make(map[string]bool, len(r.secrets)+len(knownSecrets))
	for _, s := range r.secrets {
		if !seen[s] {
			seen[s] = true
			merged = append(merged, s)
		}
	}
	for _, s := range knownSecrets {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		merged = append(merged, s)
	}
	// Longest first so that overlapping secrets are masked completely.
	sort.SliceStable(merged, func(i, j int) bool { return len(merged[i]) > len(merged[j]) })
	r.secrets = merged
}

// Redact returns in with Authorization values, sensitive key assignments and
// every known secret value masked. The input is not modified.
func (r *Redactor) Redact(in string) string {
	out := maskPatternValue(authorizationPattern, in)
	out = maskPatternValue(keyAssignmentPattern, out)
	if r == nil {
		return out
	}
	r.mu.RLock()
	secrets := append([]string(nil), r.secrets...)
	r.mu.RUnlock()
	for _, s := range secrets {
		out = strings.ReplaceAll(out, s, redactedMarker)
	}
	return out
}

func maskPatternValue(pattern *regexp.Regexp, in string) string {
	return pattern.ReplaceAllStringFunc(in, func(match string) string {
		sub := pattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return redactedMarker
		}
		prefix := sub[1]
		value := strings.TrimPrefix(match, prefix)
		if len(value) >= 2 {
			first, last := value[0], value[len(value)-1]
			if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
				return prefix + string(first) + redactedMarker + string(last)
			}
		}
		return prefix + redactedMarker
	})
}
