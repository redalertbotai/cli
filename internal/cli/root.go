package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

const (
	rootCommandName = "redalert"
	flagVerbose     = "verbose"
	flagQuiet       = "quiet"
)

// Execute runs the redalert command tree with args and returns the process
// exit code (see ExitCode). Normal output goes to os.Stdout; diagnostics and
// errors go to os.Stderr. Error messages are written after secret redaction.
//
// The returned error, when non-nil, has a redacted Error() string and wraps
// the original cause, so errors.Is(err, ErrFailOnGate) keeps working. Callers
// must not print the original cause themselves.
func Execute(ctx context.Context, args []string) (int, error) {
	return run(ctx, args, os.Stdout, os.Stderr)
}

// NewRootCommand returns a new redalert root command with the global flags and
// the version subcommand registered. Later phases add their subcommands (auth,
// scan) with AddCommand. Output writers are chosen by the caller through
// SetOut/SetErr.
func NewRootCommand() *cobra.Command {
	return newRootCommand(newRedactorFromEnv())
}

// newRootCommand builds the root command using redactor for all diagnostics.
func newRootCommand(redactor *domain.Redactor) *cobra.Command {
	var verbose, quiet bool

	cmd := &cobra.Command{
		Use:   rootCommandName,
		Short: "Red Alert Bot command-line scanner",
		Long: `redalert is the command-line client for Red Alert Bot.

It scans local workspaces, prepares code slices and dependency inventories,
and reports security findings. Diagnostics are written to stderr and never
include source code or credentials.`,
		// A runnable root makes cobra reject unknown subcommands with an error
		// (exit 1) instead of printing help and succeeding. Bare invocation
		// prints help.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cw := newConsoleWriter(cmd.ErrOrStderr(), isTerminalWriter(cmd.ErrOrStderr()))
			logger := newLogger(cw, logLevel(verbose, quiet), redactor)
			ctx := withRedactor(cmd.Context(), redactor)
			ctx = withLogger(ctx, logger)
			ctx = withConsole(ctx, cw)
			cmd.SetContext(ctx)
			return nil
		},
	}

	cmd.PersistentFlags().BoolVar(&verbose, flagVerbose, false, "enable debug logging on stderr")
	cmd.PersistentFlags().BoolVar(&quiet, flagQuiet, false, "only log warnings and errors on stderr")
	cmd.MarkFlagsMutuallyExclusive(flagVerbose, flagQuiet)

	cmd.AddCommand(newVersionCommand())
	cmd.AddCommand(newAuthCommand(defaultAuthDeps(redactor)))
	cmd.AddCommand(newScanCommand(defaultScanDeps()))

	return cmd
}

// run executes the command tree with explicit writers so tests can capture
// output without touching the process standard streams.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if args == nil {
		// A nil slice makes cobra fall back to os.Args, which must never happen here.
		args = []string{}
	}

	redactor := newRedactorFromEnv()
	root := newRootCommand(redactor)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)

	if err := root.ExecuteContext(ctx); err != nil {
		return ExitCode(err), reportError(stderr, redactor, err)
	}
	return ExitSuccess, nil
}

// newRedactorFromEnv builds a Redactor that masks the values of the API key
// environment variables in addition to the built-in key/header patterns.
func newRedactorFromEnv() *domain.Redactor {
	return domain.NewRedactor(
		os.Getenv("REDALERT_API_KEY"),
		os.Getenv("SAAS_API_KEY"),
		os.Getenv(config.LLMAPIKeyEnvVar),
	)
}

type redactorKey struct{}

func withRedactor(ctx context.Context, redactor *domain.Redactor) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, redactorKey{}, redactor)
}

// redactorFromContext returns the redactor installed by the root command.
func redactorFromContext(ctx context.Context) (*domain.Redactor, bool) {
	if ctx == nil {
		return nil, false
	}
	redactor, ok := ctx.Value(redactorKey{}).(*domain.Redactor)
	return redactor, ok && redactor != nil
}

// reportError prints err to w after redaction and returns an error whose
// message is redacted and which still unwraps to the original cause.
func reportError(w io.Writer, redactor *domain.Redactor, err error) error {
	msg := redactor.Redact(err.Error())
	// A failed write to stderr has nowhere else to be reported, so it is ignored.
	_, _ = fmt.Fprintf(w, "Error: %s\n", msg)
	return &redactedError{msg: msg, cause: err}
}

// redactedError carries a redacted message while preserving the error chain.
type redactedError struct {
	msg   string
	cause error
}

// Error returns the redacted message.
func (e *redactedError) Error() string {
	return e.msg
}

// Unwrap returns the original cause for errors.Is and errors.As.
func (e *redactedError) Unwrap() error {
	return e.cause
}
