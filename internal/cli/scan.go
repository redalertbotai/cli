package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/report"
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
	flagNoCompression   = "no-compression"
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
	flagNoColor                  = "no-color"
	// batchStatusCompleted is the BatchResult.Status of a successful batch.
	batchStatusCompleted = "COMPLETED"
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
	// clock supplies the report timestamp and scan duration. Nil means systemClock.
	clock domain.Clock
}

// systemClock is the production domain.Clock.
type systemClock struct{}

// Now returns the current wall-clock time.
func (systemClock) Now() time.Time { return time.Now() }

// clockOrDefault returns the configured clock, or systemClock when none is set.
func (d scanDeps) clockOrDefault() domain.Clock {
	if d.clock == nil {
		return systemClock{}
	}
	return d.clock
}

// defaultScanDeps wires the production dependencies.
func defaultScanDeps() scanDeps {
	return scanDeps{
		getenv:     os.Getenv,
		newClient:  client.New,
		git:        scanner.NewGitCLI(),
		isTerminal: isTerminalReader,
		clock:      systemClock{},
	}
}

// isTerminalReader reports whether r is an *os.File attached to a terminal.
func isTerminalReader(r io.Reader) bool {
	file, ok := r.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// isTerminalWriter reports whether w is an *os.File attached to a terminal.
func isTerminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// noColorRequested reports whether the NO_COLOR convention disables ANSI output.
func noColorRequested(getenv config.EnvFunc) bool {
	return getenv("NO_COLOR") != ""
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
	noColor         bool
	concurrency     int
	concurrencySet  bool
	pollTimeout     time.Duration
	yes             bool
	noCompression   bool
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
workspace into batches, and submits them. The .git/ directory is always
ignored and never appears in skipped entries. On a TRIAL plan the concurrency
defaults to 1 with a warning. If the remaining quota is lower than the number
of batches, the scan aborts before any batch is submitted. Batch payloads of
1024 bytes or more are gzip-compressed in memory before upload, unless
--no-compression is set; the --max-payload-chars budget always applies to the
uncompressed JSON.

Plans with more than 5 batches ask for confirmation on an interactive terminal;
use --yes to skip the prompt. The command exits with code 2 when findings meet
or exceed --fail-on.

BYOK flags (--llm-base-url, --llm-api-key, --llm-model) must be set together.
The API key is kept in memory for the invocation and is never persisted.`,
		Example: `  redalert scan --dry-run
  redalert scan --fail-on high --concurrency 5
  redalert scan --diff origin/main --yes
  redalert scan --no-compression --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f.diffSet = cmd.Flags().Changed(flagDiff)
			f.concurrencySet = cmd.Flags().Changed(flagConcurrency)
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
	flags.StringVar(&f.format, flagFormat, defaultFormat, "report format: terminal, markdown, json or sarif; terminal only for --dry-run")
	flags.StringVar(&f.out, flagOut, "", "write the report to this file instead of stdout")
	flags.StringVar(&f.apiURL, flagAPIURL, "", "Red Alert Bot API base URL (HTTPS, or localhost for tests)")
	flags.Int64Var(&f.maxPayloadChars, flagMaxPayloadChars, defaultMaxPayloadChars, "maximum serialized JSON characters per analysis batch, including the request envelope, JSON escaping and array separators; files that exceed it alone are skipped with reason batch_budget_exceeded")
	flags.StringVar(&f.llm.BaseURL, flagLLMBaseURL, "", "BYOK LLM base URL; requires --llm-api-key and --llm-model")
	flags.StringVar(&f.llm.APIKey, flagLLMAPIKey, "", "BYOK LLM API key, kept in memory only; requires --llm-base-url and --llm-model")
	flags.StringVar(&f.llm.Model, flagLLMModel, "", "BYOK LLM model name; requires --llm-base-url and --llm-api-key")
	flags.BoolVar(&f.dryRun, flagDryRun, false, "print the offline inventory without any network request")
	flags.BoolVar(&f.noColor, flagNoColor, false, "disable ANSI colors in terminal reports")
	flags.IntVar(&f.concurrency, flagConcurrency, defaultConcurrency, "analysis batches submitted in parallel, from 1 to 10")
	flags.DurationVar(&f.pollTimeout, flagPollTimeout, defaultPollTimeout, "maximum wait for each batch analysis to reach a terminal state")
	flags.BoolVarP(&f.yes, flagYes, "y", false, "submit without the confirmation prompt when the plan has more than 5 batches")
	flags.BoolVar(&f.noCompression, flagNoCompression, false, "send analysis batches as plain JSON without gzip Content-Encoding (troubleshooting and staging smokes)")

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
		Concurrency:        f.concurrency,
		PollTimeout:        f.pollTimeout,
		DisableCompression: f.noCompression,
	})

	status, err := checkScanAuth(ctx, c)
	if err != nil {
		return err
	}
	if strings.EqualFold(status.Plan, "TRIAL") && f.concurrency > 1 {
		if f.concurrencySet {
			logger.Warn("TRIAL plan: --concurrency above 1 may be rate limited (HTTP 429)", "concurrency", f.concurrency)
		} else {
			logger.Warn("TRIAL plan detected: limiting concurrency to 1")
			c = c.WithConcurrency(1)
		}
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
	meta := client.RequestMeta{
		ClientVersion:   Version,
		ScanMode:        scope.String(),
		Branch:          deps.git.CurrentBranch(ctx, f.path),
		CommitSHA:       deps.git.HeadSHA(ctx, f.path),
		DetectedStacks:  stackNames(result.Stacks),
		LLM:             resolved.LLM,
		MaxPayloadChars: int(maxChars),
	}
	plan, err := slicer.Slice(ctx, result, slicer.PackOptions{
		MaxPayloadChars: int(maxChars),
		EnvelopeChars:   client.RequestEnvelopeChars(meta),
		Root:            f.path,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("slice workspace: %w", err)
	}

	if status.QuotaKnown && status.QuotaRemaining >= 0 && int64(len(plan.Batches)) > status.QuotaRemaining {
		return fmt.Errorf("insufficient quota: scan requires %d batches, but only %d remain",
			len(plan.Batches), status.QuotaRemaining)
	}

	if err := checkBatchGuard(cmd, deps, f.yes, len(plan.Batches)); err != nil {
		return err
	}

	var progress chan<- int
	stopProgress := func() {}
	if !isQuiet(cmd) {
		progress, stopProgress = startProgress(cmd.ErrOrStderr(), len(plan.Batches))
	}
	logger.Debug("submitting analysis batches", "batches", len(plan.Batches), "concurrency", f.concurrency)
	clk := deps.clockOrDefault()
	start := clk.Now()
	results, batchErr := c.RunBatches(ctx, plan.Batches, meta, progress)
	stopProgress()
	completedBatches := countCompleted(results)
	if batchErr != nil && completedBatches == 0 {
		return fmt.Errorf("analyze batches: %w", batchErr)
	}
	var failures []domain.BatchFailure
	if batchErr != nil {
		failures = batchFailuresFromError(batchErr)
	}

	raw := aggregateBatchResults(results)
	raw.Errors = failures
	raw.Coverage = buildCoverage(result, plan, results, failures)
	consolidated := domain.Consolidate(raw, domain.ReportMetadata{
		Scope:     scope.String(),
		Branch:    meta.Branch,
		CommitSHA: meta.CommitSHA,
		Stacks:    meta.DetectedStacks,
		Duration:  clk.Now().Sub(start),
	})

	renderer, err := report.NewRenderer(f.format, report.RenderOptions{
		Color:       f.out == "" && isTerminalWriter(cmd.OutOrStdout()) && !f.noColor && !noColorRequested(deps.getenv),
		NoColor:     f.noColor || noColorRequested(deps.getenv),
		IsOut:       f.out != "",
		Version:     Version,
		GeneratedAt: clk.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("select report renderer: %w", err)
	}
	if err := renderReport(cmd, f.out, renderer, consolidated); err != nil {
		return err
	}

	failOn, err := domain.ParseSeverity(f.failOn)
	if err != nil {
		return fmt.Errorf("invalid --%s %q: %w", flagFailOn, f.failOn, err)
	}
	highest := consolidated.Summary.HighestSeverity
	gateTripped := domain.ExceedsThreshold(highest, failOn)
	if batchErr != nil {
		partialErr := fmt.Errorf("partial scan: %d/%d batches completed; %w",
			completedBatches, len(plan.Batches), batchErr)
		if gateTripped {
			gateErr := fmt.Errorf("%w: highest severity %s meets --%s %s",
				ErrFailOnGate, highest, flagFailOn, failOn)
			return fmt.Errorf("%w; %w", partialErr, gateErr)
		}
		return partialErr
	}
	if gateTripped {
		return fmt.Errorf("%w: highest severity %s meets --%s %s", ErrFailOnGate, highest, flagFailOn, failOn)
	}
	return nil
}

// batchFailuresFromError extracts per-batch failures from a RunBatches error.
// It falls back to a generic failure if a caller supplies an unrelated error.
func batchFailuresFromError(err error) []domain.BatchFailure {
	var runErr *domain.BatchRunError
	if errors.As(err, &runErr) && len(runErr.Failures) > 0 {
		return runErr.Failures
	}
	return []domain.BatchFailure{{Code: "ERROR", Message: err.Error()}}
}

// aggregateBatchResults flattens the completed batch results into the raw
// analysis input consumed by domain.Consolidate. Coverage is derived separately
// by buildCoverage; deduplication is left to the domain layer.
func aggregateBatchResults(results []domain.BatchResult) domain.RawAnalysisResult {
	var raw domain.RawAnalysisResult
	for _, result := range results {
		raw.Findings = append(raw.Findings, result.Findings...)
		raw.Dependencies = append(raw.Dependencies, result.Dependencies...)
	}
	return raw
}

// buildCoverage derives the report coverage from the scan inventory, the batch
// plan and the batch outcomes. Skipped entries from the scanner and the slicer
// are merged without duplicates. When failures are supplied explicitly (partial
// runs return only completed results), they are counted as failed batches.
func buildCoverage(result domain.ScanResult, plan domain.BatchPlan, results []domain.BatchResult, failureSets ...[]domain.BatchFailure) domain.Coverage {
	failed := countFailed(results)
	if len(failureSets) > 0 && len(failureSets[0]) > failed {
		failed = len(failureSets[0])
	}
	return domain.Coverage{
		FilesScanned:     len(result.Files),
		ManifestsScanned: len(result.Manifests),
		TotalBatches:     len(plan.Batches),
		CompletedBatches: countCompleted(results),
		FailedBatches:    failed,
		Skipped:          mergeSkipped(result.Skipped, plan.Skipped),
	}
}

// countCompleted counts the batch results with a successful terminal status.
// Empty entries (never filled) are not counted.
func countCompleted(results []domain.BatchResult) int {
	n := 0
	for _, r := range results {
		if r.Status == batchStatusCompleted {
			n++
		}
	}
	return n
}

// countFailed counts the batch results that reached a terminal status other
// than COMPLETED. Partial-run failures are returned separately and counted by
// buildCoverage; this keeps the count honest should a non-error failed status
// ever be returned in results.
func countFailed(results []domain.BatchResult) int {
	n := 0
	for _, r := range results {
		if r.Status != "" && r.Status != batchStatusCompleted {
			n++
		}
	}
	return n
}

// renderReport writes the consolidated report to stdout, or to out when it is
// set. Files are created with owner-only permissions.
func renderReport(cmd *cobra.Command, out string, renderer report.Renderer, consolidated domain.ConsolidatedReport) error {
	if out == "" {
		return renderer.Render(cmd.OutOrStdout(), consolidated)
	}

	if dir := filepath.Dir(out); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create report directory: %w", err)
		}
	}
	file, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open report file: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
	}()

	if err := renderer.Render(file, consolidated); err != nil {
		return fmt.Errorf("render report: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close report file: %w", err)
	}
	closed = true
	fmt.Fprintf(cmd.ErrOrStderr(), "Report saved to %s\n", out)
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
