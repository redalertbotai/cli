package domain

import "strings"

// SanitizeControl removes ANSI/OSC and other control characters from terminal
// output while preserving newlines and tabs. It also strips C1 controls
// (U+0080-U+009F), which include 8-bit CSI/OSC introducers, and Unicode
// bidirectional formatting controls that can visually reorder report text.
func SanitizeControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		if isBidiControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// isBidiControl reports whether r is a Unicode bidirectional formatting
// control that can visually reorder adjacent text.
func isBidiControl(r rune) bool {
	switch r {
	case '\u061c', // Arabic letter mark
		'\u200e', '\u200f', // LRM, RLM
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // LRE, RLE, PDF, LRO, RLO
		'\u2066', '\u2067', '\u2068', '\u2069': // LRI, RLI, FSI, PDI
		return true
	}
	return false
}
