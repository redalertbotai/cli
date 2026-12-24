package domain

import "testing"

func TestSanitizeControlStripsANSIC1AndBidiControls(t *testing.T) {
	in := "ok\nline\tvalue\x1b[31mred\x07\x7f\u009b31m\u009d0;title\x07\u202eelbash\u200f\u061c\u2066x\u2069"
	got := SanitizeControl(in)
	want := "ok\nline\tvalue[31mred31m0;titleelbashx"
	if got != want {
		t.Fatalf("SanitizeControl(%q) = %q, want %q", in, got, want)
	}
}

func TestSanitizeControlPreservesUnicodeText(t *testing.T) {
	in := "Ação — relatório 中文 🙂"
	if got := SanitizeControl(in); got != in {
		t.Fatalf("SanitizeControl(%q) = %q, want unchanged", in, got)
	}
}
