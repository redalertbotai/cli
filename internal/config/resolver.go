package config

import (
	"errors"
	"fmt"

	"github.com/redalertbotai/cli/internal/domain"
)

// KeySource identifies where the effective SaaS API key came from.
type KeySource int

const (
	// KeySourceNone means no API key is configured.
	KeySourceNone KeySource = iota
	// KeySourceFlag means the key was passed explicitly via --api-key.
	KeySourceFlag
	// KeySourceEnv means the key came from REDALERT_API_KEY.
	KeySourceEnv
	// KeySourceFile means the key came from config.yaml.
	KeySourceFile
)

// String returns a stable, human-readable label. It never includes the key.
func (s KeySource) String() string {
	switch s {
	case KeySourceFlag:
		return "flag"
	case KeySourceEnv:
		return "env"
	case KeySourceFile:
		return "file"
	default:
		return "none"
	}
}

// Flags carries values supplied explicitly on the command line. Empty fields
// mean the flag was not set.
type Flags struct {
	APIURL string
	APIKey string
	Lang   string
	LLM    LLMOverride
}

// Resolved is the effective configuration after applying precedence:
// explicit flag > environment variable > config file > default.
type Resolved struct {
	APIURL    string
	APIKey    string
	KeySource KeySource
	Lang      string
	LLM       LLMOverride
}

// Resolve computes the effective configuration. The config file is read from
// the directory returned by HomeDir(getenv), so REDALERT_HOME isolates tests.
// Only persisted fields come from the file; LLM values are never loaded from it.
func Resolve(flags Flags, getenv EnvFunc) (Resolved, error) {
	home, err := HomeDir(getenv)
	if err != nil {
		return Resolved{}, err
	}
	fileCfg, _, err := Load(FilePath(home))
	if err != nil {
		return Resolved{}, err
	}

	var out Resolved

	// API URL: flag > env > file > default.
	switch {
	case flags.APIURL != "":
		out.APIURL = flags.APIURL
	case getenv(APIURLEnvVar) != "":
		out.APIURL = getenv(APIURLEnvVar)
	case fileCfg.APIURL != "":
		out.APIURL = fileCfg.APIURL
	default:
		out.APIURL = DefaultAPIURL
	}
	if err := validateURLField("API URL", out.APIURL); err != nil {
		return Resolved{}, err
	}

	// API key: flag > env > file > none.
	switch {
	case flags.APIKey != "":
		out.APIKey, out.KeySource = flags.APIKey, KeySourceFlag
	case getenv(APIKeyEnvVar) != "":
		out.APIKey, out.KeySource = getenv(APIKeyEnvVar), KeySourceEnv
	case fileCfg.SaaSAPIKey != "":
		out.APIKey, out.KeySource = fileCfg.SaaSAPIKey, KeySourceFile
	default:
		out.KeySource = KeySourceNone
	}

	llm, err := resolveLLM(flags.LLM, getenv)
	if err != nil {
		return Resolved{}, err
	}
	out.LLM = llm

	// Report language: flag > env > file > default. Aliases are normalized to
	// the canonical identifier sent to the API and used by renderers;
	// unsupported values fall back to English.
	langRaw := pick(flags.Lang, getenv(LangEnvVar), fileCfg.Lang)
	if langRaw == "" {
		out.Lang = domain.DefaultLanguage
	} else {
		lang, err := domain.NormalizeLanguage(langRaw)
		if err != nil {
			lang = domain.DefaultLanguage
		}
		out.Lang = lang
	}

	return out, nil
}

// KeyOrigin returns where the effective API key came from.
func (r Resolved) KeyOrigin() KeySource {
	return r.KeySource
}

// Config returns the persisted subset of the resolved settings.
func (r Resolved) Config() Config {
	return Config{APIURL: r.APIURL, Lang: r.Lang, SaaSAPIKey: r.APIKey}
}

// resolveLLM merges BYOK values (flag > env) and enforces all-or-none semantics.
func resolveLLM(flag LLMOverride, getenv EnvFunc) (LLMOverride, error) {
	llm := LLMOverride{
		BaseURL: pick(flag.BaseURL, getenv(LLMBaseURLEnvVar)),
		APIKey:  pick(flag.APIKey, getenv(LLMAPIKeyEnvVar)),
		Model:   pick(flag.Model, getenv(LLMModelEnvVar)),
	}
	if !llm.Set() {
		return LLMOverride{}, nil
	}
	if llm.BaseURL == "" || llm.APIKey == "" || llm.Model == "" {
		return LLMOverride{}, errors.New("incomplete LLM override: --llm-base-url, --llm-api-key and --llm-model must be set together (or their REDALERT_LLM_* variables)")
	}
	if err := validateURLField("LLM base URL", llm.BaseURL); err != nil {
		return LLMOverride{}, fmt.Errorf("llm override: %w", err)
	}
	return llm, nil
}

// pick returns the first non-empty value.
func pick(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
