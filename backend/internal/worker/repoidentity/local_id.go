package repoidentity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// localPrefix starts the key of a repository without a remote.
const localPrefix = "local/"

const localIDLockWait = 5 * time.Second

// The file stands in the Git directory that all worktrees share, so it moves with the repository,
// and no commit has it.
func localIDPath(commonDir string) string {
	return filepath.Join(commonDir, "leapmux", "repository-id")
}

// readLocalID returns the local ID of a repository, and an empty string without one.
func (src Source) readLocalID(ctx context.Context, folder string) (string, error) {
	common, err := src.CommonGitDir(ctx, folder)
	if err != nil {
		return "", fmt.Errorf("find the git directory of the repository: %w", err)
	}
	return readLocalIDFile(localIDPath(common)), nil
}

func readLocalIDFile(path string) string {
	raw, err := regularfile.Read(path, regularfile.ConfigLimit)
	if err != nil {
		return ""
	}
	if text := strings.TrimSpace(string(raw)); id.IsGenerated(text) {
		return text
	}
	return ""
}

// ForgetLocalID removes the local ID of a repository, when key comes from it. The user decided that
// the memory under this key belongs to the repository no longer.
func ForgetLocalID(commonDir, key string) error {
	path := localIDPath(commonDir)
	if id := readLocalIDFile(path); id == "" || localPrefix+id != key {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the ID of the repository: %w", err)
	}
	return nil
}

// createLocalID returns the local ID of a repository, and it writes a new one when there is none.
func (src Source) createLocalID(ctx context.Context, folder string) (string, error) {
	common, err := src.CommonGitDir(ctx, folder)
	if err != nil {
		return "", fmt.Errorf("find the git directory of the repository: %w", err)
	}
	path := localIDPath(common)
	// Create only this directory. A .git file can point at a Git directory that somebody deleted.
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("create the directory for the ID of the repository: %w", err)
	}
	// Two Workers on this machine can store the first entry at the same moment.
	lock, err := filelock.Open(path+".lock", false)
	if err != nil {
		return "", fmt.Errorf("open the lock for the ID of the repository: %w", err)
	}
	defer func() { _ = lock.Close() }()
	lockCtx, cancel := context.WithTimeout(ctx, localIDLockWait)
	defer cancel()
	if err := filelock.Lock(lockCtx, lock); err != nil {
		return "", fmt.Errorf("lock the ID of the repository: %w", err)
	}
	defer func() { _ = filelock.Unlock(lock) }()
	if present := readLocalIDFile(path); present != "" {
		return present, nil
	}
	created := id.Generate()
	if err := atomicfile.WriteFile(path, []byte(created+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("store the ID of the repository: %w", err)
	}
	return created, nil
}
