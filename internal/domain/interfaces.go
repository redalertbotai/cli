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
//
// CurrentBranch, HeadSHA and WorktreeStatus are best-effort metadata: they
// report unknown values when root is not a git repository or git fails, and
// never report an error.
type GitClient interface {
	ChangedFiles(ctx context.Context, root string, opts GitOpts) ([]string, error)
	CurrentBranch(ctx context.Context, root string) string
	HeadSHA(ctx context.Context, root string) string
	// WorktreeStatus reports the working tree state relative to root. It is
	// best-effort and always returns a value, never an error.
	WorktreeStatus(ctx context.Context, root string) WorktreeStatus
}

// Clock provides the current time, so tests can control time.
type Clock interface {
	Now() time.Time
}

// Sleeper pauses execution for d, so tests can advance time without waiting.
// It returns the context error when ctx is cancelled before d elapses.
type Sleeper interface {
	Sleep(ctx context.Context, d time.Duration) error
}
