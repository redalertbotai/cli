package scanner

import (
	"path"
	"strings"
)

// Curated configuration/wiring files that are analyzed as primary files (role
// config) and offered as transversal context. The list is closed: it covers
// application, logging and server configuration per stack, and deliberately
// excludes generic build tooling configs (vite, webpack, jest, eslint, ...).
// Matching is case-sensitive on the slash-separated path relative to the root.

// ContextConfig reports whether rel is a curated configuration/wiring file.
// The returned language is "" when the file has a supported source extension
// and must keep the language reported by SourceLanguage (for example
// settings.py or next.config.js); otherwise it is the non-source language
// (yaml, properties, xml, json or toml). ok is false when rel is not curated.
//
// ContextConfig is pure: it never touches the filesystem.
func ContextConfig(rel string) (language string, ok bool) {
	rel = normalizeContextPath(rel)
	base := path.Base(rel)

	// Java / Spring.
	if strings.HasPrefix(rel, "src/main/resources/") {
		if lang, match := springResourceLanguage(base); match {
			return lang, true
		}
	}
	if isLogbackXML(rel, base) {
		return "xml", true
	}

	// Generic application config at the root or in config/, excluding tests.
	if !strings.HasPrefix(rel, "src/test/") && !strings.Contains(rel, "/src/test/") {
		if (rel == base || rel == "config/"+base) && isAppConfigName(base) {
			if lang, match := applicationConfigLanguage(base); match {
				return lang, true
			}
		}
	}

	// Node / TypeScript / JavaScript.
	if isNextConfig(base) {
		return "", true
	}
	if lang, match := nodeServerConfig(rel, base); match {
		return lang, true
	}

	// Python.
	if isPythonConfigPy(base) {
		return "", true
	}
	if isPythonConfigData(base) {
		return pythonConfigDataLanguage(base), true
	}

	// Go and other stacks: config*/logging*/settings* data files, configs/*.
	if lang, match := genericConfigData(rel, base); match {
		return lang, true
	}

	return "", false
}

// normalizeContextPath cleans rel to a slash-separated relative path.
func normalizeContextPath(rel string) string {
	rel = strings.ReplaceAll(rel, "\\", "/")
	return strings.TrimPrefix(path.Clean(rel), "./")
}

// springResourceLanguage matches application* config under src/main/resources.
func springResourceLanguage(base string) (string, bool) {
	if !strings.HasPrefix(base, "application") {
		return "", false
	}
	switch {
	case strings.HasSuffix(base, ".yml"), strings.HasSuffix(base, ".yaml"):
		return "yaml", true
	case strings.HasSuffix(base, ".properties"):
		return "properties", true
	}
	return "", false
}

// isLogbackXML matches logback*.xml at the root or under src/main/resources/.
func isLogbackXML(rel, base string) bool {
	if !strings.HasPrefix(base, "logback") || !strings.HasSuffix(base, ".xml") {
		return false
	}
	return rel == base || rel == "src/main/resources/"+base
}

// isAppConfigName reports whether base is an application config name.
func isAppConfigName(base string) bool {
	return strings.HasPrefix(base, "application")
}

// applicationConfigLanguage maps application* yaml/properties names.
func applicationConfigLanguage(base string) (string, bool) {
	switch {
	case strings.HasSuffix(base, ".yml"), strings.HasSuffix(base, ".yaml"):
		return "yaml", true
	case strings.HasSuffix(base, ".properties"):
		return "properties", true
	}
	return "", false
}

// isNextConfig reports whether base is next.config.{js,mjs,cjs,ts}.
func isNextConfig(base string) bool {
	switch base {
	case "next.config.js", "next.config.mjs", "next.config.cjs", "next.config.ts":
		return true
	}
	return false
}

// nodeServerNames are the server/app/logging config stems recognized for Node,
// TypeScript and JavaScript projects.
var nodeServerNames = map[string]struct{}{
	"server": {}, "app": {}, "http": {}, "logging": {}, "logger": {},
}

// nodeServerConfig matches {server,app,http,logging,logger}.config.* at the
// root and config/{server,app,http,logging,logger}.* for Node stacks. Source
// extensions keep the SourceLanguage (""); data extensions map to yaml/json.
func nodeServerConfig(rel, base string) (string, bool) {
	// <stem>.config.<ext> matches by basename at any depth.
	if stem, ext, ok := splitConfigName(base); ok {
		if _, known := nodeServerNames[stem]; known {
			return nodeExtLanguage(ext)
		}
	}
	// config/<stem>.<ext> matches only at the first level of config/.
	if rel == "config/"+base {
		if stem, ext, ok := splitDotName(base); ok {
			if _, known := nodeServerNames[stem]; known {
				return nodeExtLanguage(ext)
			}
		}
	}
	return "", false
}

// nodeExtLanguage maps a Node config extension to its language. JS/TS
// extensions return "" to keep the source language; JSON and YAML are data.
func nodeExtLanguage(ext string) (string, bool) {
	switch ext {
	case "js", "mjs", "cjs", "ts":
		return "", true
	case "json":
		return "json", true
	case "yaml", "yml":
		return "yaml", true
	}
	return "", false
}

// splitConfigName splits "<stem>.config.<ext>" into stem and ext.
func splitConfigName(base string) (stem, ext string, ok bool) {
	const sep = ".config."
	idx := strings.Index(base, sep)
	if idx <= 0 {
		return "", "", false
	}
	stem = base[:idx]
	ext = base[idx+len(sep):]
	if ext == "" || strings.Contains(ext, ".") {
		return "", "", false
	}
	return stem, ext, true
}

// splitDotName splits "<stem>.<ext>" into stem and ext (single dot only).
func splitDotName(base string) (stem, ext string, ok bool) {
	idx := strings.LastIndex(base, ".")
	if idx <= 0 || idx == len(base)-1 {
		return "", "", false
	}
	return base[:idx], base[idx+1:], true
}

// isPythonConfigPy reports whether base is settings*.py, config*.py or
// logging*.py (source language python, so ""). The name must not be just the
// prefix with no suffix stem beyond the extension.
func isPythonConfigPy(base string) bool {
	if !strings.HasSuffix(base, ".py") {
		return false
	}
	for _, prefix := range []string{"settings", "config", "logging"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

// isPythonConfigData reports whether base is settings*/logging* in yaml/toml,
// or config*/logging* data files are handled by genericConfigData. Only the
// settings/logging prefixes are Python-specific here.
func isPythonConfigData(base string) bool {
	if !(strings.HasPrefix(base, "settings") || strings.HasPrefix(base, "logging")) {
		return false
	}
	return strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".toml")
}

// pythonConfigDataLanguage maps a settings/logging data file to its language.
func pythonConfigDataLanguage(base string) string {
	if strings.HasSuffix(base, ".toml") {
		return "toml"
	}
	return "yaml"
}

// genericConfigData matches config*/logging*/settings* data files in
// yaml/yml/json/toml at the root, plus configs/*.{yaml,yml,json,toml}.
// Python settings/logging data is covered by isPythonConfigData before this.
func genericConfigData(rel, base string) (string, bool) {
	lang, ok := dataExtLanguage(base)
	if !ok {
		return "", false
	}
	if !(strings.HasPrefix(base, "config") || strings.HasPrefix(base, "logging") || strings.HasPrefix(base, "settings")) {
		if strings.HasPrefix(rel, "configs/") && strings.Count(rel, "/") == 1 {
			return lang, true
		}
		return "", false
	}
	if rel == base {
		return lang, true
	}
	if strings.HasPrefix(rel, "configs/") && strings.Count(rel, "/") == 1 {
		return lang, true
	}
	return "", false
}

// dataExtLanguage maps yaml/yml/json/toml extensions to their language.
func dataExtLanguage(base string) (string, bool) {
	switch {
	case strings.HasSuffix(base, ".yaml"), strings.HasSuffix(base, ".yml"):
		return "yaml", true
	case strings.HasSuffix(base, ".json"):
		return "json", true
	case strings.HasSuffix(base, ".toml"):
		return "toml", true
	}
	return "", false
}
