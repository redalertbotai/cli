package scanner

import "bytes"

// binarySniffBytes is the number of leading bytes inspected for binary content.
const binarySniffBytes = 512

// IsBinary reports whether content looks binary, using the null-byte heuristic
// on its first 512 bytes. Callers pass the head of the file; only that prefix
// is inspected.
func IsBinary(content []byte) bool {
	if len(content) > binarySniffBytes {
		content = content[:binarySniffBytes]
	}
	return bytes.IndexByte(content, 0) >= 0
}
