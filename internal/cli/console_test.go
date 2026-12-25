package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestConsoleWriterTTYClearsAndRedrawsAroundLogs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, true)

	cw.ShowProgress("L1", false)
	buf.Reset()

	n, err := cw.Write([]byte("log\n"))
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if n != len("log\n") {
		t.Fatalf("Write() n = %d, want %d", n, len("log\n"))
	}

	out := buf.String()
	if !strings.Contains(out, "log\n") {
		t.Fatalf("log not written as its own line: %q", out)
	}
	if !strings.Contains(out, clearLine) {
		t.Fatalf("output missing clear sequence: %q", out)
	}
	if !strings.Contains(out, "L1") {
		t.Fatalf("active progress line not redrawn: %q", out)
	}
	// The log must not be concatenated with the progress line.
	if strings.Contains(out, "logL1") || strings.Contains(out, "L1log") {
		t.Fatalf("log concatenated with progress line: %q", out)
	}
}

func TestConsoleWriterTTYFinalTerminatesLine(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, true)

	cw.ShowProgress("L2", false)
	buf.Reset()

	cw.ShowProgress("L2", true)
	if got := buf.String(); got != clearLine+"L2\n" {
		t.Fatalf("final ShowProgress = %q, want %q", got, clearLine+"L2\n")
	}

	// State is cleared: a subsequent plain write must not redraw a stale line.
	buf.Reset()
	if _, err := cw.Write([]byte("after\n")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if got := buf.String(); got != "after\n" {
		t.Fatalf("post-final write = %q, want %q", got, "after\n")
	}
}

func TestConsoleWriterTTYClearProgress(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, true)

	cw.ShowProgress("active", false)
	buf.Reset()

	cw.ClearProgress()
	if got := buf.String(); got != clearLine {
		t.Fatalf("ClearProgress output = %q, want %q", got, clearLine)
	}

	// Cleared: a subsequent write must not redraw the progress line.
	buf.Reset()
	if _, err := cw.Write([]byte("plain\n")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if got := buf.String(); got != "plain\n" {
		t.Fatalf("post-clear write = %q, want %q", got, "plain\n")
	}
}

func TestConsoleWriterNonTTYSuppressesRepeats(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, false)

	cw.ShowProgress("A", false)
	cw.ShowProgress("A", false)
	if got := buf.String(); got != "A\n" {
		t.Fatalf("repeated ShowProgress = %q, want single %q", got, "A\n")
	}

	buf.Reset()
	cw.ShowProgress("B", true)
	if got := buf.String(); got != "B\n" {
		t.Fatalf("final ShowProgress = %q, want %q", got, "B\n")
	}
}

func TestConsoleWriterNonTTYNoCarriageReturnOrANSI(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, false)

	cw.ShowProgress("A", false)
	cw.ShowProgress("B", false)
	cw.ShowProgress("B", true)
	cw.ClearProgress()
	if _, err := cw.Write([]byte("log line\n")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "\r") {
		t.Fatalf("non-TTY output contains carriage return: %q", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("non-TTY output contains ANSI escape: %q", out)
	}
	if !strings.Contains(out, "log line\n") {
		t.Fatalf("non-TTY log not written intact: %q", out)
	}
}

func TestConsoleWriterConcurrent(t *testing.T) {
	t.Parallel()

	for _, tty := range []bool{true, false} {
		var buf bytes.Buffer
		cw := newConsoleWriter(&buf, tty)

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 50; j++ {
					n, err := cw.Write([]byte("log\n"))
					if err != nil || n != len("log\n") {
						t.Errorf("concurrent Write() = (%d, %v)", n, err)
					}
					cw.ShowProgress("tick", false)
					cw.ClearProgress()
				}
			}()
		}
		wg.Wait()
	}
}

func TestConsoleWriterNilWriterDiscards(t *testing.T) {
	t.Parallel()

	cw := newConsoleWriter(nil, true)
	if _, err := cw.Write([]byte("x")); err != nil {
		t.Fatalf("Write() on nil writer error = %v", err)
	}
	cw.ShowProgress("x", false)
	cw.ClearProgress()
}

func TestNewLoggerViaConsoleWriterRedactsSecrets(t *testing.T) {
	t.Parallel()

	const secret = "rk-live-ABCDEF123456"
	var buf bytes.Buffer
	cw := newConsoleWriter(&buf, true)
	logger := newLogger(cw, slog.LevelDebug, domain.NewRedactor(secret))

	// An active progress line must not prevent redaction of logs written around it.
	cw.ShowProgress("scanning", false)
	logger.Info("calling api", "key", secret, "Authorization", "Bearer "+secret)
	cw.ShowProgress("done", true)

	out := buf.String()
	if strings.Contains(out, secret) {
		t.Fatalf("log output leaks secret: %q", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("log output = %q, want masked marker", out)
	}
}

func TestConsoleFromContext(t *testing.T) {
	t.Parallel()

	if got := consoleFrom(context.Background()); got != nil {
		t.Fatalf("consoleFrom(empty) = %v, want nil", got)
	}
	if got := consoleFrom(nil); got != nil { //nolint:staticcheck // nil context is part of the contract
		t.Fatalf("consoleFrom(nil) = %v, want nil", got)
	}

	cw := newConsoleWriter(&bytes.Buffer{}, false)
	ctx := withConsole(context.Background(), cw)
	if got := consoleFrom(ctx); got != cw {
		t.Fatal("consoleFrom did not return the installed consoleWriter")
	}
}
