package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/red-alert-bot-cli/internal/config"
	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
	"github.com/redalertbotai/red-alert-bot-cli/internal/scanner"
	"github.com/redalertbotai/red-alert-bot-cli/internal/slicer"
)

const (
	flagPath            = "path"
	flagDiff            = "diff"
	flagStaged          = "staged"
	flagFailOn          = "fail-on"
	flagFormat          = "format"
	flagOut             = "out"
	flagMaxPayloadChars = "max-payload-chars"
	flagLLMBaseURL      = "llm-base-url"
	flagLLMAPIKey       = "llm-api-key"
	flagLLMModel        = "llm-model"
	flagDryRun          = "dry-run"
)

const (
	defaultScanPath              = "."
	defaultFailOn                = "high"
	defaultFormat                = "terminal"
	defaultMaxPayloadChars int64 = 500000
	formatTerminal               = "terminal"
)

// supportedFormats lists the report formats accepted by --format.
var supportedFormats = []string{"terminal", "markdown", "json", "sarif"}

// ErrSubmissionUnavailable is returned by `scan` without --dry-run. Submitting
// analyses to the API is implemented in Phase 02.
var ErrSubmissionUnavailable = errors.New("scan submission is not available yet (Phase 03); use --dry-run to inspect the local batch plan")

// scanDeps carries the external dependencies of the scan command.
type scanDeps struct {
	// getenv reads REDALERT_HOME, REDALERT_API_KEY and BYOK variables.
	getenv config.EnvFunc
}

// defaultScanDeps wires the production dependencies.
func defaultScanDeps() scanDeps {
	return scanDeps{getenv: os.Getenv}
}

// scanFlags holds the raw values of the scan flags.
type scanFlags struct {
	path            string
	diff            string
	diffSet         bool
	staged          bool
	failOn          string
	format          string
	out             string
	apiURL          string
	maxPayloadChars int64
	llm             config.LLMOverride
	dryRun          bool
}

// newScanCommand returns the `scan` subcommand.
func newScanCommand(deps scanDeps) *cobra.Command {
	var f scanFlags

	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Scan a local workspace for security findings",
		Long: `Scan a local workspace and inventory its source files, dependency
manifests and detected stacks.

Use --dry-run to print the offline inventory: scope, stacks, file and manifest
paths with sizes, and skipped entries grouped by reason. Dry runs never read
file contents into the output and make no network requests.

Without --dry-run, the command validates configuration and BYOK settings and
then stops, because submitting analyses is implemented in a later release.

BYOK flags (--llm-base-url, --llm-api-key, --llm-model) must be set together.
The API key is kept in memory for the invocation and is never persisted.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f.diffSet = cmd.Flags().Changed(flagDiff)
			return runScan(cmd, deps, f)
		},
		// The root command reports errors and usage once, after redaction.
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	flags := cmd.Flags()
	flags.StringVar(&f.path, flagPath, defaultScanPath, "workspace directory to scan")
	flags.StringVar(&f.diff, flagDiff, "", "scan only files changed between `<base-ref>` and HEAD")
	flags.BoolVar(&f.staged, flagStaged, false, "scan only files staged in the git index")
	flags.StringVar(&f.failOn, flagFailOn, defaultFailOn, "lowest severity that makes the command fail: critical, high, medium, low or none")
	flags.StringVar(&f.format, flagFormat, defaultFormat, "report format: terminal, markdown, json or sarif")
	flags.StringVar(&f.out, flagOut, "", "write the dry-run report to this file instead of stdout")
	flags.StringVar(&f.apiURL, flagAPIURL, "", "Red Alert Bot API base URL (HTTPS, or localhost for tests)")
	flags.Int64Var(&f.maxPayloadChars, flagMaxPayloadChars, defaultMaxPayloadChars, "maximum serialized characters per analysis batch, counting file contents, manifests and per-item JSON overhead; files that exceed it alone are skipped with reason batch_budget_exceeded")
	flags.StringVar(&f.llm.BaseURL, flagLLMBaseURL, "", "BYOK LLM base URL; requires --llm-api-key and --llm-model")
	flags.StringVar(&f.llm.APIKey, flagLLMAPIKey, "", "BYOK LLM API key, kept in memory only; requires --llm-base-url and --llm-model")
	flags.StringVar(&f.llm.Model, flagLLMModel, "", "BYOK LLM model name; requires --llm-base-url and --llm-api-key")
	flags.BoolVar(&f.dryRun, flagDryRun, false, "print the offline inventory without any network request")

	cmd.MarkFlagsMutuallyExclusive(flagDiff, flagStaged)

	return cmd
}

// runScan validates the flags, resolves configuration (including the BYOK
// all-or-none rule) and then runs the requested action.
func runScan(cmd *cobra.Command, deps scanDeps, f scanFlags) error {
	if err := f.validate(); err != nil {
		return err
	}
	// BYOK and config resolution run first, so a partial override fails before any scan action.
	if _, err := resolveScanConfig(f, deps.getenv); err != nil {
		return err
	}

	scope, baseRef := f.scope()
	LoggerFrom(cmd.Context()).Debug("scan configuration resolved",
		"scope", scope.String(),
		"dry_run", f.dryRun,
		"byok", f.llm.Set(),
	)

	if !f.dryRun {
		return ErrSubmissionUnavailable
	}

	result, err := scanner.Scan(cmd.Context(), scanner.ScanOptions{
		Root:    f.path,
		Scope:   scope,
		BaseRef: baseRef,
	})
	if err != nil {
		return fmt.Errorf("scan workspace: %w", err)
	}
	logger := LoggerFrom(cmd.Context())
	plan, err := slicer.Slice(cmd.Context(), result, slicer.PackOptions{
		MaxPayloadChars: int(f.maxPayloadChars),
		Root:            f.path,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("slice workspace: %w", err)
	}
	logger.Debug("dry-run batch plan computed",
		"batches", len(plan.Batches),
		"skipped", len(plan.Skipped),
		"chars", plan.TotalChars,
	)
	return writeDryRunReport(cmd, f.out, result, plan, f.maxPayloadChars)
}

// validate checks flag values that do not depend on the environment.
func (f scanFlags) validate() error {
	if _, err := domain.ParseSeverity(f.failOn); err != nil {
		return fmt.Errorf("invalid --%s %q: %w", flagFailOn, f.failOn, err)
	}
	if !slices.Contains(supportedFormats, f.format) {
		return fmt.Errorf("unsupported --%s %q: want terminal, markdown, json or sarif", flagFormat, f.format)
	}
	if f.dryRun && f.format != formatTerminal {
		return fmt.Errorf("--%s %s is not available with --%s; only terminal output is rendered", flagFormat, f.format, flagDryRun)
	}
	if f.maxPayloadChars <= 0 {
		return fmt.Errorf("--%s must be positive, got %d", flagMaxPayloadChars, f.maxPayloadChars)
	}
	if f.diffSet && f.diff == "" {
		return fmt.Errorf("--%s requires a base ref", flagDiff)
	}
	return nil
}

// scope maps the diff and staged flags to a scan scope and base ref.
func (f scanFlags) scope() (domain.ScanScope, string) {
	switch {
	case f.diffSet:
		return domain.ScopeDiff, f.diff
	case f.staged:
		return domain.ScopeStaged, ""
	default:
		return domain.ScopeFull, ""
	}
}

// writeDryRunReport renders result to stdout, or to out when it is set. The
// file is created with owner-only permissions.
func writeDryRunReport(cmd *cobra.Command, out string, result domain.ScanResult, plan domain.BatchPlan, maxPayloadChars int64) (err error) {
	if out == "" {
		return renderDryRun(cmd.OutOrStdout(), result, plan, maxPayloadChars)
	}

	file, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open report file: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close report file: %w", closeErr)
		}
	}()

	return renderDryRun(file, result, plan, maxPayloadChars)
}
