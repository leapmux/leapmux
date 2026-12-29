package gitutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const repositoryScanTimeout = 5 * time.Second

var (
	errRepositoryScanBusy     = errors.New("repository filesystem scans are busy")
	errRepositoryScanTimedOut = errors.New("repository filesystem scan timed out")
)

// Filesystem calls can outlive a request on a stalled mount. A scan holds its
// slot until it returns. When all slots are busy, optional discovery falls
// back to Git so a stalled mount cannot prevent reads elsewhere.
var repositoryScanSlots = make(chan struct{}, 16)

// RepositoryProbe carries the resolved directory when the filesystem scan
// runs. Absent is true only when the scan ruled out repository metadata in
// Git's search range.
type RepositoryProbe struct {
	Directory string
	Absent    bool
}

// ProbeRepository checks for repository markers without starting Git.
func ProbeRepository(ctx context.Context, dir string) (RepositoryProbe, error) {
	var unresolved RepositoryProbe
	if err := ctx.Err(); err != nil {
		return unresolved, err
	}
	if !filepath.IsAbs(dir) {
		return unresolved, nil
	}
	probe, err := inspectRepositoryFilesystem(ctx, func(scanCtx context.Context) (RepositoryProbe, error) {
		return scanRepository(scanCtx, dir, repositoryMarkerPresent)
	})
	if errors.Is(err, errRepositoryScanBusy) {
		return unresolved, nil
	}
	return probe, err
}

// SameRepositoryDirectory checks directory identity for alternate spellings
// on a case-insensitive filesystem.
func SameRepositoryDirectory(ctx context.Context, first, second string) (bool, error) {
	return sameRepositoryDirectory(ctx, first, second, OpenDirectoryGuard)
}

func sameRepositoryDirectory(ctx context.Context, first, second string, open func(string) (*DirectoryGuard, error)) (bool, error) {
	return inspectRepositoryFilesystem(ctx, func(ctx context.Context) (bool, error) {
		a, err := open(first)
		if err != nil {
			return false, err
		}
		defer func() { _ = a.Close() }()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		b, err := open(second)
		if err != nil {
			return false, err
		}
		defer func() { _ = b.Close() }()
		if a.Path() != b.Path() {
			return false, nil
		}
		if err := a.Verify(); err != nil {
			return false, err
		}
		if err := b.Verify(); err != nil {
			return false, err
		}
		return true, nil
	})
}

func inspectRepositoryFilesystem[T any](ctx context.Context, inspect func(context.Context) (T, error)) (T, error) {
	var empty T
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	select {
	case repositoryScanSlots <- struct{}{}:
	default:
		return empty, errRepositoryScanBusy
	}

	scanCtx, cancel := context.WithTimeoutCause(ctx, repositoryScanTimeout, errRepositoryScanTimedOut)
	defer cancel()
	type inspectionResult struct {
		value T
		err   error
	}
	result := make(chan inspectionResult, 1)
	go func() {
		defer func() { <-repositoryScanSlots }()
		value, err := inspect(scanCtx)
		result <- inspectionResult{value, err}
	}()
	select {
	case <-scanCtx.Done():
		return empty, repositoryScanError(ctx)
	case inspected := <-result:
		if scanCtx.Err() != nil {
			return empty, repositoryScanError(ctx)
		}
		return inspected.value, inspected.err
	}
}

func repositoryScanError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errRepositoryScanTimedOut
}

func scanRepository(ctx context.Context, dir string, markerPresent func(string) (bool, error)) (RepositoryProbe, error) {
	if err := ctx.Err(); err != nil {
		return RepositoryProbe{}, err
	}
	guard, err := OpenDirectoryGuard(dir)
	if err != nil {
		if errors.Is(err, errNativePathUnavailable) {
			return RepositoryProbe{}, nil
		}
		if info, statErr := os.Stat(dir); statErr == nil && !info.IsDir() {
			return RepositoryProbe{}, fmt.Errorf("working directory %q is not a directory", dir)
		}
		return RepositoryProbe{}, fmt.Errorf("resolve Git working directory: %w", err)
	}
	defer func() { _ = guard.Close() }()
	resolved := guard.Path()
	info, err := guard.handle.File().Stat()
	if err != nil {
		return RepositoryProbe{}, fmt.Errorf("inspect Git working directory: %w", err)
	}
	probe := RepositoryProbe{Directory: resolved}
	acrossFilesystems, recognized := gitDiscoveryAcrossFilesystems()
	if _, explicit := os.LookupEnv("GIT_DIR"); explicit || !recognized {
		return probe, nil
	}
	ceilings := gitDiscoveryCeilings(ctx)
	for ancestor := resolved; ; {
		if err := ctx.Err(); err != nil {
			return RepositoryProbe{}, err
		}
		present, err := markerPresent(ancestor)
		if err != nil || present {
			return probe, err
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor || ceilings[parent] {
			break
		}
		if !acrossFilesystems {
			crossed, err := crossesGitDiscoveryFilesystem(info, parent)
			if err != nil {
				return probe, fmt.Errorf("inspect Git discovery parent: %w", err)
			}
			if crossed {
				break
			}
		}
		ancestor = parent
	}
	// Missing marker lookups can also mean that the directory disappeared.
	if err := ctx.Err(); err != nil {
		return RepositoryProbe{}, err
	}
	if err := guard.Verify(); err != nil {
		if errors.Is(err, errNativePathUnavailable) {
			return RepositoryProbe{}, nil
		}
		return RepositoryProbe{}, fmt.Errorf("recheck Git working directory: %w", err)
	}
	probe.Absent = true
	return probe, nil
}

func repositoryMarkerPresent(dir string) (bool, error) {
	present, err := repositoryEntryPresent(dir, ".git")
	if err != nil || present {
		return present, err
	}
	present, err = repositoryEntryPresent(dir, "HEAD")
	if err != nil || !present {
		return false, err
	}
	// A bare or separate administrative directory has metadata beside HEAD.
	// Git still verifies the contents and decides whether it can use it.
	if _, explicit := os.LookupEnv("GIT_COMMON_DIR"); explicit {
		return true, nil
	}
	for _, marker := range [...]string{"refs", "objects", "commondir"} {
		present, err := repositoryEntryPresent(dir, marker)
		if err != nil || present {
			return present, err
		}
	}
	return false, nil
}

func repositoryEntryPresent(dir, entry string) (bool, error) {
	_, err := os.Lstat(filepath.Join(dir, entry))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect Git repository marker: %w", err)
	}
	return err == nil, nil
}

func gitDiscoveryCeilings(ctx context.Context) map[string]bool {
	configured := os.Getenv("GIT_CEILING_DIRECTORIES")
	if configured == "" {
		return nil
	}
	ceilings := make(map[string]bool)
	resolveSymlinks := true
	for entry := range strings.SplitSeq(configured, string(os.PathListSeparator)) {
		if ctx.Err() != nil {
			break
		}
		if entry == "" {
			resolveSymlinks = false
			continue
		}
		if !filepath.IsAbs(entry) {
			continue
		}
		if resolveSymlinks {
			resolved, err := filepath.EvalSymlinks(entry)
			if err != nil {
				continue
			}
			entry = resolved
		} else if len(entry) > len(filepath.VolumeName(entry))+1 {
			// Git leaves these entries as supplied, apart from one trailing slash.
			entry = strings.TrimSuffix(filepath.FromSlash(entry), string(filepath.Separator))
		}
		ceilings[entry] = true
	}
	return ceilings
}

func gitDiscoveryAcrossFilesystems() (across, recognized bool) {
	switch strings.ToLower(os.Getenv("GIT_DISCOVERY_ACROSS_FILESYSTEM")) {
	case "", "0", "false", "no", "off":
		return false, true
	case "1", "true", "yes", "on":
		return true, true
	default:
		// Leave uncommon numeric values and malformed values to Git.
		return false, false
	}
}
