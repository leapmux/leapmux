//go:build !unix && !windows

package devtools

import (
	"errors"
	"os"
)

func hasCommandExecuteAccess(string) bool { return true }

func installCLIBinary(string, string, string, ManagedCLIEntry, bool) (ManagedCLIEntry, *ManagedCLIEntry, error) {
	return ManagedCLIEntry{}, nil, errors.New("CLI installation is not supported on this operating system")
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

func nearestExistingDirWritable(string) (bool, error) { return false, nil }
