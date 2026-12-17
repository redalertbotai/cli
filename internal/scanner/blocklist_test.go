package scanner

import "testing"

func TestIsSensitive(t *testing.T) {
	sensitive := []string{
		".env", "config/.env", ".env.local", "svc/.env.production",
		"cert.pem", "deploy/tls.key", "store.p12", "store.pfx",
		"id_rsa", "id_rsa.pub", "keys/id_ed25519", "id_ed25519_work",
		"aws.credentials", "CREDS.CREDENTIALS",
	}
	for _, rel := range sensitive {
		if !IsSensitive(rel) {
			t.Errorf("IsSensitive(%q) = false, want true", rel)
		}
	}

	normal := []string{
		"main.go", "environment.go", "env.txt", "keyboard.go",
		"key.go", "readme.md", "docs/id_notes.md", "pemfile.txt",
	}
	for _, rel := range normal {
		if IsSensitive(rel) {
			t.Errorf("IsSensitive(%q) = true, want false", rel)
		}
	}
}

func TestIsLockfile(t *testing.T) {
	for _, rel := range []string{"package-lock.json", "web/yarn.lock", "go.sum", "Cargo.lock"} {
		if !IsLockfile(rel) {
			t.Errorf("IsLockfile(%q) = false, want true", rel)
		}
	}
	for _, rel := range []string{"go.mod", "package.json", "lock.go"} {
		if IsLockfile(rel) {
			t.Errorf("IsLockfile(%q) = true, want false", rel)
		}
	}
}
