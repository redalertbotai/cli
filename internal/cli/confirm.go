package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

// confirmBatchThreshold is the batch count above which a scan asks before it
// submits anything. Plans with this many batches or fewer run without a prompt.
const confirmBatchThreshold = 5

// ErrConfirmationRequired is returned when a plan needs confirmation but no
// interactive terminal is available and --yes was not set.
var ErrConfirmationRequired = errors.New("confirmation required before submitting analysis batches")

// errScanDeclined is returned when the user answers no at the prompt.
var errScanDeclined = errors.New("scan cancelled: submission was not confirmed")

// confirmToProceedError is the error for a non-interactive run whose plan
// exceeds confirmBatchThreshold without --yes.
func confirmToProceedError(batches int) error {
	return fmt.Errorf("%w: plan has %d batches (limit %d); rerun with --yes to submit without prompting, or run in an interactive terminal",
		ErrConfirmationRequired, batches, confirmBatchThreshold)
}

// checkBatchGuard decides whether batches may be submitted. Plans of at most
// confirmBatchThreshold batches, and runs with yes set, pass without asking.
// Larger plans need an interactive terminal on stdin and an explicit yes.
func checkBatchGuard(cmd *cobra.Command, deps scanDeps, yes bool, batches int) error {
	if batches <= confirmBatchThreshold || yes {
		return nil
	}
	in := cmd.InOrStdin()
	if deps.isTerminal == nil || !deps.isTerminal(in) {
		return confirmToProceedError(batches)
	}
	accepted, err := promptYesNo(cmd.ErrOrStderr(), in,
		fmt.Sprintf("Submit %d analysis batches to the Red Alert Bot API? [y/N]: ", batches))
	if err != nil {
		return err
	}
	if !accepted {
		return errScanDeclined
	}
	return nil
}

// promptYesNo writes prompt to w and reads one line from r. Only "y" or "yes"
// (case-insensitive) accept; any other answer, including an empty line, declines.
func promptYesNo(w io.Writer, r io.Reader, prompt string) (bool, error) {
	if _, err := fmt.Fprint(w, prompt); err != nil {
		return false, fmt.Errorf("write confirmation prompt: %w", err)
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read confirmation: %w", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
