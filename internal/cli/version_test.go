package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVersionDefaults(t *testing.T) {
	t.Parallel()

	if Version != "dev" || Commit != "none" || Date != "unknown" {
		t.Fatalf("defaults = (%q, %q, %q), want (dev, none, unknown)", Version, Commit, Date)
	}
}

func TestVersionCommandPrintsMetadata(t *testing.T) {
	t.Parallel()

	cmd := newRootCommand(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"version"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("version error = %v", err)
	}
	for _, want := range []string{Version, Commit, Date} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("version output %q missing %q", out.String(), want)
		}
	}
}
