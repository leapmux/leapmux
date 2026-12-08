//go:build unix

package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func hasCommandExecuteAccess(path string) bool {
	return unix.Access(path, unix.X_OK) == nil
}

func installCLIBinary(binDir, name, source string) (ManagedCLIEntry, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("create CLI directory %s: %w", binDir, err)
	}
	dest := filepath.Join(binDir, commandFilename(name))
	tmp := filepath.Join(binDir, ".leapmux-link-"+uuid.NewString())
	if err := os.Symlink(source, tmp); err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("stage CLI symlink for %s: %w", name, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return ManagedCLIEntry{}, fmt.Errorf("publish CLI symlink %s: %w", dest, err)
	}
	return ManagedCLIEntry{
		Path:       dest,
		LinkTarget: source,
	}, nil
}

func removeCLIBinary(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func sweepOldWindowsBinaries(string) {}
