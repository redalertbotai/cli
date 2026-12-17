package scanner

// MaxFileSizeBytes is the largest file, in bytes, that the scanner analyzes.
// Larger files are skipped as oversized rather than truncated mid-syntax.
const MaxFileSizeBytes int64 = 256 * 1024

// IsOversized reports whether a file of sizeBytes exceeds MaxFileSizeBytes.
func IsOversized(sizeBytes int64) bool {
	return sizeBytes > MaxFileSizeBytes
}
