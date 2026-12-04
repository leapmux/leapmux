package developertools

import (
	"context"
	"errors"
	"os"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/useronly"
)

// RecoverInterruptedFiles reconciles only files whose content write started.
// It can restore the original without a live session. Completing the desired
// write requires the current authority and a new lease for that file.
func (h *Host) RecoverInterruptedFiles(ctx context.Context) error {
	account, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	if !checkAccount(account) {
		return ErrResultUnavailable
	}
	pending, result := pendingWindowsWrites(account)
	if len(pending) == 0 {
		return result
	}
	_, current, authErr := h.destination(ctx)
	for _, marker := range pending {
		candidate, owner, err := marker.journal(account)
		if err != nil {
			// Another writer can settle the authoritative admission and remove
			// the marker after the directory listing.
			if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrResultUnavailable) {
				result = errors.Join(result, err)
			}
			continue
		}
		op := marker.operation
		canFinish := authErr == nil && !h.config.EphemeralRegistration &&
			current.ownsJournal(account, candidate, op) && current.DesktopSession == candidate.DesktopSessionBinding &&
			candidate.BundleIdentity == bundleIdentity()
		var release func()
		if canFinish && h.config.AdmitUnit != nil {
			release, err = h.config.AdmitUnit(ctx, current)
			canFinish = err == nil
		}
		if err := ctx.Err(); err != nil {
			if release != nil {
				release()
			}
			return errors.Join(result, err)
		}
		store := journalStore{account: account, principal: owner}
		if canFinish {
			store.principal = current
		}
		err = tryExistingAccountLock(ctx, account, func() error {
			return h.recoverWindowsJournal(ctx, store, op, canFinish)
		})
		if release != nil {
			release()
		}
		if !errors.Is(err, errAccountLockBusy) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func startedWindowsFile(step *pb.SetupJournalStep) bool {
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
		return false
	}
	return usesWindowsInPlace(step) && step.WindowsInPlace != nil ||
		usesWindowsNewFile(step) && len(step.WindowsStagedAccess) != 0 && step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED
}

func (h *Host) recoverWindowsJournal(ctx context.Context, store journalStore, op string, canFinish bool) error {
	lock, err := openLockForRead(store.path(op) + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := useronly.VerifyOpen(lock); err != nil {
		return err
	}
	held, err := filelock.TryLock(lock)
	if err != nil || !held {
		return err
	}
	defer func() { _ = filelock.Unlock(lock) }()
	journal, err := store.load(op)
	if err != nil {
		return err
	}
	w := fileWriter{store: store, journal: journal, persist: func() error { return store.save(journal, false) },
		beforeInPlaceMutation: h.beforeInPlaceMutation, afterInPlaceMutation: h.afterInPlaceMutation, afterInPlaceWrite: h.afterInPlaceWrite}
	if !slices.ContainsFunc(journal.Steps, startedWindowsFile) {
		return w.clearSettledWindowsWrite()
	}
	all, err := allAccountJournals(ctx, store.account)
	if err != nil {
		return err
	}
	reservations, err := recoverReservations(all)
	if err != nil {
		return err
	}
	steps := make(map[string]*pb.SetupJournalStep, len(journal.Steps))
	for _, step := range journal.Steps {
		steps[step.ChangeId] = step
	}
	stillPending := false
	operationValid := canFinish && journal.BundleIdentity == bundleIdentity() && journal.DesktopSessionBinding == store.principal.DesktopSession
	startup := journal.GetStartupRefresh() != nil
	var startupPolicy skills.WorkerState
	if operationValid && startup {
		startupPolicy, err = h.validateStartupPolicy(store, journal)
		operationValid = err == nil
	}
	for _, step := range journal.Steps {
		if !startedWindowsFile(step) {
			continue
		}
		unitIndex := slices.IndexFunc(journal.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == step.UnitId })
		itemIndex := slices.IndexFunc(journal.Receipt.Items, func(item *pb.SetupResultItem) bool { return item.ChangeId == step.ChangeId })
		if unitIndex < 0 || itemIndex < 0 {
			return ErrReviewChanged
		}
		unit, item := journal.Units[unitIndex], journal.Receipt.Items[itemIndex]
		_, transferred := reservations.successors[journalUnitIdentity(journal, unit.UnitId)]
		if transferred || unit.ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
			continue
		}
		restore := step.GetWindowsInPlace().GetRestoreBaseline() != nil || !operationValid || unit.OrphanEvidence != nil || step.FileReadRequired && !store.principal.CanReadFiles ||
			!writesSetupFile(step) || step.GetOperation() == pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_WORKER_SKILL_POLICY ||
			startup && !h.startupSkillUnitRootEligible(store.account, startupPolicy, unit.UnitId)
		w.checkPrerequisite = func() error {
			if startup && !h.startupSkillUnitRootEligible(store.account, startupPolicy, unit.UnitId) {
				return ErrReviewChanged
			}
			return store.checkPublishedPrerequisites(ctx, journal, step, steps)
		}
		if !restore && w.checkWriteEvidence(ctx, step) != nil {
			restore = true
		}
		if usesWindowsNewFile(step) {
			final, err := w.recoverNewWindowsStep(ctx, step, item, restore)
			if err != nil {
				return err
			}
			if !final {
				continue
			}
		} else if err := w.recoverInPlaceStep(ctx, step, item, restore); err != nil {
			return err
		}
		if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED && !slices.ContainsFunc(journal.Steps, func(s *pb.SetupJournalStep) bool {
			return s.UnitId == unit.UnitId && s.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
		}) {
			unit.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED
		}
		stillPending = stillPending || startedWindowsFile(step)
		journal.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
		if err := w.persist(); err != nil {
			return err
		}
	}
	if stillPending {
		return nil
	}
	// A durable successor admission also settles the predecessor's index
	// entry. The successor fences the old unit before either writer can run.
	return store.pendingWindowsWrite(journal).removeMarker(store.account)
}

func (w fileWriter) recoverInPlaceStep(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem, restore bool) error {
	err := w.recoverInPlaceContents(ctx, step, item, restore)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if isSetupSharingViolation(err) {
		// A separate editor can still hold the file. Recover at a later start.
		return nil
	}
	if err == nil && step.WindowsInPlace.Resolution == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED {
		if err := w.commitRecoveredFileMetadata(ctx, step, item); err != nil {
			return err
		}
		item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
		item.Detail = "Setup finished this interrupted file write."
		if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_RESUME {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		}
	} else {
		staleItem(item)
		item.Detail = "The original file is in place. Review it again to apply the edit."
		if step.WindowsInPlace.Resolution == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_PRESERVED_DESIRED {
			item.Detail = "Setup kept the complete edited file. Review it again to confirm its setup state."
		}
		if err != nil {
			step.WindowsInPlace.Resolution = pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_CONFLICT
			item.Detail = "Setup could not establish the interrupted file’s current state. It kept the live file."
		}
	}
	step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
	return nil
}

func (w fileWriter) recoverInPlaceContents(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem, restore bool) error {
	if resolution := step.WindowsInPlace.Resolution; resolution == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_RESTORED ||
		resolution == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_PRESERVED_DESIRED {
		return nil
	}
	if err := w.store.validateRecoveryOrigin(ctx, w.journal, step); err != nil {
		return err
	}
	if err := validateDestinationPath(w.store.account, step.Path); err != nil {
		return err
	}
	dst, err := parentForStep(step, w.journal, nil, nil)
	if err != nil {
		return err
	}
	defer dst.parent.close()
	if len(dst.parent.remaining) != 1 {
		return ErrReviewChanged
	}
	recovery, err := privateParent(w.store.recoveryPath(w.journal, step), false)
	if err != nil {
		return err
	}
	defer recovery.parent.close()
	backup, err := verifiedBackup(ctx, recovery, step)
	if err != nil {
		return err
	}
	item.BackupPath = backup
	item.BackupResourceId = backupResourceID(w.journal, step.ChangeId)
	contents, err := openInPlaceContents(ctx, recovery, step)
	if err != nil {
		return err
	}
	defer contents.close()
	mode := recoverInPlace
	if restore {
		mode = restoreInPlace
	}
	return w.updateInPlace(ctx, step, dst, recovery, contents.inPlaceContents, mode)
}

func (w fileWriter) commitRecoveredFileMetadata(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	if isReviewedMarkerStep(step) || step.ManagedAfter == nil && !step.RemoveManagedRecord && len(step.ProfilePaths) == 0 {
		return nil
	}
	return commitMetadata(ctx, w.store.account, w.journal, step, item)
}
