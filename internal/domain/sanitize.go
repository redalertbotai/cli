package domain

import "strings"

// SanitizeControl removes ANSI/OSC and other control characters from terminal
// output while preserving newlines and tabs.
func SanitizeControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
