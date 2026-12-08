package cli

import "errors"

// Process exit codes returned by Execute.
const (
	// ExitSuccess means the command completed without error.
	ExitSuccess = 0
	// ExitFailure means a generic error (usage, I/O, configuration, runtime).
	ExitFailure = 1
	// ExitFailOnGate means the scan found severities at or above --fail-on.
	ExitFailOnGate = 2
)

// ErrFailOnGate marks an error raised when findings meet the --fail-on
// threshold. Commands wrap it so that ExitCode maps it to ExitFailOnGate.
var ErrFailOnGate = errors.New("findings meet or exceed the --fail-on threshold")

// ExitCode maps err to a process exit code. A nil error maps to ExitSuccess,
// ErrFailOnGate (possibly wrapped) to ExitFailOnGate, and anything else to
// ExitFailure.
func ExitCode(err error) int {
	switch {
	case err == nil:
		return ExitSuccess
	case errors.Is(err, ErrFailOnGate):
		return ExitFailOnGate
	default:
		return ExitFailure
	}
}
