package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/redalertbotai/cli/internal/domain"
)

// loggerKey is the context key under which the command logger is stored.
type loggerKey struct{}

// logLevel maps the global flags to a slog level: --verbose is Debug,
// --quiet is Warn, and the default is Info.
func logLevel(verbose, quiet bool) slog.Level {
	switch {
	case verbose:
		return slog.LevelDebug
	case quiet:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

// newLogger returns a text logger writing to w at level. Every string value,
// including the message, and every non-string value rendered as text, passes
// through redactor before it is written.
func newLogger(w io.Writer, level slog.Level, redactor *domain.Redactor) *slog.Logger {
	handler := slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Value.Kind() {
			case slog.KindString:
				a.Value = slog.StringValue(redactor.Redact(a.Value.String()))
			case slog.KindAny:
				a.Value = slog.StringValue(redactor.Redact(fmt.Sprint(a.Value.Any())))
			}
			return a
		},
	})
	return slog.New(handler)
}

// withLogger stores logger in ctx.
func withLogger(ctx context.Context, logger *slog.Logger) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, loggerKey{}, logger)
}

// LoggerFrom returns the logger installed by the root command for ctx. When no
// logger is present it returns a logger that discards all output, so callers
// never need a nil check.
func LoggerFrom(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok && logger != nil {
			return logger
		}
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// consoleKey is the context key under which the command consoleWriter is stored.
type consoleKey struct{}

// withConsole stores cw in ctx.
func withConsole(ctx context.Context, cw *consoleWriter) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, consoleKey{}, cw)
}

// consoleFrom returns the consoleWriter installed by the root command for ctx,
// or nil when none is present.
func consoleFrom(ctx context.Context) *consoleWriter {
	if ctx == nil {
		return nil
	}
	cw, _ := ctx.Value(consoleKey{}).(*consoleWriter)
	return cw
}
