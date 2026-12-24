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

// InfraLanguage reports the language of a curated infrastructure file (CI
// workflows, Dockerfiles, compose files, goreleaser config and install/e2e
// scripts) identified by its slash-separated path relative to the root. The
// boolean is false when rel is not in the curated list. Matching is
// case-sensitive, as the tools that read these files are.
func InfraLanguage(rel string) (string, bool) {
	rel = strings.TrimPrefix(path.Clean(strings.ReplaceAll(rel, "\\", "/")), "./")
	base := path.Base(rel)

	switch {
	case strings.HasPrefix(rel, ".github/workflows/") && hasYAMLExt(base):
		return infraLanguageYAML, true
	case base == "Dockerfile" || strings.HasPrefix(base, "Dockerfile."):
		return infraLanguageDockerfile, true
	case strings.HasPrefix(base, "docker-compose") && hasYAMLExt(base):
		return infraLanguageYAML, true
	case base == ".goreleaser.yml" || base == ".goreleaser.yaml":
		return infraLanguageYAML, true
	case strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(base, ".sh"):
		return infraLanguageShell, true
	case strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(base, ".ps1"):
		return infraLanguagePowerShell, true
	default:
		return "", false
	}
}

// hasYAMLExt reports whether name ends with .yml or .yaml.
func hasYAMLExt(name string) bool {
	return strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")
}
