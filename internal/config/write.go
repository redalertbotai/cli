package config

import (
	"fmt"
	"io/fs"
	"os"
	"runtime"

	"gopkg.in/yaml.v3"
)

// Save atomically writes cfg to config.yaml inside home. The directory is
// created with 0700 and the file is written with 0600 via a temporary file
// followed by a rename, so readers never observe a partially written file.
// Only the persisted Config fields are serialised; LLM values never reach disk.
func Save(home string, cfg Config) error {
	if err := validateURLField("api_url", cfg.APIURL); err != nil {
		return err
	}

	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("create config directory %s: %w", home, err)
	}
	if err := restrictPermissions(home, 0o700); err != nil {
		return err
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}

	path := FilePath(home)
	tmp, err := os.CreateTemp(home, "config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("restrict permissions of %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temporary config %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temporary config %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temporary config %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace config file %s: %w", path, err)
	}
	return nil
}

// restrictPermissions applies perm to path. On Windows POSIX mode bits have no
// reliable meaning, so the call is best-effort and its error is ignored.
func restrictPermissions(path string, perm fs.FileMode) error {
	err := os.Chmod(path, perm)
	if err == nil || runtime.GOOS == "windows" {
		return nil
	}
	return fmt.Errorf("restrict permissions of %s: %w", path, err)
}
