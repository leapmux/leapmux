package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"golang.org/x/sys/windows"
)

const newWindowsFileAccess = windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER

type windowsStageAccess struct {
	File   backupMetadata `json:"file"`
	Parent string         `json:"parent"`
}

func (w fileWriter) writeNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory) error {
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		if err := w.prepareNewWindowsFile(ctx, step, dst); err != nil {
			return err
		}
	}
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED && w.afterPrepared != nil {
		w.afterPrepared(step.Path)
	}
	return w.retrySharing(ctx, step.Path, func(retry bool) error {
		if !retry && w.beforePublication != nil {
			w.beforePublication(step.Path)
		}
		return dst.write(func(dir *os.File, leaf string) error {
			if err := w.checkWriteEvidence(ctx, step); err != nil {
				return err
			}
			file, err := setupfs.OpenExclusiveRegular(dir, leaf, newWindowsFileAccess, windows.FILE_OPEN)
			if errors.Is(err, os.ErrNotExist) {
				return w.publishNewWindowsFile(ctx, step, dst, leaf)
			}
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			return w.finishNewWindowsFile(ctx, step, dst, file)
		})
	})
}

func (w fileWriter) prepareNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory) error {
	return dst.write(func(dir *os.File, leaf string) error {
		present, err := observedEntry(ctx, dir, leaf, dst.parent.ancestry)
		if err != nil || present.missing == "" {
			return errors.Join(ErrReviewChanged, err)
		}
		step.StagedPath = filepath.Join(filepath.Dir(step.Path), ".leapmux-"+uuid.NewString()+".new")
		step.WindowsStagedObjectId, step.WindowsStagedAccess = "", nil
		step.ExpectedDigest = stagedDigest(step)
		if err := w.persist(); err != nil {
			return err
		}
		name := filepath.Base(step.StagedPath)
		// Create the empty file in the destination directory so NTFS assigns
		// its applicable inherited audit and access rules.
		file, err := setupfs.OpenExclusiveRegular(dir, name, newWindowsFileAccess, windows.FILE_CREATE)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		id, err := inspectIdentity(file)
		if err != nil || id.links != 1 {
			return errors.Join(ErrReviewChanged, err)
		}
		meta, err := readMetadata(file)
		if err != nil {
			return err
		}
		parent, err := storedFileAccess(dir)
		if err != nil {
			return err
		}
		step.WindowsStagedAccess, err = json.Marshal(windowsStageAccess{File: meta, Parent: parent})
		if err != nil {
			return err
		}
		step.WindowsStagedObjectId, step.AfterIdentity = id.object, id.object
		if err := w.persist(); err != nil {
			return err
		}
		// The scratch file is empty until its access becomes private. This
		// changes the DACL only and leaves the inherited SACL in place.
		if err := restrictWindowsStage(file); err != nil {
			return err
		}
		if err := writeWindowsStagePayload(file, step); err != nil {
			return err
		}
		if _, err := file.Seek(0, 0); err != nil {
			return err
		}
		written, err := readEntryFile(ctx, file, observedFile{}, false)
		if err != nil || !newContentMatches(written, step) {
			return errors.Join(ErrReviewChanged, err)
		}
		step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED
		return w.persist()
	})
}

func restrictWindowsStage(file *os.File) error {
	user, err := useronly.CurrentUserSID()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)", user))
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return err
	}
	return useronly.VerifyOpen(file)
}

func writeWindowsStagePayload(file *os.File, step *pb.SetupJournalStep) error {
	if step.StableSource == "" {
		if _, err := file.Write(step.ReviewedPayload); err != nil {
			return err
		}
		return file.Sync()
	}
	parent, err := inspectParent(step.StableSource)
	if err != nil {
		return err
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return ErrReviewChanged
	}
	source, err := setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	return copyVerified(source, file, step.ExpectedDigest)
}

func (w fileWriter) publishNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory, leaf string) error {
	if step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED || step.WindowsStagedObjectId == "" ||
		filepath.Dir(step.StagedPath) != filepath.Dir(step.Path) || !strings.HasPrefix(filepath.Base(step.StagedPath), ".leapmux-") {
		return ErrReviewChanged
	}
	file, err := setupfs.OpenExclusiveRegular(dst.parent.dir, filepath.Base(step.StagedPath), newWindowsFileAccess, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := useronly.VerifyOpen(file); err != nil {
		return err
	}
	staged, err := readEntryFile(ctx, file, observedFile{}, false)
	if err != nil || staged.identity.object != step.WindowsStagedObjectId || !newContentMatches(staged, step) {
		return errors.Join(ErrReviewChanged, err)
	}
	if _, err := readNewWindowsStageAccess(step, dst); err != nil {
		return err
	}
	if err := renameWindowsHandle(file, dst.parent.dir, leaf, false); err != nil {
		return err
	}
	return w.finishNewWindowsFile(ctx, step, dst, file)
}

func readNewWindowsStageAccess(step *pb.SetupJournalStep, dst *reviewedDirectory) (windowsStageAccess, error) {
	var expected windowsStageAccess
	err := json.Unmarshal(step.WindowsStagedAccess, &expected)
	if err != nil || expected.Parent == "" || len(expected.File.Security) == 0 {
		return expected, errors.Join(ErrReviewChanged, err)
	}
	parent, err := storedFileAccess(dst.parent.dir)
	if err != nil || parent != expected.Parent {
		return expected, errors.Join(ErrReviewChanged, err)
	}
	return expected, nil
}

func (w fileWriter) finishNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory, file *os.File) error {
	if step.WindowsStagedObjectId == "" || step.AfterIdentity != step.WindowsStagedObjectId {
		return ErrReviewChanged
	}
	if _, err := file.Seek(0, 0); err != nil {
		return err
	}
	live, err := readEntryFile(ctx, file, observedFile{ancestor: dst.parent.ancestry}, false)
	if err != nil || !newContentMatches(live, step) {
		return errors.Join(ErrReviewChanged, err)
	}
	expected, err := readNewWindowsStageAccess(step, dst)
	if err != nil {
		return err
	}
	current, err := readMetadata(file)
	if err != nil {
		return err
	}
	if !sameAccessMetadata(expected.File, current) {
		if step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
			return ErrReviewChanged
		}
		if err := useronly.VerifyOpen(file); err != nil {
			return errors.Join(ErrReviewChanged, err)
		}
		// The same object already inherited its audit rules. Restore only
		// the reviewed destination access after it reaches the final name.
		if err := copyAccessMetadata(nil, file, expected.File); err != nil {
			return err
		}
		current, err = readMetadata(file)
		if err != nil || !sameAccessMetadata(expected.File, current) {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if w.afterPublication != nil {
		w.afterPublication(step.Path)
	}
	if w.checkPrerequisite != nil {
		if err := w.checkPrerequisite(); err != nil {
			return err
		}
	}
	if err := dst.check(); err != nil {
		return err
	}
	// Read the live object's protection after the last prerequisite check.
	current, err = readMetadata(file)
	if err != nil || !sameAccessMetadata(expected.File, current) {
		return errors.Join(ErrReviewChanged, err)
	}
	step.StagedProfileAccess, err = fileAccessFingerprint(current)
	if err != nil {
		return err
	}
	if step.ManagedAfter != nil {
		step.ManagedAfter.InstalledObjectId = step.AfterIdentity
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED
	return w.persist()
}

func windowsNewFileAccessMatches(step *pb.SetupJournalStep, dst *reviewedDirectory, live observedFile) (bool, error) {
	expected, err := readNewWindowsStageAccess(step, dst)
	if err != nil {
		return false, err
	}
	fingerprint, err := fileAccessFingerprint(expected.File)
	return err == nil && fingerprint == live.protection, err
}

func checkPendingWindowsNewFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory, live observedFile) error {
	if _, err := readNewWindowsStageAccess(step, dst); err != nil {
		return err
	}
	path := step.Path
	if live.missing != "" {
		if filepath.Dir(step.StagedPath) != filepath.Dir(step.Path) || !strings.HasPrefix(filepath.Base(step.StagedPath), ".leapmux-") {
			return ErrReviewChanged
		}
		path = step.StagedPath
		var err error
		live, err = observedEntry(ctx, dst.parent.dir, filepath.Base(path), dst.parent.ancestry)
		if err != nil {
			return err
		}
	}
	if step.WindowsStagedObjectId == "" || step.WindowsStagedObjectId != live.identity.object || !newContentMatches(live, step) {
		return ErrReviewChanged
	}
	file, err := setupfs.OpenEntry(dst.parent.dir, filepath.Base(path), false)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	id, err := inspectIdentity(file)
	if err != nil || id != live.identity {
		return errors.Join(ErrReviewChanged, err)
	}
	return errors.Join(useronly.VerifyOpen(file), dst.check())
}
