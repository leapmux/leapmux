//go:build !unix && !windows

package developertools

import (
	"errors"
	"os"
)

func hasCommandExecuteAccess(string) bool { return true }

func installCLIBinary(string, string, string) (ManagedCLIEntry, error) {
	return ManagedCLIEntry{}, errors.New("CLI installation is not supported on this operating system")
}

func removeCLIBinary(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func sweepOldWindowsBinaries(string) {}
