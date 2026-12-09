package lifecycle

import (
	"errors"
	"os"

	"github.com/leapmux/leapmux/util/useronly"
)

func verifyPrivateFile(path string) error { return useronly.VerifyFile(path) }

func verifyExistingPrivateFile(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return verifyPrivateFile(path)
}

func verifyExistingPrivateDir(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return useronly.VerifyDirectory(path)
}

func verifyExistingLifecycleResources(paths Paths) error {
	for _, dir := range []string{paths.StateDir, paths.RuntimeDir, paths.Logs} {
		if err := verifyExistingPrivateDir(dir); err != nil {
			return err
		}
	}
	for _, path := range []string{
		paths.OwnershipRecord, paths.DataLock, paths.RuntimeLock, paths.OperationLock,
		paths.RuntimeRecord, paths.ControlToken, paths.ServiceSpec,
	} {
		if err := verifyExistingPrivateFile(path); err != nil {
			return err
		}
	}
	return nil
}
