package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// contextFixtureRoot is the synthetic multi-stack fixture tree. It is copied into a temporary
// directory per test so the committed fixtures are never mutated.
const contextFixtureRoot = "../../testdata/context-fixtures"

// copyContextFixture copies one named fixture into a temp dir and returns its path.
func copyContextFixture(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join(contextFixtureRoot, name)
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatalf("copy fixture %s: %v", name, err)
	}
	return dst
}

// fixtureSecretMarkers are strings that must never appear in fixture-derived output: they stand
// in for credentials and environment values, which the fixtures must not contain.
var fixtureSecretMarkers = []string{"BEGIN PRIVATE KEY", "BEGIN RSA", "password=", "secret_key"}

func TestContextFixturesDryRunInjectsTransversalControls(t *testing.T) {
	cases := []struct {
		name    string
		control string // context-only file that must appear as context in a multi-batch plan
		target  string // primary file of another batch that the control protects
	}{
		{name: "java-spring", control: "README.md", target: "src/main/java/com/example/shop/controller/OrderController.java"},
		{name: "go", control: "README.md", target: "internal/handler/orders.go"},
		{name: "node-express", control: "config/server.config.js", target: "src/routes/orders.js"},
		{name: "python-fastapi", control: "README.md", target: "app/routes/orders.py"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := copyContextFixture(t, tc.name)
			// A tight budget forces several batches so injected context is observable.
			run := execScan(t, "--dry-run", "--include-project-docs", "--max-batch-chars", "4000", "--path", root)
			if run.err != nil {
				t.Fatalf("dry-run failed: %v\nstderr:\n%s", run.err, run.stderr)
			}
			if !strings.Contains(run.stdout, tc.control) {
				t.Fatalf("expected context file %q in plan:\n%s", tc.control, run.stdout)
			}
			if !strings.Contains(run.stdout, "context: true") {
				t.Fatalf("expected a context-marked entry in plan:\n%s", run.stdout)
			}
			if !strings.Contains(run.stdout, tc.target) {
				t.Fatalf("expected primary %q in plan:\n%s", tc.target, run.stdout)
			}
			assertNoFixtureContent(t, tc.name, run.stdout)
		})
	}
}

func TestContextFixturesDryRunIsDeterministic(t *testing.T) {
	root := copyContextFixture(t, "java-spring")
	first := execScan(t, "--dry-run", "--include-project-docs", "--path", root)
	second := execScan(t, "--dry-run", "--include-project-docs", "--path", root)
	if first.err != nil || second.err != nil {
		t.Fatalf("dry-run failed: %v / %v", first.err, second.err)
	}
	if first.stdout != second.stdout {
		t.Fatalf("dry-run output differs between identical runs:\n%s\n---\n%s", first.stdout, second.stdout)
	}
}

func TestContextFixturesUnknownStackUsesPathFallback(t *testing.T) {
	root := copyContextFixture(t, "unknown-stack")
	run := execScan(t, "--dry-run", "--path", root)
	if run.err != nil {
		t.Fatalf("dry-run failed: %v", run.err)
	}
	if !strings.Contains(run.stdout, "Stacks: none") {
		t.Fatalf("expected no detected stack for unknown-stack fixture:\n%s", run.stdout)
	}
	for _, want := range []string{"support/request_guard.rb", "support/session_filter.php", "lib/order_listing.rb"} {
		if !strings.Contains(run.stdout, want) {
			t.Errorf("expected %q in plan:\n%s", want, run.stdout)
		}
	}
	assertNoFixtureContent(t, "unknown-stack", run.stdout)
}

func TestContextFixturesContainNoSecretsOrSensitiveFiles(t *testing.T) {
	err := filepath.WalkDir(contextFixtureRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") ||
			strings.HasSuffix(name, ".key") || strings.HasPrefix(name, "id_rsa") || strings.HasPrefix(name, "id_ed25519") {
			t.Errorf("sensitive fixture file must not exist: %s", p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, marker := range fixtureSecretMarkers {
			if strings.Contains(string(data), marker) {
				t.Errorf("fixture %s contains secret-like marker %q", p, marker)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk fixtures: %v", err)
	}
}

// assertNoFixtureContent fails when dry-run output leaks a fixture's source lines. Dry runs print
// only paths and sizes, so no line of a source file may appear verbatim.
func assertNoFixtureContent(t *testing.T, name, out string) {
	t.Helper()
	for _, marker := range []string{"public class", "func Orders", "def list_orders", "const express", "APP_NAME ="} {
		if strings.Contains(out, marker) {
			t.Fatalf("fixture %s dry-run leaked source content %q:\n%s", name, marker, out)
		}
	}
}
