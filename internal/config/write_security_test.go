package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveUsesExclusiveTemporaryFileAndPreservesUnrelatedTarget(t *testing.T) {
	home := t.TempDir()
	victimDir := t.TempDir()
	victim := filepath.Join(victimDir, "victim")
	if err := os.WriteFile(victim, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(home, "config.yaml.tmp")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	cfg := Config{APIURL: "https://api.redalertbot.ai", SaaSAPIKey: "rdl_secret_key"}
	if err := Save(home, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep-me" {
		t.Fatalf("predictable temp symlink target was overwritten: %q", data)
	}
	got, _, err := Load(FilePath(home))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.APIURL != cfg.APIURL || got.SaaSAPIKey != cfg.SaaSAPIKey {
		t.Fatalf("Load = %+v, want %+v", got, cfg)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "config-") && strings.HasSuffix(name, ".tmp") {
			t.Fatalf("temporary config file left behind: %s", name)
		}
	}
}
