package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/red-alert-bot-cli/internal/config"
)

func newAuthLogoutCommand(deps authDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored API key from the local config",
		Long: `Remove saas_api_key from ~/.redalert/config.yaml. The api_url setting is kept.

REDALERT_API_KEY and --api-key are not stored, so they are not affected.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, path, err := resolveConfigHome(deps)
			if err != nil {
				return fmt.Errorf("resolve config directory: %w", err)
			}

			cfg, found, err := config.Load(path)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			out := cmd.OutOrStdout()
			if !found || cfg.SaaSAPIKey == "" {
				fmt.Fprintln(out, "No stored API key to remove")
				return nil
			}

			cfg.SaaSAPIKey = ""
			if cfg.APIURL == "" {
				cfg.APIURL = config.DefaultAPIURL
			}
			if err := config.Save(home, cfg); err != nil {
				return fmt.Errorf("save config: %w", err)
			}

			fmt.Fprintf(out, "Stored API key removed from %s\n", path)
			return nil
		},
	}
}
