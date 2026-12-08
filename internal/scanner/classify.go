package scanner

import (
	"path"
	"path/filepath"
	"strings"
)

// Ecosystem names reported for dependency manifests.
const (
	EcosystemMaven     = "maven"
	EcosystemGradle    = "gradle"
	EcosystemNPM       = "npm"
	EcosystemPyPI      = "pypi"
	EcosystemGo        = "go"
	EcosystemCargo     = "cargo"
	EcosystemRubyGems  = "rubygems"
	EcosystemPackagist = "packagist"
)

// manifestEcosystems maps well-known dependency manifest base names to their
// ecosystem. Names are matched case-sensitively, as the tools that read them do.
var manifestEcosystems = map[string]string{
	"pom.xml":          EcosystemMaven,
	"build.gradle":     EcosystemGradle,
	"build.gradle.kts": EcosystemGradle,
	"package.json":     EcosystemNPM,
	"requirements.txt": EcosystemPyPI,
	"pyproject.toml":   EcosystemPyPI,
	"go.mod":           EcosystemGo,
	"Cargo.toml":       EcosystemCargo,
	"Gemfile":          EcosystemRubyGems,
	"composer.json":    EcosystemPackagist,
}

// sourceLanguages maps lower-case file extensions to the language reported for
// source files.
var sourceLanguages = map[string]string{
	".go":   "go",
	".java": "java",
	".kt":   "kotlin",
	".py":   "python",
	".ts":   "typescript",
	".tsx":  "typescript",
	".js":   "javascript",
	".jsx":  "javascript",
	".mjs":  "javascript",
	".cjs":  "javascript",
	".rb":   "ruby",
	".php":  "php",
	".rs":   "rust",
	".cs":   "csharp",
}

// ManifestEcosystem reports the ecosystem of a dependency manifest identified
// by its base name. The boolean is false when rel is not a known manifest.
func ManifestEcosystem(rel string) (string, bool) {
	ecosystem, ok := manifestEcosystems[path.Base(filepath.ToSlash(rel))]
	return ecosystem, ok
}

// SourceLanguage reports the language of a source file identified by its
// extension. The boolean is false when rel has no known source extension.
func SourceLanguage(rel string) (string, bool) {
	language, ok := sourceLanguages[strings.ToLower(path.Ext(filepath.ToSlash(rel)))]
	return language, ok
}
