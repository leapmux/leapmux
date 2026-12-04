package developertools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/windows"
)

type openedInPlaceContents struct {
	inPlaceContents
	backup, stage *os.File
}

func (c openedInPlaceContents) close() {
	_ = c.backup.Close()
	_ = c.stage.Close()
}

func openInPlaceContents(ctx context.Context, recovery *reviewedDirectory, step *pb.SetupJournalStep) (openedInPlaceContents, error) {
	var contents openedInPlaceContents
	if _, err := verifiedBackup(ctx, recovery, step); err != nil {
		return contents, errors.Join(ErrReviewChanged, err)
	}
	staged, err := observedEntry(ctx, recovery.parent.dir, "new", recovery.parent.ancestry)
	if err != nil {
		return contents, err
	}
	if err := checkStagedEntry(recovery, step, staged, step.BackupPath, stagedDigest(step)); err != nil {
		return contents, err
	}
	backup, err := setupfs.OpenExclusiveRegular(recovery.parent.dir, "backup", windows.GENERIC_READ, windows.FILE_OPEN)
	if err != nil {
		return contents, err
	}
	stage, err := setupfs.OpenExclusiveRegular(recovery.parent.dir, "new", windows.GENERIC_READ, windows.FILE_OPEN)
	if err != nil {
		_ = backup.Close()
		return contents, err
	}
	contents.backup, contents.stage = backup, stage
	snapshot := func(file *os.File, digest, objectID string) (int64, error) {
		info, err := file.Stat()
		if err != nil {
			return 0, err
		}
		state, err := readEntryFile(ctx, file, observedFile{}, false)
		if err != nil || state.digest != digest || state.identity.links != 1 || objectID != "" && state.identity.object != objectID {
			return 0, errors.Join(ErrReviewChanged, err)
		}
		return info.Size(), nil
	}
	originalSize, err := snapshot(backup, step.BeforeDigest, "")
	if err != nil {
		contents.close()
		return openedInPlaceContents{}, err
	}
	desiredSize, err := snapshot(stage, step.ExpectedDigest, step.WindowsStagedObjectId)
	if err != nil {
		contents.close()
		return openedInPlaceContents{}, err
	}
	contents.inPlaceContents = inPlaceContents{original: backup, desired: stage, originalSize: originalSize, desiredSize: desiredSize}
	return contents, nil
}

func inspectInPlaceHandle(file *os.File, objectID string) (string, int64, error) {
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	id, err := inspectIdentity(file)
	if err != nil || id.object != objectID || id.links != 1 || !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
		return "", 0, errors.Join(ErrReviewChanged, err)
	}
	metadata, err := readMetadata(file)
	if err != nil {
		return "", 0, err
	}
	access, err := fileAccessFingerprint(metadata)
	return access, info.Size(), err
}

func (w fileWriter) writeInPlace(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory) error {
	if state := step.WindowsInPlace; state != nil && (state.RestoreBaseline != nil || state.Resolution != pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED) {
		return ErrReviewChanged
	}
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		if err := w.prepare(ctx, step, dst, recovery); err != nil {
			return err
		}
	}
	if w.afterPrepared != nil && step.WindowsInPlace == nil {
		w.afterPrepared(step.Path)
	}
	contents, err := openInPlaceContents(ctx, recovery, step)
	if err != nil {
		return err
	}
	defer contents.close()
	return w.updateInPlace(ctx, step, dst, recovery, contents.inPlaceContents, false)
}

func (w fileWriter) updateInPlace(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, contents inPlaceContents, restore bool) error {
	return w.retrySharing(ctx, step.Path, func(retry bool) error {
		if !retry && w.beforePublication != nil {
			w.beforePublication(step.Path)
		}
		return dst.write(func(dir *os.File, leaf string) error {
			if err := recovery.check(); err != nil {
				return err
			}
			if !restore {
				if err := w.checkWriteEvidence(ctx, step); err != nil {
					return err
				}
			}
			file, err := setupfs.OpenExclusiveRegular(dir, leaf, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_OPEN)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			if err := w.updateInPlaceHandle(ctx, file, step, dst, recovery, contents, restore); err != nil {
				return err
			}
			return file.Close()
		})
	})
}

func (w fileWriter) updateInPlaceHandle(ctx context.Context, file *os.File, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, contents inPlaceContents, restore bool) error {
	access, size, err := inspectInPlaceHandle(file, step.BeforeObjectId)
	if err != nil {
		return err
	}
	state := step.WindowsInPlace
	if err := w.store.retainPendingWindowsWrite(w.journal); err != nil {
		return err
	}
	if state == nil {
		if restore || step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
			return ErrReviewChanged
		}
		before, err := readEntryFile(ctx, file, observedFile{ancestor: dst.parent.ancestry}, false)
		if err != nil || !captureMatches(before, step) || size != contents.originalSize {
			return errors.Join(ErrReviewChanged, err)
		}
		state = &pb.SetupWindowsInPlace{
			AccessFingerprint: access,
			Current:           &pb.SetupWindowsWriteCheckpoint{FileSize: size},
		}
		step.WindowsInPlace = state
		if err := w.persist(); err != nil {
			return err
		}
	} else {
		if access != state.AccessFingerprint {
			return ErrReviewChanged
		}
		point, err := matchingInPlaceCheckpoint(ctx, file, size, contents, state)
		if err != nil {
			return err
		}
		state.Current, state.Pending = point, nil
		if restore && state.RestoreBaseline == nil {
			if point.DataOffset == 0 && point.FileSize == contents.originalSize {
				state.Resolution = pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_RESTORED
				return w.persist()
			}
			state.RestoreBaseline = point
			state.Current = &pb.SetupWindowsWriteCheckpoint{FileSize: point.FileSize}
		}
		if err := w.persist(); err != nil {
			return err
		}
	}
	target, targetSize := contents.desired, contents.desiredSize
	if state.RestoreBaseline != nil {
		target, targetSize = contents.original, contents.originalSize
	}
	if err := w.writeInPlaceCheckpoints(ctx, file, step, dst, recovery, target, targetSize); err != nil {
		return err
	}
	matches, err := inPlaceCheckpointMatches(ctx, file, targetSize, contents, state, state.Current)
	if err != nil || !matches {
		return errors.Join(ErrReviewChanged, err)
	}
	if err := errors.Join(dst.check(), recovery.check()); err != nil {
		return err
	}
	if state.RestoreBaseline != nil {
		state.Resolution = pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_RESTORED
		return w.persist()
	}
	if w.afterPublication != nil {
		w.afterPublication(step.Path)
	}
	if w.checkPrerequisite != nil {
		if err := w.checkPrerequisite(); err != nil {
			return err
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	live, err := readEntryFile(ctx, file, observedFile{ancestor: dst.parent.ancestry}, false)
	if err != nil || !newContentMatches(live, step) {
		return errors.Join(ErrReviewChanged, err)
	}
	if len(step.ProfilePaths) != 0 {
		step.StagedProfileAccess = live.protection
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED
	return w.persist()
}

func (w fileWriter) writeInPlaceCheckpoints(ctx context.Context, file *os.File, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, target io.ReaderAt, targetSize int64) error {
	state := step.WindowsInPlace
	for next := nextInPlaceCheckpoint(state.Current, targetSize); next != nil; next = nextInPlaceCheckpoint(state.Current, targetSize) {
		if err := errors.Join(ctx.Err(), dst.check(), recovery.check()); err != nil {
			return err
		}
		state.Pending = next
		if err := w.persist(); err != nil {
			return err
		}
		if w.beforeInPlaceMutation != nil {
			w.beforeInPlaceMutation(step.Path)
		}
		access, size, err := inspectInPlaceHandle(file, step.BeforeObjectId)
		if err != nil || access != state.AccessFingerprint || size != state.Current.FileSize {
			return errors.Join(ErrReviewChanged, err)
		}
		if err := writeInPlaceCheckpoint(ctx, file, target, state.Current, next); err != nil {
			return err
		}
		if w.afterInPlaceMutation != nil {
			w.afterInPlaceMutation(step.Path)
		}
		access, size, err = inspectInPlaceHandle(file, step.BeforeObjectId)
		if err != nil || access != state.AccessFingerprint || size != next.FileSize {
			return errors.Join(ErrReviewChanged, err)
		}
		state.Current, state.Pending = next, nil
		if err := w.persist(); err != nil {
			return err
		}
	}
	return nil
}

func writeInPlaceCheckpoint(ctx context.Context, file *os.File, target io.ReaderAt, current, next *pb.SetupWindowsWriteCheckpoint) error {
	if next.DataOffset == current.DataOffset {
		if err := file.Truncate(next.FileSize); err != nil {
			return err
		}
	} else {
		offset, count := current.DataOffset, next.DataOffset-current.DataOffset
		n, err := io.Copy(io.NewOffsetWriter(file, offset), io.NewSectionReader(target, offset, count))
		if err != nil || n != count {
			return errors.Join(io.ErrUnexpectedEOF, err)
		}
		match, err := equalInPlaceContents(ctx, io.NewSectionReader(file, offset, count), io.NewSectionReader(target, offset, count), count)
		if err != nil || !match {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	return file.Sync()
}

func windowsLeafModeAllowsWrite(parent *inspectedParent) (bool, error) {
	file, err := setupfs.NativeEntry(parent.dir, parent.remaining[0], windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, synchronousEntry|windows.FILE_NON_DIRECTORY_FILE, windows.FILE_OPEN)
	if err != nil {
		return false, err
	}
	info, err := file.Stat()
	if err := errors.Join(err, file.Close()); err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
		return false, nil
	}
	return true, nil
}

func inspectWritableWindowsFile(parent *inspectedParent) (bool, error) {
	writable, err := windowsLeafModeAllowsWrite(parent)
	if err != nil || !writable {
		return false, err
	}
	file, err := setupfs.OpenExclusiveRegular(parent.dir, parent.remaining[0], windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_OPEN)
	if isSetupSharingViolation(err) {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, file.Close()
}

func (s journalStore) inPlaceFileEvidence(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep) (setupFileEvidence, error) {
	var evidence setupFileEvidence
	if step.StagedPath == "" {
		return evidence, nil
	}
	recovery, err := privateParent(s.recoveryPath(journal, step), false)
	if err != nil {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	defer recovery.parent.close()
	evidence.backupPath, err = verifiedBackup(ctx, recovery, step)
	if errors.Is(err, os.ErrNotExist) && step.BackupPath == "" {
		return evidence, nil
	}
	if err != nil {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	state := step.WindowsInPlace
	if state == nil {
		return evidence, nil
	}
	if state.Resolution != pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED {
		return evidence, ErrReviewChanged
	}
	contents, err := openInPlaceContents(ctx, recovery, step)
	if err != nil {
		return evidence, err
	}
	defer contents.close()
	dst, err := parentForStep(step, journal, nil, nil)
	if err != nil {
		return evidence, err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return evidence, ErrReviewChanged
	}
	file, err := setupfs.OpenEntry(dst.parent.dir, filepath.Base(step.Path), false)
	if err != nil {
		return evidence, err
	}
	defer func() { _ = file.Close() }()
	before, err := file.Stat()
	if err != nil {
		return evidence, err
	}
	access, size, err := inspectInPlaceHandle(file, step.BeforeObjectId)
	if err != nil || access != state.AccessFingerprint {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	point, err := matchingInPlaceCheckpoint(ctx, file, size, contents.inPlaceContents, state)
	if err != nil {
		return evidence, err
	}
	after, err := file.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return evidence, errors.Join(ErrReviewChanged, err)
	}
	evidence.published = state.RestoreBaseline == nil && nextInPlaceCheckpoint(point, contents.desiredSize) == nil
	return evidence, errors.Join(dst.check(), recovery.check())
}
