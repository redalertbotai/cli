package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveRoundTripAndPermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), "redalert-home")
	want := Config{APIURL: "https://api.redalertbot.ai", Lang: "pt-BR", SaaSAPIKey: "rdl_saved"}

	if err := Save(home, want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, found, err := Load(FilePath(home))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !found || got != want {
		t.Fatalf("Load = %+v (found=%v), want %+v", got, found, want)
	}

	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("config file perm = %o, want no group/other bits", perm)
	}
	di, err := os.Stat(home)
	if err != nil {
		t.Fatalf("stat home: %v", err)
	}
	if perm := di.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("home dir perm = %o, want no group/other bits", perm)
	}
}

func TestSaveDoesNotLeaveTemporaryFile(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Config{APIURL: "https://api.redalertbot.ai", SaaSAPIKey: "rdl_x"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(FilePath(home) + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file should be renamed away, stat err = %v", err)
	}
}

func TestSaveNeverWritesLLMValues(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Config{APIURL: "https://api.redalertbot.ai", SaaSAPIKey: "rdl_x"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(FilePath(home))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(strings.ToLower(string(data)), "llm") {
		t.Fatalf("persisted config must not contain LLM keys:\n%s", data)
	}
}

func TestSaveRejectsInsecureURL(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Config{APIURL: "http://example.com"}); err == nil {
		t.Fatal("expected Save to reject plain HTTP non-local URL")
	}
	if _, err := os.Stat(FilePath(home)); !os.IsNotExist(err) {
		t.Fatalf("no config should be written on validation failure, stat err = %v", err)
	}
}

func TestHomeDirHonoursREDALERTHome(t *testing.T) {
	dir := t.TempDir()
	got, err := HomeDir(fakeEnv(map[string]string{HomeEnvVar: dir}))
	if err != nil {
		t.Fatalf("HomeDir: %v", err)
	}
	if got != dir {
		t.Fatalf("HomeDir = %q, want %q", got, dir)
	}
}

func TestLoadMissingFileIsNotAnError(t *testing.T) {
	cfg, found, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if found || cfg != (Config{}) {
		t.Fatalf("Load = %+v (found=%v), want zero value", cfg, found)
	}
}

func TestConfigStringMasksKey(t *testing.T) {
	s := Config{APIURL: "https://api.redalertbot.ai", SaaSAPIKey: "rdl_supersecret"}.String()
	if strings.Contains(s, "rdl_supersecret") {
		t.Fatalf("String leaks key: %s", s)
	}
	llm := LLMOverride{BaseURL: "https://llm.example.com", APIKey: "sk-supersecret", Model: "m"}.String()
	if strings.Contains(llm, "sk-supersecret") {
		t.Fatalf("LLM String leaks key: %s", llm)
	}
}
