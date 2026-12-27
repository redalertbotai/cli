package scanner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// ErrGitNotFound is returned when the git binary cannot be resolved in PATH.
// The message begins with the GIT_NOT_FOUND token. Callers detect it with
// errors.Is(err, ErrGitNotFound) and wrapped errors keep the sentinel.
var ErrGitNotFound = errors.New("GIT_NOT_FOUND: git executable not found in PATH; install Git >= 2.23 to use --diff or --staged")

// ErrNotAGitRepo is returned when the scan root is not inside a git work tree.
// The message begins with the NOT_A_GIT_REPO token. Callers detect it with
// errors.Is(err, ErrNotAGitRepo).
var ErrNotAGitRepo = errors.New("NOT_A_GIT_REPO: scan path is not inside a git work tree; run from a repository or omit --diff/--staged")

// gitBinary is the executable name resolved through PATH.
const gitBinary = "git"

// maxGitStderr bounds how much git diagnostic output is echoed in errors.
const maxGitStderr = 512

// Compile-time check that GitCLI satisfies the domain port.
var _ domain.GitClient = (*GitCLI)(nil)

// GitCLI implements domain.GitClient by running the local git executable via
// os/exec. It performs no network access. Returned paths are relative to the
// repository root and use forward slashes.
type GitCLI struct {
	// lookPath resolves the git binary. Tests inject a fake resolver.
	lookPath func(file string) (string, error)
}

// NewGitCLI returns a GitCLI that resolves git through the process PATH.
func NewGitCLI() *GitCLI {
	return &GitCLI{lookPath: exec.LookPath}
}

// newGitCLIWithLookPath returns a GitCLI using a custom binary resolver.
func newGitCLIWithLookPath(lookPath func(string) (string, error)) *GitCLI {
	return &GitCLI{lookPath: lookPath}
}

// ChangedFiles lists files changed for opts.Scope relative to the repository
// that contains root. ScopeDiff runs `git -c diff.relative=false diff
// --name-only -z --diff-filter=ACMR <ref>...HEAD`; ScopeStaged runs
// `git -c diff.relative=false diff --cached --name-only -z --diff-filter=ACMR`.
// -z disables path quoting so names with non-ASCII, tabs or newlines are
// returned verbatim; diff.relative=false neutralizes user configuration that
// would make paths relative to the current subdirectory. Options are validated
// before any process is started. The git binary and the repository are checked
// before the diff is attempted.
func (g *GitCLI) ChangedFiles(ctx context.Context, root string, opts domain.GitOpts) ([]string, error) {
	var diffArgs []string
	switch opts.Scope {
	case domain.ScopeDiff:
		ref := strings.TrimSpace(opts.BaseRef)
		if ref == "" {
			return nil, errors.New("git client: diff scope requires a non-empty base ref")
		}
		if strings.HasPrefix(ref, "-") {
			return nil, fmt.Errorf("git client: invalid base ref %q: must not start with '-'", ref)
		}
		diffArgs = []string{"-c", "diff.relative=false", "diff", "--name-only", "-z", "--diff-filter=ACMR", ref + "...HEAD"}
	case domain.ScopeStaged:
		diffArgs = []string{"-c", "diff.relative=false", "diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR"}
	default:
		return nil, fmt.Errorf("git client: unsupported scan scope %s", opts.Scope)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("git client: %w", err)
	}

	bin, err := g.lookPath(gitBinary)
	if err != nil {
		return nil, fmt.Errorf("git client: %w", ErrGitNotFound)
	}

	if err := g.checkWorkTree(ctx, bin, root); err != nil {
		return nil, err
	}

	out, err := g.run(ctx, bin, root, diffArgs...)
	if err != nil {
		return nil, fmt.Errorf("git client: git diff failed: %w", err)
	}

	return parseNulSeparated(out), nil
}

// CurrentBranch returns the abbreviated name of the checked-out branch for the
// repository that contains root, as `git -C root rev-parse --abbrev-ref HEAD`.
// It is best-effort: any failure (git missing, root not a repository, detached
// or unborn HEAD, cancelled context) yields an empty string and no error.
func (g *GitCLI) CurrentBranch(ctx context.Context, root string) string {
	return g.revParse(ctx, root, "--abbrev-ref", "HEAD")
}

// HeadSHA returns the full commit id of HEAD for the repository that contains
// root, as `git -C root rev-parse HEAD`. It is best-effort: any failure yields
// an empty string and no error.
func (g *GitCLI) HeadSHA(ctx context.Context, root string) string {
	return g.revParse(ctx, root, "HEAD")
}

// WorktreeStatus reports the working tree state relative to root, listing the
// paths changed or untracked under root when dirty. It runs
// `git -C root rev-parse --show-prefix` to map porcelain paths (which are
// relative to the repository root) onto the scan root, then parses
// `git -C root status --porcelain=v1 -z --untracked-files=all`. It is
// best-effort: a cancelled context, missing git binary, non-repository root,
// failed command or malformed output yields WorktreeUnknown with no files and
// never an error. It reads no file content, logs no paths and makes no network
// access.
func (g *GitCLI) WorktreeStatus(ctx context.Context, root string) domain.WorktreeStatus {
	unknown := domain.WorktreeStatus{State: domain.WorktreeUnknown, Files: []string{}}
	if ctx.Err() != nil {
		return unknown
	}
	bin, err := g.lookPath(gitBinary)
	if err != nil {
		return unknown
	}
	if err := g.checkWorkTree(ctx, bin, root); err != nil {
		return unknown
	}
	// The prefix is the path from the repository root to the scan root, with a
	// trailing slash (empty when the scan root is the repository root). It is
	// read directly through g.run because revParse masks errors.
	prefixOut, err := g.run(ctx, bin, root, "rev-parse", "--show-prefix")
	if err != nil {
		return unknown
	}
	prefix := strings.TrimSpace(string(prefixOut))
	statusOut, err := g.run(ctx, bin, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return unknown
	}
	files := parsePorcelainWorktree(statusOut, prefix)
	if len(files) == 0 {
		return domain.WorktreeStatus{State: domain.WorktreeClean, Files: []string{}}
	}
	return domain.WorktreeStatus{State: domain.WorktreeDirty, Files: files}
}

// revParse runs `git rev-parse <args>` and returns the trimmed single-line
// result, or "" on any failure. It never reports errors to the caller.
func (g *GitCLI) revParse(ctx context.Context, root string, args ...string) string {
	if ctx.Err() != nil {
		return ""
	}
	bin, err := g.lookPath(gitBinary)
	if err != nil {
		return ""
	}
	out, err := g.run(ctx, bin, root, append([]string{"rev-parse"}, args...)...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// checkWorkTree verifies with `git rev-parse --is-inside-work-tree` that root
// belongs to a git work tree. Any failure other than context cancellation is
// reported as ErrNotAGitRepo, with the bounded git diagnostic attached.
func (g *GitCLI) checkWorkTree(ctx context.Context, bin, root string) error {
	out, err := g.run(ctx, bin, root, "rev-parse", "--is-inside-work-tree")
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("git client: %w", ctxErr)
	}
	if err != nil {
		return fmt.Errorf("git client: %w: %v", ErrNotAGitRepo, err)
	}
	if strings.TrimSpace(string(out)) != "true" {
		return fmt.Errorf("git client: %w", ErrNotAGitRepo)
	}
	return nil
}

// run executes git with -C root and returns stdout. Stderr is captured and
// included only as a bounded diagnostic; file contents are never echoed.
func (g *GitCLI) run(ctx context.Context, bin, root string, args ...string) ([]byte, error) {
	full := append([]string{"-C", root}, args...)
	cmd := exec.CommandContext(ctx, bin, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err := cmd.Run(); err != nil {
		label := gitSubcommand(args)
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > maxGitStderr {
			msg = msg[:maxGitStderr] + "..."
		}
		if msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", label, err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", label, err)
	}
	return stdout.Bytes(), nil
}

// gitSubcommand returns the git subcommand name from args, skipping any
// leading `-c key=value` global options so error messages stay accurate.
func gitSubcommand(args []string) string {
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	if i < len(args) {
		return args[i]
	}
	return ""
}

// parseNulSeparated converts NUL-terminated `git diff -z` output into a slice
// of normalized, forward-slash relative paths. Empty entries are skipped and
// names are kept verbatim (no unquoting, no trimming).
func parseNulSeparated(out []byte) []string {
	var paths []string
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		paths = append(paths, filepath.ToSlash(string(entry)))
	}
	return paths
}

// parsePorcelainWorktree extracts the changed and untracked paths from
// `git status --porcelain=v1 -z` output and returns them relative to the scan
// root, sorted and de-duplicated. Each record is `XY path` (a leading status
// byte, a second status byte, a space and the path) or, for renames and
// copies, `XY newpath` followed by a separate original-path record. Every
// non-empty path outside the scan root (given by prefix) is dropped. The input
// is never mutated.
func parsePorcelainWorktree(out []byte, prefix string) []string {
	var files []string
	tokens := bytes.Split(out, []byte{0})
	for i := 0; i < len(tokens); i++ {
		token := string(tokens[i])
		if len(token) < 4 || token[2] != ' ' {
			continue
		}
		x, y := token[0], token[1]
		path := token[3:]
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			// A rename/copy carries the original path in the next record.
			i++
		}
		if rel, ok := worktreePathRelativeToRoot(path, prefix); ok {
			files = append(files, rel)
		}
	}
	return sortedUniquePaths(files)
}

// worktreePathRelativeToRoot returns path (relative to the repository root)
// made relative to prefix (the scan-root prefix of the repository), reporting
// false when path is outside the scan root.
func worktreePathRelativeToRoot(path, prefix string) (string, bool) {
	path = filepath.ToSlash(path)
	if path == "" {
		return "", false
	}
	prefix = filepath.ToSlash(prefix)
	if prefix == "" {
		return path, true
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(path, prefix)
	if rel == "" {
		return "", false
	}
	return rel, true
}

// sortedUniquePaths returns the sorted, de-duplicated, non-empty paths as a
// non-nil slice.
func sortedUniquePaths(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
