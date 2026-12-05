package developertools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/useronly"
)

var errManualPublication = errors.New("this destination needs a manual edit because setup cannot establish guarded file publication")

func checkDestinationPublication(destination *inspectedParent) error {
	writable, err := canPublishEntry(destination)
	if err != nil || !writable {
		return errors.Join(errors.New("setup cannot change entries in the destination directory"), err)
	}
	return nil
}

func checkStepDestinationPublication(destination *inspectedParent, step *pb.SetupJournalStep) error {
	if usesWindowsInPlace(step) {
		if len(destination.remaining) != 1 {
			return ErrReviewChanged
		}
		writable, err := inspectWritableWindowsFile(destination)
		if err != nil || !writable {
			return errors.Join(errors.New("setup cannot write the existing destination file"), err)
		}
		return nil
	}
	return checkDestinationPublication(destination)
}

func reviewPublication(account Account, step *pb.SetupJournalStep) error {
	destination, err := openReviewedDirectoryOrMissing(step.Path, step.ParentIdentity, nil)
	if err != nil {
		return err
	}
	defer destination.parent.close()
	if err := checkStepDestinationPublication(destination.parent, step); err != nil {
		return err
	}
	return checkSetupRecoveryVolume(account, destination.parent.dir, step)
}

func checkSetupRecoveryVolume(account Account, destination *os.File, step *pb.SetupJournalStep) error {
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
	return checkPublicationParents(destination, recovery.dir, step)
}

func checkPublicationParents(destination, recovery *os.File, step *pb.SetupJournalStep) error {
	return checkPublicationVolumes(destination, recovery, step, publicationVolume)
}

func checkPublicationVolumes(destination, recovery *os.File, step *pb.SetupJournalStep, volume func(*os.File) (string, error)) error {
	destinationVolume, err := volume(destination)
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	recoveryVolume, err := volume(recovery)
	if err != nil {
		return errors.Join(errManualPublication, err)
	}
	movesAcrossParents := runtime.GOOS != "windows" || step.RemoveFile
	if destinationVolume == "" || recoveryVolume == "" || movesAcrossParents && destinationVolume != recoveryVolume {
		return errManualPublication
	}
	return nil
}
