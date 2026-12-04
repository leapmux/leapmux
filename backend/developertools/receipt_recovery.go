package developertools

import (
	"context"
	"errors"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
)

func journalUnitIdentity(j *pb.SetupJournal, unitID string) unitIdentity {
	return unitIdentity{j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, unitID}
}

func (s journalStore) ownedJournals(all []*pb.SetupJournal) []*pb.SetupJournal {
	var owned []*pb.SetupJournal
	for _, journal := range all {
		if s.principal.ownsJournal(s.account, journal, journal.Receipt.OperationId) {
			owned = append(owned, journal)
		}
	}
	return owned
}

func (s journalStore) withReceiptSnapshot(ctx context.Context, load func(context.Context, Account) ([]*pb.SetupJournal, error), use func([]*pb.SetupJournal, *reservations) error) error {
	return tryExistingAccountLock(ctx, s.account, func() error {
		all, err := load(ctx, s.account)
		if err != nil {
			return err
		}
		index, err := recoverReservations(all)
		if err != nil {
			return err
		}
		return use(all, index)
	})
}

func (s journalStore) linkedReceipt(ctx context.Context, j *pb.SetupJournal) (*pb.SetupReceipt, error) {
	var receipt *pb.SetupReceipt
	err := s.withReceiptSnapshot(ctx, allAccountJournals, func(journals []*pb.SetupJournal, reservations *reservations) error {
		current, err := s.load(j.Receipt.OperationId)
		if err != nil {
			return err
		}
		var links linkedOutcomes
		if current.GetRequest() != nil {
			links = indexLinkedOutcomes(s.ownedJournals(journals))
		}
		receipt, err = s.projectReceipt(ctx, current, links, reservations)
		return err
	})
	if errors.Is(err, errAccountLockBusy) {
		// The journal is atomically replaced. A reader can return the last
		// durable receipt during a write without inspecting recovery files
		// or drawing conclusions from the operation lock.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, err := s.load(j.Receipt.OperationId)
		if err != nil {
			return nil, err
		}
		return receiptForDisplay(current), nil
	}
	return receipt, err
}

func (s journalStore) projectReceipt(ctx context.Context, j *pb.SetupJournal, links linkedOutcomes, index *reservations) (*pb.SetupReceipt, error) {
	r, err := s.publicReceipt(j)
	if err != nil {
		return nil, err
	}
	steps := make(map[string]*pb.SetupJournalStep, len(j.Steps))
	held := make(map[string]bool, len(j.Units))
	for _, unit := range j.Units {
		held[unit.UnitId] = unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
	}
	for _, step := range j.Steps {
		steps[step.ChangeId] = step
	}
	reviewInvalidated := r.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED &&
		(j.DesktopSessionBinding != s.principal.DesktopSession || j.BundleIdentity != bundleIdentity())
	conflictingUnits := make(map[string]bool)
	for _, item := range r.Items {
		if reviewInvalidated && held[item.UnitId] && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
		}
		if step := steps[item.ChangeId]; step != nil && held[step.UnitId] && step.Path != "" && step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED && writesSetupFile(step) {
			evidence, err := s.fileEvidence(ctx, j, step)
			var prerequisiteErr error
			if err == nil && evidence.published && r.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED &&
				item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
				prerequisiteErr = s.checkPublishedPrerequisites(ctx, j, step, steps)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if evidence.backupPath != "" {
				item.BackupPath = evidence.backupPath
				item.BackupResourceId = backupResourceID(j, step.ChangeId)
			}
			if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
				switch {
				case prerequisiteErr != nil:
					conflictingUnits[item.UnitId] = true
					staleItem(item)
					item.Detail = "Setup published the file before the operation ended. Review its prerequisites before continuing."
				case err == nil && evidence.published:
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
				case r.State != pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS && errors.Is(err, ErrReviewChanged):
					conflictingUnits[item.UnitId] = true
					staleItem(item)
				}
				if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW && evidence.capturePath != "" {
					item.Detail += " The captured original is at " + evidence.capturePath + "."
				} else if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW && evidence.unverifiedCapturePath != "" {
					item.Detail += " Setup retained a different file at " + evidence.unverifiedCapturePath + "."
				}
			}
		}
	}
	skillUnits := skillRecoveryUnits(j)
	for _, item := range r.Items {
		if conflictingUnits[item.UnitId] {
			if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
				staleItem(item)
			} else if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_RESUME {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
			}
		}
		identity := journalUnitIdentity(j, item.UnitId)
		if target, fenced := index.successors[identity]; fenced {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
			if target.authority == identity.authority && target.principal == identity.principal {
				item.SuccessorOperationId = target.operation
				item.SuccessorUnitId = target.unit
			}
		} else if held[item.UnitId] && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN {
			item.CanSupersede = true
			if skillUnits[item.UnitId] {
				item.RecoveryMode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
			}
		}
	}
	if j.GetRequest() != nil {
		links.project(r)
	}
	if err := s.projectMarkerRecovery(ctx, j, r, steps); err != nil {
		return nil, err
	}
	return r, nil
}

// A crash can publish a skill payload before the ownership marker changes.
// Trust that payload only when the exact reviewed predecessor still proves
// its publication. The successor can then publish the reviewed marker.
func (s journalStore) observePredecessorPayloads(ctx context.Context, scan *inventory, predecessors []*pb.SetupPredecessor) (map[string]bool, error) {
	if len(predecessors) == 0 {
		return nil, nil
	}
	pendingRemovals := make(map[string]bool)
	skillFiles := make(map[string]*fileResource)
	for _, resource := range scan.files {
		if resource.skill != nil {
			skillFiles[resource.row.Path] = resource
		}
	}
	for _, predecessor := range predecessors {
		j, err := s.load(predecessor.OperationId)
		if errors.Is(err, ErrResultUnavailable) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if mode := j.GetRequest().GetIntent().GetMode(); mode != pb.SetupMode_SETUP_MODE_CONFIGURE && mode != pb.SetupMode_SETUP_MODE_UNSPECIFIED {
			return nil, errors.New("review the interrupted operation in its original uninstall mode")
		}
		if j.Receipt.JournalRevision != predecessor.JournalRevision {
			continue
		}
		for _, step := range j.Steps {
			if step.UnitId != predecessor.UnitId {
				continue
			}
			if step.RemoveFile {
				if step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
					pendingRemovals[step.Path] = true
				}
				continue
			}
			file := skillFiles[step.Path]
			if file == nil || !file.observed || !newContentMatches(file.file, step) {
				continue
			}
			if !slices.ContainsFunc(file.skill.skill.Files, func(bundled skills.SkillFile) bool {
				return bundled.RelPath == file.row.Name && bundled.ContentHash == step.ExpectedDigest
			}) {
				continue
			}
			evidence, err := s.fileEvidence(ctx, j, step)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil && evidence.published {
				file.row.State = pb.SetupState_SETUP_STATE_CURRENT
			}
		}
	}
	return pendingRemovals, nil
}
