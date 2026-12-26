// Package repoidentity finds out which repository a folder belongs to. Two clones of one
// repository have the same key, also with an SSH and an HTTPS remote and on two machines. The
// shared memory and the sidebar group by it.
//
// The package imports no other package of the Worker, because gitutil calls it.
package repoidentity

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"slices"
	"strings"
)

// maxSteps ends a chain of repositories whose remotes are paths, also one that is a circle.
const maxSteps = 5

// Remote is a remote of a repository.
type Remote struct {
	Name string
	// URL is where Git fetches from, with each insteadOf applied.
	URL string
}

// ErrNoRepository says that no repository holds a folder.
var ErrNoRepository = errors.New("no repository")

// Source reads from Git what a key needs.
type Source struct {
	// Remotes returns the remotes of the repository that holds a folder. It returns ErrNoRepository
	// outside of one, and every other error means that nobody can say.
	Remotes func(ctx context.Context, folder string) ([]Remote, error)
	// CommonGitDir returns the Git directory that a repository shares with its linked worktrees.
	CommonGitDir func(ctx context.Context, folder string) (string, error)
}

// Keys returns the keys of the repository that holds a folder. The first one is the main key: the
// app shows it, and an agent saves under it. A folder outside of a repository has none, and so
// has a repository without a usable remote until EnsureKey created its local ID. An error means
// that Git failed, so the repository can have a key that nobody can read now.
func Keys(ctx context.Context, src Source, folder string) ([]string, error) {
	var keys []string
	for key, err := range src.keys(ctx, folder, maxSteps) {
		if err != nil {
			return nil, err
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// MainKey returns the first one of Keys, and an empty string without one. It runs fewer Git
// commands.
func MainKey(ctx context.Context, src Source, folder string) (string, error) {
	for key, err := range src.keys(ctx, folder, maxSteps) {
		return key, err
	}
	return "", nil
}

// keys ends after an error.
func (src Source) keys(ctx context.Context, folder string, steps int) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		if steps == 0 {
			return
		}
		remotes, err := src.Remotes(ctx, folder)
		if errors.Is(err, ErrNoRepository) {
			return
		}
		if err != nil {
			yield("", fmt.Errorf("read the remotes of the repository: %w", err))
			return
		}
		for _, remote := range usableRemotes(remotes) {
			key, path := Normalize(remote.URL, func(host string) string { return sshHosts.resolve(ctx, host) })
			if key != "" && !yield(key, nil) {
				return
			}
			if path == "" {
				continue
			}
			for key, err := range src.keys(ctx, src.resolvePath(ctx, folder, path), steps-1) {
				if !yield(key, err) || err != nil {
					return
				}
			}
		}
		switch id, err := src.readLocalID(ctx, folder); {
		case err != nil:
			yield("", err)
		case id != "":
			yield(localPrefix+id, nil)
		}
	}
}

// usableRemotes returns the remotes that identify a repository: the one that a fork comes from,
// and then the own one. A remote with another name counts only alone, because nobody knows which
// one of several is the right one.
func usableRemotes(remotes []Remote) []Remote {
	var usable []Remote
	for _, name := range []string{"upstream", "origin"} {
		if i := slices.IndexFunc(remotes, func(r Remote) bool { return r.Name == name }); i >= 0 {
			usable = append(usable, remotes[i])
		}
	}
	if len(usable) == 0 && len(remotes) == 1 {
		return remotes
	}
	return usable
}

// resolvePath returns the absolute form of a remote that is a path. Git reads a relative one from
// the top of the main checkout, or from a bare repository itself.
func (src Source) resolvePath(ctx context.Context, folder, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	base := folder
	if common, err := src.CommonGitDir(ctx, folder); err == nil {
		if base = common; filepath.Base(common) == ".git" {
			base = filepath.Dir(common)
		}
	}
	return filepath.Join(base, filepath.FromSlash(path))
}

// EnsureKey returns the main key of a repository, and it creates a local ID for one without a
// usable remote. Call it only to store something under the key: a read creates no file.
func EnsureKey(ctx context.Context, src Source, folder string) (string, error) {
	if key, err := MainKey(ctx, src, folder); key != "" || err != nil {
		return key, err
	}
	// A clone of a path is the same repository as its source, so the ID belongs there. A source
	// that this user cannot write leaves it to the clone.
	source, err := src.sourceOf(ctx, folder)
	if err != nil {
		return "", err
	}
	if source != folder {
		if id, err := src.createLocalID(ctx, source); err == nil {
			return localPrefix + id, nil
		}
	}
	id, err := src.createLocalID(ctx, folder)
	if err != nil {
		return "", err
	}
	return localPrefix + id, nil
}

// sourceOf follows the remotes that are paths, and returns the last repository.
func (src Source) sourceOf(ctx context.Context, folder string) (string, error) {
	visited := []string{folder}
	for range maxSteps {
		next := ""
		remotes, err := src.Remotes(ctx, folder)
		if err != nil && !errors.Is(err, ErrNoRepository) {
			return "", fmt.Errorf("read the remotes of the repository: %w", err)
		}
		for _, remote := range usableRemotes(remotes) {
			if _, path := Normalize(remote.URL, func(host string) string { return host }); path != "" {
				next = src.resolvePath(ctx, folder, path)
				break
			}
		}
		if next == "" || slices.Contains(visited, next) {
			return folder, nil
		}
		if _, err := src.CommonGitDir(ctx, next); err != nil {
			return folder, nil
		}
		folder, visited = next, append(visited, next)
	}
	return folder, nil
}

// IsLocal reports whether a key belongs to a repository without a remote.
func IsLocal(key string) bool { return strings.HasPrefix(key, localPrefix) }
