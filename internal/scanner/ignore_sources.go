package scanner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const maxControlFileBytes = 1 << 20

// loadIgnoreMatcher builds the matcher from the built-in defaults, Git's
// standard ignore sources and the workspace .gitignore/.redalertignore files.
// Missing source files are ignored; malformed rules are reported.
func loadIgnoreMatcher(ctx context.Context, fsys fs.FS, root string) (*IgnoreMatcher, error) {
	sources, err := loadIgnoreSources(ctx, fsys, root)
	if err != nil {
		return nil, err
	}
	matcher, err := newIgnoreMatcher(sources...)
	if err != nil {
		return nil, fmt.Errorf("scanner: parse ignore rules: %w", err)
	}
	return matcher, nil
}

// loadIgnoreSources returns the ignore sources in ascending precedence order,
// matching Git's native order: built-in defaults, global excludes, repository
// info/exclude, per-directory .gitignore from shallow to deep, and finally the
// tool-specific .redalertignore files.
func loadIgnoreSources(ctx context.Context, fsys fs.FS, root string) ([]ignoreSource, error) {
	defaults := ignoreSource{name: "built-in ignore rules", content: DefaultIgnoreRules}
	pre := []ignoreSource{defaults}

	globalPath := globalExcludesPath(ctx, root)
	if globalPath != "" {
		content, ok, err := readRegularOSLimited(globalPath)
		if err != nil {
			return nil, fmt.Errorf("scanner: read global excludes %s: %w", globalPath, err)
		}
		if ok {
			pre = append(pre, ignoreSource{name: globalPath, content: content})
		}
	}

	infoContent, hasInfo, err := gitInfoExclude(fsys, root)
	if err != nil {
		return nil, err
	}
	if hasInfo {
		pre = append(pre, ignoreSource{name: ".git/info/exclude", content: infoContent})
	}

	rootGitignore, hasRootGitignore, err := readWorkspaceOptional(fsys, root, ".gitignore")
	if err != nil {
		return nil, err
	}
	if hasRootGitignore {
		pre = append(pre, ignoreSource{name: ".gitignore", content: rootGitignore})
	}

	rootRedalert, hasRootRedalert, err := readWorkspaceOptional(fsys, root, ".redalertignore")
	if err != nil {
		return nil, err
	}
	if hasRootRedalert {
		pre = append(pre, ignoreSource{name: ".redalertignore", content: rootRedalert})
	}

	// Build the preliminary matcher from root-level sources so the discovery
	// walk does not descend into .git, default-ignored directories or already
	// ignored trees just to look for nested ignore files.
	preMatcher, err := newIgnoreMatcher(pre...)
	if err != nil {
		return nil, fmt.Errorf("scanner: parse ignore rules: %w", err)
	}

	var nestedGitignores, nestedRedalertignores []string
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("scanner: walk ignore files %s: %w", p, walkErr)
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == gitMetadataName || preMatcher.Match(p, true) {
				return fs.SkipDir
			}
			return nil
		}
		switch d.Name() {
		case ".gitignore":
			if p != ".gitignore" {
				nestedGitignores = append(nestedGitignores, p)
			}
		case ".redalertignore":
			if p != ".redalertignore" {
				nestedRedalertignores = append(nestedRedalertignores, p)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sortIgnorePaths(nestedGitignores)
	sortIgnorePaths(nestedRedalertignores)

	sources := append([]ignoreSource(nil), pre[:len(pre)-boolToInt(hasRootRedalert)]...)
	for _, p := range nestedGitignores {
		content, ok, err := readWorkspaceOptional(fsys, root, p)
		if err != nil || !ok {
			if err != nil {
				return nil, err
			}
			continue
		}
		sources = append(sources, ignoreSource{name: p, base: path.Dir(p), content: content})
	}
	if hasRootRedalert {
		sources = append(sources, ignoreSource{name: ".redalertignore", content: rootRedalert})
	}
	for _, p := range nestedRedalertignores {
		content, ok, err := readWorkspaceOptional(fsys, root, p)
		if err != nil || !ok {
			if err != nil {
				return nil, err
			}
			continue
		}
		sources = append(sources, ignoreSource{name: p, base: path.Dir(p), content: content})
	}
	return sources, nil
}

// boolToInt converts a boolean to 0 or 1 for source-slice trimming.
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// sortIgnorePaths orders ignore files shallowest first and lexicographically
// within the same depth, so deeper files override shallower ones as in Git.
func sortIgnorePaths(paths []string) {
	sort.Slice(paths, func(i, j int) bool {
		di, dj := ignorePathDepth(paths[i]), ignorePathDepth(paths[j])
		if di != dj {
			return di < dj
		}
		return paths[i] < paths[j]
	})
}

// ignorePathDepth returns the directory depth of an ignore file path.
func ignorePathDepth(p string) int {
	dir := path.Dir(p)
	if dir == "." || dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
}

// gitInfoExclude returns the contents of <root>/.git/info/exclude when the
// Git metadata directory exists. When .git is a gitdir pointer file (worktree
// or submodule), the real Git directory and its commondir are resolved first.
func gitInfoExclude(fsys fs.FS, root string) (string, bool, error) {
	if root == "" {
		info, err := fs.Stat(fsys, ".git")
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("scanner: stat .git: %w", err)
		}
		if !info.IsDir() {
			return "", false, nil
		}
		content, ok, err := readFSLimited(fsys, ".git/info/exclude")
		if err != nil {
			return "", false, fmt.Errorf("scanner: read git info/exclude: %w", err)
		}
		return content, ok, nil
	}

	root = filepath.Clean(root)
	gitPath := filepath.Join(root, ".git")
	if !pathWithinRoot(root, gitPath) {
		return "", false, nil
	}
	info, err := os.Lstat(gitPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("scanner: stat .git: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", false, nil
	}
	if info.IsDir() {
		content, ok, err := readRegularOSLimited(filepath.Join(gitPath, "info", "exclude"))
		if err != nil {
			return "", false, fmt.Errorf("scanner: read git info/exclude: %w", err)
		}
		return content, ok, nil
	}

	pointer, ok, err := readRegularOSLimited(gitPath)
	if err != nil {
		return "", false, fmt.Errorf("scanner: read .git: %w", err)
	}
	if !ok {
		return "", false, nil
	}
	gitDir := resolveGitDir(pointer, root)
	if gitDir == "" || !pathWithinRoot(root, gitDir) {
		return "", false, nil
	}
	if gitDirInfo, err := os.Lstat(gitDir); err != nil || gitDirInfo.Mode()&os.ModeSymlink != 0 || !gitDirInfo.IsDir() {
		return "", false, nil
	}

	commonDir := gitDir
	common, ok, err := readRegularOSLimited(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return "", false, fmt.Errorf("scanner: read git commondir: %w", err)
	}
	if ok {
		target := strings.TrimSpace(common)
		if target != "" {
			if !filepath.IsAbs(target) {
				target = filepath.Join(gitDir, target)
			}
			target = filepath.Clean(target)
			if !pathWithinRoot(root, target) {
				return "", false, nil
			}
			if commonInfo, err := os.Lstat(target); err != nil || commonInfo.Mode()&os.ModeSymlink != 0 || !commonInfo.IsDir() {
				return "", false, nil
			}
			commonDir = target
		}
	}

	content, ok, err := readRegularOSLimited(filepath.Join(commonDir, "info", "exclude"))
	if err != nil {
		return "", false, fmt.Errorf("scanner: read git info/exclude: %w", err)
	}
	if ok {
		return content, true, nil
	}
	if commonDir != gitDir {
		content, ok, err = readRegularOSLimited(filepath.Join(gitDir, "info", "exclude"))
		if err != nil {
			return "", false, fmt.Errorf("scanner: read git info/exclude: %w", err)
		}
		return content, ok, nil
	}
	return "", false, nil
}

// resolveGitDir parses the "gitdir: <path>" pointer stored in a .git file and
// resolves relative targets against root. Targets outside root are rejected.
func resolveGitDir(content, root string) string {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "gitdir:") {
			continue
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if target == "" {
			return ""
		}
		if !filepath.IsAbs(target) {
			if root == "" {
				return ""
			}
			target = filepath.Join(root, target)
		}
		target = filepath.Clean(target)
		if root != "" && !pathWithinRoot(root, target) {
			return ""
		}
		return target
	}
	return ""
}

// globalExcludesPath returns the user-level Git excludes file. It asks git for
// core.excludesFile and falls back to $XDG_CONFIG_HOME/git/ignore or
// ~/.config/git/ignore when git is unavailable or the option is unset.
func globalExcludesPath(ctx context.Context, root string) string {
	if p := gitConfigExcludesFile(ctx, root); p != "" {
		return p
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "git", "ignore")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "git", "ignore")
}

// gitConfigExcludesFile runs `git config --path --get core.excludesFile` and
// returns the resolved path, or "" when git is missing, the option is unset or
// the command fails.
func gitConfigExcludesFile(ctx context.Context, root string) string {
	bin, err := exec.LookPath(gitBinary)
	if err != nil {
		return ""
	}
	// Query only the user's global configuration so a malicious repository
	// cannot point core.excludesFile at arbitrary files on the host.
	cmd := exec.CommandContext(ctx, bin, "config", "--global", "--path", "--get", "core.excludesFile")
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	p := strings.TrimRight(string(out), "\r\n")
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && root != "" {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p)
}

// readWorkspaceOptional reads a workspace-relative control file from fsys,
// enforcing Lstat-regular containment within root when a real root is known.
func readWorkspaceOptional(fsys fs.FS, root, rel string) (string, bool, error) {
	if root == "" {
		content, ok, err := readFSLimited(fsys, rel)
		if err != nil {
			return "", false, fmt.Errorf("scanner: read %s: %w", rel, err)
		}
		return content, ok, nil
	}
	full := filepath.Join(filepath.Clean(root), filepath.FromSlash(rel))
	content, ok, err := readContainedOSLimited(root, full)
	if err != nil {
		return "", false, fmt.Errorf("scanner: read %s: %w", rel, err)
	}
	return content, ok, nil
}

// readFSLimited reads a regular file from fsys capped at maxControlFileBytes.
func readFSLimited(fsys fs.FS, name string) (string, bool, error) {
	f, err := fsys.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxControlFileBytes))
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// readContainedOSLimited reads name only when it resolves inside root.
func readContainedOSLimited(root, name string) (string, bool, error) {
	if !pathWithinRoot(root, name) {
		return "", false, nil
	}
	return readRegularOSLimited(name)
}

// readRegularOSLimited reads a regular, non-symlink file capped at 1 MiB.
func readRegularOSLimited(name string) (string, bool, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, nil
	}
	f, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxControlFileBytes))
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// pathWithinRoot reports whether candidate stays inside root after cleaning.
func pathWithinRoot(root, candidate string) bool {
	if root == "" || candidate == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
