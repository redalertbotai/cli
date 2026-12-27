package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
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

func TestLogAnalysisCoverageEmitsKnowledgeOnlyAtDebug(t *testing.T) {
	t.Parallel()

	ac := &domain.AnalysisCoverage{
		Knowledge: domain.KnowledgeCoverage{
			Enabled:           true,
			Queries:           9,
			Chunks:            4,
			SurfaceCategories: []string{"auth-surface"},
			Checklists:        domain.ChecklistCoverage{Contexts: 2, StackItems: 5, StackIDs: []string{"stack-x"}},
		},
		Sca: domain.ScaCoverage{
			Status:                 domain.ScaStatusDegraded,
			Manifests:              1,
			DependenciesExtracted:  13,
			DependenciesQueried:    5,
			DependenciesUnresolved: 8,
			ManifestCoverage:       []domain.ManifestCoverage{{Path: "pom.xml", Ecosystem: "maven", DependenciesExtracted: 13, DependenciesQueried: 5, DependenciesUnresolved: 8}},
			AdvisoryDBIngestedAt:   "2026-12-01T00:00:00Z",
			CoveredEcosystems:      []string{"maven"},
			ObservedEcosystems:     []string{"go", "maven"},
			UncoveredEcosystems:    []string{"go"},
		},
	}

	var debug bytes.Buffer
	logAnalysisCoverage(newLogger(&debug, slog.LevelDebug, domain.NewRedactor()), ac)
	for _, want := range []string{
		"engine knowledge coverage", "queries=9", "chunks=4", "auth-surface", "stack-x",
		"engine SCA coverage", "advisory_db_ingested_at=2026-12-01T00:00:00Z", "uncovered_ecosystems",
		"dependencies_unresolved=8", "manifest_coverage=1",
	} {
		if !strings.Contains(debug.String(), want) {
			t.Fatalf("debug log missing %q:\n%s", want, debug.String())
		}
	}
	// The SCA counters stay content-free: neither manifest paths nor any content
	// may leak into the telemetry line.
	for _, forbidden := range []string{"pom.xml", "manifestCoverage="} {
		if strings.Contains(debug.String(), forbidden) {
			t.Fatalf("debug log leaked %q:\n%s", forbidden, debug.String())
		}
	}

	var info bytes.Buffer
	logAnalysisCoverage(newLogger(&info, slog.LevelInfo, domain.NewRedactor()), ac)
	if info.Len() != 0 {
		t.Fatalf("coverage telemetry must be silent without --verbose:\n%s", info.String())
	}

	// Nil inputs must be no-ops.
	logAnalysisCoverage(nil, ac)
	logAnalysisCoverage(newLogger(&info, slog.LevelDebug, domain.NewRedactor()), nil)
}
