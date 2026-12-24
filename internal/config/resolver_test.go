package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEnv returns an EnvFunc backed by a map, so tests never read the real environment.
func fakeEnv(vars map[string]string) EnvFunc {
	return func(key string) string { return vars[key] }
}

// writeConfigFile writes raw YAML into a fresh REDALERT_HOME and returns its env.
func writeConfigFile(t *testing.T, content string) map[string]string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, fileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	return map[string]string{HomeEnvVar: home}
}

func TestResolvePrecedenceFlagEnvFileDefault(t *testing.T) {
	const fileYAML = "api_url: https://file.example.com\nsaas_api_key: rdl_file\n"

	t.Run("flag wins over env and file", func(t *testing.T) {
		env := writeConfigFile(t, fileYAML)
		env[APIURLEnvVar] = "https://env.example.com"
		env[APIKeyEnvVar] = "rdl_env"

		got, err := Resolve(Flags{APIURL: "https://flag.example.com", APIKey: "rdl_flag"}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.APIURL != "https://flag.example.com" || got.APIKey != "rdl_flag" || got.KeySource != KeySourceFlag {
			t.Fatalf("got %+v, want flag values", got)
		}
	})

	t.Run("env wins over file", func(t *testing.T) {
		env := writeConfigFile(t, fileYAML)
		env[APIURLEnvVar] = "https://env.example.com"
		env[APIKeyEnvVar] = "rdl_env"

		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.APIURL != "https://env.example.com" || got.APIKey != "rdl_env" || got.KeySource != KeySourceEnv {
			t.Fatalf("got %+v, want env values", got)
		}
	})

	t.Run("file wins over default", func(t *testing.T) {
		env := writeConfigFile(t, fileYAML)

		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.APIURL != "https://file.example.com" || got.APIKey != "rdl_file" || got.KeySource != KeySourceFile {
			t.Fatalf("got %+v, want file values", got)
		}
	})

	t.Run("default when nothing is set", func(t *testing.T) {
		env := map[string]string{HomeEnvVar: t.TempDir()}

		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.APIURL != DefaultAPIURL {
			t.Fatalf("APIURL = %q, want default %q", got.APIURL, DefaultAPIURL)
		}
		if got.KeySource != KeySourceNone || got.APIKey != "" {
			t.Fatalf("key = %q (%s), want none", got.APIKey, got.KeySource)
		}
	})
}

func TestResolveKeyOrigin(t *testing.T) {
	tests := []struct {
		name  string
		flags Flags
		env   map[string]string
		yaml  string
		want  KeySource
	}{
		{name: "flag", flags: Flags{APIKey: "rdl_x"}, want: KeySourceFlag},
		{name: "env", env: map[string]string{APIKeyEnvVar: "rdl_x"}, want: KeySourceEnv},
		{name: "file", yaml: "saas_api_key: rdl_x\n", want: KeySourceFile},
		{name: "none", want: KeySourceNone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			if env == nil {
				env = map[string]string{}
			}
			if tc.yaml != "" {
				env = writeConfigFile(t, tc.yaml)
			} else if _, ok := env[HomeEnvVar]; !ok {
				env[HomeEnvVar] = t.TempDir()
			}

			got, err := Resolve(tc.flags, fakeEnv(env))
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got.KeyOrigin() != tc.want {
				t.Fatalf("KeyOrigin() = %s, want %s", got.KeyOrigin(), tc.want)
			}
		})
	}
}

func TestResolveLLMAllOrNone(t *testing.T) {
	env := map[string]string{HomeEnvVar: t.TempDir()}

	_, err := Resolve(Flags{LLM: LLMOverride{BaseURL: "https://llm.example.com"}}, fakeEnv(env))
	if err == nil {
		t.Fatal("expected error for partial LLM override")
	}

	full := Flags{LLM: LLMOverride{BaseURL: "https://llm.example.com", APIKey: "sk-secret", Model: "m"}}
	got, err := Resolve(full, fakeEnv(env))
	if err != nil {
		t.Fatalf("Resolve full override: %v", err)
	}
	if !got.LLM.Set() || got.LLM.APIKey != "sk-secret" {
		t.Fatalf("LLM override not applied: %+v", got.LLM)
	}
}

func TestResolveLLMErrorDoesNotLeakKey(t *testing.T) {
	env := map[string]string{HomeEnvVar: t.TempDir()}
	_, err := Resolve(Flags{LLM: LLMOverride{APIKey: "sk-secret-value"}}, fakeEnv(env))
	if err == nil {
		t.Fatal("expected error for partial LLM override")
	}
	if strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatalf("error leaks LLM key: %v", err)
	}
}

func TestResolveRejectsInsecureURL(t *testing.T) {
	env := map[string]string{HomeEnvVar: t.TempDir()}
	if _, err := Resolve(Flags{APIURL: "http://example.com"}, fakeEnv(env)); err == nil {
		t.Fatal("expected error for plain HTTP non-local API URL")
	}
}

func TestResolveIgnoresLegacyLLMKeysInFile(t *testing.T) {
	env := writeConfigFile(t, "api_url: https://file.example.com\nllm_api_key: sk-legacy\n")

	got, err := Resolve(Flags{}, fakeEnv(env))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.LLM.Set() {
		t.Fatalf("LLM values must not be loaded from file: %+v", got.LLM)
	}
}

func TestResolveLanguagePrecedenceAndNormalization(t *testing.T) {
	t.Run("default is en", func(t *testing.T) {
		env := map[string]string{HomeEnvVar: t.TempDir()}
		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.Lang != "en" {
			t.Fatalf("Lang = %q, want en", got.Lang)
		}
	})

	t.Run("file value is normalized", func(t *testing.T) {
		env := writeConfigFile(t, "lang: pt\n")
		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.Lang != "pt-BR" {
			t.Fatalf("Lang = %q, want pt-BR", got.Lang)
		}
	})

	t.Run("env wins over file and accepts alias", func(t *testing.T) {
		env := writeConfigFile(t, "lang: en\n")
		env[LangEnvVar] = " PT "
		got, err := Resolve(Flags{}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.Lang != "pt-BR" {
			t.Fatalf("Lang = %q, want pt-BR", got.Lang)
		}
	})

	t.Run("flag wins over env and file", func(t *testing.T) {
		env := writeConfigFile(t, "lang: pt-BR\n")
		env[LangEnvVar] = "pt-BR"
		got, err := Resolve(Flags{Lang: "en"}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.Lang != "en" {
			t.Fatalf("Lang = %q, want en", got.Lang)
		}
	})

	t.Run("flag pt alias is normalized", func(t *testing.T) {
		env := map[string]string{HomeEnvVar: t.TempDir()}
		got, err := Resolve(Flags{Lang: "pt"}, fakeEnv(env))
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if got.Lang != "pt-BR" {
			t.Fatalf("Lang = %q, want pt-BR", got.Lang)
		}
	})
}

func TestResolveRejectsUnsupportedLanguage(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		env := map[string]string{HomeEnvVar: t.TempDir()}
		_, err := Resolve(Flags{Lang: "fr"}, fakeEnv(env))
		if err == nil || !strings.Contains(err.Error(), `unsupported language "fr"`) {
			t.Fatalf("error = %v, want unsupported language error", err)
		}
	})
	t.Run("env", func(t *testing.T) {
		env := map[string]string{HomeEnvVar: t.TempDir(), LangEnvVar: "es"}
		_, err := Resolve(Flags{}, fakeEnv(env))
		if err == nil || !strings.Contains(err.Error(), `unsupported language "es"`) {
			t.Fatalf("error = %v, want unsupported language error", err)
		}
	})
	t.Run("file", func(t *testing.T) {
		env := writeConfigFile(t, "lang: de\n")
		_, err := Resolve(Flags{}, fakeEnv(env))
		if err == nil || !strings.Contains(err.Error(), `unsupported language "de"`) {
			t.Fatalf("error = %v, want unsupported language error", err)
		}
	})
}
