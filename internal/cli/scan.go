package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	flagLang            = "lang"
	flagOut             = "out"
	flagMaxPayloadChars = "max-payload-chars"
	flagMaxBatchChars   = "max-batch-chars"
	flagLLMBaseURL      = "llm-base-url"
	flagLLMAPIKey       = "llm-api-key"
	flagLLMModel        = "llm-model"
	flagDryRun          = "dry-run"
	flagConcurrency     = "concurrency"
	flagPollTimeout     = "poll-timeout"
	flagYes             = "yes"
	flagNoCompression   = "no-compression"
	flagIncludeInfra    = "include-infra"
	flagMaxRateWait     = "max-rate-wait"

	flagNoContextConfig    = "no-context-config"
	flagIncludeProjectDocs = "include-project-docs"
	flagRetryFailedBatches = "retry-failed-batches"
)

const (
	// minRetryFailedBatches and maxRetryFailedBatches bound --retry-failed-batches.
	minRetryFailedBatches = 0
	maxRetryFailedBatches = 3
	// defaultRetryFailedBatches is the number of retry rounds for batches whose submission failed transiently.
	defaultRetryFailedBatches = 1
)

const (
	defaultScanPath              = "."
	defaultFailOn                = "high"
	defaultFormat                = "terminal"
	defaultMaxPayloadChars int64 = 250000
	defaultMaxBatchChars   int64 = 250000
	batchPayloadMargin           = 0.85
	defaultConcurrency           = 3
	minConcurrency               = 1
	maxConcurrency               = 10
	defaultPollTimeout           = 360 * time.Second
	defaultMaxRateWait           = 5 * time.Minute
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
	path               string
	diff               string
	diffSet            bool
	staged             bool
	failOn             string
	format             string
	lang               string
	langSet            bool
	out                string
	apiURL             string
	maxPayloadChars    int64
	maxPayloadCharsSet bool
	maxBatchChars      int64
	maxBatchCharsSet   bool
	llm                config.LLMOverride
	dryRun             bool
	noColor            bool
	concurrency        int
	concurrencySet     bool
	pollTimeout        time.Duration
	maxRateWait        time.Duration
	includeInfra       bool
	yes                bool
	noCompression      bool
	noContextConfig    bool
	includeProjectDocs bool
	retryFailedBatches int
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

During an online scan a friendly progress line is written to stderr (never to
stdout, which carries the report). It shows the current phase (preparing,
scanning, planning, analyzing, reporting), completed/total batches, a
percentage, completed/failed/pending counters, any active rate-limit wait with
its remaining time, and retry rounds. On an interactive terminal the line is
updated in place; on a non-TTY stream (CI, redirected file) complete lines are
emitted without carriage returns. --quiet disables the progress entirely and
--lang (en or pt-BR; other values fall back to en) selects both the report and
the progress labels. When --out is set or stdout is redirected to a regular
file, the final progress line shows where the report was created.

HTTP 429 rate-limit responses are expected on plans with more analysis batches
than the API burst: they do not consume quota. After the first non-quota 429
the client switches to a single-flight pacing mode that submits one batch per
learned window (retryAfterSeconds, then Retry-After) so workers do not stampede
the server. --max-rate-wait bounds the wait each batch accumulates from 429
responses it received itself; queueing and pacing time caused by other batches
is not charged to it. A batch that exceeds its own budget fails with
RATE_LIMITED and may be retried during the extra rounds selected by
--retry-failed-batches. A quota 429 is terminal and is never retried, and an
accepted batch (with an analysisUuid) is never resubmitted.

Rate-limit and other technical diagnostics are logged at DEBUG level and are
shown only with --verbose (always redacted); --quiet shows only warnings and
errors on stderr and suppresses the progress. Secrets, source code, headers and
payloads are never logged or shown in progress.

Plans with more than 5 batches ask for confirmation on an interactive terminal;
use --yes to skip the prompt. Curated infrastructure files (CI workflows, Dockerfile/Dockerfile.*/*.Dockerfile,
dockerfiles/**, compose and goreleaser config, scripts/** and root .sh/.ps1) are not sent by default;
they are listed as not evaluated in the coverage. Use --include-infra to analyze them.

The command exits with code 2 when findings meet
or exceed --fail-on.

BYOK flags (--llm-base-url, --llm-api-key, --llm-model) must be set together.
The API key is kept in memory for the invocation and is never persisted.`,
		Example: `  redalert scan --dry-run
  redalert scan --fail-on high --concurrency 5
  redalert scan --diff origin/main --yes
  redalert scan --include-infra --dry-run
  redalert scan --include-project-docs --dry-run
  redalert scan --no-context-config --yes
  redalert scan --max-rate-wait 10m --retry-failed-batches 2 --yes
  redalert scan --lang pt-br --yes
  redalert scan --verbose --yes
  redalert scan --no-compression --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f.diffSet = cmd.Flags().Changed(flagDiff)
			f.concurrencySet = cmd.Flags().Changed(flagConcurrency)
			f.langSet = cmd.Flags().Changed(flagLang)
			f.maxPayloadCharsSet = cmd.Flags().Changed(flagMaxPayloadChars)
			f.maxBatchCharsSet = cmd.Flags().Changed(flagMaxBatchChars)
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
	flags.StringVar(&f.lang, flagLang, domain.DefaultLanguage, "report and progress language: en or pt-BR (pt is normalized to pt-BR; other values fall back to en)")
	flags.StringVar(&f.out, flagOut, "", "write the report to this file instead of stdout; the final status shows its path (also detected for redirected stdout on Unix)")
	flags.StringVar(&f.apiURL, flagAPIURL, "", "Red Alert Bot API base URL (HTTPS, or localhost for tests)")
	flags.Int64Var(&f.maxPayloadChars, flagMaxPayloadChars, defaultMaxPayloadChars, "maximum serialized JSON characters per analysis batch, including the request envelope, JSON escaping and array separators")
	flags.Int64Var(&f.maxBatchChars, flagMaxBatchChars, 0, "explicit per-batch character budget; overrides the dynamic API limit only when lower (or when the API limit is unavailable); env REDALERT_MAX_BATCH_CHARS")
	flags.StringVar(&f.llm.BaseURL, flagLLMBaseURL, "", "BYOK LLM base URL; requires --llm-api-key and --llm-model")
	flags.StringVar(&f.llm.APIKey, flagLLMAPIKey, "", "BYOK LLM API key, kept in memory only; requires --llm-base-url and --llm-model")
	flags.StringVar(&f.llm.Model, flagLLMModel, "", "BYOK LLM model name; requires --llm-base-url and --llm-api-key")
	flags.BoolVar(&f.dryRun, flagDryRun, false, "print the offline inventory without any network request")
	flags.BoolVar(&f.noColor, flagNoColor, false, "disable ANSI colors in terminal reports")
	flags.IntVar(&f.concurrency, flagConcurrency, defaultConcurrency, "analysis batches submitted in parallel (1 to 10) before any rate limit; after a non-quota HTTP 429 submissions are paced single-flight")
	flags.DurationVar(&f.pollTimeout, flagPollTimeout, defaultPollTimeout, "maximum wait per polling phase (queue and processing) for each batch analysis")
	flags.DurationVar(&f.maxRateWait, flagMaxRateWait, defaultMaxRateWait, "maximum own wait per batch on HTTP 429 rate-limit responses; queueing/pacing waits caused by other batches do not count toward this limit; must be positive")
	flags.BoolVar(&f.includeInfra, flagIncludeInfra, false, "analyze curated infrastructure files (CI workflows, Dockerfile/Dockerfile.*/*.Dockerfile, dockerfiles/**, compose, goreleaser, scripts/** and root .sh/.ps1); without it they are listed as not evaluated")
	flags.BoolVarP(&f.yes, flagYes, "y", false, "submit without the confirmation prompt when the plan has more than 5 batches")
	flags.BoolVar(&f.noCompression, flagNoCompression, false, "send analysis batches as plain JSON without gzip Content-Encoding (troubleshooting and staging smokes)")
	flags.BoolVar(&f.noContextConfig, flagNoContextConfig, false, "do not send curated configuration and wiring files (application, logging, framework configs); they are listed as not evaluated")
	flags.BoolVar(&f.includeProjectDocs, flagIncludeProjectDocs, false, "send README.md and top-level docs/*.md as context-only files (never produce findings), capped at 32 KiB")
	flags.IntVar(&f.retryFailedBatches, flagRetryFailedBatches, defaultRetryFailedBatches, "extra submission rounds for batches that failed transiently (RATE_LIMITED, 5xx, transport) before an analysis was accepted, from 0 to 3; the shared pacing is kept across rounds and accepted batches are never resubmitted")

	cmd.MarkFlagsMutuallyExclusive(flagDiff, flagStaged)

	return cmd
}

// runScan validates the flags, resolves configuration (including the BYOK
// all-or-none rule) and then runs the requested action.
func runScan(cmd *cobra.Command, deps scanDeps, f scanFlags) error {
	activeRedactor, ok := redactorFromContext(cmd.Context())
	if !ok {
		activeRedactor = newRedactorFromEnv()
		cmd.SetContext(withRedactor(cmd.Context(), activeRedactor))
	}
	var envLLMKey string
	if deps.getenv != nil {
		envLLMKey = deps.getenv(config.LLMAPIKeyEnvVar)
	}
	activeRedactor.AddSecrets(f.llm.APIKey, envLLMKey)

	if err := f.validate(); err != nil {
		return err
	}
	if f.maxBatchChars == 0 && deps.getenv != nil {
		if raw := strings.TrimSpace(deps.getenv(config.MaxBatchCharsEnvVar)); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid %s %q: must be a positive integer", config.MaxBatchCharsEnvVar, raw)
			}
			f.maxBatchChars = n
		}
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
		return runDryScan(cmd, f, resolved.Lang, scope, baseRef)
	}
	return runSubmitScan(cmd, deps, f, resolved, scope, baseRef)
}

// runDryScan prints the offline batch plan without any network request.
func runDryScan(cmd *cobra.Command, f scanFlags, lang string, scope domain.ScanScope, baseRef string) error {
	result, err := scanner.Scan(cmd.Context(), f.scanOptions(scope, baseRef))
	if err != nil {
		return fmt.Errorf("scan workspace: %w", err)
	}
	logger := LoggerFrom(cmd.Context())
	dryBudget := f.dryRunBudget()
	plan, err := slicer.Slice(cmd.Context(), result, slicer.PackOptions{
		MaxPayloadChars: int(dryBudget),
		Root:            f.path,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("slice workspace: %w", err)
	}
	logger.Debug("dry-run batch plan computed",
		"include_infra", f.includeInfra,
		"not_evaluated_count", len(result.NotEvaluated),
		"batches", len(plan.Batches),
		"skipped", len(plan.Skipped),
		"chars", plan.TotalChars,
	)
	if err := writeDryRunReport(cmd, f.out, result, plan, dryBudget); err != nil {
		return err
	}
	if f.out != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), reportCreatedText(progressLabelsFor(lang), f.out))
	}
	return nil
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

	// The progress renderer owns every progress line; nil under --quiet so the
	// nil-safe methods turn every call into a no-op and no progress is emitted.
	ui := newScanProgressFor(cmd, deps, resolved.Lang)
	defer ui.Finish()

	ui.Phase(phasePreparing)
	c := deps.newClient(endpoint, resolved.APIKey, "red-alert-bot-cli/"+Version, client.Options{
		Concurrency:        f.concurrency,
		PollTimeout:        f.pollTimeout,
		MaxRateWait:        f.maxRateWait,
		DisableCompression: f.noCompression,
		Logger:             logger,
		Progress:           ui.Event,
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
	// Prefer the generic runtime ingress snapshot when available (older
	// backends may 404); its maxDiffChars (with a safety margin under
	// maxPayloadChars) sets the dynamic per-batch budget. 250000 is only the
	// fallback when the endpoint is unavailable or omits maxDiffChars.
	limitsCtx, cancelLimits := context.WithTimeout(ctx, authStatusTimeout)
	limits, limitsErr := c.CheckIngressLimits(limitsCtx)
	cancelLimits()
	limitsOK := limitsErr == nil
	maxChars := resolveBatchChars(int64(status.MaxPayloadChars), limits, limitsOK, f.maxBatchChars, f.maxPayloadChars, f.maxPayloadCharsSet)
	if limitsErr != nil {
		logger.Debug("ingress limits unavailable; using fallback batch budget", "fallback", maxChars)
	} else {
		logger.Debug("ingress limits resolved", "max_diff_chars", limits.MaxDiffChars, "max_payload_chars", limits.MaxPayloadChars, "batch_chars", maxChars)
	}

	ui.Phase(phaseScanning)
	result, err := scanner.Scan(ctx, f.scanOptions(scope, baseRef))
	if err != nil {
		return fmt.Errorf("scan workspace: %w", err)
	}
	meta := client.RequestMeta{
		ClientVersion:   Version,
		ScanMode:        scope.String(),
		Branch:          deps.git.CurrentBranch(ctx, f.path),
		CommitSHA:       deps.git.HeadSHA(ctx, f.path),
		DetectedStacks:  stackNames(result.Stacks),
		Lang:            resolved.Lang,
		LLM:             resolved.LLM,
		MaxPayloadChars: int(maxChars),
	}
	ui.Phase(phaseSlicing)
	plan, err := slicer.Slice(ctx, result, slicer.PackOptions{
		MaxPayloadChars: int(maxChars),
		EnvelopeChars:   client.RequestEnvelopeChars(meta),
		Root:            f.path,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("slice workspace: %w", err)
	}
	ui.SetPlan(len(plan.Batches))

	if status.QuotaKnown && status.QuotaRemaining >= 0 && int64(len(plan.Batches)) > status.QuotaRemaining {
		return fmt.Errorf("insufficient quota: scan requires %d batches, but only %d remain",
			len(plan.Batches), status.QuotaRemaining)
	}

	ui.Pause()
	guardErr := checkBatchGuard(cmd, deps, f.yes, len(plan.Batches))
	ui.Resume()
	if guardErr != nil {
		return guardErr
	}

	logger.Debug("submitting analysis batches",
		"batches", len(plan.Batches),
		"concurrency", f.concurrency,
		"include_infra", f.includeInfra,
		"not_evaluated_count", len(result.NotEvaluated),
	)
	clk := deps.clockOrDefault()
	start := clk.Now()
	ui.Phase(phaseAnalyzing)
	results, batchErr := c.RunBatchesWithRetry(ctx, plan.Batches, meta, nil, f.retryFailedBatches)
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
	// The working tree state is local report metadata only: it is read once from
	// the same context/root as Branch/CommitSHA, never enters the request meta or
	// payload, and is never logged. The adapter is best-effort and returns
	// unknown when git is unavailable, so the scan itself never aborts here.
	worktree := domain.NormalizeWorktreeStatus(deps.git.WorktreeStatus(ctx, f.path))
	consolidated := domain.Consolidate(raw, domain.ReportMetadata{
		Scope:         scope.String(),
		Branch:        meta.Branch,
		CommitSHA:     meta.CommitSHA,
		Stacks:        meta.DetectedStacks,
		Duration:      clk.Now().Sub(start),
		Worktree:      worktree.State,
		WorktreeFiles: worktree.Files,
	})
	logAnalysisCoverage(logger, consolidated.AnalysisCoverage)

	// The progress line is finished before a stdout report is rendered so no
	// progress text can reach stdout and no partial line survives next to the
	// report or a final error. When the destination is known (--out or a
	// redirected stdout file) the final line shows the report path instead of
	// the generic rendering phase.
	ui.Phase(phaseReporting)
	destination, destinationKnown := reportDestination(cmd.OutOrStdout(), f.out)

	activeRedactor, _ := redactorFromContext(ctx)
	renderer, err := report.NewRenderer(f.format, report.RenderOptions{
		Color:       f.out == "" && isTerminalWriter(cmd.OutOrStdout()) && !f.noColor && !noColorRequested(deps.getenv),
		NoColor:     f.noColor || noColorRequested(deps.getenv),
		IsOut:       f.out != "",
		Version:     Version,
		GeneratedAt: clk.Now().UTC(),
		Lang:        resolved.Lang,
		Redactor:    activeRedactor,
	})
	if err != nil {
		return fmt.Errorf("select report renderer: %w", err)
	}
	if f.out == "" && !destinationKnown {
		ui.Finish()
		if err := renderReport(cmd, f.out, renderer, consolidated); err != nil {
			return err
		}
	} else {
		if err := renderReport(cmd, f.out, renderer, consolidated); err != nil {
			ui.Finish()
			return err
		}
		if ui != nil {
			ui.ReportCreated(destination)
			ui.Finish()
		} else if destinationKnown {
			fmt.Fprintln(cmd.ErrOrStderr(), reportCreatedText(progressLabelsFor(resolved.Lang), destination))
		}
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

// newScanProgressFor builds the progress renderer for an online scan. Under
// --quiet it returns nil, whose methods are no-ops, so nothing is emitted. It
// prefers the consoleWriter installed by the root command (which coordinates
// the progress line with log writes) and falls back to a local console over
// stderr for callers that mount the command without the production pre-run.
func newScanProgressFor(cmd *cobra.Command, deps scanDeps, lang string) *scanProgress {
	if isQuiet(cmd) {
		return nil
	}
	stderr := cmd.ErrOrStderr()
	out := consoleFrom(cmd.Context())
	if out == nil {
		out = newConsoleWriter(stderr, isTerminalWriter(stderr))
	}
	return newScanProgress(out, deps.clockOrDefault(), lang)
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

// logAnalysisCoverage emits the engine knowledge and SCA telemetry at debug
// level, so it is visible only with --verbose. The report renderers intentionally
// omit this internal telemetry from the default output. Only counters and
// categorical metadata are logged; no source code, payload or secret is ever
// emitted, and the logger redacts the string fields defensively.
func logAnalysisCoverage(logger *slog.Logger, ac *domain.AnalysisCoverage) {
	if logger == nil || ac == nil {
		return
	}
	k := ac.Knowledge
	logger.Debug("engine knowledge coverage",
		"enabled", k.Enabled,
		"degraded", k.Degraded,
		"queries", k.Queries,
		"chunks", k.Chunks,
		"surface_categories", k.SurfaceCategories,
		"checklist_contexts", k.Checklists.Contexts,
		"checklist_stack_items", k.Checklists.StackItems,
		"checklist_stack_ids", k.Checklists.StackIDs,
	)
	s := ac.Sca
	logger.Debug("engine SCA coverage",
		"status", s.Status,
		"manifests", s.Manifests,
		"dependencies_extracted", s.DependenciesExtracted,
		"dependencies_queried", s.DependenciesQueried,
		"dependencies_unresolved", s.DependenciesUnresolved,
		"manifest_coverage", len(s.ManifestCoverage),
		"advisory_db_ingested_at", s.AdvisoryDBIngestedAt,
		"covered_ecosystems", s.CoveredEcosystems,
		"observed_ecosystems", s.ObservedEcosystems,
		"uncovered_ecosystems", s.UncoveredEcosystems,
	)
}

// aggregateBatchResults flattens the completed batch results into the raw
// analysis input consumed by domain.Consolidate. The per-batch analysisCoverage
// blocks are merged by domain.MergeAnalysisCoverage (nil when no batch reported
// one). Coverage is derived separately by buildCoverage; deduplication is left
// to the domain layer.
func aggregateBatchResults(results []domain.BatchResult) domain.RawAnalysisResult {
	var raw domain.RawAnalysisResult
	coverages := make([]*domain.AnalysisCoverage, 0, len(results))
	for _, result := range results {
		raw.Findings = append(raw.Findings, result.Findings...)
		raw.Dependencies = append(raw.Dependencies, result.Dependencies...)
		coverages = append(coverages, result.AnalysisCoverage)
	}
	raw.AnalysisCoverage = domain.MergeAnalysisCoverage(coverages)
	return raw
}

// buildCoverage derives the report coverage from the scan inventory, the batch
// plan and the final batch outcomes. results holds only the batches that
// reached a terminal status (retries already applied), and failures holds the
// final failures of the run, so a retry that succeeded counts as completed and
// a failure that survived every retry is reported.
//
// FilesInScope counts primary source files (documentation context is excluded).
// FilesAnalyzed counts distinct primary files of completed batches and
// FilesScanned mirrors it for compatibility. FailedBatchFiles lists the primary
// files of batches that did not complete. ContextFiles counts distinct context
// paths sent in completed batches. Skipped and NotEvaluated are merged as before,
// and ContextOmitted is copied from the plan.
func buildCoverage(result domain.ScanResult, plan domain.BatchPlan, results []domain.BatchResult, failures []domain.BatchFailure) domain.Coverage {
	completedIdx := make(map[int]struct{}, len(results))
	failedIdx := make(map[int]struct{}, len(failures))
	for _, r := range results {
		if r.Status == batchStatusCompleted {
			completedIdx[r.BatchIndex] = struct{}{}
		} else {
			failedIdx[r.BatchIndex] = struct{}{}
		}
	}
	for _, f := range failures {
		failedIdx[f.BatchIndex] = struct{}{}
	}

	inScope := 0
	for _, f := range result.Files {
		if !f.ContextOnly {
			inScope++
		}
	}

	analyzed := make(map[string]struct{})
	contextSent := make(map[string]struct{})
	failedFiles := make(map[string]struct{})
	for _, batch := range plan.Batches {
		_, done := completedIdx[batch.Index]
		_, failed := failedIdx[batch.Index]
		for _, file := range batch.Files {
			switch {
			case done && file.Context:
				contextSent[file.Path] = struct{}{}
			case done && !file.Context:
				analyzed[file.Path] = struct{}{}
			case failed && !file.Context:
				failedFiles[file.Path] = struct{}{}
			}
		}
	}

	failed := len(failedIdx)
	if len(failures) > failed {
		failed = len(failures)
	}
	return domain.Coverage{
		FilesScanned:     len(analyzed),
		FilesInScope:     inScope,
		FilesAnalyzed:    len(analyzed),
		ManifestsScanned: len(result.Manifests),
		TotalBatches:     len(plan.Batches),
		CompletedBatches: len(completedIdx),
		FailedBatches:    failed,
		FailedBatchFiles: sortedKeys(failedFiles),
		ContextFiles:     len(contextSent),
		Skipped:          mergeSkipped(result.Skipped, plan.Skipped),
		NotEvaluated:     sortedNotEvaluated(result.NotEvaluated),
		ContextOmitted:   sortedContextOmissions(plan.ContextOmitted),
	}
}

// sortedKeys returns the keys of set sorted ascending. It never returns nil.
func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// sortedNotEvaluated returns a copy of the not-evaluated entries ordered by
// path, keeping Skipped untouched. The result is never nil so JSON renders [].
func sortedNotEvaluated(in []domain.SkippedFile) []domain.SkippedFile {
	out := make([]domain.SkippedFile, len(in))
	copy(out, in)
	slices.SortStableFunc(out, func(a, b domain.SkippedFile) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})
	return out
}

// sortedContextOmissions returns a deep, sorted copy of context omissions by
// path with sorted, de-duplicated batch indexes. It never returns nil.
func sortedContextOmissions(in []domain.ContextOmission) []domain.ContextOmission {
	out := make([]domain.ContextOmission, len(in))
	for i, entry := range in {
		out[i] = domain.ContextOmission{
			Path:                 entry.Path,
			Reason:               entry.Reason,
			BatchIndexes:         sortedUniqueIndexes(entry.BatchIndexes),
			IncludedBatchIndexes: sortedUniqueIndexes(entry.IncludedBatchIndexes),
		}
	}
	slices.SortStableFunc(out, func(a, b domain.ContextOmission) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})
	return out
}

// sortedUniqueIndexes returns a sorted unique copy of batch indexes. Empty and
// nil inputs return nil.
func sortedUniqueIndexes(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	out := slices.Clone(values)
	slices.Sort(out)
	dedup := out[:1]
	for _, v := range out[1:] {
		if v != dedup[len(dedup)-1] {
			dedup = append(dedup, v)
		}
	}
	return dedup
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

// reportDestination returns the report destination and whether it is a real
// path that can be shown to the user. An explicit --out path is always known.
// When the report goes to stdout, a shell redirection to a regular file (for
// example "> report.md") is detected from the file descriptor target on Unix
// systems; terminals, pipes and in-memory writers return unknown so the CLI
// does not claim a path it cannot know.
func reportDestination(stdout io.Writer, out string) (string, bool) {
	if out != "" {
		return out, true
	}
	file, ok := stdout.(*os.File)
	if !ok {
		return "", false
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	fd := file.Fd()
	for _, link := range []string{
		fmt.Sprintf("/proc/self/fd/%d", fd),
		fmt.Sprintf("/dev/fd/%d", fd),
	} {
		target, err := os.Readlink(link)
		if err != nil || target == "" {
			continue
		}
		if abs, err := filepath.Abs(target); err == nil {
			return abs, true
		}
		return target, true
	}
	return "", false
}

// renderReport writes the consolidated report to stdout, or to out when it is
// set. Files are created with owner-only permissions. Callers report the final
// destination to the user (the progress renderer shows the path for --out or a
// redirected stdout file).
func renderReport(cmd *cobra.Command, out string, renderer report.Renderer, consolidated domain.ConsolidatedReport) error {
	if out == "" {
		return renderer.Render(cmd.OutOrStdout(), consolidated)
	}
	return writeReportFileAtomic(out, func(w io.Writer) error {
		if err := renderer.Render(w, consolidated); err != nil {
			return fmt.Errorf("render report: %w", err)
		}
		return nil
	})
}

// writeReportFileAtomic writes a report to out without following symlinks and
// replaces the destination atomically via CreateTemp + Rename in its directory.
func writeReportFileAtomic(out string, write func(io.Writer) error) error {
	if info, err := os.Lstat(out); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write report to symlink %s", out)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("report path %s is not a regular file", out)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat report file: %w", err)
	}

	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".redalert-report-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary report: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("restrict report permissions: %w", err)
	}
	if err := write(tmp); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync report file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close report file: %w", err)
	}
	if err := os.Rename(tmpName, out); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace report file: %w", err)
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

// ValidationError reports an invalid flag value. It is raised before any
// configuration lookup or network request and its message never echoes
// workspace content or secrets.
type ValidationError struct {
	Message string
}

// Error returns the validation message.
func (e *ValidationError) Error() string { return e.Message }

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
	if f.maxBatchCharsSet && f.maxBatchChars <= 0 {
		return fmt.Errorf("--%s must be positive, got %d", flagMaxBatchChars, f.maxBatchChars)
	}
	if f.maxBatchChars < 0 {
		return fmt.Errorf("--%s must be positive, got %d", flagMaxBatchChars, f.maxBatchChars)
	}
	if f.concurrency < minConcurrency || f.concurrency > maxConcurrency {
		return fmt.Errorf("--%s must be between %d and %d, got %d", flagConcurrency, minConcurrency, maxConcurrency, f.concurrency)
	}
	if f.pollTimeout <= 0 {
		return fmt.Errorf("--%s must be positive, got %s", flagPollTimeout, f.pollTimeout)
	}
	if f.maxRateWait <= 0 {
		return fmt.Errorf("--%s must be positive, got %s", flagMaxRateWait, f.maxRateWait)
	}
	if f.diffSet && f.diff == "" {
		return fmt.Errorf("--%s requires a base ref", flagDiff)
	}
	if f.retryFailedBatches < minRetryFailedBatches || f.retryFailedBatches > maxRetryFailedBatches {
		return &ValidationError{Message: fmt.Sprintf("--%s must be between %d and %d", flagRetryFailedBatches, minRetryFailedBatches, maxRetryFailedBatches)}
	}
	return nil
}

// dryRunBudget returns the offline per-batch budget. Without an explicit
// --max-batch-chars/--max-payload-chars it uses the 250000 fallback.
func (f scanFlags) dryRunBudget() int64 {
	budget := f.maxPayloadChars
	if budget <= 0 {
		budget = defaultMaxBatchChars
	}
	if f.maxBatchChars > 0 {
		budget = f.maxBatchChars
		if f.maxPayloadCharsSet && f.maxPayloadChars > 0 && f.maxPayloadChars < budget {
			budget = f.maxPayloadChars
		}
	}
	if budget <= 0 {
		budget = defaultMaxBatchChars
	}
	return budget
}

// resolveBatchChars computes the effective per-batch character budget from
// the server-reported ceilings, the runtime ingress limits and the explicit
// --max-batch-chars/env override. maxDiffChars is bounded by 85% of
// maxPayloadChars; 250000 is used only when the ingress endpoint is
// unavailable or omits maxDiffChars.
func resolveBatchChars(authMaxPayload int64, limits domain.IngressLimits, limitsOK bool, override, payloadCap int64, payloadCapSet bool) int64 {
	apiMaxPayload := int64(0)
	if authMaxPayload > 0 {
		apiMaxPayload = authMaxPayload
	}
	if limitsOK && limits.MaxPayloadChars > 0 {
		if apiMaxPayload == 0 || int64(limits.MaxPayloadChars) < apiMaxPayload {
			apiMaxPayload = int64(limits.MaxPayloadChars)
		}
	}
	apiCeiling := int64(0)
	if limitsOK && limits.MaxDiffChars > 0 {
		apiCeiling = int64(limits.MaxDiffChars)
		if apiMaxPayload > 0 {
			margin := int64(float64(apiMaxPayload) * batchPayloadMargin)
			if margin <= 0 {
				margin = 1
			}
			if margin < apiCeiling {
				apiCeiling = margin
			}
		}
	}
	var budget int64
	switch {
	case override > 0:
		budget = override
		if apiCeiling > 0 && apiCeiling < budget {
			budget = apiCeiling
		} else if apiCeiling == 0 && apiMaxPayload > 0 && apiMaxPayload < budget {
			budget = apiMaxPayload
		}
	case apiCeiling > 0:
		budget = apiCeiling
	default:
		budget = defaultMaxBatchChars
		if apiMaxPayload > 0 && apiMaxPayload < budget {
			budget = apiMaxPayload
		}
	}
	if payloadCapSet && payloadCap > 0 && payloadCap < budget {
		budget = payloadCap
	}
	if budget > int64(client.MaxUncompressedPayloadBytes) {
		budget = int64(client.MaxUncompressedPayloadBytes)
	}
	if budget <= 0 {
		budget = defaultMaxBatchChars
	}
	return budget
}

// scanOptions builds the scanner options shared by dry-run and submit scans.
// MaxProjectDocsBytes stays zero so the scanner applies its default cap.
func (f scanFlags) scanOptions(scope domain.ScanScope, baseRef string) scanner.ScanOptions {
	return scanner.ScanOptions{
		Root:                 f.path,
		Scope:                scope,
		BaseRef:              baseRef,
		IncludeInfra:         f.includeInfra,
		IncludeContextConfig: !f.noContextConfig,
		IncludeProjectDocs:   f.includeProjectDocs,
		MaxProjectDocsBytes:  0,
	}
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
func writeDryRunReport(cmd *cobra.Command, out string, result domain.ScanResult, plan domain.BatchPlan, maxPayloadChars int64) error {
	if out == "" {
		return renderDryRun(cmd.OutOrStdout(), result, plan, maxPayloadChars)
	}
	return writeReportFileAtomic(out, func(w io.Writer) error {
		return renderDryRun(w, result, plan, maxPayloadChars)
	})
}
