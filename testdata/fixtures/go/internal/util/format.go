package util

import "fmt"

// FormatStatus renders a status label for log and response output.
func FormatStatus(component string, status string) string {
	return fmt.Sprintf("%s: %s", component, status)
}
