package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// EnvFunc looks up an environment variable. It matches os.Getenv and allows
// tests to run without depending on the real process environment.
type EnvFunc func(key string) string

// HomeDir returns the configuration directory. REDALERT_HOME takes precedence
// when set; otherwise the directory is ~/.redalert.
func HomeDir(getenv EnvFunc) (string, error) {
	if home := getenv(HomeEnvVar); home != "" {
		return home, nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	return filepath.Join(userHome, dirName), nil
}

// FilePath returns the config file location inside the configuration directory.
func FilePath(home string) string {
	return filepath.Join(home, fileName)
}

// Load reads the config file at path. A missing file is not an error: it
// returns the zero Config with found set to false. Unknown keys, including any
// legacy llm_* entries, are ignored and never copied into Config.
func Load(path string) (cfg Config, found bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, fmt.Errorf("read config file %s: %w", path, err)
	}

	if err := yaml.Unmarshal(data, &cfg); err != nil {
		// yaml errors may echo fragments of the document, so mask them first.
		redacted := domain.NewRedactor().Redact(err.Error())
		return Config{}, false, fmt.Errorf("parse config file %s: %w", path, errors.New(redacted))
	}
	return cfg, true, nil
}
