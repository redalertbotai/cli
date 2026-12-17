package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ValidateURL enforces the endpoint policy: HTTPS is required, and plain HTTP
// is accepted only for loopback hosts (localhost, 127.0.0.1, ::1). Error
// messages deliberately omit the raw value, which may contain credentials.
func ValidateURL(raw string) error {
	if raw == "" {
		return errors.New("URL is empty: set --api-url, REDALERT_API_URL or api_url in the config file")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid URL: value could not be parsed")
	}
	if u.User != nil {
		return errors.New("URL must not embed credentials; use the API key settings instead")
	}
	if u.Hostname() == "" {
		return errors.New("URL must include a host name")
	}

	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("plain HTTP is allowed only for localhost, 127.0.0.1 or ::1; use https://")
	default:
		return errors.New("unsupported URL scheme: use https://")
	}
}

// isLoopbackHost reports whether host is a local-only address.
func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

// validateURLField wraps ValidateURL with the name of the setting that failed.
func validateURLField(field, raw string) error {
	if err := ValidateURL(raw); err != nil {
		return fmt.Errorf("invalid %s: %w", field, err)
	}
	return nil
}
