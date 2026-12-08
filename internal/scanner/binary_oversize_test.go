package scanner

import (
	"bytes"
	"testing"
)

func TestIsBinary(t *testing.T) {
	if !IsBinary([]byte("abc\x00def")) {
		t.Error("null byte must mark content as binary")
	}
	if IsBinary([]byte("plain text\n")) {
		t.Error("plain text must not be binary")
	}
	if IsBinary(nil) {
		t.Error("empty content must not be binary")
	}
}

func TestIsBinaryOnlySniffsFirst512Bytes(t *testing.T) {
	late := append(bytes.Repeat([]byte("a"), 512), 0)
	if IsBinary(late) {
		t.Error("null byte beyond 512 bytes must not trigger binary detection")
	}
	early := append(bytes.Repeat([]byte("a"), 511), 0)
	if !IsBinary(early) {
		t.Error("null byte at offset 511 must trigger binary detection")
	}
}

func TestIsOversized(t *testing.T) {
	tests := []struct {
		size int64
		want bool
	}{
		{0, false},
		{MaxFileSizeBytes, false},
		{MaxFileSizeBytes + 1, true},
	}
	for _, tt := range tests {
		if got := IsOversized(tt.size); got != tt.want {
			t.Errorf("IsOversized(%d) = %v, want %v", tt.size, got, tt.want)
		}
	}
}
