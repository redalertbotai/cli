package domain

import (
	"context"
	"io"
	"io/fs"
	"time"
)

// FileSystem abstracts the file access used by the scanner. Implementations
// must not follow the contract of os directly inside domain; the real adapter
// lives outside this package.
type FileSystem interface {
	// ReadFile returns the full content of the file at path.
	ReadFile(path string) ([]byte, error)
	// Walk visits every entry under root in lexical order, like fs.WalkDir.
	Walk(root string, fn fs.WalkDirFunc) error
	// Stat returns the file information for path.
	Stat(path string) (fs.FileInfo, error)
	// Open opens path for streaming reads. The caller must close it.
	Open(path string) (io.ReadCloser, error)
}

// GitOpts configures a GitClient query.
type GitOpts struct {
	// Scope is ScopeDiff (compare BaseRef...HEAD) or ScopeStaged (index vs HEAD).
	Scope ScanScope
	// BaseRef is the base revision for ScopeDiff, for example "origin/main".
	BaseRef string
}

// GitClient lists files changed according to git. Returned paths are relative
// to the repository root and use forward slashes.
type GitClient interface {
	ChangedFiles(ctx context.Context, root string, opts GitOpts) ([]string, error)
}

// Clock provides the current time, so tests can control time.
type Clock interface {
	Now() time.Time
}
