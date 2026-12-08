package scanner

import (
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// recordingFS is an in-memory domain.FileSystem that records every read so
// tests can prove which paths were touched.
type recordingFS struct {
	files map[string][]byte
	reads []string
}

func (f *recordingFS) ReadFile(p string) ([]byte, error) {
	f.reads = append(f.reads, p)
	b, ok := f.files[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

func (f *recordingFS) Open(p string) (io.ReadCloser, error) {
	f.reads = append(f.reads, p)
	return nil, errors.New("not used")
}

func (f *recordingFS) Walk(string, fs.WalkDirFunc) error { return nil }

func (f *recordingFS) Stat(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }

var _ domain.FileSystem = (*recordingFS)(nil)

// readIfAllowed mirrors the scanner contract: the blocklist is checked before
// any content is read.
func readIfAllowed(fsys domain.FileSystem, rel string) (skipped string, err error) {
	if IsSensitive(rel) {
		return domain.SkipReasonSensitive, nil
	}
	_, err = fsys.ReadFile(rel)
	return "", err
}

func TestSensitiveFilesAreNeverRead(t *testing.T) {
	fsys := &recordingFS{files: map[string][]byte{
		".env":              []byte("SECRET=1"),
		"deploy/server.key": []byte("-----BEGIN"),
		"main.go":           []byte("package main"),
	}}
	paths := []string{".env", "deploy/server.key", "main.go"}

	got := map[string]string{}
	for _, p := range paths {
		reason, err := readIfAllowed(fsys, p)
		if err != nil {
			t.Fatalf("readIfAllowed(%q): %v", p, err)
		}
		if reason != "" {
			got[p] = reason
		}
	}

	if got[".env"] != domain.SkipReasonSensitive || got["deploy/server.key"] != domain.SkipReasonSensitive {
		t.Fatalf("sensitive paths not skipped: %v", got)
	}
	for _, r := range fsys.reads {
		if r == ".env" || r == "deploy/server.key" {
			t.Fatalf("sensitive path was read: %q (reads=%v)", r, fsys.reads)
		}
	}
	if len(fsys.reads) != 1 || fsys.reads[0] != "main.go" {
		t.Fatalf("expected only main.go to be read, got %v", fsys.reads)
	}
}
