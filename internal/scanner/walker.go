package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/redalertbotai/cli/internal/domain"
)

// ScanOptions configures a workspace scan.
type ScanOptions struct {
	// Root is the workspace directory to scan.
	Root string
	// Scope selects which files are scanned: the whole tree (ScopeFull), the
	// files changed against BaseRef (ScopeDiff) or the staged index files
	// (ScopeStaged). The scopes are mutually exclusive.
	Scope domain.ScanScope
	// BaseRef is the git ref compared against HEAD by ScopeDiff. It is required
	// for ScopeDiff and ignored by the other scopes.
	BaseRef string
	// MaxFileBytes is the largest analyzable file size. Zero selects
	// MaxFileSizeBytes.
	MaxFileBytes int64
	// IncludeInfra analyzes the curated infrastructure files (see InfraLanguage)
	// as source files. When false they are recorded in ScanResult.NotEvaluated
	// without their content being read.
	IncludeInfra bool
	// IncludeContextConfig analyzes the curated configuration/wiring files (see
	// ContextConfig) as primary config files that are also transversal context.
	// When false they are recorded in ScanResult.NotEvaluated without being read.
	IncludeContextConfig bool
	// IncludeProjectDocs sends the root README.md and top-level docs/*.md files
	// as context-only documentation (see IsProjectDoc). Off by default.
	IncludeProjectDocs bool
	// MaxProjectDocsBytes caps the total bytes of project docs read. Zero selects
	// DefaultProjectDocsMaxBytes. Docs that do not fit are skipped with
	// SkipReasonContextBudget and are not read.
	MaxProjectDocsBytes int
}

// scanState carries per-scan options and running counters through the walk.
type scanState struct {
	includeInfra         bool
	includeContextConfig bool
	includeProjectDocs   bool
	docsBudgetBytes      int64
	docsBytesUsed        int64
}

// newScanState builds the walk state from opts.
func newScanState(opts ScanOptions) *scanState {
	budget := int64(opts.MaxProjectDocsBytes)
	if budget <= 0 {
		budget = DefaultProjectDocsMaxBytes
	}
	return &scanState{
		includeInfra:         opts.IncludeInfra,
		includeContextConfig: opts.IncludeContextConfig,
		includeProjectDocs:   opts.IncludeProjectDocs,
		docsBudgetBytes:      budget,
	}
}

// Scan returns the deterministic inventory of source files, dependency
// manifests, detected stacks and skipped entries for opts.Root.
//
// ScopeFull walks the whole tree. ScopeDiff and ScopeStaged ask git for the
// changed files and run them through the same filters as the full walk. Only
// local git commands are executed; no network access is performed.
func Scan(ctx context.Context, opts ScanOptions) (domain.ScanResult, error) {
	switch opts.Scope {
	case domain.ScopeFull, domain.ScopeDiff, domain.ScopeStaged:
	default:
		return domain.ScanResult{}, fmt.Errorf("scanner: unsupported scan scope %s", opts.Scope)
	}
	if opts.Scope == domain.ScopeDiff {
		if err := validateBaseRef(opts.BaseRef); err != nil {
			return domain.ScanResult{}, err
		}
	}
	if opts.Root == "" {
		return domain.ScanResult{}, errors.New("scanner: root directory is required")
	}
	info, err := os.Stat(opts.Root)
	if err != nil {
		return domain.ScanResult{}, fmt.Errorf("scanner: stat root %s: %w", opts.Root, err)
	}
	if !info.IsDir() {
		return domain.ScanResult{}, fmt.Errorf("scanner: root %s is not a directory", opts.Root)
	}
	root := filepath.Clean(opts.Root)

	state := newScanState(opts)
	if opts.Scope == domain.ScopeFull {
		return walkWithRoot(ctx, os.DirFS(root), root, opts.MaxFileBytes, state)
	}
	return scanChanged(ctx, NewGitCLI(), root, domain.GitOpts{Scope: opts.Scope, BaseRef: opts.BaseRef}, opts.MaxFileBytes, state)
}

// validateBaseRef rejects empty refs and refs that git would parse as options,
// before any process is started.
func validateBaseRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return errors.New("scanner: diff scope requires a base ref")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("scanner: invalid base ref %q: must not start with '-'", ref)
	}
	return nil
}

// scanChanged inventories only the files reported by git for opts. Paths are
// mapped from repository-relative to root-relative and skipped when they lie
// outside root, so scanning a subdirectory of a repository works.
func scanChanged(ctx context.Context, git domain.GitClient, root string, opts domain.GitOpts, maxFileBytes int64, state *scanState) (domain.ScanResult, error) {
	if maxFileBytes <= 0 {
		maxFileBytes = MaxFileSizeBytes
	}
	changed, err := git.ChangedFiles(ctx, root, opts)
	if err != nil {
		return domain.ScanResult{}, fmt.Errorf("scanner: list %s files: %w", opts.Scope, err)
	}
	prefix, err := repoPrefix(ctx, root)
	if err != nil {
		return domain.ScanResult{}, err
	}

	fsys := os.DirFS(root)
	matcher, err := loadIgnoreMatcher(ctx, fsys, root)
	if err != nil {
		return domain.ScanResult{}, err
	}

	result := domain.ScanResult{Scope: opts.Scope}
	for _, repoPath := range changed {
		if err := ctx.Err(); err != nil {
			return domain.ScanResult{}, err
		}
		rel, ok := strings.CutPrefix(repoPath, prefix)
		if !ok || rel == "" {
			continue
		}
		statRel := rel
		err := inspectFile(fsys, statRel, matcher, maxFileBytes, state, &result, func() (fs.FileInfo, bool, error) {
			// Lstat so symlinks are never followed out of root.
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(statRel)))
			if errors.Is(err, fs.ErrNotExist) {
				// Files deleted in the diff have no content to scan.
				return nil, false, nil
			}
			if err != nil {
				return nil, false, err
			}
			return info, info.Mode().IsRegular(), nil
		})
		if err != nil {
			return domain.ScanResult{}, err
		}
	}
	finalizeResult(&result)
	return result, nil
}

// repoPrefix returns the directory of root relative to the repository top
// level, with a trailing slash, or an empty string when root is the top level.
func repoPrefix(ctx context.Context, root string) (string, error) {
	bin, err := exec.LookPath(gitBinary)
	if err != nil {
		return "", fmt.Errorf("scanner: resolve prefix: %w", ErrGitNotFound)
	}
	cmd := exec.CommandContext(ctx, bin, "-C", root, "rev-parse", "--show-prefix")
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("scanner: resolve repository prefix for %s: %w", root, err)
	}
	return filepath.ToSlash(strings.TrimRight(string(out), "\r\n")), nil
}

// Walk inventories fsys using the full-scope rules. It is the I/O-injectable
// core of Scan: tests pass fstest.MapFS or a directory FS.
//
// Filters run in this order for every regular file: sensitive blocklist (by
// name, before any read), ignore matcher and lockfiles, stat-based size limit,
// binary sniffing, then manifest or source classification. Curated
// infrastructure and configuration left out by their options are recorded in
// NotEvaluated without being read. Every other regular, non-empty text file
// that is not a manifest or a source file is recorded in Skipped with
// SkipReasonNotSource; only its path is kept, never its content. Ignored
// directories are recorded once and not descended into.
func Walk(ctx context.Context, fsys fs.FS, maxFileBytes int64) (domain.ScanResult, error) {
	return walkWithRoot(ctx, fsys, "", maxFileBytes, newScanState(ScanOptions{}))
}

// walkWithRoot is Walk with the workspace root path, when available, so Git
// metadata sources such as worktree gitdir pointers can be resolved.
func walkWithRoot(ctx context.Context, fsys fs.FS, root string, maxFileBytes int64, state *scanState) (domain.ScanResult, error) {
	if maxFileBytes <= 0 {
		maxFileBytes = MaxFileSizeBytes
	}
	matcher, err := loadIgnoreMatcher(ctx, fsys, root)
	if err != nil {
		return domain.ScanResult{}, err
	}

	result := domain.ScanResult{Scope: domain.ScopeFull}
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("scanner: walk %s: %w", p, walkErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			// Git metadata is never inventoried: skip it silently at any depth,
			// before the matcher, so .gitignore/.redalertignore cannot re-include it.
			if d.Name() == gitMetadataName {
				return fs.SkipDir
			}
			if matcher.Match(p, true) {
				result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonIgnored})
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == gitMetadataName {
			// Worktree or submodule where .git is a regular file.
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return inspectFile(fsys, p, matcher, maxFileBytes, state, &result, func() (fs.FileInfo, bool, error) {
			info, err := d.Info()
			if err != nil {
				return nil, false, err
			}
			return info, true, nil
		})
	})
	if err != nil {
		return domain.ScanResult{}, err
	}

	finalizeResult(&result)
	return result, nil
}

// inspectFile applies the per-file filter pipeline to p and records the outcome
// in result. stat is called only after the sensitive, ignore and lockfile
// checks, and it reports whether the entry is a regular file; non-regular
// entries are dropped silently. Callers pass slash-separated paths relative to
// the fsys root.
//
// Order: git metadata, sensitive blocklist, ignore matcher and lockfiles, stat
// (regular file), size, then curated infrastructure, curated configuration
// files, project docs, manifests and source files. Infrastructure and
// configuration files are recorded in NotEvaluated without a read when their
// option is off; project docs are read only when they fit the remaining budget.
// Any other regular, non-empty text file that is not a manifest or a source
// file is recorded in Skipped with SkipReasonNotSource; its content is used only
// for the existing binary sniff and never stored. Git metadata and non-regular
// entries are dropped silently.
func inspectFile(fsys fs.FS, p string, matcher *IgnoreMatcher, maxFileBytes int64, state *scanState, result *domain.ScanResult, stat func() (fs.FileInfo, bool, error)) error {
	// Git metadata is ignored silently, before any read or classification. This
	// also covers the diff/staged path (scanChanged), which bypasses Walk.
	if hasGitSegment(p) {
		return nil
	}
	if IsSensitive(p) {
		result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonSensitive})
		return nil
	}
	if matcher.Match(p, false) || IsLockfile(p) {
		result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonIgnored})
		return nil
	}
	info, regular, err := stat()
	if err != nil {
		return fmt.Errorf("scanner: stat %s: %w", p, err)
	}
	if !regular {
		return nil
	}
	if info.Size() == 0 {
		// Empty files have no analyzable content and would be rejected by the API's
		// non-blank content validation; they are omitted from the inventory.
		return nil
	}
	if info.Size() > maxFileBytes {
		result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonOversized})
		return nil
	}
	infraLang, isInfra := InfraLanguage(p)
	if isInfra && !state.includeInfra {
		// Recorded for coverage only; the content is intentionally not read.
		result.NotEvaluated = append(result.NotEvaluated, domain.SkippedFile{Path: p, Reason: domain.SkipReasonNotEvaluated})
		return nil
	}
	if isInfra {
		content, err := readCheckedFile(fsys, p)
		if err != nil {
			return err
		}
		if content == nil {
			result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBinary})
			return nil
		}
		result.Files = append(result.Files, domain.SourceFile{
			Path: p, Language: infraLang, SizeBytes: info.Size(), Content: content,
		})
		return nil
	}

	if cfgLang, isConfig := ContextConfig(p); isConfig {
		if !state.includeContextConfig {
			// Recorded for coverage only; the content is intentionally not read.
			result.NotEvaluated = append(result.NotEvaluated, domain.SkippedFile{Path: p, Reason: domain.SkipReasonNotEvaluated})
			return nil
		}
		language := cfgLang
		if language == "" {
			sourceLang, ok := SourceLanguage(p)
			if !ok {
				// The curated config has no supported source extension and no
				// data language: it cannot be analyzed. Recorded without a read.
				result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonNotSource})
				return nil
			}
			language = sourceLang
		}
		content, err := readCheckedFile(fsys, p)
		if err != nil {
			return err
		}
		if content == nil {
			result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBinary})
			return nil
		}
		result.Files = append(result.Files, domain.SourceFile{
			Path: p, Language: language, SizeBytes: info.Size(), Content: content,
			ContextConfig: true,
		})
		return nil
	}

	if IsProjectDoc(p) {
		if !state.includeProjectDocs {
			// Docs are not analyzed by default. Recorded without a read so they
			// never disappear silently from coverage.
			result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonNotSource})
			return nil
		}
		if info.Size() > state.docsBudgetBytes-state.docsBytesUsed {
			result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonContextBudget})
			return nil
		}
		content, err := readCheckedFile(fsys, p)
		if err != nil {
			return err
		}
		if content == nil {
			result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBinary})
			return nil
		}
		state.docsBytesUsed += info.Size()
		result.Files = append(result.Files, domain.SourceFile{
			Path: p, Language: "markdown", SizeBytes: info.Size(), Content: content,
			ContextOnly: true,
		})
		return nil
	}

	// Manifests, source files and any other text file are read and sniffed for
	// binary content, as before. Text files that are neither a manifest nor a
	// source file are recorded as not_source, keeping only their path.
	content, err := readCheckedFile(fsys, p)
	if err != nil {
		return err
	}
	if content == nil {
		result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonBinary})
		return nil
	}
	if ecosystem, ok := ManifestEcosystem(p); ok {
		result.Manifests = append(result.Manifests, newManifestFile(p, ecosystem, info.Size(), content))
		return nil
	}
	if language, ok := SourceLanguage(p); ok {
		result.Files = append(result.Files, domain.SourceFile{
			Path: p, Language: language, SizeBytes: info.Size(), Content: content,
		})
		return nil
	}
	result.Skipped = append(result.Skipped, domain.SkippedFile{Path: p, Reason: domain.SkipReasonNotSource})
	return nil
}

// readCheckedFile reads p and returns its content, or nil when the content
// looks binary. Callers decide the skip reason for binary content.
func readCheckedFile(fsys fs.FS, p string) ([]byte, error) {
	content, err := fs.ReadFile(fsys, p)
	if err != nil {
		return nil, fmt.Errorf("scanner: read %s: %w", p, err)
	}
	if IsBinary(content) {
		return nil, nil
	}
	return content, nil
}

// gitMetadataName is the name of the Git metadata entry (directory or worktree/
// submodule pointer file) that is never inventoried.
const gitMetadataName = ".git"

// hasGitSegment reports whether any slash-separated segment of p is ".git",
// at any depth.
func hasGitSegment(p string) bool {
	for _, segment := range strings.Split(p, "/") {
		if segment == gitMetadataName {
			return true
		}
	}
	return false
}

// finalizeResult sorts every list by path and detects the stacks. It keeps
// the output identical for identical inputs.
func finalizeResult(result *domain.ScanResult) {
	sort.Slice(result.Files, func(i, j int) bool { return result.Files[i].Path < result.Files[j].Path })
	sort.Slice(result.Manifests, func(i, j int) bool { return result.Manifests[i].Path < result.Manifests[j].Path })
	sort.Slice(result.Skipped, func(i, j int) bool { return result.Skipped[i].Path < result.Skipped[j].Path })
	sort.Slice(result.NotEvaluated, func(i, j int) bool { return result.NotEvaluated[i].Path < result.NotEvaluated[j].Path })
	result.Stacks = DetectStacks(result.Files, result.Manifests)
}
