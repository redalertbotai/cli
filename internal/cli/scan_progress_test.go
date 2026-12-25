package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/domain"
)

// progressTestClock is a deterministic domain.Clock for progress tests. It is
// advanced explicitly, so no test depends on real time passing.
type progressTestClock struct{ now time.Time }

func newProgressTestClock() *progressTestClock {
	return &progressTestClock{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
}

func (c *progressTestClock) Now() time.Time { return c.now }

func (c *progressTestClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// newProgressConsole returns a console over buf with the given tty mode.
func newProgressConsole(buf *bytes.Buffer, tty bool) *consoleWriter {
	return newConsoleWriter(buf, tty)
}

func TestScanProgressPhaseLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		lang string
		want map[progressPhase]string
	}{
		{
			name: "english default",
			lang: "en",
			want: map[progressPhase]string{
				phasePreparing: "Preparing analysis...",
				phaseScanning:  "Scanning workspace...",
				phaseSlicing:   "Planning batches...",
				phaseReporting: "Rendering report...",
			},
		},
		{
			name: "unknown falls back to english",
			lang: "xx",
			want: map[progressPhase]string{
				phasePreparing: "Preparing analysis...",
				phaseScanning:  "Scanning workspace...",
				phaseSlicing:   "Planning batches...",
				phaseReporting: "Rendering report...",
			},
		},
		{
			name: "portuguese",
			lang: domain.LanguagePortugueseBrazil,
			want: map[progressPhase]string{
				phasePreparing: "Preparando análise...",
				phaseScanning:  "Lendo workspace...",
				phaseSlicing:   "Planejando lotes...",
				phaseReporting: "Gerando relatório...",
			},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			ui := newScanProgress(newProgressConsole(&buf, false), newProgressTestClock(), tt.lang)
			for phase, label := range tt.want {
				buf.Reset()
				ui.Phase(phase)
				if !strings.Contains(buf.String(), label) {
					t.Fatalf("phase %d = %q, want %q", phase, buf.String(), label)
				}
			}
			ui.Finish()
		})
	}
}

func TestScanProgressAnalyzingCounters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		lang string
		want string
	}{
		{name: "english", lang: "en", want: "Analyzing batches 7/15 (46%) · 7 completed · 0 failed · 8 pending"},
		{name: "portuguese", lang: domain.LanguagePortugueseBrazil, want: "Analisando lotes 7/15 (46%) · 7 concluídos · 0 falhas · 8 pendentes"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			ui := newScanProgress(newProgressConsole(&buf, false), newProgressTestClock(), tt.lang)
			ui.Phase(phaseAnalyzing)
			ui.SetPlan(15)
			// Cumulative snapshots are authoritative.
			ui.Event(client.ProgressEvent{Kind: client.ProgressBatchSubmitted, Total: 15})
			ui.Event(client.ProgressEvent{Kind: client.ProgressBatchCompleted, Total: 15, Completed: 7, Failed: 0})
			ui.Finish()
			if !strings.Contains(buf.String(), tt.want) {
				t.Fatalf("output = %q, want line %q", buf.String(), tt.want)
			}
		})
	}
}

func TestScanProgressFailedCounters(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	ui := newScanProgress(newProgressConsole(&buf, false), newProgressTestClock(), "en")
	ui.Phase(phaseAnalyzing)
	ui.SetPlan(10)
	ui.Event(client.ProgressEvent{Kind: client.ProgressBatchCompleted, Total: 10, Completed: 8, Failed: 1})
	ui.Finish()
	if !strings.Contains(buf.String(), "8/10 (80%) · 8 completed · 1 failed · 1 pending") {
		t.Fatalf("output = %q", buf.String())
	}
}

func TestScanProgressEmptyTotal(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	ui := newScanProgress(newProgressConsole(&buf, false), newProgressTestClock(), "en")
	ui.Phase(phaseAnalyzing)
	ui.Finish()
	if !strings.Contains(buf.String(), "Analyzing batches 0/0 (0%)") {
		t.Fatalf("output = %q", buf.String())
	}
}

func TestScanProgressRateLimitCountdown(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	clock := newProgressTestClock()
	ui := newScanProgress(newProgressConsole(&buf, false), clock, "en")
	ui.Phase(phaseAnalyzing)
	ui.SetPlan(10)
	ui.Event(client.ProgressEvent{Kind: client.ProgressBatchCompleted, Total: 10, Completed: 2, Failed: 0})

	// A 2m wait leaves ~01:57 after 3s.
	ui.Event(client.ProgressEvent{Kind: client.ProgressRateLimitWait, Wait: 2 * time.Minute})
	clock.advance(3 * time.Second)
	buf.Reset()
	ui.Refresh()
	if !strings.Contains(buf.String(), "~01:57") {
		t.Fatalf("countdown missing ~01:57:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "8 pending") {
		t.Fatalf("wait line missing pending count:\n%s", buf.String())
	}

	// Ending the wait returns to the analyzing line.
	buf.Reset()
	ui.Event(client.ProgressEvent{Kind: client.ProgressRateLimitEnd})
	if !strings.Contains(buf.String(), "Analyzing batches 2/10 (20%)") {
		t.Fatalf("did not return to analyzing line:\n%s", buf.String())
	}
	ui.Finish()
}

func TestScanProgressRateLimitCountdownRoundsUp(t *testing.T) {
	t.Parallel()
	// 00:00 must never be shown while the wait is active; round up to 00:01.
	mm, ss := countdownParts(500 * time.Millisecond)
	if mm != 0 || ss != 1 {
		t.Fatalf("countdownParts(500ms) = %02d:%02d, want 00:01", mm, ss)
	}
	if mm, ss := countdownParts(-time.Second); mm != 0 || ss != 0 {
		t.Fatalf("countdownParts(negative) = %02d:%02d, want 00:00", mm, ss)
	}
}

func TestScanProgressNonTTYSuppressesCountdownTicks(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	clock := newProgressTestClock()
	ui := newScanProgress(newProgressConsole(&buf, false), clock, "en")
	ui.Phase(phaseAnalyzing)
	ui.SetPlan(4)
	ui.Event(client.ProgressEvent{Kind: client.ProgressRateLimitWait, Wait: time.Minute})

	before := buf.String()
	if strings.Contains(before, "\r") {
		t.Fatalf("non-TTY output contains carriage return:\n%q", before)
	}
	// A countdown tick must not emit another non-TTY line.
	clock.advance(time.Second)
	ui.draw(true) // simulates a ticker tick
	if buf.String() != before {
		t.Fatalf("non-TTY tick emitted a line:\nbefore=%q\nafter=%q", before, buf.String())
	}
	ui.Finish()
}

func TestScanProgressTTYSingleLineAndFinish(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	ui := newScanProgress(newProgressConsole(&buf, true), newProgressTestClock(), "en")
	ui.Phase(phasePreparing)
	ui.Phase(phaseAnalyzing)
	ui.SetPlan(2)
	ui.Event(client.ProgressEvent{Kind: client.ProgressBatchCompleted, Total: 2, Completed: 2, Failed: 0})
	ui.Finish()
	// Idempotent: a second Finish writes nothing more.
	n := buf.Len()
	ui.Finish()
	if buf.Len() != n {
		t.Fatalf("second Finish wrote more output")
	}
	out := buf.String()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("TTY Finish did not end with newline:\n%q", out)
	}
	if !strings.Contains(out, "Analyzing batches 2/2 (100%)") {
		t.Fatalf("TTY output missing final line:\n%q", out)
	}
}

func TestScanProgressRetryRound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		lang string
		want string
	}{
		{name: "english", lang: "en", want: "Retrying unaccepted batches (round 1/1): 2 pending"},
		{name: "portuguese", lang: domain.LanguagePortugueseBrazil, want: "Reenviando lotes não aceitos (rodada 1/1): 2 pendentes"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			ui := newScanProgress(newProgressConsole(&buf, false), newProgressTestClock(), tt.lang)
			ui.Phase(phaseAnalyzing)
			ui.SetPlan(6)
			ui.Event(client.ProgressEvent{Kind: client.ProgressRetryRound, Round: 1, Rounds: 1, Pending: 2, Total: 6})
			ui.Finish()
			if !strings.Contains(buf.String(), tt.want) {
				t.Fatalf("output = %q, want %q", buf.String(), tt.want)
			}
		})
	}
}

func TestScanProgressPauseResume(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	ui := newScanProgress(newProgressConsole(&buf, true), newProgressTestClock(), "en")
	ui.Phase(phasePreparing)
	ui.Pause()
	beforePaused := buf.Len()
	ui.Phase(phaseScanning) // must not draw while paused
	if buf.Len() != beforePaused {
		t.Fatalf("phase drawn while paused:\n%q", buf.String())
	}
	ui.Resume()
	if !strings.Contains(buf.String(), "Scanning workspace...") {
		t.Fatalf("Resume did not redraw the current phase:\n%q", buf.String())
	}
	ui.Finish()
}

func TestScanProgressReportCreatedFinalLine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		lang string
		want string
	}{
		{name: "english", lang: "en", want: "Report created at: /tmp/report.json"},
		{name: "portuguese", lang: domain.LanguagePortugueseBrazil, want: "Relatório criado em: /tmp/report.json"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			ui := newScanProgress(newProgressConsole(&buf, true), newProgressTestClock(), tt.lang)
			ui.Phase(phaseReporting)
			ui.ReportCreated("/tmp/report.json")
			ui.Finish()
			out := buf.String()
			if !strings.HasSuffix(out, tt.want+"\n") {
				t.Fatalf("TTY output did not end with report path line %q:\n%q", tt.want, out)
			}
			if strings.Contains(out, "Rendering report...\n") {
				t.Fatalf("TTY final line did not replace rendering phase:\n%q", out)
			}
		})
	}
}

func TestScanProgressNilSafe(t *testing.T) {
	t.Parallel()
	// A nil renderer (the --quiet case) must never panic.
	var ui *scanProgress
	ui.Phase(phasePreparing)
	ui.SetPlan(3)
	ui.Event(client.ProgressEvent{Kind: client.ProgressBatchCompleted, Total: 3, Completed: 3})
	ui.Refresh()
	ui.Pause()
	ui.Resume()
	ui.ReportCreated("/tmp/report.json")
	ui.Finish()
}
