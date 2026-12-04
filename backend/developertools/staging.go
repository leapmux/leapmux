package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
)

func stageReplacement(ctx context.Context, recovery *reviewedDirectory, dst *reviewedDirectory, step *pb.SetupJournalStep) error {
	if step.RemoveFile {
		return nil
	}
	stageName := filepath.Base(step.StagedPath)
	staged, err := observedEntry(ctx, recovery.parent.dir, stageName, recovery.parent.ancestry)
	if err != nil {
		return err
	}
	step.ExpectedDigest = stagedDigest(step)
	if staged.missing != "" && (step.AfterIdentity != "" || step.WindowsStagedObjectId != "") {
		return ErrReviewChanged
	}
	if staged.missing != "" {
		if err := createStagedFile(recovery, dst, step, stageName); err != nil {
			return err
		}
		staged, err = observedEntry(ctx, recovery.parent.dir, stageName, recovery.parent.ancestry)
		if err != nil {
			return err
		}
	}
	if err := checkStagedEntry(recovery, step, staged, step.BackupPath, step.ExpectedDigest); err != nil {
		return err
	}
	if usesWindowsInPlace(step) {
		step.WindowsStagedObjectId = staged.identity.object
		step.AfterIdentity = step.BeforeObjectId
		if step.ManagedAfter != nil {
			step.ManagedAfter.InstalledObjectId = step.AfterIdentity
		}
		return syncDirectoryHandle(recovery.parent.dir)
	}
	if staged.mode.IsRegular() {
		if staged.access == "" || step.StagedProfileAccess != "" && step.StagedProfileAccess != staged.access {
			return ErrReviewChanged
		}
		step.StagedProfileAccess = staged.access
	}
	step.AfterIdentity = staged.identity.object
	if step.ManagedAfter != nil {
		step.ManagedAfter.InstalledObjectId = step.AfterIdentity
	}
	return syncDirectoryHandle(recovery.parent.dir)
}

func stagedDigest(step *pb.SetupJournalStep) string {
	if step.StableSource == "" {
		return step.ExpectedDigest
	}
	if runtime.GOOS == "windows" {
		return step.ManagedAfter.GetInstalledDigest()
	}
	return blockDigest(step.StableSource)
}

func createStagedFile(recovery, dst *reviewedDirectory, step *pb.SetupJournalStep, stageName string) error {
	if step.StableSource != "" && runtime.GOOS != "windows" {
		return recovery.write(func(dir *os.File, _ string) error {
			return stageCommandLink(dir, stageName, step.StableSource)
		})
	}
	return recovery.write(func(dir *os.File, _ string) error {
		temp := stageName
		if usesWindowsInPlace(step) {
			temp = ".new-" + uuid.NewString()
		}
		f, err := createRegularEntry(dir, temp, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		if step.StableSource != "" {
			srcp, err := inspectParent(step.StableSource)
			if err != nil {
				return err
			}
			defer srcp.close()
			if len(srcp.remaining) != 1 {
				return ErrReviewChanged
			}
			src, err := setupfs.OpenEntry(srcp.dir, srcp.remaining[0], false)
			if err != nil {
				return err
			}
			defer func() { _ = src.Close() }()
			if err := copyVerified(src, f, step.ExpectedDigest); err != nil {
				return err
			}
		} else {
			if _, err := f.Write(step.ReviewedPayload); err != nil {
				return err
			}
			if step.BeforeObjectId != "" && !usesWindowsInPlace(step) {
				source, err := setupfs.OpenEntry(dst.parent.dir, filepath.Base(step.Path), false)
				if err != nil {
					return err
				}
				defer func() { _ = source.Close() }()
				meta, err := readMetadata(source)
				if err != nil {
					return err
				}
				if err := copyAccessMetadata(source, f, meta); err != nil {
					return err
				}
				got, err := readMetadata(f)
				if err != nil {
					return err
				}
				if !sameAccessMetadata(meta, got) {
					return errors.New("the staged file did not preserve the original access permissions")
				}
			}
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
		if temp != stageName {
			return publishExclusive(dir, temp, dir, stageName)
		}
		return nil
	})
}

func checkStagedEntry(recovery *reviewedDirectory, step *pb.SetupJournalStep, staged observedFile, backupPath, expectedDigest string) error {
	expectedObject := step.AfterIdentity
	if usesWindowsInPlace(step) {
		expectedObject = step.WindowsStagedObjectId
	}
	if staged.missing != "" || staged.identity.links != 1 || staged.digest != expectedDigest ||
		!usesWindowsInPlace(step) && step.StagedProfileAccess != "" && staged.access != step.StagedProfileAccess ||
		(expectedObject != "" && expectedObject != staged.identity.object) {
		return ErrReviewChanged
	}
	if step.StableSource != "" && runtime.GOOS != "windows" {
		if !matchesReviewedSymlink(staged.link, step.StableSource) {
			return ErrReviewChanged
		}
		return nil
	}
	if !staged.mode.IsRegular() {
		return ErrReviewChanged
	}
	file, err := setupfs.OpenEntry(recovery.parent.dir, "new", false)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	id, err := inspectIdentity(file)
	if err != nil || id != staged.identity {
		return errors.Join(ErrReviewChanged, err)
	}
	if backupPath == "" || step.StableSource != "" || usesWindowsInPlace(step) {
		return useronly.VerifyOpen(file)
	}
	original, err := readBackupMetadata(recovery)
	if err != nil {
		return err
	}
	meta, err := readMetadata(file)
	if err != nil {
		return err
	}
	if !sameAccessMetadata(original, meta) {
		return ErrReviewChanged
	}
	return nil
}
