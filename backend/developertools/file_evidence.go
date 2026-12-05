package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func captureMatches(o observedFile, step *pb.SetupJournalStep) bool {
	o.ancestor = step.ParentIdentity
	return o.missing == "" && o.identity.object == step.BeforeObjectId && o.digest == step.BeforeDigest && o.identity.links == 1 && o.revision() == step.BeforeIdentity
}

func newContentMatches(o observedFile, step *pb.SetupJournalStep) bool {
	if step.RemoveFile && step.AfterIdentity == "" {
		return o.missing != ""
	}
	if saved := step.WindowsInPlace; saved != nil && (saved.AccessFingerprint == "" || saved.AccessFingerprint != o.protection) {
		return false
	}
	access := o.access
	if step.WindowsInPlace != nil || len(step.WindowsStagedAccess) != 0 {
		access = o.protection
	}
	return o.missing == "" && o.identity.object == step.AfterIdentity && o.identity.links == 1 && o.digest == step.ExpectedDigest &&
		(step.StagedProfileAccess == "" || access == step.StagedProfileAccess)
}

func committedFileMatches(path string, file observedFile, journal *pb.SetupJournal, step *pb.SetupJournalStep) bool {
	if step.GetProgress() != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED || !newContentMatches(file, step) {
		return false
	}
	dst, err := parentForStep(step, journal, nil, nil)
	if err != nil {
		return false
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return false
	}
	if dst.parent.ancestry == file.ancestor {
		return true
	}
	for _, alias := range step.ProfilePaths {
		if samePath(alias.Path, path) && alias.ParentIdentity == file.ancestor {
			return true
		}
	}
	return false
}

type setupFileEvidence struct {
	backupPath            string
	capturePath           string
	unverifiedCapturePath string
	published             bool
}

// fileEvidence observes completed effects under the account lock. It never
// creates a missing directory, stages a file or performs a pending write.
func (s journalStore) fileEvidence(ctx context.Context, j *pb.SetupJournal, step *pb.SetupJournalStep) (setupFileEvidence, error) {
	var evidence setupFileEvidence
	if err := s.validateRecoveryOrigin(ctx, j, step); err != nil {
		return evidence, err
	}
	if usesWindowsInPlace(step) {
		return s.inPlaceFileEvidence(ctx, j, step)
	}
	if usesWindowsNewFile(step) && step.StagedPath != "" {
		return s.newWindowsFileEvidence(ctx, j, step)
	}
	if step.StagedPath == "" && step.CapturePath == "" {
		return evidence, nil
	}
	recovery, err := privateParent(s.recoveryPath(j, step), false)
	if err != nil {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	defer recovery.parent.close()
	var backupErr error
	if step.BeforeObjectId != "" {
		evidence.backupPath, err = verifiedBackup(ctx, recovery, step)
		if err != nil && (!errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrReviewChanged) || step.BackupPath != "") {
			backupErr = errors.Join(ErrReviewChanged, err)
		}
	}
	if step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		return evidence, backupErr
	}
	var captured observedFile
	if step.BeforeObjectId != "" {
		captured, err = observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
		if err != nil {
			return evidence, errors.Join(backupErr, ErrReviewChanged, err)
		}
		if step.CapturePlaceholderIdentity != "" {
			slot, slotErr := recoverySlotIdentity(recovery.parent.dir, "captured")
			if slotErr != nil && !errors.Is(slotErr, os.ErrNotExist) {
				return evidence, slotErr
			}
			if slotErr == nil && slot.object != step.CapturePlaceholderIdentity {
				if err := recovery.check(); err != nil {
					return evidence, err
				}
				if slot.object == step.BeforeObjectId && slot.links == 1 {
					evidence.capturePath = recovery.path
				} else if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
					// Capture may have taken a different entry before the process
					// recorded its identity. A replacement of a recorded capture
					// provides no evidence of the file this operation retained.
					evidence.unverifiedCapturePath = recovery.path
				}
			}
		}
	}
	if backupErr != nil {
		return evidence, backupErr
	}
	dst, err := parentForStep(step, j, nil, nil)
	if err != nil {
		return evidence, err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return evidence, nil
	}
	live, err := observedEntry(ctx, dst.parent.dir, filepath.Base(step.Path), dst.parent.ancestry)
	if err != nil {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	originalCaptured := step.BeforeObjectId != "" && captureMatches(captured, step)
	if step.BeforeObjectId != "" && !originalCaptured && (step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED ||
		!matchesCapturePlaceholder(captured, step) || !captureMatches(live, step)) {
		return evidence, ErrReviewChanged
	}
	if newContentMatches(live, step) && len(step.WindowsStagedAccess) != 0 {
		matches, err := windowsNewFileAccessMatches(step, dst, live)
		if err != nil || !matches {
			return evidence, err
		}
	}
	if newContentMatches(live, step) && (step.BeforeObjectId == "" || originalCaptured) {
		if err := errors.Join(dst.check(), recovery.check(), checkCommandSource(ctx, j, step, systemSourceTrusted)); err != nil {
			return evidence, err
		}
		evidence.published = true
	} else if step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED ||
		(live.missing == "" && (originalCaptured || step.BeforeObjectId == "")) {
		return evidence, ErrReviewChanged
	}
	return evidence, nil
}

func (s journalStore) checkPendingFile(ctx context.Context, j *pb.SetupJournal, step *pb.SetupJournalStep) error {
	evidence, err := s.fileEvidence(ctx, j, step)
	if err != nil || evidence.published {
		return err
	}
	if err := checkCommandSource(ctx, j, step, systemSourceTrusted); err != nil {
		return err
	}
	dst, err := parentForStep(step, j, nil, nil)
	if err != nil {
		return err
	}
	defer dst.parent.close()
	if err := checkSetupRecoveryVolume(s.account, dst.parent.dir, step); err != nil {
		return err
	}
	before := observedFile{missing: filepath.Join(dst.parent.remaining...)}
	if len(dst.parent.remaining) == 1 {
		before, err = observedEntry(ctx, dst.parent.dir, filepath.Base(step.Path), dst.parent.ancestry)
		if err != nil {
			return err
		}
	}
	if step.BeforeObjectId != "" && !captureMatches(before, step) &&
		(step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED || usesWindowsInPlace(step) && step.WindowsInPlace == nil) {
		return ErrReviewChanged
	}
	if usesWindowsNewFile(step) && step.StagedPath != "" {
		return checkPendingWindowsNewFile(ctx, step, dst, before)
	}
	if step.BeforeObjectId == "" && before.missing == "" {
		return ErrReviewChanged
	}
	if step.StagedPath == "" || usesWindowsInPlace(step) && step.WindowsInPlace != nil {
		return nil
	}
	recovery, err := privateParent(s.recoveryPath(j, step), false)
	if err != nil {
		return err
	}
	defer recovery.parent.close()
	if step.BeforeObjectId != "" && step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED && !usesWindowsInPlace(step) {
		slot, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
		if err != nil {
			return err
		}
		if slot.missing != "" && step.CapturePlaceholderIdentity != "" {
			if err := checkedCaptureSeed(ctx, recovery, step); err != nil {
				return err
			}
		} else if slot.missing == "" && !matchesCapturePlaceholder(slot, step) {
			return ErrReviewChanged
		}
	}
	if step.RemoveFile {
		return nil
	}
	staged, err := observedEntry(ctx, recovery.parent.dir, "new", recovery.parent.ancestry)
	if err != nil {
		return err
	}
	if staged.missing != "" && step.AfterIdentity == "" && step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		return nil
	}
	return checkStagedEntry(recovery, step, staged, evidence.backupPath, stagedDigest(step))
}
