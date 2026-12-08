package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

func TestLogLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		verbose bool
		quiet   bool
		want    slog.Level
	}{
		{name: "default", want: slog.LevelInfo},
		{name: "verbose", verbose: true, want: slog.LevelDebug},
		{name: "quiet", quiet: true, want: slog.LevelWarn},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := logLevel(tt.verbose, tt.quiet); got != tt.want {
				t.Fatalf("logLevel() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoggerRedactsSecrets(t *testing.T) {
	t.Parallel()

	const secret = "rk-live-ABCDEF123456"
	var buf bytes.Buffer
	logger := newLogger(&buf, slog.LevelDebug, domain.NewRedactor(secret))

	logger.Info("calling api", "key", secret, "header", "Authorization: Bearer "+secret)

	out := buf.String()
	if strings.Contains(out, secret) {
		t.Fatalf("log output leaks secret: %q", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("log output = %q, want masked marker", out)
	}
}

func TestLoggerFromContextFallbackDiscards(t *testing.T) {
	t.Parallel()

	// Must not panic and must not write anywhere when no logger is installed.
	LoggerFrom(context.Background()).Error("ignored")
	LoggerFrom(nil).Error("ignored") //nolint:staticcheck // nil context is part of the contract
}

func TestLoggerFromContextReturnsInstalledLogger(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := newLogger(&buf, slog.LevelInfo, domain.NewRedactor())
	ctx := withLogger(context.Background(), logger)

	if got := LoggerFrom(ctx); got != logger {
		t.Fatal("LoggerFrom did not return the installed logger")
	}
}
