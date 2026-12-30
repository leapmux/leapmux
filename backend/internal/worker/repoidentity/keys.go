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

// Place says where a repository stands.
type Place struct {
	// Path is a folder of a user. Git finds the repository in the folder or in its parents.
	Path string
	// IsGitDir says that Path is the Git directory itself, so nobody searches for it.
	IsGitDir bool
}

// Source reads from Git what a key needs.
type Source struct {
	// Remotes returns the remotes of a repository. It returns ErrNoRepository without one, and every
	// other error means that nobody can say.
	Remotes func(ctx context.Context, place Place) ([]Remote, error)
	// CommonGitDir returns the Git directory that a repository shares with its linked worktrees.
	CommonGitDir func(ctx context.Context, place Place) (string, error)
	// FindGitDir is the function FindGitDir. A path can stand on a drive that does not answer.
	FindGitDir func(ctx context.Context, path string) (string, error)
}

// Keys returns the keys of the repository that holds a folder. The first one is the main key: the
// app shows it, and an agent saves under it. A folder outside of a repository has none, and so
// has a repository without a usable remote until EnsureKey created its local ID. An error means
// that Git failed, so the repository can have a key that nobody can read now.
func Keys(ctx context.Context, src Source, folder string) ([]string, error) {
	return KeysOf(ctx, src, Place{Path: folder})
}

// KeysOf is Keys for a place that can be a Git directory.
func KeysOf(ctx context.Context, src Source, place Place) ([]string, error) {
	var keys []string
	for key, err := range src.keys(ctx, place, maxSteps) {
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
	for key, err := range src.keys(ctx, Place{Path: folder}, maxSteps) {
		return key, err
	}
	return "", nil
}

// keys ends after an error.
func (src Source) keys(ctx context.Context, place Place, steps int) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		if steps == 0 {
			return
		}
		remotes, err := src.Remotes(ctx, place)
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
			source, err := src.follow(ctx, place, path)
			if errors.Is(err, ErrNoRepository) {
				continue
			}
			if err != nil {
				yield("", err)
				return
			}
			for key, err := range src.keys(ctx, source, steps-1) {
				if !yield(key, err) || err != nil {
					return
				}
			}
		}
		switch id, err := src.readLocalID(ctx, place); {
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

// Follow returns the repository behind the URL of a remote. isPath is false for a URL of a server.
func (src Source) Follow(ctx context.Context, place Place, url string) (source Place, isPath bool, err error) {
	_, path := Normalize(url, func(host string) string { return host })
	if path == "" {
		return Place{}, false, nil
	}
	source, err = src.follow(ctx, place, path)
	return source, true, err
}

// follow returns the repository behind a remote that is a path. Git reads a relative path from the top
// of the main checkout, or from a bare repository itself. It returns ErrNoRepository for a path that is
// no repository, so a clone of a deleted one or of a bundle file keeps an ID of its own.
func (src Source) follow(ctx context.Context, place Place, path string) (Place, error) {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		base := place.Path
		if common, err := src.CommonGitDir(ctx, place); err == nil {
			if base = common; filepath.Base(common) == ".git" {
				base = filepath.Dir(common)
			}
		}
		path = filepath.Join(base, path)
	}
	gitDir, err := src.FindGitDir(ctx, path)
	if err != nil {
		return Place{}, err
	}
	return Place{Path: gitDir, IsGitDir: true}, nil
}

// EnsureKey returns the main key of a repository, and it creates a local ID for one without a
// usable remote. Call it only to store something under the key: a read creates no file. It returns
// ErrNoRepository only for a folder outside of every repository.
func EnsureKey(ctx context.Context, src Source, folder string) (string, error) {
	if key, err := MainKey(ctx, src, folder); key != "" || err != nil {
		return key, err
	}
	// A clone of a path is the same repository as its source, so the ID belongs there. A source
	// that this user cannot write leaves it to the clone.
	place := Place{Path: folder}
	source, err := src.sourceOf(ctx, place)
	if err != nil {
		return "", err
	}
	if source != place {
		if id, err := src.createLocalID(ctx, source); err == nil {
			return localPrefix + id, nil
		}
	}
	id, err := src.createLocalID(ctx, place)
	if err != nil {
		return "", err
	}
	return localPrefix + id, nil
}

// sourceOf follows the remotes that are paths, and returns the last repository. The first place must be in a
// repository. A later one without a repository ends the chain.
func (src Source) sourceOf(ctx context.Context, place Place) (Place, error) {
	visited := []Place{place}
	for range maxSteps - 1 {
		remotes, err := src.Remotes(ctx, place)
		if err != nil && (len(visited) == 1 || !errors.Is(err, ErrNoRepository)) {
			return Place{}, fmt.Errorf("read the remotes of the repository: %w", err)
		}
		var next Place
		for _, remote := range usableRemotes(remotes) {
			_, path := Normalize(remote.URL, func(host string) string { return host })
			if path == "" {
				continue
			}
			next, err = src.follow(ctx, place, path)
			if err == nil {
				break
			}
			if !errors.Is(err, ErrNoRepository) {
				return Place{}, err
			}
		}
		if next == (Place{}) || slices.Contains(visited, next) {
			return place, nil
		}
		place, visited = next, append(visited, next)
	}
	return place, nil
}

// IsLocal reports whether a key belongs to a repository without a remote.
func IsLocal(key string) bool { return strings.HasPrefix(key, localPrefix) }
