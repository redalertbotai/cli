package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// Build metadata. The defaults identify an unreleased local build; release
// builds override them through -ldflags "-X" on the variables below.
var (
	// Version is the semantic version of the binary, for example "1.0.0".
	Version = "dev"
	// Commit is the git commit SHA the binary was built from.
	Commit = "none"
	// Date is the build timestamp.
	Date = "unknown"
)

// newVersionCommand returns the `version` subcommand.
func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the redalert version, commit SHA and build date",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), versionString()); err != nil {
				return fmt.Errorf("write version output: %w", err)
			}
			return nil
		},
	}
}

// versionString formats the build metadata for display.
func versionString() string {
	return fmt.Sprintf("redalert %s (commit %s, built %s)", Version, Commit, Date)
}
