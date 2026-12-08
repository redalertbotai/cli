package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/scanner"
	"github.com/redalertbotai/cli/internal/slicer"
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
	flagConcurrency     = "concurrency"
	flagPollTimeout     = "poll-timeout"
	flagYes             = "yes"
)

const (
	defaultScanPath              = "."
	defaultFailOn                = "high"
	defaultFormat                = "terminal"
	defaultMaxPayloadChars int64 = 500000
	defaultConcurrency           = 3
	minConcurrency               = 1
	maxConcurrency               = 10
	defaultPollTimeout           = 305 * time.Second
	formatTerminal               = "terminal"
	formatMarkdown               = "markdown"
	formatJSON                   = "json"
	formatSARIF                  = "sarif"
)

// supportedFormats lists the report formats accepted by --format.
var supportedFormats = []string{"terminal", "markdown", "json", "sarif"}

// scanDeps carries the external dependencies of the scan command. Tests replace
// the network, git and terminal ports; production uses defaultScanDeps.
type scanDeps struct {
	// getenv reads REDALERT_HOME, REDALERT_API_KEY, REDALERT_API_URL and BYOK variables.
	getenv config.EnvFunc
	// newClient builds the API client. The factory is the only place where
	// network-capable construction happens.
	newClient func(baseURL *url.URL, apiKey, userAgent string, opts client.Options) *client.Client
	// git reports the branch and commit recorded in the request metadata.
	git domain.GitClient
	// isTerminal reports whether r is an interactive terminal, which gates the
	// confirmation prompt.
	isTerminal func(r io.Reader) bool
}

// defaultScanDeps wires the production dependencies.
func defaultScanDeps() scanDeps {
	return scanDeps{
		getenv:     os.Getenv,
		newClient:  client.New,
		git:        scanner.NewGitCLI(),
		isTerminal: isTerminalReader,
	}
}

// isTerminalReader reports whether r is an *os.File attached to a terminal.
func isTerminalReader(r io.Reader) bool {
	file, ok := r.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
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
	concurrency     int
	pollTimeout     time.Duration
	yes             bool
}

// newScanCommand returns the `scan` subcommand.
func newScanCommand(deps scanDeps) *cobra.Command {
	var f scanFlags

	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Scan a local workspace for security findings",
		Long: `Scan a local workspace, submit its analysis batches to the Red Alert Bot
API and report the findings.

Use --dry-run to print the offline inventory: scope, stacks, file and manifest
paths with sizes, and skipped entries grouped by reason. Dry runs never read
file contents into the output and make no network requests.

Without --dry-run, the command checks the API key and auth status, slices the
workspace into batches, and submits them. Plans with more than 5 batches ask
for confirmation on an interactive terminal; use --yes to skip the prompt. The
command exits with code 2 when findings meet or exceed --fail-on.

BYOK flags (--llm-base-url, --llm-api-key, --llm-model) must be set together.
The API key is kept in memory for the invocation and is never persisted.`,
		Example: `  redalert scan --dry-run
  redalert scan --fail-on high --concurrency 5
  redalert scan --diff origin/main --yes`,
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
	flags.StringVar(&f.format, flagFormat, defaultFormat, "report format: terminal or json for online scans; terminal only for --dry-run")
	flags.StringVar(&f.out, flagOut, "", "write the dry-run report to this file instead of stdout")
	flags.StringVar(&f.apiURL, flagAPIURL, "", "Red Alert Bot API base URL (HTTPS, or localhost for tests)")
	flags.Int64Var(&f.maxPayloadChars, flagMaxPayloadChars, defaultMaxPayloadChars, "maximum serialized characters per analysis batch, counting file contents, manifests and per-item JSON overhead; files that exceed it alone are skipped with reason batch_budget_exceeded")
	flags.StringVar(&f.llm.BaseURL, flagLLMBaseURL, "", "BYOK LLM base URL; requires --llm-api-key and --llm-model")
	flags.StringVar(&f.llm.APIKey, flagLLMAPIKey, "", "BYOK LLM API key, kept in memory only; requires --llm-base-url and --llm-model")
	flags.StringVar(&f.llm.Model, flagLLMModel, "", "BYOK LLM model name; requires --llm-base-url and --llm-api-key")
	flags.BoolVar(&f.dryRun, flagDryRun, false, "print the offline inventory without any network request")
	flags.IntVar(&f.concurrency, flagConcurrency, defaultConcurrency, "analysis batches submitted in parallel, from 1 to 10")
	flags.DurationVar(&f.pollTimeout, flagPollTimeout, defaultPollTimeout, "maximum wait for each batch analysis to reach a terminal state")
	flags.BoolVarP(&f.yes, flagYes, "y", false, "submit without the confirmation prompt when the plan has more than 5 batches")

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
	resolved, err := resolveScanConfig(f, deps.getenv)
	if err != nil {
		return err
	}

	scope, baseRef := f.scope()
	LoggerFrom(cmd.Context()).Debug("scan configuration resolved",
		"scope", scope.String(),
		"dry_run", f.dryRun,
		"byok", f.llm.Set(),
	)

	if f.dryRun {
		return runDryScan(cmd, f, scope, baseRef)
	}
	return runSubmitScan(cmd, deps, f, resolved, scope, baseRef)
}

// runDryScan prints the offline batch plan without any network request.
func runDryScan(cmd *cobra.Command, f scanFlags, scope domain.ScanScope, baseRef string) error {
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

// runSubmitScan scans the workspace, submits every batch, and prints the summary.
// Findings at or above --fail-on make it return ErrFailOnGate. No batch is
// submitted before the batch guard has passed.
func runSubmitScan(cmd *cobra.Command, deps scanDeps, f scanFlags, resolved config.Resolved, scope domain.ScanScope, baseRef string) error {
	ctx := cmd.Context()
	logger := LoggerFrom(ctx)

	if resolved.APIKey == "" {
		return errors.New("no API key configured: run redalert auth login or set REDALERT_API_KEY")
	}
	endpoint, err := url.Parse(resolved.APIURL)
	if err != nil {
		return fmt.Errorf("parse API URL: %w", err)
	}
	c := deps.newClient(endpoint, resolved.APIKey, "red-alert-bot-cli/"+Version, client.Options{
		Concurrency: f.concurrency,
		PollTimeout: f.pollTimeout,
	})

	status, err := checkScanAuth(ctx, c)
	if err != nil {
		return err
	}
	maxChars := f.maxPayloadChars
	if status.MaxPayloadChars > 0 && int64(status.MaxPayloadChars) < maxChars {
		maxChars = int64(status.MaxPayloadChars)
	}

	result, err := scanner.Scan(ctx, scanner.ScanOptions{
		Root:    f.path,
		Scope:   scope,
		BaseRef: baseRef,
	})
	if err != nil {
		return fmt.Errorf("scan workspace: %w", err)
	}
	plan, err := slicer.Slice(ctx, result, slicer.PackOptions{
		MaxPayloadChars: int(maxChars),
		Root:            f.path,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("slice workspace: %w", err)
	}

	if err := checkBatchGuard(cmd, deps, f.yes, len(plan.Batches)); err != nil {
		return err
	}

	meta := client.RequestMeta{
		ClientVersion:   Version,
		ScanMode:        scope.String(),
		Branch:          deps.git.CurrentBranch(ctx, f.path),
		CommitSHA:       deps.git.HeadSHA(ctx, f.path),
		DetectedStacks:  stackNames(result.Stacks),
		LLM:             resolved.LLM,
		MaxPayloadChars: int(maxChars),
	}

	var progress chan<- int
	stopProgress := func() {}
	if !isQuiet(cmd) {
		progress, stopProgress = startProgress(cmd.ErrOrStderr(), len(plan.Batches))
	}
	logger.Debug("submitting analysis batches", "batches", len(plan.Batches), "concurrency", f.concurrency)
	results, err := c.RunBatches(ctx, plan.Batches, meta, progress)
	stopProgress()
	if err != nil {
		return fmt.Errorf("analyze batches: %w", err)
	}

	summary := summarizeResults(results)
	if f.format == formatJSON {
		raw := domain.RawAnalysisResult{
			Findings:     summary.findings,
			Dependencies: summary.dependencies,
			Coverage: domain.Coverage{
				TotalBatches:     len(plan.Batches),
				CompletedBatches: len(results),
				Skipped:          plan.Skipped,
			},
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(raw); err != nil {
			return fmt.Errorf("write json report: %w", err)
		}
	} else if err := renderSummary(cmd.OutOrStdout(), scope, summary); err != nil {
		return err
	}

	failOn, err := domain.ParseSeverity(f.failOn)
	if err != nil {
		return fmt.Errorf("invalid --%s %q: %w", flagFailOn, f.failOn, err)
	}
	if domain.ExceedsThreshold(summary.highest, failOn) {
		return fmt.Errorf("%w: highest severity %s meets --%s %s", ErrFailOnGate, summary.highest, flagFailOn, failOn)
	}
	return nil
}

// checkScanAuth verifies the API key with GET /v1/cli/auth/status before any
// batch is built or submitted.
func checkScanAuth(ctx context.Context, c *client.Client) (domain.AuthStatus, error) {
	authCtx, cancel := context.WithTimeout(ctx, authStatusTimeout)
	defer cancel()

	status, err := c.CheckAuthStatus(authCtx)
	if err != nil {
		return domain.AuthStatus{}, authStatusError(err)
	}
	if !status.Valid {
		return domain.AuthStatus{}, errors.New("auth status: API key is not valid for this tenant; run: redalert auth login")
	}
	return status, nil
}

// isQuiet reports whether the root --quiet flag is set for cmd.
func isQuiet(cmd *cobra.Command) bool {
	quiet, err := cmd.Flags().GetBool(flagQuiet)
	return err == nil && quiet
}

// stackNames converts detected stacks to the plain names sent in the request.
func stackNames(stacks []domain.Stack) []string {
	names := make([]string, 0, len(stacks))
	for _, stack := range stacks {
		names = append(names, string(stack))
	}
	return names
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
		return fmt.Errorf("--%s %s is not available with --%s; use terminal", flagFormat, f.format, flagDryRun)
	}
	if f.format == formatMarkdown || f.format == formatSARIF {
		return fmt.Errorf("--%s %s is not available yet; use terminal or json", flagFormat, f.format)
	}
	if !f.dryRun && f.out != "" {
		return fmt.Errorf("--%s is only available with --%s", flagOut, flagDryRun)
	}
	if f.maxPayloadChars <= 0 {
		return fmt.Errorf("--%s must be positive, got %d", flagMaxPayloadChars, f.maxPayloadChars)
	}
	if f.concurrency < minConcurrency || f.concurrency > maxConcurrency {
		return fmt.Errorf("--%s must be between %d and %d, got %d", flagConcurrency, minConcurrency, maxConcurrency, f.concurrency)
	}
	if f.pollTimeout <= 0 {
		return fmt.Errorf("--%s must be positive, got %s", flagPollTimeout, f.pollTimeout)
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
