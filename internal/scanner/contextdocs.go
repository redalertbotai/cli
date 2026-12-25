package scanner

import "strings"

// DefaultProjectDocsMaxBytes is the default total byte budget for project
// documentation sent as context when --include-project-docs is enabled.
const DefaultProjectDocsMaxBytes = 32 * 1024

// IsProjectDoc reports whether rel is project documentation eligible as
// transversal context: the root README.md, or a *.md file directly inside
// docs/ (not recursive). Matching is case-sensitive. rel must be a
// slash-separated path relative to the root.
//
// IsProjectDoc is pure: it never touches the filesystem.
func IsProjectDoc(rel string) bool {
	rel = normalizeContextPath(rel)
	if rel == "README.md" {
		return true
	}
	if !strings.HasPrefix(rel, "docs/") || !strings.HasSuffix(rel, ".md") {
		return false
	}
	rest := strings.TrimPrefix(rel, "docs/")
	return rest != "" && !strings.Contains(rest, "/")
}
