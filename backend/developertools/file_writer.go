package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func isNewSkillStep(step *pb.SetupJournalStep, j *pb.SetupJournal) bool {
	if step.RemoveFile || step.BeforeObjectId != "" {
		return false
	}
	return slices.ContainsFunc(j.GetReceipt().GetItems(), func(item *pb.SetupResultItem) bool {
		if item.GetChangeId() != step.ChangeId {
			return false
		}
		switch step.Operation {
		case pb.SetupStepOperation_SETUP_STEP_OPERATION_CREATE_DIRECTORY:
			return item.GetKey().GetSkillTarget() != ""
		case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE,
			pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER,
			pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_REVIEWED_SKILL_MARKER:
			return item.GetKey().GetSkillName() != ""
		default:
			return false
		}
	})
}

func checkCreatedSkillDirectory(dir *os.File, expected *pb.SetupCreatedDirectory) error {
	access, err := windowsSkillPublicationObjectAccess(dir, expected.ObjectId)
	if err != nil || skillDirectoryAccessFingerprint(access) != expected.AccessFingerprint {
		return errors.Join(ErrReviewChanged, err)
	}
	return nil
}

func parentForStep(step *pb.SetupJournalStep, j *pb.SetupJournal, persist func() error, afterCreate func(string)) (*reviewedDirectory, error) {
	dir := filepath.Dir(step.Path)
	for range step.MissingParentComponents {
		dir = filepath.Dir(dir)
	}
	skillCreation := runtime.GOOS == "windows" && isNewSkillStep(step, j)
	var checkHome func(*os.File) error
	if step.CreateSkillRoot != "" {
		if !skillCreation || !pathBelow(step.CreateSkillRoot, step.Path) {
			return nil, ErrReviewChanged
		}
		profile, err := nativeSkillCreationProfile(step.CreateSkillRoot)
		if err != nil {
			return nil, errors.Join(ErrReviewChanged, err)
		}
		if !samePath(dir, profile.home) {
			return nil, ErrReviewChanged
		}
		checkHome = profile.checkHome
	}
	var check func(*os.File) error
	if skillCreation {
		initialParent := dir
		check = func(opened *os.File) error {
			if samePath(opened.Name(), initialParent) {
				if checkHome != nil {
					return checkHome(opened)
				}
				return checkSkillDirectory(opened)
			}
			if !pathBelow(initialParent, opened.Name()) {
				return nil
			}
			for _, entry := range j.CreatedDirectories {
				if samePath(opened.Name(), entry.Path) {
					return checkCreatedSkillDirectory(opened, entry)
				}
			}
			return ErrReviewChanged
		}
	}
	ancestry := step.ParentIdentity
	for _, component := range step.MissingParentComponents {
		next := filepath.Join(dir, component)
		parent, err := openReviewedDirectoryChecked(next, ancestry, check)
		if err != nil {
			return nil, err
		}
		parent.skillCreation = skillCreation
		var prior *pb.SetupCreatedDirectory
		for _, entry := range j.CreatedDirectories {
			if entry.Path == next {
				prior = entry
				break
			}
		}
		if prior == nil && persist == nil {
			parent.parent.close()
			return openReviewedDirectoryOrMissing(step.Path, ancestry, check)
		}
		if prior == nil {
			prior, err = parent.stageDirectory(j, persist)
		}
		if err == nil {
			err = parent.finishDirectory(prior, persist, afterCreate)
		}
		parent.parent.close()
		if errors.Is(err, errDirectoryStaged) && persist == nil {
			return openReviewedDirectoryOrMissing(step.Path, ancestry, check)
		}
		if err != nil {
			return nil, err
		}
		id := prior.ObjectId
		ancestry = digestParts(ancestry, id)
		dir = next
	}
	reviewed, err := openReviewedDirectoryChecked(step.Path, ancestry, check)
	if err != nil {
		return nil, err
	}
	reviewed.skillCreation = skillCreation
	reviewed.profilePaths, _ = startupPathsThroughCreatedParent(step.ProfilePaths, step.ParentIdentity, ancestry)
	if len(step.MissingParentComponents) == 0 {
		reviewed.profilePhysicalKeys = step.PhysicalKeys
	}
	if len(reviewed.profilePaths) != 0 {
		if err := reviewed.check(); err != nil {
			reviewed.parent.close()
			return nil, err
		}
	}
	return reviewed, nil
}

func openReviewedDirectoryOrMissing(path, ancestry string, check func(*os.File) error) (*reviewedDirectory, error) {
	parent, err := inspectParentChecked(path, nil, check)
	if err != nil {
		return nil, err
	}
	if parent.ancestry != ancestry {
		parent.close()
		return nil, ErrReviewChanged
	}
	return &reviewedDirectory{path: path, parent: parent, checkDirectory: check}, nil
}

var errUncertainCapture = errors.New("the captured original no longer matches the reviewed file")
var errUnverifiedStage = errors.New("cannot verify the staged file. Review the change again")

func matchesCapturePlaceholder(slot observedFile, step *pb.SetupJournalStep) bool {
	return step.CapturePlaceholderIdentity != "" && slot.mode.IsRegular() &&
		slot.digest == blockDigest("") && slot.identity.links == 1 &&
		slot.identity.object != step.BeforeObjectId && slot.identity.object == step.CapturePlaceholderIdentity
}

func captureSeedName(identity string) string {
	return ".capture-" + digestParts(identity)
}

// Before the final slot exists, only the private seed with its recorded
// identity can become the placeholder. An interrupted, unrecorded seed
// never authorizes a capture.
func checkedCaptureSeed(ctx context.Context, recovery *reviewedDirectory, step *pb.SetupJournalStep) error {
	seed, err := observedEntry(ctx, recovery.parent.dir, captureSeedName(step.CapturePlaceholderIdentity), recovery.parent.ancestry)
	if err != nil || !matchesCapturePlaceholder(seed, step) {
		return errors.Join(ErrReviewChanged, err)
	}
	return recovery.check()
}

func (w fileWriter) prepareCaptureSlot(ctx context.Context, recovery *reviewedDirectory, step *pb.SetupJournalStep) error {
	slot, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
	if err != nil {
		return err
	}
	if slot.missing == "" {
		if !matchesCapturePlaceholder(slot, step) {
			return ErrReviewChanged
		}
		return recovery.check()
	}
	if step.CapturePlaceholderIdentity == "" {
		if err := recovery.write(func(dir *os.File, _ string) error {
			scratch := ".seed-" + uuid.NewString()
			file, err := createRegularEntry(dir, scratch, 0o600)
			if err != nil {
				return err
			}
			id, err := inspectIdentity(file)
			if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
				return err
			}
			if err := publishExclusive(dir, scratch, dir, captureSeedName(id.object)); err != nil {
				return err
			}
			if err := syncDirectoryHandle(dir); err != nil {
				return err
			}
			step.CapturePlaceholderIdentity = id.object
			return nil
		}); err != nil {
			return err
		}
		if err := w.persist(); err != nil {
			return err
		}
	}
	return recovery.write(func(dir *os.File, _ string) error {
		if err := checkedCaptureSeed(ctx, recovery, step); err != nil {
			return err
		}
		if err := publishExclusive(dir, captureSeedName(step.CapturePlaceholderIdentity), dir, "captured"); err != nil {
			return err
		}
		return syncDirectoryHandle(dir)
	})
}

func (s journalStore) recoveryPath(j *pb.SetupJournal, step *pb.SetupJournalStep) string {
	operation := j.Receipt.OperationId
	if step.RecoveryOperationId != "" {
		operation = step.RecoveryOperationId
	}
	return filepath.Join(s.account.stateRoot(), "backups", s.principal.namespace(s.account),
		operation, digestParts(step.ChangeId), "captured")
}

func checkSystemCommand(j *pb.SetupJournal, step *pb.SetupJournalStep, pathTrusted func(string) bool) error {
	for _, item := range j.Receipt.Items {
		if item.ChangeId != step.ChangeId || item.Key.GetCliDirectory() != pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM {
			continue
		}
		if step.StableSource == "" || !pathTrusted(step.StableSource) || !pathTrusted(filepath.Dir(step.Path)) {
			return ErrReviewChanged
		}
		return nil
	}
	return nil
}

func checkCommandSource(ctx context.Context, j *pb.SetupJournal, step *pb.SetupJournalStep, pathTrusted func(string) bool) error {
	if step.StableSource != "" {
		if _, err := observeCommandSource(ctx, step); err != nil {
			return err
		}
	}
	return checkSystemCommand(j, step, pathTrusted)
}

func usesWindowsInPlace(step *pb.SetupJournalStep) bool {
	return runtime.GOOS == "windows" && step.BeforeObjectId != "" && !step.RemoveFile
}

func usesWindowsNewFile(step *pb.SetupJournalStep) bool {
	return runtime.GOOS == "windows" && step.BeforeObjectId == "" && !step.RemoveFile
}

type fileWriter struct {
	afterPrepared, afterCapture                 func(string)
	beforePublication, afterPublication         func(string)
	beforeSharingRetry                          func(string)
	beforeInPlaceMutation, afterInPlaceMutation func(string)
	afterInPlaceWrite                           func(int64)
	afterDirectoryCreated                       func(string)
	checkPrerequisite                           func() error
	systemPathTrusted                           func(string) bool
	store                                       journalStore
	journal                                     *pb.SetupJournal
	persist                                     func() error
}

func (w fileWriter) checkWriteEvidence(ctx context.Context, step *pb.SetupJournalStep) error {
	trust := w.systemPathTrusted
	if trust == nil {
		trust = systemSourceTrusted
	}
	if err := checkCommandSource(ctx, w.journal, step, trust); err != nil {
		return err
	}
	if w.checkPrerequisite != nil {
		return w.checkPrerequisite()
	}
	return nil
}

func (w fileWriter) retrySharing(ctx context.Context, path string, fn func(retry bool) error) error {
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		err := fn(attempt != 1)
		if errors.Is(err, ErrReviewChanged) || !isSetupSharingViolation(err) || attempt == maxAttempts {
			return err
		}
		if w.beforeSharingRetry != nil {
			w.beforeSharingRetry(path)
		} else {
			timer := time.NewTimer(10 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}

func (w fileWriter) prepare(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory) error {
	before, err := observedEntry(ctx, dst.parent.dir, filepath.Base(step.Path), dst.parent.ancestry)
	if err != nil {
		return err
	}
	if step.BeforeObjectId == "" && before.missing == "" || step.BeforeObjectId != "" && !captureMatches(before, step) {
		return ErrReviewChanged
	}
	step.StagedPath = filepath.Join(filepath.Dir(recovery.path), "new")
	if step.BeforeObjectId != "" && !usesWindowsInPlace(step) {
		step.CapturePath = recovery.path
	}
	if err := w.persist(); err != nil {
		return err
	}
	if step.BeforeObjectId != "" {
		if err := backupExisting(ctx, recovery, dst, step); err != nil {
			return err
		}
		if err := w.persist(); err != nil {
			return err
		}
	}
	if err := stageReplacement(ctx, recovery, dst, step); err != nil {
		return err
	}
	if err := w.persist(); err != nil {
		return err
	}
	if step.BeforeObjectId != "" && !usesWindowsInPlace(step) {
		if err := w.prepareCaptureSlot(ctx, recovery, step); err != nil {
			return err
		}
		if err := w.persist(); err != nil {
			return err
		}
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED
	return w.persist()
}

func (w fileWriter) capture(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory) error {
	id, err := recoverySlotIdentity(recovery.parent.dir, "captured")
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	if id.object != step.CapturePlaceholderIdentity {
		// A restart may find the original in the slot before CAPTURED was saved.
		// Preserve every other object for explicit review.
		return checkCapturedOriginal(ctx, recovery, step)
	}
	err = w.retrySharing(ctx, step.Path, func(retry bool) error {
		return dst.write(func(dir *os.File, leaf string) error {
			if err := recovery.check(); err != nil {
				return err
			}
			slot, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
			if err != nil || !matchesCapturePlaceholder(slot, step) {
				return errors.Join(ErrReviewChanged, err)
			}
			if retry {
				current, err := observedEntry(ctx, dir, leaf, dst.parent.ancestry)
				if err != nil || !captureMatches(current, step) {
					return errors.Join(ErrReviewChanged, err)
				}
			}
			if err := w.checkWriteEvidence(ctx, step); err != nil {
				return err
			}
			if err := captureEntry(dir, leaf, recovery.parent.dir, "captured", step.BeforeObjectId); err != nil {
				return err
			}
			return errors.Join(syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir), recovery.check())
		})
	})
	if err != nil {
		return err
	}
	if w.afterCapture != nil {
		w.afterCapture(step.Path)
	}
	if err := checkCapturedOriginal(ctx, recovery, step); err != nil {
		captured, e := recoverySlotIdentity(recovery.parent.dir, "captured")
		if e != nil || captured == id {
			return errors.Join(ErrReviewChanged, err, e)
		}
		// This invocation captured the entry. Restore it only to an empty
		// live slot and preserve it in recovery if another writer saved there.
		restore := dst.write(func(dir *os.File, leaf string) error {
			if err := recovery.check(); err != nil {
				return err
			}
			current, e := recoverySlotIdentity(recovery.parent.dir, "captured")
			if e != nil || current != captured {
				return errors.Join(ErrReviewChanged, e)
			}
			err := publishExclusive(recovery.parent.dir, "captured", dir, leaf)
			return errors.Join(err, syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir))
		})
		return errors.Join(ErrReviewChanged, err, restore)
	}
	return nil
}

func checkCapturedOriginal(ctx context.Context, recovery *reviewedDirectory, step *pb.SetupJournalStep) error {
	captured, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
	if err != nil || !captureMatches(captured, step) {
		return errors.Join(ErrReviewChanged, err)
	}
	if captured.link == "" {
		if _, err := verifiedBackup(ctx, recovery, step); err != nil {
			return errors.Join(ErrReviewChanged, err)
		}
	}
	return recovery.check()
}

// restoreCaptured returns the verified original to an empty, still-reviewed
// entry. Another writer's entry and all evidence of an uncertain capture stay
// in place. The private byte backup survives a successful restoration.
func (w fileWriter) restoreCaptured(ctx context.Context, step *pb.SetupJournalStep, dst, recovery *reviewedDirectory) error {
	restored := false
	err := dst.write(func(dir *os.File, leaf string) error {
		live, err := observedEntry(ctx, dir, leaf, dst.parent.ancestry)
		if err != nil || live.missing == "" {
			return err
		}
		if err := checkCapturedOriginal(ctx, recovery, step); err != nil {
			return errors.Join(errUncertainCapture, err)
		}
		if err := publishExclusive(recovery.parent.dir, "captured", dir, leaf); err != nil {
			return err
		}
		restored = true
		return errors.Join(syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir), recovery.check())
	})
	if err != nil || !restored {
		return err
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED
	step.CapturePath = ""
	step.CapturePlaceholderIdentity = ""
	return w.persist()
}

func (w fileWriter) write(ctx context.Context, step *pb.SetupJournalStep) error {
	if err := w.store.validateRecoveryOrigin(ctx, w.journal, step); err != nil {
		return err
	}
	if err := validateDestinationPath(w.store.account, step.Path); err != nil {
		return err
	}
	if err := w.checkWriteEvidence(ctx, step); err != nil {
		return err
	}
	reviewed, err := parentForStep(step, w.journal, nil, nil)
	if err != nil {
		return err
	}
	err = errors.Join(checkStepDestinationPublication(reviewed.parent, step), checkSetupRecoveryVolume(w.store.account, reviewed.parent.dir, step))
	reviewed.parent.close()
	if err != nil {
		return err
	}
	dst, err := parentForStep(step, w.journal, w.persist, w.afterDirectoryCreated)
	if err != nil {
		return err
	}
	defer dst.parent.close()
	recovery, err := privateParent(w.store.recoveryPath(w.journal, step), true)
	if err != nil {
		return err
	}
	defer recovery.parent.close()
	if err := checkPublicationParents(dst.parent.dir, recovery.parent.dir, step); err != nil {
		return err
	}
	if usesWindowsInPlace(step) {
		return w.writeInPlace(ctx, step, dst, recovery)
	}
	if usesWindowsNewFile(step) {
		return w.writeNewWindowsFile(ctx, step, dst)
	}
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		if err := w.prepare(ctx, step, dst, recovery); err != nil {
			return err
		}
	}
	if w.afterPrepared != nil && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		w.afterPrepared(step.Path)
	}
	if step.BeforeObjectId != "" && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		if err := w.capture(ctx, step, dst, recovery); err != nil {
			return err
		}
		step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED
		if err := w.persist(); err != nil {
			return err
		}
	}
	if step.BeforeObjectId != "" {
		if err := checkCapturedOriginal(ctx, recovery, step); err != nil {
			return errors.Join(errUncertainCapture, err)
		}
	}
	name := filepath.Base(step.Path)
	live, err := observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
	if err != nil {
		return err
	}
	if !newContentMatches(live, step) {
		if live.missing == "" || step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED || step.AfterIdentity == "" {
			return ErrReviewChanged
		}
		published := false
		if err := w.retrySharing(ctx, step.Path, func(retry bool) error {
			return dst.write(func(dir *os.File, leaf string) error {
				if err := recovery.check(); err != nil {
					return err
				}
				if !retry && w.beforePublication != nil {
					w.beforePublication(step.Path)
				}
				if retry {
					current, err := observedEntry(ctx, dir, leaf, dst.parent.ancestry)
					if err != nil || current.missing == "" {
						return errors.Join(ErrReviewChanged, err)
					}
				}
				staged, err := observedEntry(ctx, recovery.parent.dir, "new", recovery.parent.ancestry)
				if err != nil {
					return err
				}
				if err := checkStagedEntry(recovery, step, staged, step.BackupPath, step.ExpectedDigest); err != nil {
					return err
				}
				if step.BeforeObjectId != "" {
					if err := checkCapturedOriginal(ctx, recovery, step); err != nil {
						return errors.Join(errUncertainCapture, err)
					}
				}
				if err := w.checkWriteEvidence(ctx, step); err != nil {
					return err
				}
				if err := publishExclusive(recovery.parent.dir, "new", dir, leaf); err != nil {
					return err
				}
				published = true
				return errors.Join(syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir), recovery.check())
			})
		}); err != nil {
			if !published && step.BeforeObjectId != "" && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED {
				return errors.Join(err, w.restoreCaptured(ctx, step, dst, recovery))
			}
			return err
		}
		if w.afterPublication != nil {
			w.afterPublication(step.Path)
		}
		live, err = observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
		if err != nil {
			return err
		}
		if !newContentMatches(live, step) {
			return ErrReviewChanged
		}
	}
	if w.checkPrerequisite != nil {
		if err := w.checkPrerequisite(); err != nil {
			return err
		}
	}
	if err := dst.check(); err != nil {
		return err
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED
	return w.persist()
}
