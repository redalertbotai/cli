package cli

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/domain"
)

// progressPhase identifies the coarse stage of an online scan shown by the
// progress renderer. The zero value is the idle phase, which shows nothing.
type progressPhase int

const (
	phaseIdle progressPhase = iota
	phasePreparing
	phaseScanning
	phaseSlicing
	phaseAnalyzing
	phaseReporting
)

// progressRefreshInterval is the ticker period used while a rate-limit wait is
// active on a TTY. Tests drive the countdown through Refresh instead of the
// ticker, so they never depend on real time passing.
const progressRefreshInterval = time.Second

// progressLabels holds the localized strings of one progress language.
type progressLabels struct {
	preparing      string
	scanning       string
	slicing        string
	analyzing      string // fmt: completed, total, percent, completed, failed, pending
	rateLimitWait  string // fmt: mm, ss, pending
	retryRound     string // fmt: round, rounds, pending
	reporting      string
	reportCreated  string // fmt: path
	emptyAnalyzing string
}

// progressLabelsEN and progressLabelsPTBR are the two supported sets. The
// English set is the fallback for an unknown language.
var (
	progressLabelsEN = progressLabels{
		preparing:      "Preparing analysis...",
		scanning:       "Scanning workspace...",
		slicing:        "Planning batches...",
		analyzing:      "Analyzing batches %d/%d (%d%%) · %d completed · %d failed · %d pending",
		rateLimitWait:  "Waiting for API rate limit: next submission in ~%02d:%02d · %d pending",
		retryRound:     "Retrying unaccepted batches (round %d/%d): %d pending",
		reporting:      "Rendering report...",
		reportCreated:  "Report created at: %s",
		emptyAnalyzing: "Analyzing batches 0/0 (0%)",
	}
	progressLabelsPTBR = progressLabels{
		preparing:      "Preparando análise...",
		scanning:       "Lendo workspace...",
		slicing:        "Planejando lotes...",
		analyzing:      "Analisando lotes %d/%d (%d%%) · %d concluídos · %d falhas · %d pendentes",
		rateLimitWait:  "Aguardando liberação da API (rate limit): próximo envio em ~%02d:%02d · %d pendentes",
		retryRound:     "Reenviando lotes não aceitos (rodada %d/%d): %d pendentes",
		reporting:      "Gerando relatório...",
		reportCreated:  "Relatório criado em: %s",
		emptyAnalyzing: "Analisando lotes 0/0 (0%)",
	}
)

// progressLabelsFor returns the localized label set for lang, falling back to
// English when the value is not a canonical supported language.
func progressLabelsFor(lang string) progressLabels {
	switch lang {
	case domain.LanguagePortugueseBrazil:
		return progressLabelsPTBR
	default:
		return progressLabelsEN
	}
}

// scanProgress renders the online-scan progress on stderr. It consumes
// client.ProgressEvent values through Event, which the client calls from
// several goroutines, and therefore serializes all state under mu. A nil
// *scanProgress is valid and every method is a no-op, which is how --quiet
// disables progress without branching at each call site.
//
// The renderer never prints file paths, source code, headers or credentials:
// only phases, counters and durations.
type scanProgress struct {
	mu        sync.Mutex
	out       *consoleWriter
	clock     domain.Clock
	labels    progressLabels
	total     int
	completed int
	failed    int
	submitted int
	round     int
	rounds    int
	pending   int
	waitUntil time.Time
	phase     progressPhase
	showRetry bool
	paused    bool
	done      bool
	finalLine string

	// Ticker control. The countdown ticker is created lazily while a
	// rate-limit wait is active on a TTY and stopped in Finish or when the
	// wait ends. The goroutine reads a snapshot of the drawing inputs under mu
	// and writes through the consoleWriter outside of it, so stopping the
	// ticker never waits on mu and there is no lock-ordering hazard.
	ticker     *time.Ticker
	stopTicker chan struct{}
	tickerWG   sync.WaitGroup
	// stopping reports whether a ticker is being torn down; a tick that picks
	// it up returns without drawing so Finish/Pause see a quiet stream.
	stopping atomic.Bool
}

// newScanProgress returns a scanProgress writing to out and reading time from
// clock. lang selects the label set (en or pt-BR); an unknown value falls back
// to English. A nil out still yields a usable, no-op renderer.
func newScanProgress(out *consoleWriter, clock domain.Clock, lang string) *scanProgress {
	if clock == nil {
		clock = systemClock{}
	}
	return &scanProgress{out: out, clock: clock, labels: progressLabelsFor(lang)}
}

// Phase records the current phase and redraws the line. Repeated calls for the
// same phase are cheap; the console suppresses duplicate non-TTY lines.
func (ui *scanProgress) Phase(p progressPhase) {
	if ui == nil {
		return
	}
	ui.mu.Lock()
	ui.phase = p
	ui.mu.Unlock()
	ui.draw(false)
}

// SetPlan records the total batch count discovered by the slicer so the
// analyzing line can show x/y and a percentage.
func (ui *scanProgress) SetPlan(total int) {
	if ui == nil {
		return
	}
	ui.mu.Lock()
	ui.total = total
	ui.pending = total - ui.completed - ui.failed
	if ui.pending < 0 {
		ui.pending = 0
	}
	ui.mu.Unlock()
	ui.draw(false)
}

// Event applies a client progress event. Submitted events are informational;
// completed and failed events carry authoritative cumulative snapshots that
// replace the local counters, so retry rounds never double count.
func (ui *scanProgress) Event(ev client.ProgressEvent) {
	if ui == nil {
		return
	}

	startTicker, stopTicker := false, false
	ui.mu.Lock()
	if ev.Total > ui.total {
		ui.total = ev.Total
	}
	switch ev.Kind {
	case client.ProgressBatchSubmitted:
		ui.showRetry = false
		ui.submitted++
	case client.ProgressBatchCompleted:
		ui.showRetry = false
		ui.completed = ev.Completed
		ui.failed = ev.Failed
		ui.recomputePendingLocked()
	case client.ProgressBatchFailed:
		ui.showRetry = false
		ui.completed = ev.Completed
		ui.failed = ev.Failed
		ui.recomputePendingLocked()
	case client.ProgressRateLimitWait:
		ui.showRetry = false
		ui.waitUntil = ui.clock.Now().Add(ev.Wait)
		if ui.ticker == nil {
			startTicker = true
		}
	case client.ProgressRateLimitEnd:
		ui.showRetry = false
		ui.waitUntil = time.Time{}
		if ui.ticker != nil {
			stopTicker = true
		}
	case client.ProgressRetryRound:
		ui.round = ev.Round
		ui.rounds = ev.Rounds
		if ev.Pending >= 0 {
			ui.pending = ev.Pending
		}
		ui.showRetry = true
	default:
		ui.mu.Unlock()
		return
	}
	line, draw := ui.snapshotLocked(false)
	ui.mu.Unlock()

	if stopTicker {
		ui.stopTickerRun()
	}
	if startTicker {
		ui.maybeStartTicker()
	}
	if draw {
		ui.out.ShowProgress(line, false)
	}
}

// Refresh recomputes and redraws the current line. It is safe to call from
// tests after advancing a fake clock; in production the internal ticker calls
// it while a rate-limit wait is active.
func (ui *scanProgress) Refresh() {
	if ui == nil {
		return
	}
	ui.draw(false)
}

// Pause clears the active progress line so an interactive prompt or other
// external output is not overwritten, and suppresses redraws until Resume.
func (ui *scanProgress) Pause() {
	if ui == nil {
		return
	}
	ui.mu.Lock()
	ui.paused = true
	out := ui.out
	ui.mu.Unlock()
	if out != nil {
		out.ClearProgress()
	}
}

// Resume re-enables redraws and draws the current phase/state again.
func (ui *scanProgress) Resume() {
	if ui == nil {
		return
	}
	ui.mu.Lock()
	ui.paused = false
	ui.mu.Unlock()
	ui.draw(false)
}

// ReportCreated records the destination of the written report so the final
// progress line shows where the report was created instead of the generic
// rendering phase. It is a no-op for an empty path or a nil renderer.
func (ui *scanProgress) ReportCreated(path string) {
	if ui == nil || path == "" {
		return
	}
	ui.mu.Lock()
	ui.finalLine = reportCreatedText(ui.labels, path)
	ui.mu.Unlock()
}

// reportCreatedText formats the report-created confirmation in the label set.
func reportCreatedText(labels progressLabels, path string) string {
	return fmt.Sprintf(labels.reportCreated, path)
}

// Finish stops the ticker, emits the final line with a terminating newline and
// marks the renderer done. It is idempotent: later calls are no-ops.
func (ui *scanProgress) Finish() {
	if ui == nil {
		return
	}
	ui.mu.Lock()
	if ui.done {
		ui.mu.Unlock()
		return
	}
	ui.done = true
	ui.paused = false
	line := ui.lineLocked()
	out := ui.out
	ui.mu.Unlock()

	ui.stopTickerRun()
	if line != "" && out != nil {
		out.ShowProgress(line, true)
	}
}

// draw renders the current state outside of the caller's lock.
func (ui *scanProgress) draw(fromTick bool) {
	ui.mu.Lock()
	line, ok := ui.snapshotLocked(fromTick)
	ui.mu.Unlock()
	if ok {
		ui.out.ShowProgress(line, false)
	}
}

// snapshotLocked returns the current line and whether it should be drawn. A
// countdown tick is suppressed in non-TTY mode so no repetitive lines are
// emitted. The caller holds ui.mu.
func (ui *scanProgress) snapshotLocked(fromTick bool) (string, bool) {
	if ui.done || ui.paused || ui.out == nil {
		return "", false
	}
	if fromTick && !ui.out.tty {
		return "", false
	}
	line := ui.lineLocked()
	return line, line != ""
}

// lineLocked returns the current progress line for the active phase. The
// caller holds ui.mu.
func (ui *scanProgress) lineLocked() string {
	if ui.finalLine != "" {
		return ui.finalLine
	}
	switch ui.phase {
	case phasePreparing:
		return ui.labels.preparing
	case phaseScanning:
		return ui.labels.scanning
	case phaseSlicing:
		return ui.labels.slicing
	case phaseAnalyzing:
		return ui.analyzingLineLocked()
	case phaseReporting:
		return ui.labels.reporting
	default:
		return ""
	}
}

// analyzingLineLocked renders the analyzing line, preferring the rate-limit
// wait state when one is active. The caller holds ui.mu.
func (ui *scanProgress) analyzingLineLocked() string {
	if ui.waitActiveLocked() {
		remaining := ui.waitUntil.Sub(ui.clock.Now())
		mm, ss := countdownParts(remaining)
		return fmt.Sprintf(ui.labels.rateLimitWait, mm, ss, ui.pending)
	}
	if ui.showRetry {
		return fmt.Sprintf(ui.labels.retryRound, ui.round, ui.rounds, ui.pending)
	}
	if ui.total == 0 {
		return ui.labels.emptyAnalyzing
	}
	percent := ui.completed * 100 / ui.total
	return fmt.Sprintf(ui.labels.analyzing, ui.completed, ui.total, percent, ui.completed, ui.failed, ui.pending)
}

// recomputePendingLocked keeps pending non-negative after cumulative counters.
// The caller holds ui.mu.
func (ui *scanProgress) recomputePendingLocked() {
	pending := ui.total - ui.completed - ui.failed
	if pending < 0 {
		pending = 0
	}
	ui.pending = pending
}

// waitActiveLocked reports whether a rate-limit wait is still in effect. The
// caller holds ui.mu.
func (ui *scanProgress) waitActiveLocked() bool {
	return !ui.waitUntil.IsZero() && ui.clock.Now().Before(ui.waitUntil)
}

// maybeStartTicker starts the countdown ticker on a TTY when one is not
// already running. It is a no-op on a non-TTY stream or when the renderer is
// done.
func (ui *scanProgress) maybeStartTicker() {
	ui.mu.Lock()
	if ui.done || ui.out == nil || !ui.out.tty || ui.ticker != nil {
		ui.mu.Unlock()
		return
	}
	ticker := time.NewTicker(progressRefreshInterval)
	stop := make(chan struct{})
	ui.ticker = ticker
	ui.stopTicker = stop
	ui.stopping.Store(false)
	ui.tickerWG.Add(1)
	ui.mu.Unlock()

	go func() {
		defer ui.tickerWG.Done()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				ui.tick()
			}
		}
	}()
}

// stopTickerRun stops the countdown ticker and waits for its goroutine to exit.
// It must not be called while holding ui.mu.
func (ui *scanProgress) stopTickerRun() {
	ui.mu.Lock()
	ticker := ui.ticker
	stop := ui.stopTicker
	if ticker == nil {
		ui.mu.Unlock()
		return
	}
	ui.stopping.Store(true)
	ui.ticker = nil
	ui.stopTicker = nil
	ui.mu.Unlock()

	ticker.Stop()
	close(stop)
	ui.tickerWG.Wait()
	ui.stopping.Store(false)
}

// tick advances the countdown from the ticker goroutine. It returns without
// drawing while a teardown is in progress so stopTickerRun can complete
// without contending for mu.
func (ui *scanProgress) tick() {
	if ui.stopping.Load() {
		return
	}
	ui.mu.Lock()
	if ui.done {
		ui.mu.Unlock()
		return
	}
	if !ui.waitActiveLocked() {
		ui.waitUntil = time.Time{}
		ui.mu.Unlock()
		return
	}
	line, ok := ui.snapshotLocked(true)
	ui.mu.Unlock()
	if ok {
		ui.out.ShowProgress(line, false)
	}
}

// countdownParts splits a remaining duration into whole minutes and seconds,
// rounding up to the next second so the countdown never shows 00:00 while a
// wait is still active. Negative durations clamp to zero.
func countdownParts(remaining time.Duration) (int, int) {
	if remaining < 0 {
		remaining = 0
	}
	// Round up to the next whole second.
	secs := int((remaining + time.Second - 1) / time.Second)
	return secs / 60, secs % 60
}
