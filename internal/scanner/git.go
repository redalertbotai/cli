package scanner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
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
