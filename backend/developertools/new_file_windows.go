package developertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
	"golang.org/x/sys/windows"
)

const newWindowsFileAccess = windows.GENERIC_READ | windows.GENERIC_WRITE | windows.DELETE | windows.WRITE_DAC

type windowsStageAccess struct {
	File    backupMetadata `json:"file"`
	Parent  string         `json:"parent"`
	Private string         `json:"private,omitempty"`
}

func (w fileWriter) writeNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory) error {
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		resumingStage := step.StagedPath != ""
		if err := w.prepareNewWindowsFile(ctx, step, dst); err != nil {
			if resumingStage && errors.Is(err, ErrReviewChanged) {
				return errors.Join(errUnverifiedStage, err)
			}
			return fmt.Errorf("prepare the new file: %w", err)
		}
	}
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED && w.afterPrepared != nil {
		w.afterPrepared(step.Path)
	}
	err := w.retrySharing(ctx, step.Path, func(retry bool) error {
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
	if err != nil {
		return fmt.Errorf("publish the new file: %w", err)
	}
	return nil
}

func (w fileWriter) prepareNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory) error {
	return dst.write(func(dir *os.File, leaf string) error {
		present, err := observedEntry(ctx, dir, leaf, dst.parent.ancestry)
		if err != nil || present.missing == "" {
			return errors.Join(ErrReviewChanged, err)
		}
		if err := w.checkWriteEvidence(ctx, step); err != nil {
			return err
		}
		if step.StagedPath == "" {
			step.StagedPath = filepath.Join(filepath.Dir(step.Path), ".leapmux-"+uuid.NewString()+".new")
			step.ExpectedDigest = stagedDigest(step)
			if err := w.persist(); err != nil {
				return err
			}
		}
		name, err := windowsStageName(step)
		if err != nil {
			return err
		}
		create := step.WindowsStagedObjectId == ""
		disposition := uint32(windows.FILE_OPEN)
		var descriptor *windows.SECURITY_DESCRIPTOR
		if create {
			disposition = windows.FILE_CREATE
			if dst.skillCreation {
				private, err := windowsSkillChildNeedsPrivate(dir, false)
				if err != nil {
					return err
				}
				if private {
					descriptor, err = privateWindowsFileDescriptor()
					if err != nil {
						return err
					}
				}
			}
		}
		file, err := setupfs.OpenExclusiveRegularWithSecurity(dir, name, newWindowsFileAccess, disposition, descriptor)
		if err != nil {
			if create && errors.Is(err, os.ErrExist) {
				return ErrReviewChanged
			}
			return err
		}
		defer func() { _ = file.Close() }()
		if create {
			if err := w.saveNewWindowsStageIdentity(file, step, dst); err != nil {
				return err
			}
		}
		expected, empty, err := inspectNewWindowsStage(ctx, file, step, dst, true)
		if err != nil {
			return fmt.Errorf("verify the staged file before writing: %w", err)
		}
		if empty || expected.Private == "" {
			// The stage contains no payload until the private DACL is durable.
			// The DACL change leaves the inherited SACL in place.
			if err := restrictWindowsStage(file); err != nil {
				return err
			}
			if err := file.Sync(); err != nil {
				return err
			}
			expected.Private, err = windowsFileProtection(file)
			if err != nil {
				return err
			}
			if err := w.saveNewWindowsStageAccess(step, expected); err != nil {
				return err
			}
			if err := w.checkWriteEvidence(ctx, step); err != nil {
				return err
			}
			if err := writeWindowsStagePayload(file, step); err != nil {
				return err
			}
		}
		if _, _, err := inspectNewWindowsStage(ctx, file, step, dst, false); err != nil {
			return fmt.Errorf("verify the staged file after writing: %w", err)
		}
		step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED
		return w.persist()
	})
}

func windowsStageName(step *pb.SetupJournalStep) (string, error) {
	name := filepath.Base(step.StagedPath)
	id, prefix := strings.CutPrefix(name, ".leapmux-")
	id, suffix := strings.CutSuffix(id, ".new")
	if filepath.Dir(step.StagedPath) != filepath.Dir(step.Path) || !prefix || !suffix || !canonicalUUID(id) {
		return "", ErrReviewChanged
	}
	return name, nil
}

func (w fileWriter) saveNewWindowsStageIdentity(file *os.File, step *pb.SetupJournalStep, dst *reviewedDirectory) error {
	id, err := inspectIdentity(file)
	if err != nil || id.links != 1 {
		return errors.Join(ErrReviewChanged, err)
	}
	meta, err := readMetadata(file)
	if err != nil {
		return err
	}
	if dst.skillCreation {
		info, err := file.Stat()
		if err != nil || info.Size() != 0 {
			return errors.Join(ErrReviewChanged, err)
		}
		if err := checkWindowsSkillPublicationAccess(string(meta.Security)); err != nil {
			return err
		}
	}
	parent, err := storedFileAccess(dst.parent.dir)
	if err != nil {
		return err
	}
	step.WindowsStagedObjectId, step.AfterIdentity = id.object, id.object
	return w.saveNewWindowsStageAccess(step, windowsStageAccess{File: meta, Parent: parent})
}

func (w fileWriter) saveNewWindowsStageAccess(step *pb.SetupJournalStep, access windowsStageAccess) error {
	var err error
	step.WindowsStagedAccess, err = json.Marshal(access)
	if err != nil {
		return err
	}
	return w.persist()
}

func windowsFileProtection(file *os.File) (string, error) {
	meta, err := readMetadata(file)
	if err != nil {
		return "", err
	}
	return fileAccessFingerprint(meta)
}

func inspectNewWindowsStage(ctx context.Context, file *os.File, step *pb.SetupJournalStep, dst *reviewedDirectory, preparing bool) (windowsStageAccess, bool, error) {
	expected, err := readNewWindowsStageAccess(step, dst)
	if err != nil {
		return expected, false, err
	}
	if _, err := file.Seek(0, 0); err != nil {
		return expected, false, err
	}
	staged, err := readEntryFile(ctx, file, observedFile{}, false)
	if err != nil || step.WindowsStagedObjectId == "" || staged.identity.object != step.WindowsStagedObjectId || staged.identity.links != 1 {
		return expected, false, errors.Join(ErrReviewChanged, err)
	}
	empty := staged.digest == blockDigest("")
	if expected.Private != "" && staged.protection == expected.Private && (newContentMatches(staged, step) || preparing && empty) {
		return expected, empty, useronly.VerifyOpen(file)
	}
	if preparing && empty && expected.Private == "" {
		inherited, err := fileAccessFingerprint(expected.File)
		if err != nil {
			return expected, false, err
		}
		if staged.protection == inherited || emptyStageHasReviewedOwner(file, expected.File) {
			return expected, true, nil
		}
	}
	if staged.digest != step.ExpectedDigest && !(preparing && empty) {
		return expected, false, fmt.Errorf("the staged contents differ from the reviewed file: %w", ErrReviewChanged)
	}
	return expected, false, fmt.Errorf("the stage no longer has the reviewed protection: %w", ErrReviewChanged)
}

// A crash between restricting the empty stage and saving its private
// fingerprint leaves no payload. Only the reviewed owner and group can
// re-establish the private DACL on that same recorded object.
func emptyStageHasReviewedOwner(file *os.File, expected backupMetadata) bool {
	if useronly.VerifyOpen(file) != nil {
		return false
	}
	current, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	original, err := windows.SecurityDescriptorFromString(string(expected.Security))
	if err != nil {
		return false
	}
	owner, _, err := current.Owner()
	wantOwner, _, ownerErr := original.Owner()
	group, _, groupErr := current.Group()
	wantGroup, _, wantGroupErr := original.Group()
	return errors.Join(err, ownerErr, groupErr, wantGroupErr) == nil && owner != nil && wantOwner != nil && group != nil && wantGroup != nil && owner.Equals(wantOwner) && group.Equals(wantGroup)
}

// privateWindowsFileDescriptor supplies a protected DACL without changing
// native audit inheritance.
func privateWindowsFileDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := useronly.CurrentUserSID()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)", user))
}

func restrictWindowsStage(file *os.File) error {
	sd, err := privateWindowsFileDescriptor()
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
	if step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		return ErrReviewChanged
	}
	name, err := windowsStageName(step)
	if err != nil {
		return err
	}
	file, err := setupfs.OpenExclusiveRegular(dst.parent.dir, name, newWindowsFileAccess, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if _, _, err := inspectNewWindowsStage(ctx, file, step, dst, false); err != nil {
		return err
	}
	// An adjacent stage is not a started publication. Index the admission
	// before the first change to the final name.
	if err := w.store.retainPendingWindowsWrite(w.journal); err != nil {
		return err
	}
	if err := w.checkWriteEvidence(ctx, step); err != nil {
		return err
	}
	if err := dst.check(); err != nil {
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
	if dst.skillCreation {
		if err := checkWindowsSkillPublicationAccess(string(expected.File.Security)); err != nil {
			return expected, errors.Join(ErrReviewChanged, err)
		}
	}
	return expected, checkNewWindowsParentAccess(dst, expected.Parent)
}

func checkNewWindowsParentAccess(dst *reviewedDirectory, expected string) error {
	parent, err := storedFileAccess(dst.parent.dir)
	if err != nil || parent != expected {
		return fmt.Errorf("the destination directory's access rules no longer match the review: %w", errors.Join(ErrReviewChanged, err))
	}
	return nil
}

// Keep the exact access comparison. Report the part that differed without
// disclosing account identifiers or the contents of access rules.
func verifyNewWindowsFileAccess(file *os.File, expected backupMetadata) (backupMetadata, error) {
	current, err := readMetadata(file)
	if err != nil {
		return current, errors.Join(ErrReviewChanged, err)
	}
	if sameAccessMetadata(expected, current) {
		return current, nil
	}
	if expected.Mode != current.Mode {
		return current, fmt.Errorf("the file attributes differ from the reviewed attributes: %w", ErrReviewChanged)
	}
	return current, fmt.Errorf("the file's %s differs from the reviewed value: %w", windowsAccessField(expected, current), ErrReviewChanged)
}

func windowsAccessField(expected, current backupMetadata) string {
	before, beforeErr := windows.SecurityDescriptorFromString(string(expected.Security))
	after, afterErr := windows.SecurityDescriptorFromString(string(current.Security))
	if beforeErr != nil || afterErr != nil {
		return "access descriptor"
	}
	beforeOwner, _, beforeErr := before.Owner()
	afterOwner, _, afterErr := after.Owner()
	if beforeErr != nil || afterErr != nil || beforeOwner == nil || afterOwner == nil || !beforeOwner.Equals(afterOwner) {
		return "owner"
	}
	beforeGroup, _, beforeErr := before.Group()
	afterGroup, _, afterErr := after.Group()
	if beforeErr != nil || afterErr != nil || beforeGroup == nil || afterGroup == nil || !beforeGroup.Equals(afterGroup) {
		return "primary group"
	}
	beforeControl, _, beforeErr := before.Control()
	afterControl, _, afterErr := after.Control()
	if beforeErr != nil || afterErr != nil {
		return "access-control state"
	}
	if beforeControl != afterControl {
		return fmt.Sprintf("access-control state (reviewed %#x, observed %#x)", beforeControl, afterControl)
	}
	return "encoded access list"
}

func (w fileWriter) finishNewWindowsFile(ctx context.Context, step *pb.SetupJournalStep, dst *reviewedDirectory, file *os.File) error {
	if step.WindowsStagedObjectId == "" || step.AfterIdentity != step.WindowsStagedObjectId {
		return fmt.Errorf("the saved file identity differs from the staged object: %w", ErrReviewChanged)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return err
	}
	live, err := readEntryFile(ctx, file, observedFile{ancestor: dst.parent.ancestry}, false)
	if err != nil || !newContentMatches(live, step) {
		return fmt.Errorf("verify the contents and identity of the published file: %w", errors.Join(ErrReviewChanged, err))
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
			return fmt.Errorf("the published file's access rules changed after setup: %w", ErrReviewChanged)
		}
		if expected.Private == "" || live.protection != expected.Private {
			return fmt.Errorf("the published file no longer has the reviewed staging permissions: %w", ErrReviewChanged)
		}
		if err := useronly.VerifyOpen(file); err != nil {
			return errors.Join(ErrReviewChanged, err)
		}
		if err := w.checkWriteEvidence(ctx, step); err != nil {
			return err
		}
		if err := dst.check(); err != nil {
			return err
		}
		if err := verifyNewWindowsFileStreams(file); err != nil {
			return fmt.Errorf("verify the file streams before restoring access: %w", err)
		}
		if err := checkNewWindowsParentAccess(dst, expected.Parent); err != nil {
			return err
		}
		// The same object already inherited its audit rules. Restore only
		// the reviewed destination access after it reaches the final name.
		if err := setWindowsAccessMetadata(file, expected.File, windows.DACL_SECURITY_INFORMATION); err != nil {
			return fmt.Errorf("restore the reviewed file access list: %w", err)
		}
		if _, err := verifyNewWindowsFileAccess(file, expected.File); err != nil {
			return fmt.Errorf("restore inherited access on the published file: %w", err)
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
	current, err = verifyNewWindowsFileAccess(file, expected.File)
	if err != nil {
		return fmt.Errorf("verify access after publication: %w", err)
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
	name, err := windowsStageName(step)
	if err != nil || len(dst.parent.remaining) != 1 {
		return errors.Join(ErrReviewChanged, err)
	}
	if live.missing == "" {
		if step.Progress < pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED || !newContentMatches(live, step) {
			return ErrReviewChanged
		}
		expected, err := readNewWindowsStageAccess(step, dst)
		if err != nil {
			return err
		}
		inherited, err := fileAccessFingerprint(expected.File)
		if err != nil || live.protection != inherited && live.protection != expected.Private {
			return errors.Join(ErrReviewChanged, err)
		}
		return dst.check()
	}
	file, err := setupfs.OpenEntry(dst.parent.dir, name, false)
	if step.WindowsStagedObjectId == "" {
		if errors.Is(err, os.ErrNotExist) {
			return dst.check()
		}
		if file != nil {
			_ = file.Close()
		}
		return errors.Join(ErrReviewChanged, err)
	}
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	defer func() { _ = file.Close() }()
	_, _, err = inspectNewWindowsStage(ctx, file, step, dst, step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED)
	return errors.Join(err, dst.check())
}

// The default payload digest does not cover named streams. Check the open
// object before an operation could expose or discard an intervening stream.
func verifyNewWindowsFileStreams(file *os.File) error {
	handle := windows.Handle(file.Fd())
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return err
	}
	const namedStreams = 0x00040000
	if flags&namedStreams == 0 {
		return nil
	}
	// A buffer for one unnamed stream is sufficient. A longer list fails
	// the check without reading or retaining the independent stream names.
	var stream struct {
		Next, NameBytes  uint32
		Size, Allocation int64
		Name             [8]uint16
	}
	const fileStreamInfo = 7
	err := windows.GetFileInformationByHandleEx(handle, fileStreamInfo, (*byte)(unsafe.Pointer(&stream)), uint32(unsafe.Sizeof(stream)))
	if errors.Is(err, windows.ERROR_HANDLE_EOF) {
		return nil
	}
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	if stream.Next != 0 || stream.NameBytes != 0 &&
		(stream.NameBytes != 14 || windows.UTF16ToString(stream.Name[:7]) != "::$DATA") {
		return ErrReviewChanged
	}
	return nil
}
