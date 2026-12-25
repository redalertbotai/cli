package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestRootCommandUse(t *testing.T) {
	t.Parallel()

	cmd := newRootCommand(domain.NewRedactor())
	if cmd.Use != "redalert" {
		t.Fatalf("Use = %q, want %q", cmd.Use, "redalert")
	}
}

func TestRootHelpListsGlobalFlags(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code, err := run(context.Background(), []string{"--help"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run(--help) error = %v", err)
	}
	if code != ExitSuccess {
		t.Fatalf("run(--help) code = %d, want %d", code, ExitSuccess)
	}

	help := stdout.String()
	for _, want := range []string{"redalert", "--verbose", "--quiet", "version"} {
		if !strings.Contains(help, want) {
			t.Errorf("help output missing %q:\n%s", want, help)
		}
	}
}

func TestRootRejectsVerboseWithQuiet(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code, err := run(context.Background(), []string{"--verbose", "--quiet", "version"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("run(--verbose --quiet) error = nil, want mutual exclusion error")
	}
	if code != ExitFailure {
		t.Fatalf("run(--verbose --quiet) code = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr.String(), "verbose") || !strings.Contains(stderr.String(), "quiet") {
		t.Errorf("stderr = %q, want it to name both flags", stderr.String())
	}
}

func TestRunVersionSucceeds(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code, err := run(context.Background(), []string{"version"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run(version) error = %v", err)
	}
	if code != ExitSuccess {
		t.Fatalf("run(version) code = %d, want %d", code, ExitSuccess)
	}
	want := "redalert " + Version + " (commit " + Commit + ", built " + Date + ")"
	if got := strings.TrimSpace(stdout.String()); got != want {
		t.Errorf("version output = %q, want %q", got, want)
	}
}

func TestRunUnknownCommandReturnsFailure(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code, err := run(context.Background(), []string{"does-not-exist"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("run(unknown) error = nil, want error")
	}
	if code != ExitFailure {
		t.Fatalf("run(unknown) code = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr.String(), "Error: ") {
		t.Errorf("stderr = %q, want an Error: line", stderr.String())
	}
}

func TestReportErrorRedactsSecrets(t *testing.T) {
	t.Parallel()

	const secret = "sk-test-0123456789abcdef"
	redactor := domain.NewRedactor(secret)
	var stderr bytes.Buffer

	cause := errLeak("request failed with key " + secret)
	got := reportError(&stderr, redactor, cause)

	if strings.Contains(stderr.String(), secret) {
		t.Errorf("stderr leaks secret: %q", stderr.String())
	}
	if strings.Contains(got.Error(), secret) {
		t.Errorf("returned error leaks secret: %q", got.Error())
	}
	if !strings.Contains(got.Error(), "[REDACTED]") {
		t.Errorf("returned error = %q, want masked marker", got.Error())
	}
}

// errLeak is a minimal error used to exercise reportError.
type errLeak string

func (e errLeak) Error() string { return string(e) }

func TestRootPreRunInstallsConsole(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	root := newRootCommand(domain.NewRedactor())

	var installed *consoleWriter
	probe := &cobra.Command{
		Use: "probe-console",
		RunE: func(cmd *cobra.Command, _ []string) error {
			installed = consoleFrom(cmd.Context())
			return nil
		},
	}
	root.AddCommand(probe)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"probe-console"})

	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}
	if installed == nil {
		t.Fatal("PersistentPreRunE did not install a consoleWriter in the context")
	}
}

func TestRootQuietVerboseStillSelectLogLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		args   []string
		logs   bool
		debugs bool
	}{
		{name: "verbose logs debug", args: []string{"--verbose"}, logs: true, debugs: true},
		{name: "default logs info no debug", args: nil, logs: true, debugs: false},
		{name: "quiet suppresses info", args: []string{"--quiet"}, logs: false, debugs: false},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			root := newRootCommand(domain.NewRedactor())
			probe := &cobra.Command{
				Use: "probe-loglevel",
				RunE: func(cmd *cobra.Command, _ []string) error {
					logger := LoggerFrom(cmd.Context())
					logger.Info("info-probe")
					logger.Debug("debug-probe")
					return nil
				},
			}
			root.AddCommand(probe)
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(append(append([]string{}, tt.args...), "probe-loglevel"))

			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatalf("ExecuteContext() error = %v", err)
			}

			out := stderr.String()
			if gotInfo := strings.Contains(out, "info-probe"); gotInfo != tt.logs {
				t.Fatalf("info probe present = %v, want %v (stderr=%q)", gotInfo, tt.logs, out)
			}
			if gotDebug := strings.Contains(out, "debug-probe"); gotDebug != tt.debugs {
				t.Fatalf("debug probe present = %v, want %v (stderr=%q)", gotDebug, tt.debugs, out)
			}
		})
	}
}

func TestNewRedactorFromEnvIncludesLLMAPIKey(t *testing.T) {
	const secret = "sk-llm-env-secret-42"
	t.Setenv("REDALERT_LLM_API_KEY", secret)
	redactor := newRedactorFromEnv()
	if got := redactor.Redact("leak " + secret); strings.Contains(got, secret) {
		t.Fatalf("LLM env secret was not redacted: %q", got)
	}
}
