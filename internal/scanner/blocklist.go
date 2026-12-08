package scanner

import (
	"path"
	"strings"
)

// sensitivePatterns is the unconditional blocklist of files that must never be
// read or sent for analysis. Patterns are matched against the base name only,
// using path.Match semantics. This list is intentionally not configurable.
var sensitivePatterns = []string{
	".env",
	".env.*",
	"*.pem",
	"*.key",
	"*.p12",
	"*.pfx",
	"id_rsa*",
	"id_ed25519*",
	"*.credentials",
}

// IsSensitive reports whether the entry at rel matches the sensitive blocklist.
// It is a pure name check: callers must invoke it before opening the file, so
// blocklisted content is never read.
func IsSensitive(rel string) bool {
	name := strings.ToLower(path.Base(strings.ReplaceAll(rel, "\\", "/")))
	for _, pattern := range sensitivePatterns {
		if ok, err := path.Match(pattern, name); err == nil && ok {
			return true
		}
	}
	return false
}

// lockfiles are dependency lock files. They are skipped as ignored: their
// resolved versions are noisy and the manifests already drive SCA.
var lockfiles = map[string]struct{}{
	"package-lock.json": {},
	"yarn.lock":         {},
	"pnpm-lock.yaml":    {},
	"Cargo.lock":        {},
	"poetry.lock":       {},
	"go.sum":            {},
}

// IsLockfile reports whether the entry at rel is a dependency lock file.
func IsLockfile(rel string) bool {
	_, ok := lockfiles[path.Base(strings.ReplaceAll(rel, "\\", "/"))]
	return ok
}
