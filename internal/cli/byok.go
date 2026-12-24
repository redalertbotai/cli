package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/redalertbotai/cli/internal/config"
)

// canonicalPartialOverride is the user-facing message for a partial BYOK
// override, as required by the Phase 01 task contract.
const canonicalPartialOverride = "llm override requires all of base-url, api-key and model"

// partialOverrideMarker is the prefix config.Resolve uses when only some of the
// BYOK values are set. The all-or-none rule itself lives in config.Resolve.
const partialOverrideMarker = "incomplete LLM override"

// resolveScanConfig runs config.Resolve with the scan flags. It is the single
// BYOK all-or-none gate: a partial override fails here, before any scan action.
// Values are used in memory only and are never written to disk.
func resolveScanConfig(f scanFlags, getenv config.EnvFunc) (config.Resolved, error) {
	flags := config.Flags{APIURL: f.apiURL, LLM: f.llm}
	if f.langSet {
		flags.Lang = f.lang
	}
	resolved, err := config.Resolve(flags, getenv)
	if err != nil {
		if strings.HasPrefix(err.Error(), partialOverrideMarker) {
			return config.Resolved{}, errors.New(canonicalPartialOverride)
		}
		return config.Resolved{}, fmt.Errorf("resolve configuration: %w", err)
	}
	return resolved, nil
}
