package skilldraft

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TargetGuard refuses the directories a draft must never enter.
//
// A draft is a proposal for a person; a proposal that installs itself is an
// instruction nobody read, and the harness reads every file in a skill
// directory as instructions for the model. So the batch entry point writes
// only under a drafts root, and this guard is the single place that decides
// what "a drafts root" means.
//
// The directories that are refused:
//
//   - the user's install directory, ~/.harness/skills (and ~/.agents/skills);
//   - the repository's own skill roots, <repo>/skills and
//     <repo>/.agents/skills, plus the .agents/skills directories the harness
//     walks up to from a working directory;
//   - a pack's skills directory, <pack>/skills (recognizable by the pack.json
//     beside it);
//   - any path with a component named "skills", case-insensitively. Every
//     skill root the harness reads ends in that name, and a guard that has to
//     enumerate them one by one is a guard that misses the next one.
type TargetGuard struct {
	// HomeDir overrides the home directory. Empty reads it from the system,
	// which is what the harness itself does.
	HomeDir string
	// RepoRoot overrides the repository root. Empty discovers it from the
	// working directory.
	RepoRoot string
}

// CheckTarget reports whether target may receive a draft.
//
// The path is checked twice: as the caller spelled it, and after resolving the
// symlinks of the existing part. A symlinked drafts directory that points into
// a skill directory is exactly the mistake a string check alone would miss.
func (g TargetGuard) CheckTarget(target string) error {
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("skilldraft: a draft needs a target path")
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("skilldraft: %w", err)
	}
	seen := map[string]bool{}
	var variants []string
	for _, candidate := range []string{filepath.Clean(absolute), resolveSymlinks(absolute)} {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		variants = append(variants, candidate)
	}
	// The named roots are checked before the generic rule so the message
	// names the directory the caller actually configured. Both spellings of
	// a path are tried, because macOS resolves /var to /private/var and the
	// caller's path may carry either.
	for _, candidate := range variants {
		if err := g.checkKnownRoots(candidate); err != nil {
			return err
		}
	}
	for _, candidate := range variants {
		if err := g.checkSkillsComponent(candidate); err != nil {
			return err
		}
	}
	return nil
}

// checkKnownRoots applies the named install directories.
func (g TargetGuard) checkKnownRoots(absolute string) error {
	if home := g.homeDir(); home != "" {
		for _, name := range []string{
			filepath.Join(home, ".harness", "skills"),
			filepath.Join(home, ".agents", "skills"),
		} {
			if withinDir(name, absolute) || withinDir(resolveSymlinks(name), absolute) {
				return fmt.Errorf(
					"skilldraft: %s is inside the skill install directory %s: a draft is never installed; review it and copy it there yourself",
					absolute, name)
			}
		}
	}
	if root := g.repoRoot(); root != "" {
		for _, name := range []string{
			filepath.Join(root, "skills"),
			filepath.Join(root, ".agents", "skills"),
			filepath.Join(root, ".harness", "skills"),
		} {
			if withinDir(name, absolute) || withinDir(resolveSymlinks(name), absolute) {
				return fmt.Errorf(
					"skilldraft: %s is inside the repository's skill directory %s: drafts go to a drafts root, not to a skill root",
					absolute, name)
			}
		}
	}
	return nil
}

// checkSkillsComponent refuses any path under a directory named "skills".
func (g TargetGuard) checkSkillsComponent(absolute string) error {
	// The catch-all: any directory named "skills" on the way to the file.
	for dir := filepath.Dir(absolute); ; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(dir), "skills") {
			if info, err := os.Stat(filepath.Join(filepath.Dir(dir), "pack.json")); err == nil && !info.IsDir() {
				return fmt.Errorf(
					"skilldraft: %s is inside the pack's skill directory %s: a reviewed draft is moved by hand, never written there",
					absolute, dir)
			}
			return fmt.Errorf(
				"skilldraft: %s is inside a skill directory %s: drafts are never installed, so the target must be a drafts root",
				absolute, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return nil
}

// homeDir is the home the harness would use.
func (g TargetGuard) homeDir() string {
	if strings.TrimSpace(g.HomeDir) != "" {
		if absolute, err := filepath.Abs(g.HomeDir); err == nil {
			return absolute
		}
		return g.HomeDir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return os.Getenv("HOME")
}

// repoRoot is the repository whose skill roots are protected.
func (g TargetGuard) repoRoot() string {
	if strings.TrimSpace(g.RepoRoot) != "" {
		if absolute, err := filepath.Abs(g.RepoRoot); err == nil {
			return absolute
		}
		return g.RepoRoot
	}
	return discoverRepoRoot()
}

// discoverRepoRoot walks up from the working directory looking for the
// repository's marks. An empty result is not an error: outside a repository
// there are no repository skill roots to protect.
func discoverRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		for _, mark := range []string{".git", "go.mod"} {
			if _, err := os.Stat(filepath.Join(dir, mark)); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// withinDir reports whether path is root or inside it.
//
// The comparison folds case: on a case-insensitive file system "Skills" and
// "skills" are one directory, and refusing the spelling that does not exist on
// this machine costs a draft, while missing the spelling that does costs the
// review step.
func withinDir(root, path string) bool {
	if root == "" {
		return false
	}
	cleanRoot := strings.TrimSuffix(filepath.Clean(root), string(filepath.Separator))
	cleanPath := filepath.Clean(path)
	if cleanRoot == "" || cleanRoot == string(filepath.Separator) {
		return false
	}
	rootLower := strings.ToLower(cleanRoot)
	pathLower := strings.ToLower(cleanPath)
	return pathLower == rootLower ||
		strings.HasPrefix(pathLower, rootLower+strings.ToLower(string(filepath.Separator)))
}

// resolveSymlinks resolves the part of path that exists and rejoins the rest.
//
// A drafts directory that has not been created yet cannot be resolved as a
// whole; its nearest existing ancestor can, and that is the part a symlink
// would redirect.
func resolveSymlinks(path string) string {
	current := filepath.Clean(path)
	remainder := ""
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			if remainder == "" {
				return resolved
			}
			return filepath.Join(resolved, remainder)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path)
		}
		remainder = filepath.Join(filepath.Base(current), remainder)
		current = parent
	}
}
