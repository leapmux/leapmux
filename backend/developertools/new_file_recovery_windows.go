package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/windows"
)

func (s journalStore) newWindowsFileEvidence(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep) (setupFileEvidence, error) {
	var evidence setupFileEvidence
	if step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		return evidence, nil
	}
	dst, err := parentForStep(step, journal, nil, nil)
	if err != nil {
		return evidence, err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return evidence, ErrReviewChanged
	}
	live, err := observedEntry(ctx, dst.parent.dir, filepath.Base(step.Path), dst.parent.ancestry)
	if err != nil || live.missing != "" {
		return evidence, err
	}
	if err := checkPendingWindowsNewFile(ctx, step, dst, live); err != nil {
		return evidence, err
	}
	evidence.published, err = windowsNewFileAccessMatches(step, dst, live)
	if err == nil && evidence.published {
		err = checkCommandSource(ctx, journal, step, systemSourceTrusted)
	}
	return evidence, err
}

func (w fileWriter) recoverNewWindowsStep(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem, reviewOnly bool) (bool, error) {
	published, err := w.reconcileNewWindowsFile(ctx, step, reviewOnly)
	if ctx.Err() != nil {
		return published, ctx.Err()
	}
	if isSetupSharingViolation(err) {
		return true, nil
	}
	if !published && err == nil {
		// An adjacent stage alone is for explicit Resume. Startup must
		// never publish the absent final name.
		return false, nil
	}
	switch {
	case err != nil:
		staleItem(item)
		item.Detail = "Setup could not verify the published file. It kept the live file."
	case reviewOnly:
		staleItem(item)
		item.Detail = "Setup kept the file and its permissions when authorization ended. Review it again to finish setup."
	default:
		if err := w.commitRecoveredFileMetadata(ctx, step, item); err != nil {
			return true, err
		}
		item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
		item.Detail = "Setup finished the published file’s access rules."
		if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_RESUME {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		}
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
	return true, nil
}

func (w fileWriter) reconcileNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, reviewOnly bool) (bool, error) {
	if err := w.store.validateRecoveryOrigin(ctx, w.journal, step); err != nil {
		return false, err
	}
	if err := validateDestinationPath(w.store.account, step.Path); err != nil {
		return false, err
	}
	dst, err := parentForStep(step, w.journal, nil, nil)
	if err != nil {
		return false, err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return false, ErrReviewChanged
	}
	published := false
	err = dst.write(func(dir *os.File, leaf string) error {
		if reviewOnly {
			// A standard account cannot establish whether an audit rule changed.
			// Ending authorization leaves the complete object at its current name.
			id, err := recoverySlotIdentity(dir, leaf)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			published = true
			if id.object != step.WindowsStagedObjectId || id.links != 1 {
				return ErrReviewChanged
			}
			return nil
		}
		file, err := setupfs.OpenExclusiveRegular(dir, leaf, newWindowsFileAccess, windows.FILE_OPEN)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		published = true
		defer func() { _ = file.Close() }()
		if err := w.checkWriteEvidence(ctx, step); err != nil {
			return err
		}
		return w.finishNewWindowsFile(ctx, step, dst, file)
	})
	return published, err
}
