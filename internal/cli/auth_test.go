package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/red-alert-bot-cli/internal/config"
	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

const testKey = "rab-test-secret-7f3a"

// authRun is the captured result of one auth command invocation.
type authRun struct {
	stdout string
	stderr string
	err    error
}

// newTestEnv returns an isolated environment whose config directory is a temp dir.
func newTestEnv(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{config.HomeEnvVar: t.TempDir()}
}

// runAuth executes `redalert auth <args...>` with the given environment. prompt
// is returned by the hidden-prompt stub; an empty prompt means the stub fails
// if called, so tests that must not prompt fail loudly.
func runAuth(t *testing.T, env map[string]string, prompt string, args ...string) authRun {
	t.Helper()

	deps := authDeps{
		getenv: func(key string) string { return env[key] },
		readSecret: func(io.Writer) (string, error) {
			if prompt == "" {
				return "", errors.New("unexpected hidden prompt in test")
			}
			return prompt, nil
		},
		redactor: domain.NewRedactor(),
	}

	root := &cobra.Command{
		Use:           "redalert",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(newAuthCommand(deps))

	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(append([]string{"auth"}, args...))

	err := root.Execute()
	return authRun{stdout: out.String(), stderr: errBuf.String(), err: err}
}

// configPath returns the config file path inside the test environment.
func configPath(t *testing.T, env map[string]string) string {
	t.Helper()
	return config.FilePath(env[config.HomeEnvVar])
}

// readConfig returns the raw config file contents.
func readConfig(t *testing.T, env map[string]string) string {
	t.Helper()
	data, err := os.ReadFile(configPath(t, env))
	if err != nil {
		t.Fatalf("read config file: %v", err)
	}
	return string(data)
}

// assertNoSecret fails if the secret appears in any captured output.
func assertNoSecret(t *testing.T, run authRun, secret string) {
	t.Helper()
	for name, s := range map[string]string{"stdout": run.stdout, "stderr": run.stderr} {
		if strings.Contains(s, secret) {
			t.Fatalf("%s leaked the API key: %q", name, s)
		}
	}
}

func TestLoginWritesConfigWith0600(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "", "login", "--api-key", testKey, "--api-url", "https://api.example.test")
	if run.err != nil {
		t.Fatalf("login: %v", run.err)
	}

	if got := readConfig(t, env); !strings.Contains(got, "saas_api_key: "+testKey) {
		t.Fatalf("config does not contain the saved key:\n%s", got)
	}
	if !strings.Contains(readConfig(t, env), "api_url: https://api.example.test") {
		t.Fatalf("config does not contain the api_url")
	}
	assertNoSecret(t, run, testKey)

	if runtime.GOOS != "windows" {
		info, err := os.Stat(configPath(t, env))
		if err != nil {
			t.Fatalf("stat config: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config permissions = %o, want 0600", perm)
		}
	}
}

func TestLoginUsesHiddenPromptWhenFlagOmitted(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, testKey, "login")
	if run.err != nil {
		t.Fatalf("login with prompt: %v", run.err)
	}
	if !strings.Contains(readConfig(t, env), "saas_api_key: "+testKey) {
		t.Fatalf("prompted key was not saved")
	}
	assertNoSecret(t, run, testKey)
}

func TestLoginRejectsEmptyKey(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "   ", "login")
	if run.err == nil {
		t.Fatal("login with blank key succeeded, want error")
	}
	if _, err := os.Stat(configPath(t, env)); !os.IsNotExist(err) {
		t.Fatalf("config written despite blank key (stat err: %v)", err)
	}
}

func TestLoginRejectsNonLocalHTTP(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "", "login", "--api-key", testKey, "--api-url", "http://api.example.test")
	if run.err == nil {
		t.Fatal("login with non-local HTTP URL succeeded, want error")
	}
	if _, err := os.Stat(configPath(t, env)); !os.IsNotExist(err) {
		t.Fatalf("config written despite rejected URL (stat err: %v)", err)
	}
	assertNoSecret(t, run, testKey)
}

func TestLoginAllowsLocalhostHTTP(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "", "login", "--api-key", testKey, "--api-url", "http://127.0.0.1:8080")
	if run.err != nil {
		t.Fatalf("login with loopback HTTP: %v", run.err)
	}
	if !strings.Contains(readConfig(t, env), "api_url: http://127.0.0.1:8080") {
		t.Fatalf("loopback api_url not saved")
	}
}

func TestLoginNeverPersistsLLMSettings(t *testing.T) {
	env := newTestEnv(t)
	env[config.LLMBaseURLEnvVar] = "https://llm.example.test/v1"
	env[config.LLMAPIKeyEnvVar] = "llm-secret-value"
	env[config.LLMModelEnvVar] = "example-model"

	run := runAuth(t, env, "", "login", "--api-key", testKey)
	if run.err != nil {
		t.Fatalf("login: %v", run.err)
	}

	got := readConfig(t, env)
	for _, forbidden := range []string{"llm", "llm-secret-value", "example-model", "llm.example.test"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("config persisted LLM data %q:\n%s", forbidden, got)
		}
	}
}

func TestStatusEnvOverridesFileKey(t *testing.T) {
	env := newTestEnv(t)
	if run := runAuth(t, env, "", "login", "--api-key", testKey); run.err != nil {
		t.Fatalf("login: %v", run.err)
	}

	// Without the env var the file is the source.
	fileRun := runAuth(t, env, "", "status")
	if fileRun.err != nil {
		t.Fatalf("status (file): %v", fileRun.err)
	}
	if !strings.Contains(fileRun.stdout, "source: file") {
		t.Fatalf("status did not report file origin:\n%s", fileRun.stdout)
	}
	assertNoSecret(t, fileRun, testKey)

	// The env var takes precedence over the file.
	env[config.APIKeyEnvVar] = "env-override-key"
	envRun := runAuth(t, env, "", "status")
	if envRun.err != nil {
		t.Fatalf("status (env): %v", envRun.err)
	}
	if !strings.Contains(envRun.stdout, "source: env") {
		t.Fatalf("status did not report env origin:\n%s", envRun.stdout)
	}
	assertNoSecret(t, envRun, "env-override-key")
	assertNoSecret(t, envRun, testKey)
}

func TestStatusReportsNotConfigured(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "", "status")
	if run.err != nil {
		t.Fatalf("status: %v", run.err)
	}
	if !strings.Contains(run.stdout, "not configured") {
		t.Fatalf("status output = %q, want not configured", run.stdout)
	}
}

func TestLogoutRemovesKeyAndKeepsAPIURL(t *testing.T) {
	env := newTestEnv(t)
	if run := runAuth(t, env, "", "login", "--api-key", testKey, "--api-url", "https://api.example.test"); run.err != nil {
		t.Fatalf("login: %v", run.err)
	}

	run := runAuth(t, env, "", "logout")
	if run.err != nil {
		t.Fatalf("logout: %v", run.err)
	}
	got := readConfig(t, env)
	if strings.Contains(got, testKey) || strings.Contains(got, "saas_api_key") {
		t.Fatalf("logout left the key on disk:\n%s", got)
	}
	if !strings.Contains(got, "api_url: https://api.example.test") {
		t.Fatalf("logout removed api_url:\n%s", got)
	}
	assertNoSecret(t, run, testKey)

	status := runAuth(t, env, "", "status")
	if !strings.Contains(status.stdout, "not configured") {
		t.Fatalf("status after logout = %q, want not configured", status.stdout)
	}
}

func TestLogoutWithoutStoredKeyIsNoop(t *testing.T) {
	env := newTestEnv(t)

	run := runAuth(t, env, "", "logout")
	if run.err != nil {
		t.Fatalf("logout without config: %v", run.err)
	}
	if !strings.Contains(run.stdout, "No stored API key") {
		t.Fatalf("logout output = %q", run.stdout)
	}
	if _, err := os.Stat(filepath.Join(env[config.HomeEnvVar], "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("logout created a config file (stat err: %v)", err)
	}
}

func TestRedactLoginErrorMasksFlagAndResolvedKey(t *testing.T) {
	const flagKey = "rab-flag-secret-91c2"
	const promptKey = "rab-prompt-secret-44d8"
	sentinel := errors.New("sentinel")

	base := domain.NewRedactor("rab-env-secret-0e5b")
	err := fmt.Errorf("failed with %s and %s and rab-env-secret-0e5b: %w", flagKey, promptKey, sentinel)

	got := redactLoginError(base, err, flagKey, "", promptKey)
	for _, secret := range []string{flagKey, promptKey, "rab-env-secret-0e5b"} {
		if strings.Contains(got.Error(), secret) {
			t.Fatalf("redacted error still contains %q: %q", secret, got.Error())
		}
	}
	if strings.Count(got.Error(), "[REDACTED]") != 3 {
		t.Fatalf("redacted error = %q, want three markers", got.Error())
	}
	if !errors.Is(got, sentinel) {
		t.Fatal("redacted error lost its cause chain")
	}
}

func TestRedactLoginErrorWithoutFlagKeyKeepsMessage(t *testing.T) {
	err := errors.New("save config: disk full")
	got := redactLoginError(domain.NewRedactor(), err, "")
	if got.Error() != err.Error() {
		t.Fatalf("message changed: %q", got.Error())
	}
	if redactLoginError(domain.NewRedactor(), nil, testKey) != nil {
		t.Fatal("nil error must stay nil")
	}
}
