package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/redalertbotai/cli/internal/client"
	"github.com/redalertbotai/cli/internal/config"
	"github.com/redalertbotai/cli/internal/domain"
)

// statusRun is the captured result of one `auth status` invocation, plus the
// calls made to the injected client factory.
type statusRun struct {
	stdout       string
	stderr       string
	err          error
	factoryCalls int
	factoryURLs  []string
}

// runStatusCmd executes `redalert auth status <args...>` with a recording
// client factory that delegates to client.New. The httptest server used by a
// test is the only endpoint reachable through the factory.
func runStatusCmd(t *testing.T, env map[string]string, args ...string) statusRun {
	t.Helper()

	var run statusRun
	deps := authDeps{
		getenv: func(key string) string { return env[key] },
		readSecret: func(io.Writer) (string, error) {
			return "", errors.New("unexpected hidden prompt in test")
		},
		redactor: domain.NewRedactor(),
		newClient: func(baseURL *url.URL, apiKey, userAgent string, opts client.Options) *client.Client {
			run.factoryCalls++
			run.factoryURLs = append(run.factoryURLs, baseURL.String())
			return client.New(baseURL, apiKey, userAgent, opts)
		},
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
	root.SetArgs(append([]string{"auth", "status"}, args...))

	run.err = root.Execute()
	run.stdout = out.String()
	run.stderr = errBuf.String()
	return run
}

// newStatusServer starts an httptest server that answers GET
// /v1/cli/auth/status with status and body, and counts hits. It asserts that
// the bearer token matches testKey on every request.
func newStatusServer(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/cli/auth/status" {
			http.Error(w, "unexpected request", http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			http.Error(w, "bad credentials", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// statusEnv returns an isolated environment pointing the API at serverURL
// with the test key supplied through the environment.
func statusEnv(t *testing.T, serverURL string) map[string]string {
	t.Helper()
	env := newTestEnv(t)
	env[config.APIURLEnvVar] = serverURL
	env[config.APIKeyEnvVar] = testKey
	return env
}

func TestStatusOnlinePrintsTenantSummaryWithoutKey(t *testing.T) {
	srv, hits := newStatusServer(t, http.StatusOK,
		`{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`)
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env)
	if run.err != nil {
		t.Fatalf("status (online): %v\nstderr: %s", run.err, run.stderr)
	}
	if run.factoryCalls != 1 {
		t.Fatalf("factory calls = %d, want 1", run.factoryCalls)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1", hits.Load())
	}
	for _, want := range []string{
		"Tenant: acme\n",
		"Plan: pro\n",
		"Quota remaining: 42\n",
		"Max payload chars: 500000\n",
		"source: env",
	} {
		if !strings.Contains(run.stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, run.stdout)
		}
	}
	assertStatusNoSecret(t, run, testKey)
}

func TestStatusOnlinePrintsQuotaUnknownWhenAbsent(t *testing.T) {
	srv, _ := newStatusServer(t, http.StatusOK,
		`{"valid":true,"tenantSlug":"acme","plan":"unlimited","maxPayloadChars":500000}`)
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env)
	if run.err != nil {
		t.Fatalf("status (online, no quota): %v\nstderr: %s", run.err, run.stderr)
	}
	if !strings.Contains(run.stdout, "Quota remaining: unknown\n") {
		t.Fatalf("stdout missing unknown quota line:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "Quota remaining: 0") {
		t.Fatalf("absent quota printed as zero:\n%s", run.stdout)
	}
	assertStatusNoSecret(t, run, testKey)
}

func TestStatusOfflineSkipsNetworkAndKeepsOfflineOutput(t *testing.T) {
	srv, hits := newStatusServer(t, http.StatusOK,
		`{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`)
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env, "--offline")
	if run.err != nil {
		t.Fatalf("status --offline: %v", run.err)
	}
	if run.factoryCalls != 0 || hits.Load() != 0 {
		t.Fatalf("offline status touched the network: factory=%d hits=%d", run.factoryCalls, hits.Load())
	}
	if strings.Contains(run.stdout, "Tenant:") || strings.Contains(run.stdout, "Quota remaining:") {
		t.Fatalf("offline status printed online fields:\n%s", run.stdout)
	}

	// The offline output keeps the URL, config file and key source lines.
	want := []string{
		fmt.Sprintf("API URL: %s\n", srv.URL),
		"API key: configured (source: env)\n",
	}
	for _, line := range want {
		if !strings.Contains(run.stdout, line) {
			t.Fatalf("offline stdout missing %q:\n%s", line, run.stdout)
		}
	}
	assertStatusNoSecret(t, run, testKey)
}

func TestStatusOnlineWithoutKeyFallsBackToOffline(t *testing.T) {
	srv, hits := newStatusServer(t, http.StatusOK,
		`{"valid":true,"tenantSlug":"acme","plan":"pro","quotaRemaining":42,"maxPayloadChars":500000}`)
	env := newTestEnv(t)
	env[config.APIURLEnvVar] = srv.URL

	run := runStatusCmd(t, env)
	if run.err != nil {
		t.Fatalf("status without key: %v", run.err)
	}
	if run.factoryCalls != 0 || hits.Load() != 0 {
		t.Fatalf("status without key touched the network: factory=%d hits=%d", run.factoryCalls, hits.Load())
	}
	if !strings.Contains(run.stdout, "not configured") {
		t.Fatalf("stdout = %q, want not configured", run.stdout)
	}
}

func TestStatusOnlineRejectedKeyIsTerminalAndNotRetried(t *testing.T) {
	srv, hits := newStatusServer(t, http.StatusUnauthorized, `{"code":"UNAUTHORIZED"}`)
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env)
	if !errors.Is(run.err, domain.ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", run.err)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1 (no retry on 401)", hits.Load())
	}
	if strings.Contains(run.stdout, "Tenant:") {
		t.Fatalf("rejected key printed tenant data:\n%s", run.stdout)
	}
	if !strings.Contains(run.err.Error(), "redalert auth login") {
		t.Fatalf("error is not actionable: %v", run.err)
	}
	assertStatusNoSecret(t, run, testKey)
}

func TestStatusOnlineForbiddenTenantIsTerminalAndNotRetried(t *testing.T) {
	srv, hits := newStatusServer(t, http.StatusForbidden, `{"code":"FORBIDDEN"}`)
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env)
	if !errors.Is(run.err, domain.ErrTenantSuspended) {
		t.Fatalf("err = %v, want ErrTenantSuspended", run.err)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1 (no retry on 403)", hits.Load())
	}
	assertStatusNoSecret(t, run, testKey)
}

func TestStatusOnlineInvalidTenantStateIsAnError(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"valid": false, "tenantSlug": "acme", "plan": "free", "quotaRemaining": 0, "maxPayloadChars": 500000,
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	srv, _ := newStatusServer(t, http.StatusOK, string(body))
	env := statusEnv(t, srv.URL)

	run := runStatusCmd(t, env)
	if run.err == nil {
		t.Fatalf("status with valid=false returned no error:\n%s", run.stdout)
	}
	if strings.Contains(run.stdout, "Tenant:") {
		t.Fatalf("invalid tenant printed summary:\n%s", run.stdout)
	}
	assertStatusNoSecret(t, run, testKey)
}

// assertStatusNoSecret fails when secret appears in stdout, stderr or the error.
func assertStatusNoSecret(t *testing.T, run statusRun, secret string) {
	t.Helper()
	if strings.Contains(run.stdout, secret) || strings.Contains(run.stderr, secret) {
		t.Fatalf("output leaked secret %q\nstdout: %s\nstderr: %s", secret, run.stdout, run.stderr)
	}
	if run.err != nil && strings.Contains(run.err.Error(), secret) {
		t.Fatalf("error leaked secret %q: %v", secret, run.err)
	}
}
