package cli

import (
	"errors"
	"fmt"
	"testing"
)

func TestExitCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "nil", err: nil, want: ExitSuccess},
		{name: "generic", err: errors.New("boom"), want: ExitFailure},
		{name: "fail-on gate", err: ErrFailOnGate, want: ExitFailOnGate},
		{name: "wrapped fail-on gate", err: fmt.Errorf("scan: %w", ErrFailOnGate), want: ExitFailOnGate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ExitCode(tt.err); got != tt.want {
				t.Fatalf("ExitCode() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestExitCodeConstants(t *testing.T) {
	t.Parallel()

	if ExitSuccess != 0 || ExitFailure != 1 || ExitFailOnGate != 2 {
		t.Fatalf("exit codes = (%d, %d, %d), want (0, 1, 2)", ExitSuccess, ExitFailure, ExitFailOnGate)
	}
}
