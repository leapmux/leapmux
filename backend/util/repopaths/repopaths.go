// Package repopaths owns the LeapMux directory of a working directory: the
// .leapmux directory at the Git toplevel, or in the working directory itself
// outside a repository. It computes that directory (Dir), gives it to a spawned
// process as LEAPMUX_DIR (ApplyDirVariable), and lists its excluded categories
// in the repository's local Git exclude file (.git/info/exclude).
package repopaths

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
)

// DirVariable is the environment variable that holds the LeapMux directory of
// a spawned agent or terminal (see Dir and ApplyDirVariable).
const DirVariable = "LEAPMUX_DIR"

// The categories under the LeapMux directory that Git must not see. Each one
// holds local files that no commit should take.
const (
	// CategoryPlans holds the Worker's copy of each plan of an agent.
	CategoryPlans = "plans"
	// CategoryLedgers holds the ledgers and run directories of agents.
	CategoryLedgers = "ledgers"
	// CategoryUploads holds the attachments that the Worker writes for an
	// agent.
	CategoryUploads = "uploads"
	// CategoryTmp holds scratch files: briefs, schemas, checkpoints and
	// exports.
	CategoryTmp = "tmp"
)

const (
	leapmuxDirName  = ".leapmux"
	confDirName     = "conf"
	rolesFileName   = "roles.yaml"
	excludeLockWait = 10 * time.Second
)

// excludedCategories lists the categories in the order of their lines in the
// exclude file. .leapmux/conf is absent on purpose: it holds repository
// settings (such as .leapmux/conf/roles.yaml) that a team commits, so the
// exclusion lists each local category instead of the whole .leapmux directory.
var excludedCategories = []string{CategoryPlans, CategoryLedgers, CategoryUploads, CategoryTmp}

var excludeMu sync.Mutex

type gitLocation struct {
	toplevel string
	gitDir   string
}

// findGitLocation walks up from dir (after filepath.Abs and filepath.Clean)
// looking for a .git directory of a repository or a regular .git file starting
// with "gitdir:".
//
// A .git directory without HEAD is no repository, and Git ignores it too. The
// Codex sandbox makes an empty one as a placeholder and removes it again. A
// write into it would keep it there, and every directory below it would then
// look like a part of one repository.
func findGitLocation(dir string) (gitLocation, bool) {
	if strings.TrimSpace(dir) == "" {
		return gitLocation{}, false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return gitLocation{}, false
	}
	cur := filepath.Clean(abs)
	for {
		gitPath := filepath.Join(cur, ".git")
		fi, statErr := os.Stat(gitPath)
		if statErr == nil {
			if fi.IsDir() {
				if _, headErr := os.Lstat(filepath.Join(gitPath, "HEAD")); headErr == nil {
					return gitLocation{toplevel: cur, gitDir: gitPath}, true
				}
			}
			if fi.Mode().IsRegular() {
				if gitDir, ok := parseGitDirFile(cur, gitPath); ok {
					return gitLocation{toplevel: cur, gitDir: gitDir}, true
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return gitLocation{}, false
		}
		cur = parent
	}
}

func parseGitDirFile(toplevel, gitFilePath string) (string, bool) {
	raw, err := regularfile.Read(gitFilePath, regularfile.ConfigLimit)
	if err != nil {
		return "", false
	}
	firstLine, _, _ := strings.Cut(string(raw), "\n")
	firstLine = strings.TrimSuffix(firstLine, "\r")
	target, ok := strings.CutPrefix(firstLine, "gitdir:")
	if !ok {
		return "", false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(toplevel, target)
	}
	return filepath.Clean(target), true
}

// GitToplevel walks up from dir looking for a .git entry (either a directory
// with HEAD or a regular file starting with "gitdir:"). It returns the directory holding
// .git and true, or "", false when dir is not inside a Git repository.
func GitToplevel(dir string) (string, bool) {
	loc, ok := findGitLocation(dir)
	if !ok {
		return "", false
	}
	return loc.toplevel, true
}

// RolesFile returns the path to the repository roles file
// (<git toplevel>/.leapmux/conf/roles.yaml) when dir lies inside a Git
// repository, or "", false otherwise.
func RolesFile(dir string) (string, bool) {
	toplevel, ok := GitToplevel(dir)
	if !ok {
		return "", false
	}
	return filepath.Join(toplevel, leapmuxDirName, confDirName, rolesFileName), true
}

// GitInfoExcludePath resolves the local Git info/exclude file path for dir.
// For linked worktrees (whose gitdir contains a commondir file), it resolves
// commondir and returns <commondir>/info/exclude; for regular repositories and
// submodules without commondir, it returns <gitdir>/info/exclude.
func GitInfoExcludePath(dir string) (string, bool) {
	loc, ok := findGitLocation(dir)
	if !ok {
		return "", false
	}
	return gitInfoExcludePathForLocation(loc)
}

func gitInfoExcludePathForLocation(loc gitLocation) (string, bool) {
	excludeRoot := loc.gitDir
	commonDirFile := filepath.Join(loc.gitDir, "commondir")
	raw, err := regularfile.Read(commonDirFile, regularfile.ConfigLimit)
	if err == nil {
		common := strings.TrimSpace(string(raw))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(loc.gitDir, common)
			}
			excludeRoot = filepath.Clean(common)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	return filepath.Join(excludeRoot, "info", "exclude"), true
}

// Dir returns the LeapMux directory of workingDir: <git toplevel>/.leapmux when
// workingDir lies in a Git repository, and <workingDir>/.leapmux otherwise. A
// linked worktree and a submodule have a toplevel of their own, so each one
// gets its own LeapMux directory.
//
// It returns "", false when workingDir is blank, or when it does not exist as a
// directory. A writer under the LeapMux directory then fails, instead of
// creating a working directory that someone deleted.
func Dir(workingDir string) (string, bool) {
	if strings.TrimSpace(workingDir) == "" {
		return "", false
	}
	abs, err := filepath.Abs(workingDir)
	if err != nil {
		return "", false
	}
	abs = filepath.Clean(abs)
	if fi, statErr := os.Stat(abs); statErr != nil || !fi.IsDir() {
		return "", false
	}
	if toplevel, ok := GitToplevel(abs); ok {
		return filepath.Join(toplevel, leapmuxDirName), true
	}
	return filepath.Join(abs, leapmuxDirName), true
}

// ApplyDirVariable returns environ with LEAPMUX_DIR set to the LeapMux
// directory of workingDir (see Dir). It always removes an inherited
// LEAPMUX_DIR, whatever the case of its name: a Worker that runs inside a
// LeapMux tab inherits the value of that tab, and a process that the Worker
// starts must never see the directory of its parent. It appends the fresh value
// only when Dir succeeds, so a blank or missing working directory leaves the
// variable unset.
//
// The removal comes first, so a second call on its own result still leaves one
// entry. ApplyDirVariable never changes environ.
func ApplyDirVariable(environ []string, workingDir string) []string {
	// FilterEnv returns a new slice, so the append never changes environ.
	env := envutil.FilterEnv(environ, DirVariable)
	if dir, ok := Dir(workingDir); ok {
		env = append(env, DirVariable+"="+dir)
	}
	return env
}

// EnsureExcluded ensures that the local Git exclude file of the repository
// enclosing dir lists each excluded category of the LeapMux directory
// (.leapmux/plans/, .leapmux/ledgers/, .leapmux/uploads/ and .leapmux/tmp/). It
// returns nil when dir is not inside a Git repository. It adds only the missing
// entries, in one write, and writes nothing when no entry is missing.
func EnsureExcluded(dir string) error {
	excludePath, ok := GitInfoExcludePath(dir)
	if !ok {
		return nil
	}
	return ensureExcludedAt(excludePath, nil)
}

// EnsureExcludedInCommonDir writes only through a verified Git common directory.
func EnsureExcludedInCommonDir(commonDir string, verify func() error) error {
	if !filepath.IsAbs(commonDir) || verify == nil {
		return errors.New("a verified absolute Git common directory is required")
	}
	return ensureExcludedAt(filepath.Join(commonDir, "info", "exclude"), verify)
}

func ensureExcludedAt(excludePath string, verify func() error) error {
	excludeMu.Lock()
	defer excludeMu.Unlock()

	// Create only info/, which a Git directory can lack, as after `git init`
	// with a template that has none. The Git directory itself must exist: a
	// .git file can point at a Git directory that somebody moved or deleted,
	// and this call must not rebuild that directory outside the checkout.
	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	infoDir := filepath.Dir(excludePath)
	if err := os.Mkdir(infoDir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create git info directory %s: %w", infoDir, err)
	}

	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	lockPath := excludePath + ".lock"
	lockFile, err := filelock.Open(lockPath, false)
	if err != nil {
		return fmt.Errorf("open git exclude lock %s: %w", lockPath, err)
	}
	defer func() { _ = lockFile.Close() }()

	lockCtx, cancel := context.WithTimeout(context.Background(), excludeLockWait)
	defer cancel()
	if err := filelock.Lock(lockCtx, lockFile); err != nil {
		return fmt.Errorf("lock git exclude file %s: %w", excludePath, err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	// Preserve a symlinked info/exclude file by resolving its target before
	// atomic replacement so the symlink itself is never replaced with a regular
	// file.
	targetPath := excludePath
	if lfi, lstatErr := os.Lstat(excludePath); lstatErr == nil && lfi.Mode()&os.ModeSymlink != 0 {
		resolved, evalErr := filepath.EvalSymlinks(excludePath)
		if evalErr != nil {
			return fmt.Errorf("resolve git exclude symlink %s: %w", excludePath, evalErr)
		}
		targetPath = resolved
	} else if lstatErr != nil && !errors.Is(lstatErr, os.ErrNotExist) {
		return fmt.Errorf("inspect git exclude file %s: %w", excludePath, lstatErr)
	}

	mode := os.FileMode(0o644)
	var existing []byte
	fi, statErr := os.Stat(targetPath)
	if statErr == nil {
		if fi.IsDir() {
			return fmt.Errorf("git exclude path %s is a directory", targetPath)
		}
		if perm := fi.Mode().Perm(); perm != 0 {
			mode = perm
		}
		var readErr error
		existing, readErr = regularfile.Read(targetPath, regularfile.ConfigLimit)
		if readErr != nil {
			return fmt.Errorf("read git exclude file %s: %w", targetPath, readErr)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect git exclude file %s: %w", targetPath, statErr)
	}

	missing := missingExcludeEntries(existing)
	if len(missing) == 0 {
		return nil
	}

	var b strings.Builder
	b.Write(existing)
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		b.WriteByte('\n')
	}
	for _, entry := range missing {
		b.WriteString(entry)
		b.WriteByte('\n')
	}

	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	if err := atomicfile.WriteFile(targetPath, []byte(b.String()), mode); err != nil {
		return fmt.Errorf("write git exclude file %s: %w", targetPath, err)
	}
	return nil
}

// excludeEntry is the line that excludes one category: ".leapmux/<category>/".
func excludeEntry(category string) string {
	return leapmuxDirName + "/" + category + "/"
}

// missingExcludeEntries returns the exclude line of each category that raw
// does not list yet, in the order of excludedCategories. A category counts as
// listed when a line that is not a comment equals ".leapmux/<category>" or
// ".leapmux/<category>/".
func missingExcludeEntries(raw []byte) []string {
	present := make(map[string]bool, len(excludedCategories))
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		present[strings.TrimSuffix(trimmed, "/")] = true
	}
	var missing []string
	for _, category := range excludedCategories {
		entry := excludeEntry(category)
		if !present[strings.TrimSuffix(entry, "/")] {
			missing = append(missing, entry)
		}
	}
	return missing
}

// containsExcludedCategorySegments reports whether abs holds a ".leapmux"
// segment that an excluded category follows.
func containsExcludedCategorySegments(abs string) bool {
	parts := strings.Split(filepath.ToSlash(abs), "/")
	for i := 0; i+1 < len(parts); i++ {
		if !pathSegmentEqual(parts[i], leapmuxDirName) {
			continue
		}
		for _, category := range excludedCategories {
			if pathSegmentEqual(parts[i+1], category) {
				return true
			}
		}
	}
	return false
}

func pathSegmentEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// resolveInsideExcludedCategory returns the Git location of path when path lies
// at or inside <git toplevel>/.leapmux/<category> for an excluded category.
func resolveInsideExcludedCategory(path string) (gitLocation, bool) {
	if strings.TrimSpace(path) == "" {
		return gitLocation{}, false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return gitLocation{}, false
	}
	abs = filepath.Clean(abs)
	// Fast path: skip walking parent directories for .git unless the cleaned
	// path holds the ".leapmux" segment and a category segment in sequence.
	if !containsExcludedCategorySegments(abs) {
		return gitLocation{}, false
	}
	loc, ok := findGitLocation(abs)
	if !ok {
		return gitLocation{}, false
	}
	for _, category := range excludedCategories {
		if pathutil.HasPathPrefix(abs, filepath.Join(loc.toplevel, leapmuxDirName, category)) {
			return loc, true
		}
	}
	return gitLocation{}, false
}

// EnsureExcludedIfInside ensures that the local Git exclude file lists each
// excluded category (see EnsureExcluded) when path lies at or inside
// <git-toplevel>/.leapmux/<category> for one of them. It inspects path segments
// in memory before it walks the filesystem for .git, and it resolves the Git
// location at most once.
func EnsureExcludedIfInside(path string) error {
	loc, ok := resolveInsideExcludedCategory(path)
	if !ok {
		return nil
	}
	excludePath, ok := gitInfoExcludePathForLocation(loc)
	if !ok {
		return nil
	}
	return ensureExcludedAt(excludePath, nil)
}
