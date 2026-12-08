package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

const (
	flagAPIKey = "api-key"
	flagAPIURL = "api-url"
)

// authDeps carries the external dependencies of the auth subcommands so that
// tests can run without touching the real environment or terminal.
type authDeps struct {
	// getenv reads environment variables (REDALERT_HOME, REDALERT_API_KEY, ...).
	getenv config.EnvFunc
	// readSecret prompts for the API key without echo. The prompt is written
	// to w, which is stderr in production so stdout stays machine-readable.
	readSecret func(w io.Writer) (string, error)
	// redactor masks secrets in error messages produced by the subcommands.
	redactor *domain.Redactor
	// newClient builds the API client used by online checks such as
	// `auth status`. The URL is already parsed; the factory is the only place
	// that performs network-capable construction, so tests inject a factory
	// that points at httptest servers. A nil factory keeps online checks
	// disabled and the subcommands behave offline; production always sets it.
	newClient func(baseURL *url.URL, apiKey, userAgent string, opts client.Options) *client.Client
}

// defaultAuthDeps wires the production dependencies.
func defaultAuthDeps(redactor *domain.Redactor) authDeps {
	return authDeps{
		getenv:     os.Getenv,
		readSecret: readSecretFromTerminal,
		redactor:   redactor,
		newClient:  client.New,
	}
}

// newAuthCommand returns the `auth` parent command with login, status and logout.
func newAuthCommand(deps authDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage local Red Alert Bot credentials",
		Long: `Manage the Red Alert Bot API key stored in ~/.redalert/config.yaml.

None of these subcommands contact the network. The config directory can be
changed with REDALERT_HOME.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		// The root command reports errors and usage once, after redaction.
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	cmd.AddCommand(
		newAuthLoginCommand(deps),
		newAuthStatusCommand(deps),
		newAuthLogoutCommand(deps),
	)
	return cmd
}

// readSecretFromTerminal reads a line from the terminal with echo disabled.
// It refuses to run when stdin is not a terminal, so scripts must use
// --api-key or REDALERT_API_KEY instead of a silent hang.
func readSecretFromTerminal(w io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("no terminal available for the hidden API key prompt: pass --api-key or set REDALERT_API_KEY")
	}
	if _, err := fmt.Fprint(w, "API key: "); err != nil {
		return "", fmt.Errorf("write API key prompt: %w", err)
	}
	secret, err := term.ReadPassword(fd)
	// The newline is printed even on failure so the cursor leaves the prompt line.
	_, _ = fmt.Fprintln(w)
	if err != nil {
		return "", fmt.Errorf("read API key from terminal: %w", err)
	}
	return string(secret), nil
}

// resolveConfigHome returns the config directory and the config file path.
func resolveConfigHome(deps authDeps) (home, path string, err error) {
	home, err = config.HomeDir(deps.getenv)
	if err != nil {
		return "", "", err
	}
	return home, config.FilePath(home), nil
}
