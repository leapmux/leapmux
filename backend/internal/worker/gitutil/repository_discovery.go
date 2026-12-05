package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const repositoryScanTimeout = 5 * time.Second

// Filesystem calls can outlive a request when a mount stops responding.
// Keep each slot until its scan returns so repeated requests cannot start
// unlimited scans on a stalled mount.
var repositoryScanSlots = make(chan struct{}, 16)

// RepositoryDefinitelyAbsent proves absence for an existing absolute directory
// when its physical ancestors contain no repository markers. Git still
// decides whether any marker identifies a usable checkout.
func RepositoryDefinitelyAbsent(ctx context.Context, dir string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !filepath.IsAbs(dir) {
		return false, nil
	}
	for _, key := range [...]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		if _, set := os.LookupEnv(key); set {
			return false, nil
		}
	}
	scanCtx, cancel := context.WithTimeout(ctx, repositoryScanTimeout)
	defer cancel()
	select {
	case repositoryScanSlots <- struct{}{}:
	case <-scanCtx.Done():
		return false, scanCtx.Err()
	}

	type scanResult struct {
		absent bool
		err    error
	}
	result := make(chan scanResult, 1)
	go func() {
		defer func() { <-repositoryScanSlots }()
		absent, err := repositoryMarkersAbsent(scanCtx, dir)
		result <- scanResult{absent, err}
	}()
	select {
	case <-scanCtx.Done():
		return false, scanCtx.Err()
	case scan := <-result:
		if err := scanCtx.Err(); err != nil {
			return false, err
		}
		return scan.absent, scan.err
	}
}

func repositoryMarkersAbsent(ctx context.Context, dir string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, fmt.Errorf("resolve Git working directory: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return false, fmt.Errorf("inspect Git working directory: %w", err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("working directory %q is not a directory", dir)
	}

	for ancestor := resolved; ; ancestor = filepath.Dir(ancestor) {
		// Git checks for a .git file or directory and for a repository whose
		// metadata lives directly in the ancestor directory.
		for _, marker := range [...]string{".git", "HEAD"} {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			_, err := os.Lstat(filepath.Join(ancestor, marker))
			if err == nil {
				return false, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return false, fmt.Errorf("inspect Git repository marker: %w", err)
			}
		}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	// Missing marker lookups can also mean that the directory disappeared.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	current, err := os.Stat(dir)
	if err != nil {
		return false, fmt.Errorf("recheck Git working directory: %w", err)
	}
	if !os.SameFile(info, current) {
		return false, fmt.Errorf("working directory %q changed during Git discovery", dir)
	}
	return true, nil
}
