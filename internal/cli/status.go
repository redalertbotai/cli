package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

const (
	flagOffline = "offline"

	// authStatusTimeout bounds the online auth check so a stalled endpoint
	// cannot hang the command indefinitely.
	authStatusTimeout = 30 * time.Second
)

func newAuthStatusCommand(deps authDeps) *cobra.Command {
	if deps.newClient == nil {
		deps.newClient = client.New
	}
	var offline bool

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show where the effective API key comes from and verify it online",
		Long: `Show whether an API key is configured and which source provides it:
flag, env (REDALERT_API_KEY), file (~/.redalert/config.yaml), or none.

When a key is configured, this command also calls the Red Alert Bot API
(GET /v1/cli/auth/status) and prints the tenant, plan, remaining quota and
the maximum payload size. Use --offline to skip the network call.

The key itself is never printed.`,
		Example: `  redalert auth status
  redalert auth status --offline`,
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

			if offline || deps.newClient == nil {
				return nil
			}
			return printOnlineAuthStatus(cmd, deps, resolved)
		},
	}

	cmd.Flags().BoolVar(&offline, flagOffline, false, "skip the network call and only report the local key configuration")
	return cmd
}

// printOnlineAuthStatus calls GET /v1/cli/auth/status and prints the tenant
// summary. Errors never contain the API key: the sentinel errors are wrapped
// with actionable text, and other failures come from the client, which does
// not include credentials in its messages.
func printOnlineAuthStatus(cmd *cobra.Command, deps authDeps, resolved config.Resolved) error {
	endpoint, err := url.Parse(resolved.APIURL)
	if err != nil {
		return fmt.Errorf("parse API URL: %w", err)
	}

	c := deps.newClient(endpoint, resolved.APIKey, "red-alert-bot-cli/"+Version, client.Options{
		Logger: LoggerFrom(cmd.Context()),
	})

	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, authStatusTimeout)
	defer cancel()

	status, err := c.CheckAuthStatus(ctx)
	if err != nil {
		return authStatusError(err)
	}
	if !status.Valid {
		return errors.New("auth status: API key is not valid for this tenant; run: redalert auth login")
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Tenant: %s\n", status.TenantSlug)
	fmt.Fprintf(out, "Plan: %s\n", status.Plan)
	if status.QuotaKnown {
		fmt.Fprintf(out, "Quota remaining: %d\n", status.QuotaRemaining)
	} else {
		fmt.Fprintln(out, "Quota remaining: unknown")
	}
	fmt.Fprintf(out, "Max payload chars: %d\n", status.MaxPayloadChars)
	return nil
}

// authStatusError turns client failures into actionable terminal errors.
// 401 and 403 are not retried by the client and map to the domain sentinels.
func authStatusError(err error) error {
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		return fmt.Errorf("auth status: API key rejected; run: redalert auth login to store a valid key: %w", domain.ErrUnauthorized)
	case errors.Is(err, domain.ErrTenantSuspended):
		return fmt.Errorf("auth status: tenant suspended or forbidden; check the account in the Red Alert Bot dashboard: %w", domain.ErrTenantSuspended)
	default:
		return fmt.Errorf("auth status: online check failed (use --offline to skip the network call): %w", err)
	}
}
