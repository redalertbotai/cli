package scanner

import (
	"fmt"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// ignoreRule is one parsed, non-empty line of a .gitignore or .redalertignore
// file.
type ignoreRule struct {
	// pattern is the glob without leading "/" or trailing "/".
	pattern string
	// negate is true for "!" rules, which re-include a previously excluded path.
	negate bool
	// dirOnly is true for "dir/" rules, which apply to directories only.
	dirOnly bool
	// anchored is true when the pattern contains a "/" (other than a trailing
	// one) and is therefore matched against the full relative path. Otherwise
	// it is matched against the entry's base name at any depth.
	anchored bool
}

// IgnoreMatcher applies .gitignore and .redalertignore rules to relative,
// slash-separated paths. It is pure: it performs no I/O.
//
// Supported syntax: "#" comments, blank lines, "!" negation, "/" anchoring,
// "dir/" directory-only rules and the wildcards "*", "?" and "**" (via
// doublestar/v4).
//
// Known limitation: POSIX escapes such as "\ " or "\#" and bracket
// expressions "[...]" are not interpreted by this parser and are documented as
// unsupported in the README.
type IgnoreMatcher struct {
	rules []ignoreRule
}

// NewIgnoreMatcher parses each ignore file content in order. Later rules take
// precedence over earlier ones, as in git, so pass .gitignore before
// .redalertignore. It returns an error when a pattern is malformed.
func NewIgnoreMatcher(contents ...string) (*IgnoreMatcher, error) {
	m := &IgnoreMatcher{}
	for _, content := range contents {
		for lineNo, rawLine := range strings.Split(content, "\n") {
			rule, ok, err := parseIgnoreLine(rawLine)
			if err != nil {
				return nil, fmt.Errorf("ignore line %d: %w", lineNo+1, err)
			}
			if ok {
				m.rules = append(m.rules, rule)
			}
		}
	}
	return m, nil
}

// parseIgnoreLine converts one source line into a rule. The boolean result is
// false for lines that carry no rule (comments and blank lines).
func parseIgnoreLine(raw string) (ignoreRule, bool, error) {
	line := strings.TrimRight(raw, " \t\r")
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false, nil
	}

	var rule ignoreRule
	if strings.HasPrefix(line, "!") {
		rule.negate = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		rule.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if strings.HasPrefix(line, "/") {
		rule.anchored = true
		line = strings.TrimPrefix(line, "/")
	} else if strings.Contains(line, "/") {
		rule.anchored = true
	}
	if line == "" {
		return ignoreRule{}, false, nil
	}
	if !doublestar.ValidatePattern(line) {
		return ignoreRule{}, false, fmt.Errorf("malformed pattern %q", line)
	}
	rule.pattern = line
	return rule, true, nil
}

// Match reports whether rel is excluded by the rules. rel is relative to the
// scan root and uses forward slashes. isDir must be true when rel names a
// directory.
//
// Like git, an excluded ancestor directory excludes everything beneath it, so
// every prefix of rel is evaluated before the final result is returned.
func (m *IgnoreMatcher) Match(rel string, isDir bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	rel = strings.Trim(path.Clean(rel), "/")
	if rel == "" || rel == "." {
		return false
	}
	segments := strings.Split(rel, "/")
	for i := range segments {
		prefix := strings.Join(segments[:i+1], "/")
		prefixIsDir := i < len(segments)-1 || isDir
		if m.ignoredEntry(prefix, prefixIsDir) {
			return true
		}
	}
	return false
}

// ignoredEntry applies the rules to a single path in order; the last matching
// rule decides.
func (m *IgnoreMatcher) ignoredEntry(p string, isDir bool) bool {
	ignored := false
	for _, rule := range m.rules {
		if rule.dirOnly && !isDir {
			continue
		}
		if rule.matches(p) {
			ignored = !rule.negate
		}
	}
	return ignored
}

// matches reports whether the rule's glob matches the slash-separated path p.
// Patterns that cannot be evaluated never match; they are rejected up front by
// NewIgnoreMatcher.
func (r ignoreRule) matches(p string) bool {
	target := p
	if !r.anchored {
		target = path.Base(p)
	}
	ok, err := doublestar.Match(r.pattern, target)
	return err == nil && ok
}

// DefaultIgnoreRules are the built-in directory and minified-asset exclusions
// applied before any user .gitignore or .redalertignore rules. They are
// expressed in the same syntax as ignore files.
const DefaultIgnoreRules = `.git/
node_modules/
target/
vendor/
.venv/
__pycache__/
dist/
build/
.idea/
.vscode/
*.min.js
`
