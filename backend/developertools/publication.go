package developertools

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/useronly"
)

var errManualPublication = errors.New("this destination needs a manual edit because setup cannot establish private same-volume publication")

func checkDestinationPublication(destination *inspectedParent) error {
	writable, err := canPublishEntry(destination)
	if err != nil || !writable {
		return errors.Join(errors.New("setup cannot change entries in the destination directory"), err)
	}
	return nil
}

func reviewPublication(account Account, stepPath, reviewedAncestry string) error {
	destination, err := openReviewedDirectoryOrMissing(stepPath, reviewedAncestry)
	if err != nil {
		return err
	}
	defer destination.parent.close()
	if err := checkDestinationPublication(destination.parent); err != nil {
		return err
	}
	return checkSetupRecoveryVolume(account, destination.parent.dir)
}

func checkSetupRecoveryVolume(account Account, destination *os.File) error {
	recovery, err := inspectParent(filepath.Join(account.stateRoot(), "backups", "captured"))
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	defer recovery.close()
	relative, err := filepath.Rel(account.stateRoot(), recovery.dir.Name())
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	if filepath.IsLocal(relative) {
		if err := useronly.VerifyOpen(recovery.dir); err != nil {
			return errors.Join(errManualPublication, err)
		}
	}
	writable, _, err := checkDirectoryWrite(recovery.dir)
	if err != nil || !writable {
		return errors.Join(errManualPublication, err)
	}
	return checkPublicationParents(destination, recovery.dir)
}

func checkPublicationParents(destination, recovery *os.File) error {
	destinationVolume, err := publicationVolume(destination)
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	recoveryVolume, err := publicationVolume(recovery)
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	if destinationVolume == "" || destinationVolume != recoveryVolume {
		return errManualPublication
	}
	return nil
}
