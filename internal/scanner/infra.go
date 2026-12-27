package scanner

import (
	"path"
	"strings"
)

// Infrastructure languages reported for curated infrastructure files. They are
// the languages the slicer maps to RoleConfig without AST parsing.
const (
	infraLanguageYAML       = "yaml"
	infraLanguageDockerfile = "dockerfile"
	infraLanguageShell      = "shell"
	infraLanguagePowerShell = "powershell"
)

// InfraLanguage reports the language of a curated infrastructure file
// identified by its slash-separated path relative to the root. The curated list
// is closed and ordered:
//
//   - anything under dockerfiles/ (at any depth): Dockerfile names map to
//     dockerfile, .sh to shell, .ps1 to powershell, .yml/.yaml to yaml, and any
//     other file in the directory falls back to dockerfile so nothing in the
//     curated directory stays invisible;
//   - Dockerfile names at any depth: base == "Dockerfile", or a Dockerfile
//     variant whose name ends with a Dockerfile token such as
//     "Dockerfile.dev" or "app.Dockerfile". Non-Dockerfile extensions like
//     "Dockerfile.md" are not treated as Dockerfiles.
//   - CI workflows (.github/workflows/*.yml|yaml), compose files and
//     .goreleaser YAML;
//   - shell and PowerShell scripts under scripts/** and directly at the scan
//     root (rel == base).
//
// The boolean is false when rel is not in the curated list. Matching is
// case-sensitive, as the tools that read these files are.
func InfraLanguage(rel string) (string, bool) {
	rel = strings.TrimPrefix(path.Clean(strings.ReplaceAll(rel, "\\", "/")), "./")
	base := path.Base(rel)

	switch {
	case strings.HasPrefix(rel, "dockerfiles/"):
		return dockerfilesLanguage(base), true
	case isDockerfileName(base):
		return infraLanguageDockerfile, true
	case strings.HasPrefix(rel, ".github/workflows/") && hasYAMLExt(base):
		return infraLanguageYAML, true
	case strings.HasPrefix(base, "docker-compose") && hasYAMLExt(base):
		return infraLanguageYAML, true
	case base == ".goreleaser.yml" || base == ".goreleaser.yaml":
		return infraLanguageYAML, true
	case strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(base, ".sh"):
		return infraLanguageShell, true
	case strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(base, ".ps1"):
		return infraLanguagePowerShell, true
	case rel == base && strings.HasSuffix(base, ".sh"):
		return infraLanguageShell, true
	case rel == base && strings.HasSuffix(base, ".ps1"):
		return infraLanguagePowerShell, true
	default:
		return "", false
	}
}

// isDockerfileName reports whether base is a Dockerfile name: exactly
// "Dockerfile", or a variant that starts with the "Dockerfile." prefix or ends
// with the ".Dockerfile" suffix. A variant only qualifies when its tail segment
// (after the token) is a short Dockerfile token rather than a documentation or
// backup extension, so "Dockerfile.api" and "app.Dockerfile" match while
// "Dockerfile.md" and "Dockerfile.bak" do not.
func isDockerfileName(base string) bool {
	if base == "Dockerfile" {
		return true
	}
	if tail, ok := strings.CutPrefix(base, "Dockerfile."); ok {
		return isDockerfileToken(tail)
	}
	if stem, ok := strings.CutSuffix(base, ".Dockerfile"); ok {
		return stem != ""
	}
	return false
}

// isDockerfileToken reports whether tail is a non-empty Dockerfile variant
// token (letters/digits/underscore/dash only), rejecting recognised non-
// Dockerfile extensions such as markdown or backup suffixes.
func isDockerfileToken(tail string) bool {
	if tail == "" {
		return false
	}
	if _, docExt := nonDockerfileExtensions[strings.ToLower(tail)]; docExt {
		return false
	}
	for _, r := range tail {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// nonDockerfileExtensions are document/backup extensions that must not be
// treated as Dockerfile variants even though they share the "Dockerfile."
// prefix (for example docs/Dockerfile.md or app.Dockerfile.bak).
var nonDockerfileExtensions = map[string]struct{}{
	"md": {}, "markdown": {}, "txt": {}, "bak": {}, "bakup": {}, "orig": {},
	"rst": {}, "adoc": {}, "html": {}, "pdf": {},
}

// dockerfilesLanguage maps a file under dockerfiles/ to its curated language.
// Dockerfile names stay dockerfile, scripts keep their shell language and YAML
// keeps yaml; anything else falls back to dockerfile so the directory never
// yields invisible files.
func dockerfilesLanguage(base string) string {
	switch {
	case isDockerfileName(base):
		return infraLanguageDockerfile
	case strings.HasSuffix(base, ".sh"):
		return infraLanguageShell
	case strings.HasSuffix(base, ".ps1"):
		return infraLanguagePowerShell
	case hasYAMLExt(base):
		return infraLanguageYAML
	default:
		return infraLanguageDockerfile
	}
}

// hasYAMLExt reports whether name ends with .yml or .yaml.
func hasYAMLExt(name string) bool {
	return strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")
}
