package domain

import (
	"fmt"
	"strings"
)

// Supported report languages. Canonical values are sent to the API and used by
// the report renderers.
const (
	DefaultLanguage          = "en"
	LanguageEnglish          = "en"
	LanguagePortugueseBrazil = "pt-BR"
)

// NormalizeLanguage validates a language identifier and returns its canonical
// form. It is case-insensitive, trims surrounding whitespace and maps the
// known alias "pt" to "pt-BR".
func NormalizeLanguage(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LanguageEnglish:
		return LanguageEnglish, nil
	case "pt", "pt-br":
		return LanguagePortugueseBrazil, nil
	default:
		return "", fmt.Errorf("unsupported language %q: supported values are en and pt-BR", raw)
	}
}
