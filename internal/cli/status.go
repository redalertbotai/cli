package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/red-alert-bot-cli/internal/config"
)

func newAuthStatusCommand(deps authDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where the effective API key comes from",
		Long: `Show whether an API key is configured and which source provides it:
flag, env (REDALERT_API_KEY), file (~/.redalert/config.yaml), or none.

The key itself is never printed. This command makes no network calls.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := config.Resolve(config.Flags{}, deps.getenv)
			if err != nil {
				return fmt.Errorf("resolve configuration: %w", err)
			}
			_, path, err := resolveConfigHome(deps)
			if err != nil {
				return fmt.Errorf("resolve config directory: %w", err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "API URL: %s\n", resolved.APIURL)
			fmt.Fprintf(out, "Config file: %s\n", path)
			if resolved.APIKey == "" {
				fmt.Fprintln(out, "API key: not configured (run: redalert auth login)")
				return nil
			}
			fmt.Fprintf(out, "API key: configured (source: %s)\n", resolved.KeySource.String())
			return nil
		},
	}
}
