package developertools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"golang.org/x/sys/windows"
)

type inPlaceMode uint8

const (
	applyInPlace inPlaceMode = iota
	recoverInPlace
	restoreInPlace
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
	metadata, err := windowsMetadataFromStat(file, info)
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
	return w.updateInPlace(ctx, step, dst, recovery, contents.inPlaceContents, applyInPlace)
}

func (w fileWriter) updateInPlace(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, contents inPlaceContents, mode inPlaceMode) error {
	return w.retrySharing(ctx, step.Path, func(retry bool) error {
		if !retry && w.beforePublication != nil {
			w.beforePublication(step.Path)
		}
		return dst.write(func(dir *os.File, leaf string) error {
			if err := recovery.check(); err != nil {
				return err
			}
			if mode != restoreInPlace {
				if err := w.checkWriteEvidence(ctx, step); err != nil {
					return err
				}
			}
			file, err := setupfs.OpenExclusiveRegular(dir, leaf, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_OPEN)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			if err := w.updateInPlaceHandle(ctx, file, step, dst, recovery, contents, mode); err != nil {
				return err
			}
			return file.Close()
		})
	})
}

func (w fileWriter) updateInPlaceHandle(ctx context.Context, file *os.File, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, contents inPlaceContents, mode inPlaceMode) error {
	access, size, err := inspectInPlaceHandle(file, step.BeforeObjectId)
	if err != nil {
		return err
	}
	state := step.WindowsInPlace
	if err := w.store.retainPendingWindowsWrite(w.journal); err != nil {
		return err
	}
	if state == nil {
		if mode != applyInPlace || step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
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
		var point *pb.SetupWindowsWriteCheckpoint
		if mode != applyInPlace {
			original, err := matchesInPlaceArtifact(ctx, file, size, contents.original, contents.originalSize)
			if err != nil {
				return err
			}
			if original {
				if err := errors.Join(dst.check(), recovery.check()); err != nil {
					return err
				}
				state.Resolution = pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_RESTORED
				state.Pending = nil
				return w.persist()
			}
			desired, err := matchesInPlaceArtifact(ctx, file, size, contents.desired, contents.desiredSize)
			if err != nil {
				return err
			}
			if desired {
				if mode == restoreInPlace || state.RestoreBaseline != nil {
					if err := errors.Join(dst.check(), recovery.check()); err != nil {
						return err
					}
					state.Resolution = pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_PRESERVED_DESIRED
					state.Pending = nil
					return w.persist()
				}
				point = &pb.SetupWindowsWriteCheckpoint{DataOffset: size, FileSize: size}
			}
		}
		if point == nil {
			var err error
			point, err = matchingInPlaceCheckpoint(ctx, file, size, contents, state)
			if err != nil {
				return err
			}
		}
		point.WriteQuantum = 0
		state.Current, state.Pending = point, nil
		if mode == restoreInPlace && state.RestoreBaseline == nil {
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
	step.StagedProfileAccess = live.protection
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED
	return w.persist()
}

func matchesInPlaceArtifact(ctx context.Context, file *os.File, liveSize int64, artifact io.ReaderAt, size int64) (bool, error) {
	if liveSize != size {
		return false, nil
	}
	return equalInPlaceContents(ctx, io.NewSectionReader(file, 0, size), io.NewSectionReader(artifact, 0, size), size)
}

func (w fileWriter) writeInPlaceCheckpoints(ctx context.Context, file *os.File, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory, target io.ReaderAt, targetSize int64) error {
	state := step.WindowsInPlace
	quantum := windowsInPlaceQuantum(file)
	for next := nextInPlaceCheckpoint(state.Current, targetSize); next != nil; next = nextInPlaceCheckpoint(state.Current, targetSize) {
		if err := errors.Join(ctx.Err(), dst.check(), recovery.check()); err != nil {
			return err
		}
		if next.DataOffset > state.Current.DataOffset {
			next.WriteQuantum = quantum
		}
		state.Pending = next
		if err := w.persist(); err != nil {
			return err
		}
		if w.beforeInPlaceMutation != nil {
			w.beforeInPlaceMutation(step.Path)
		}
		check := func(size int64) error {
			if err := errors.Join(ctx.Err(), dst.check(), recovery.check()); err != nil {
				return err
			}
			access, liveSize, err := inspectInPlaceHandle(file, step.BeforeObjectId)
			if err != nil || access != state.AccessFingerprint || liveSize != size {
				return errors.Join(ErrReviewChanged, err)
			}
			return nil
		}
		if err := writeInPlaceCheckpoint(ctx, file, target, state.Current, next, check, w.afterInPlaceWrite); err != nil {
			return err
		}
		if w.afterInPlaceMutation != nil {
			w.afterInPlaceMutation(step.Path)
		}
		if err := check(next.FileSize); err != nil {
			return err
		}
		next.WriteQuantum = 0
		state.Current, state.Pending = next, nil
		if err := w.persist(); err != nil {
			return err
		}
	}
	return nil
}

func writeInPlaceCheckpoint(ctx context.Context, file *os.File, target io.ReaderAt, current, next *pb.SetupWindowsWriteCheckpoint, check func(int64) error, afterWrite func(int64)) error {
	offset, count := current.DataOffset, next.DataOffset-current.DataOffset
	if count == 0 {
		if err := check(current.FileSize); err != nil {
			return err
		}
		if err := file.Truncate(next.FileSize); err != nil {
			return err
		}
		return file.Sync()
	}
	if count < 0 || count > inPlaceWriteRange {
		return ErrReviewChanged
	}
	// Read the whole source range before touching the live handle. A short
	// artifact read must leave the current checkpoint intact.
	payload := make([]byte, count)
	if _, err := io.ReadFull(io.NewSectionReader(target, offset, count), payload); err != nil {
		return err
	}
	// The exclusive synchronous handle advances its file position after each
	// write. The evidence checks read metadata without moving that position.
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	for start := offset; start < next.DataOffset; {
		end := nextInPlaceWriteOffset(start, next.DataOffset, int64(next.WriteQuantum))
		if err := check(max(current.FileSize, start)); err != nil {
			return err
		}
		var size uint32
		if err := windows.WriteFile(windows.Handle(file.Fd()), payload[start-offset:end-offset], &size, nil); err != nil {
			return err
		}
		if size != uint32(end-start) {
			return io.ErrShortWrite
		}
		if afterWrite != nil {
			afterWrite(end)
		}
		if err := check(max(current.FileSize, end)); err != nil {
			return err
		}
		start = end
	}
	match, err := equalInPlaceContents(ctx, io.NewSectionReader(file, offset, count), bytes.NewReader(payload), count)
	if err != nil || !match {
		return errors.Join(ErrReviewChanged, err)
	}
	return file.Sync()
}

type windowsStorageInfo struct {
	logical, physical, performance, effective uint32
	flags, sectorOffset, partitionOffset      uint32
}

func windowsInPlaceQuantum(file *os.File) uint32 {
	handle := windows.Handle(file.Fd())
	var fileInfo windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &fileInfo) != nil ||
		fileInfo.FileAttributes&(windows.FILE_ATTRIBUTE_COMPRESSED|windows.FILE_ATTRIBUTE_ENCRYPTED|windows.FILE_ATTRIBUTE_SPARSE_FILE) != 0 {
		return 0
	}
	var storage windowsStorageInfo
	const fileStorageInfo = 16
	const storageAligned = 3
	if windows.GetFileInformationByHandleEx(handle, fileStorageInfo, (*byte)(unsafe.Pointer(&storage)), uint32(unsafe.Sizeof(storage))) != nil ||
		storage.flags&storageAligned != storageAligned || storage.sectorOffset != 0 || storage.partitionOffset != 0 ||
		!validInPlaceQuantum(int64(storage.effective)) || storage.logical == 0 || storage.effective%storage.logical != 0 ||
		storage.physical < storage.effective || storage.physical%storage.effective != 0 {
		return 0
	}
	return storage.effective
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
