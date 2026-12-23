package config

import "fmt"

// DefaultAPIURL is the Red Alert Bot API endpoint used when no other source
// configures one.
const DefaultAPIURL = "https://api.redalertbot.ai"

// Environment variable names recognised by the configuration resolver.
const (
	// HomeEnvVar overrides the configuration directory (default ~/.redalert).
	HomeEnvVar = "REDALERT_HOME"
	// APIKeyEnvVar supplies the SaaS API key and overrides the config file.
	APIKeyEnvVar = "REDALERT_API_KEY"
	// APIURLEnvVar supplies the SaaS API URL and overrides the config file.
	APIURLEnvVar = "REDALERT_API_URL"
	// LLMBaseURLEnvVar supplies the in-memory BYOK LLM base URL.
	LLMBaseURLEnvVar = "REDALERT_LLM_BASE_URL"
	// LLMAPIKeyEnvVar supplies the in-memory BYOK LLM API key.
	LLMAPIKeyEnvVar = "REDALERT_LLM_API_KEY"
	// LLMModelEnvVar supplies the in-memory BYOK LLM model name.
	LLMModelEnvVar = "REDALERT_LLM_MODEL"
	// LangEnvVar supplies the default report language.
	LangEnvVar = "REDALERT_LANG"
	// MaxBatchCharsEnvVar overrides the per-batch character budget.
	MaxBatchCharsEnvVar = "REDALERT_MAX_BATCH_CHARS"
)

const (
	dirName  = ".redalert"
	fileName = "config.yaml"
)

// Config is the subset of configuration persisted to config.yaml. It must
// never hold LLM (BYOK) values: those live in LLMOverride and stay in memory.
type Config struct {
	APIURL     string `yaml:"api_url"`
	Lang       string `yaml:"lang,omitempty"`
	SaaSAPIKey string `yaml:"saas_api_key,omitempty"`
}

// String implements fmt.Stringer without exposing the SaaS API key.
func (c Config) String() string {
	key := "<unset>"
	if c.SaaSAPIKey != "" {
		key = "[REDACTED]"
	}
	return fmt.Sprintf("Config{APIURL: %q, Lang: %q, SaaSAPIKey: %s}", c.APIURL, c.Lang, key)
}

// LLMOverride holds ephemeral BYOK settings for a single scan invocation.
// It is never written to disk and must not be logged.
type LLMOverride struct {
	BaseURL string
	APIKey  string
	Model   string
}

// Set reports whether any BYOK value is present.
func (l LLMOverride) Set() bool {
	return l.BaseURL != "" || l.APIKey != "" || l.Model != ""
}

// String implements fmt.Stringer without exposing the LLM API key.
func (l LLMOverride) String() string {
	key := "<unset>"
	if l.APIKey != "" {
		key = "[REDACTED]"
	}
	return fmt.Sprintf("LLMOverride{BaseURL: %q, APIKey: %s, Model: %q}", l.BaseURL, key, l.Model)
}
