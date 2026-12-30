package repoidentity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

// remotePathSuffixes says where Git looks for the repository of a remote that is a path, in this
// order. See enter_repo in the source of Git.
var remotePathSuffixes = []string{"/.git", "", ".git/.git", ".git"}

// gitFileLimit is far above the length of a path. A bundle file is often longer.
const gitFileLimit = 64 << 10

// FindGitDir returns the Git directory that Git opens for a remote that is a path. Git adds ".git"
// where it is necessary, and unlike for the folder of a user, it never searches the parents of the
// path. FindGitDir returns ErrNoRepository for a path that is no repository, also for a bundle file.
// Every other error means that nobody can say.
func FindGitDir(path string) (string, error) {
	path = filepath.Clean(path)
	for _, suffix := range remotePathSuffixes {
		candidate := path + filepath.FromSlash(suffix)
		info, err := os.Stat(candidate)
		switch {
		case isAbsent(err):
		case err != nil:
			return "", fmt.Errorf("find the repository of a remote: %w", err)
		case info.Mode().IsRegular():
			return followGitFile(candidate)
		case info.IsDir():
			if found, err := isGitDir(candidate); found || err != nil {
				return candidate, err
			}
		}
	}
	return "", ErrNoRepository
}

// followGitFile returns the Git directory that the .git file of a linked worktree or of a submodule
// states.
func followGitFile(path string) (string, error) {
	raw, err := regularfile.Read(path, gitFileLimit)
	if errors.Is(err, regularfile.ErrTooLarge) {
		return "", ErrNoRepository
	}
	if err != nil {
		return "", fmt.Errorf("read the .git file of a remote: %w", err)
	}
	target, ok := strings.CutPrefix(string(raw), "gitdir: ")
	if !ok {
		return "", ErrNoRepository
	}
	target = filepath.FromSlash(strings.TrimRight(target, "\r\n"))
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	found, err := isGitDir(target)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrNoRepository
	}
	return target, nil
}

// isGitDir reports whether a directory has the parts of a Git directory. Git checks their content.
func isGitDir(dir string) (bool, error) {
	has := func(name string) (bool, error) {
		// An old HEAD can be a symbolic link to a branch without a commit.
		_, err := os.Lstat(filepath.Join(dir, name))
		if isAbsent(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("inspect the repository of a remote: %w", err)
		}
		return true, nil
	}
	if found, err := has("HEAD"); !found || err != nil {
		return false, err
	}
	// The Git directory of a linked worktree has only this file for the other two.
	if found, err := has("commondir"); found || err != nil {
		return found, err
	}
	for _, name := range []string{"objects", "refs"} {
		if found, err := has(name); !found || err != nil {
			return false, err
		}
	}
	return true, nil
}

// isAbsent reports whether nothing stands at a path. A part of the path can also be a file.
func isAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
