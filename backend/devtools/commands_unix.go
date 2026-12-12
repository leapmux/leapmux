//go:build unix

package devtools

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

func installCLIBinary(binDir, name, source string, _ ManagedCLIEntry, _ bool) (ManagedCLIEntry, *ManagedCLIEntry, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ManagedCLIEntry{}, nil, fmt.Errorf("create CLI directory %s: %w", binDir, err)
	}
	dest := filepath.Join(binDir, commandFilename(name))
	tmp := filepath.Join(binDir, ".leapmux-link-"+uuid.NewString())
	if err := os.Symlink(source, tmp); err != nil {
		return ManagedCLIEntry{}, nil, fmt.Errorf("stage CLI symlink for %s: %w", name, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return ManagedCLIEntry{}, nil, fmt.Errorf("publish CLI symlink %s: %w", dest, err)
	}
	return ManagedCLIEntry{
		Path:       dest,
		LinkTarget: source,
	}, nil, nil
}

func ownsCommand(entry ManagedCLIEntry) (bool, error) {
	info, err := os.Lstat(entry.Path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 || entry.LinkTarget == "" {
		return false, err
	}
	target, err := os.Readlink(entry.Path)
	return target == entry.LinkTarget, err
}

func removeCLIBinary(entry ManagedCLIEntry) (*ManagedCLIEntry, error) {
	err := os.Remove(entry.Path)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return nil, err
}

func verifiedImage(string) (ManagedCLIEntry, error) {
	return ManagedCLIEntry{}, errors.New("cannot verify a Windows image on this platform")
}

func restoreLockedCLI([]ManagedCLIEntry, []ManagedCLIEntry) ([]string, error) { return nil, nil }

func cleanupRetiredCLI(string, []ManagedCLIEntry, *AccountState) bool { return false }
