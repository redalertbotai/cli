package domain

import (
	"errors"
	"testing"
)

func TestSeverityOrdering(t *testing.T) {
	order := []Severity{SeverityNone, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}
	for i := 1; i < len(order); i++ {
		if order[i-1] >= order[i] {
			t.Fatalf("expected %s < %s", order[i-1], order[i])
		}
	}
}

func TestParseSeverity(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    Severity
		wantErr bool
	}{
		{"critical lower", "critical", SeverityCritical, false},
		{"high upper", "HIGH", SeverityHigh, false},
		{"medium mixed", "Medium", SeverityMedium, false},
		{"low", "low", SeverityLow, false},
		{"none", "none", SeverityNone, false},
		{"unknown", "severe", SeverityNone, true},
		{"empty", "", SeverityNone, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSeverity(tt.input)
			if tt.wantErr {
				if !errors.Is(err, ErrUnknownSeverity) {
					t.Fatalf("expected ErrUnknownSeverity, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSeverityString(t *testing.T) {
	tests := map[Severity]string{
		SeverityCritical: "CRITICAL",
		SeverityHigh:     "HIGH",
		SeverityMedium:   "MEDIUM",
		SeverityLow:      "LOW",
		SeverityNone:     "NONE",
	}
	for sev, want := range tests {
		if got := sev.String(); got != want {
			t.Fatalf("%d: got %q, want %q", sev, got, want)
		}
	}
}

func TestExceedsThreshold(t *testing.T) {
	all := []Severity{SeverityNone, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}
	for _, highest := range all {
		for _, failOn := range all {
			want := false
			if failOn != SeverityNone && highest != SeverityNone {
				want = highest >= failOn
			}
			if got := ExceedsThreshold(highest, failOn); got != want {
				t.Errorf("ExceedsThreshold(%s, %s) = %v, want %v", highest, failOn, got, want)
			}
		}
	}
}

func TestExceedsThresholdExplicitCases(t *testing.T) {
	tests := []struct {
		name    string
		highest Severity
		failOn  Severity
		want    bool
	}{
		{"high meets default high", SeverityHigh, SeverityHigh, true},
		{"medium below high", SeverityMedium, SeverityHigh, false},
		{"critical exceeds medium", SeverityCritical, SeverityMedium, true},
		{"gate disabled with critical", SeverityCritical, SeverityNone, false},
		{"no findings with low gate", SeverityNone, SeverityLow, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExceedsThreshold(tt.highest, tt.failOn); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
