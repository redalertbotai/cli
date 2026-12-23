package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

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
		content, ok, err := readOSOptional(globalPath)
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

	rootGitignore, hasRootGitignore, err := readFSOptional(fsys, ".gitignore")
	if err != nil {
		return nil, err
	}
	if hasRootGitignore {
		pre = append(pre, ignoreSource{name: ".gitignore", content: rootGitignore})
	}

	rootRedalert, hasRootRedalert, err := readFSOptional(fsys, ".redalertignore")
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
		content, ok, err := readFSOptional(fsys, p)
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
		content, ok, err := readFSOptional(fsys, p)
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
	info, err := fs.Stat(fsys, ".git")
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("scanner: stat .git: %w", err)
	}
	if info.IsDir() {
		return readFSOptional(fsys, ".git/info/exclude")
	}

	pointer, err := fs.ReadFile(fsys, ".git")
	if err != nil {
		return "", false, fmt.Errorf("scanner: read .git: %w", err)
	}
	gitDir := resolveGitDir(string(pointer), root)
	if gitDir == "" {
		return "", false, nil
	}

	commonDir := gitDir
	common, ok, err := readOSOptional(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return "", false, fmt.Errorf("scanner: read git commondir: %w", err)
	}
	if ok {
		target := strings.TrimSpace(common)
		if target != "" {
			if !filepath.IsAbs(target) {
				target = filepath.Join(gitDir, target)
			}
			commonDir = filepath.Clean(target)
		}
	}

	content, ok, err := readOSOptional(filepath.Join(commonDir, "info", "exclude"))
	if err != nil {
		return "", false, fmt.Errorf("scanner: read git info/exclude: %w", err)
	}
	if ok {
		return content, true, nil
	}
	if commonDir != gitDir {
		return readOSOptional(filepath.Join(gitDir, "info", "exclude"))
	}
	return "", false, nil
}

// resolveGitDir parses the "gitdir: <path>" pointer stored in a .git file and
// resolves relative targets against root.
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
		return filepath.Clean(target)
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
	args := make([]string, 0, 5)
	if root != "" {
		args = append(args, "-C", root)
	}
	args = append(args, "config", "--path", "--get", "core.excludesFile")
	cmd := exec.CommandContext(ctx, bin, args...)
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

// readFSOptional reads a file from fsys, reporting missing files as absent
// rather than as an error.
func readFSOptional(fsys fs.FS, name string) (string, bool, error) {
	data, err := fs.ReadFile(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("scanner: read %s: %w", name, err)
	}
	return string(data), true, nil
}

// readOSOptional reads a file from the host filesystem, reporting missing files
// as absent rather than as an error.
func readOSOptional(name string) (string, bool, error) {
	data, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}
