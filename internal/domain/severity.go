package domain

import (
	"errors"
	"strings"
)

// ErrUnknownSeverity is returned by ParseSeverity for unsupported input.
var ErrUnknownSeverity = errors.New("unknown severity")

// Severity ranks a finding. Higher values are more severe.
type Severity int

const (
	// SeverityNone means no finding (also used to disable the --fail-on gate).
	SeverityNone Severity = iota
	// SeverityLow is the lowest real finding level.
	SeverityLow
	// SeverityMedium is a moderate finding level.
	SeverityMedium
	// SeverityHigh is the default --fail-on threshold.
	SeverityHigh
	// SeverityCritical is the most severe finding level.
	SeverityCritical
)

// String returns the canonical upper-case name of the severity.
func (s Severity) String() string {
	switch s {
	case SeverityCritical:
		return "CRITICAL"
	case SeverityHigh:
		return "HIGH"
	case SeverityMedium:
		return "MEDIUM"
	case SeverityLow:
		return "LOW"
	default:
		return "NONE"
	}
}

// ParseSeverity converts a case-insensitive name (critical, high, medium, low,
// none) into a Severity. Unknown names return ErrUnknownSeverity.
func ParseSeverity(name string) (Severity, error) {
	switch strings.ToUpper(name) {
	case "CRITICAL":
		return SeverityCritical, nil
	case "HIGH":
		return SeverityHigh, nil
	case "MEDIUM":
		return SeverityMedium, nil
	case "LOW":
		return SeverityLow, nil
	case "NONE":
		return SeverityNone, nil
	default:
		return SeverityNone, ErrUnknownSeverity
	}
}

// ExceedsThreshold reports whether the scan must fail the --fail-on gate.
// It returns false when failOn is SeverityNone (gate disabled) or when highest
// is SeverityNone (no findings). Otherwise it returns highest >= failOn.
func ExceedsThreshold(highest, failOn Severity) bool {
	if failOn == SeverityNone || highest == SeverityNone {
		return false
	}
	return highest >= failOn
}
