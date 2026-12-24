package ast

import (
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

const cobraRootSrc = `package cli

import "github.com/spf13/cobra"

func NewRootCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "redalert",
		RunE: func(cmd *cobra.Command, args []string) error { return nil },
	}
}
`

func TestPathRoleRecognizesLeadingCmdDirectory(t *testing.T) {
	cases := map[string]domain.FileRole{
		"cmd/redalert/main.go": domain.RoleEntrypoint,
		"tools/cmd/tool.go":    domain.RoleEntrypoint,
		"internal/cli/root.go": domain.RoleShared,
	}
	for rel, want := range cases {
		got, err := Extract(rel, []byte("package main\n\nfunc main() {}\n"))
		if err != nil {
			t.Fatalf("Extract(%s): %v", rel, err)
		}
		if got.Role != want {
			t.Errorf("Extract(%s).Role=%q, want %q", rel, got.Role, want)
		}
	}
}

func TestExtractGoCobraRunEIsEntrypoint(t *testing.T) {
	got, err := Extract("internal/cli/root.go", []byte(cobraRootSrc))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Fatalf("Role=%q, want entrypoint for cobra RunE command", got.Role)
	}
}

func TestExtractGoCobraWithoutRunIsNotEntrypoint(t *testing.T) {
	src := []byte(`package cli

import "github.com/spf13/cobra"

var help = cobra.Command{Use: "help", Short: "shows help"}
`)
	got, err := Extract("internal/cli/help.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("Role=%q, want non-entrypoint when no Run/RunE is set", got.Role)
	}
}

func TestExtractGoCobraIgnoresCommentsAndStrings(t *testing.T) {
	src := []byte(`package cli

import "github.com/spf13/cobra"

// cobra.Command{RunE: nil} is only mentioned in this comment.
var doc = "cobra.Command{RunE: func() {}}"
`)
	got, err := Extract("internal/cli/doc.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("Role=%q, comments/strings must not produce an entrypoint", got.Role)
	}
}

func TestExtractGoRunWithoutCobraImportIsNotEntrypoint(t *testing.T) {
	src := []byte(`package cli

type Command struct{ RunE func() }

var c = cobra.Command{RunE: nil}
`)
	got, err := Extract("internal/cli/local.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role == domain.RoleEntrypoint {
		t.Fatalf("Role=%q, cobra literal without cobra import must not be an entrypoint", got.Role)
	}
}

func TestExtractGoCobraRoleIsDeterministic(t *testing.T) {
	a, err := Extract("internal/cli/root.go", []byte(cobraRootSrc))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	b, err := Extract("internal/cli/root.go", []byte(cobraRootSrc))
	if err != nil {
		t.Fatalf("Extract again: %v", err)
	}
	if a.Role != b.Role {
		t.Fatalf("non-deterministic role: %q vs %q", a.Role, b.Role)
	}
}
