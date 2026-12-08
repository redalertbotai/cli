package scanner

import "github.com/redalertbotai/red-alert-bot-cli/internal/domain"

// newManifestFile builds a manifest entry from a path, its ecosystem and the
// content already read by the walker. The content is kept in memory only for
// dependency extraction and is never written to disk.
func newManifestFile(path, ecosystem string, sizeBytes int64, content []byte) domain.ManifestFile {
	return domain.ManifestFile{Path: path, Ecosystem: ecosystem, SizeBytes: sizeBytes, Content: content}
}
