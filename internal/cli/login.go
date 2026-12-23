package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

func newAuthLoginCommand(deps authDeps) *cobra.Command {
	var apiKey, apiURL string

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Store the Red Alert Bot API key in the local config",
		Long: `Store the Red Alert Bot API key in ~/.redalert/config.yaml with 0600 permissions.

If --api-key is omitted, the key is read from a hidden terminal prompt. Use the
prompt or REDALERT_API_KEY instead of --api-key to keep the key out of shell
history. The key is never echoed.

Only api_url, saas_api_key and an existing lang setting are persisted in
config.yaml. LLM (BYOK) settings are never written to disk.`,
		Example: `  redalert auth login
  redalert auth login --api-url https://api.redalertbot.ai`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := runLogin(cmd, deps, apiURL, apiKey)
			if err != nil {
				// The flag value and the resolved key are masked on top of the
				// root redactor, so an accidental echo cannot leak either one.
				return redactLoginError(deps.redactor, err, apiKey, resolved)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&apiKey, flagAPIKey, "", "Red Alert Bot API key (prefer the hidden prompt or REDALERT_API_KEY)")
	cmd.Flags().StringVar(&apiURL, flagAPIURL, "", "Red Alert Bot API base URL (HTTPS, or HTTP for localhost only)")
	return cmd
}

// runLogin performs the login work. It returns the key that was resolved
// (from the flag, or from the hidden prompt) so the caller can redact it from
// any error, even when the prompt supplied it.
func runLogin(cmd *cobra.Command, deps authDeps, apiURL, apiKey string) (string, error) {
	home, path, err := resolveConfigHome(deps)
	if err != nil {
		return "", fmt.Errorf("resolve config directory: %w", err)
	}

	cfg, _, err := config.Load(path)
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}

	if apiURL != "" {
		cfg.APIURL = apiURL
	}
	if cfg.APIURL == "" {
		cfg.APIURL = config.DefaultAPIURL
	}
	if err := config.ValidateURL(cfg.APIURL); err != nil {
		return "", fmt.Errorf("invalid API URL: %w", err)
	}

	key := strings.TrimSpace(apiKey)
	if key == "" {
		if key, err = deps.readSecret(cmd.ErrOrStderr()); err != nil {
			return "", err
		}
		key = strings.TrimSpace(key)
	}
	if key == "" {
		return "", errors.New("API key is empty: nothing was saved")
	}

	cfg.SaaSAPIKey = key
	if err := config.Save(home, cfg); err != nil {
		return key, fmt.Errorf("save config: %w", err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "API key saved to %s\n", path)
	return key, nil
}

// redactLoginError returns an error whose message has every value in secrets
// masked and then the base redactor applied. Empty secrets are ignored. The
// original cause stays reachable through Unwrap so errors.Is keeps working.
func redactLoginError(base *domain.Redactor, err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := base.Redact(domain.NewRedactor(secrets...).Redact(err.Error()))
	return &redactedError{msg: msg, cause: err}
}
