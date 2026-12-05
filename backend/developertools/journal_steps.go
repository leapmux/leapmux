package developertools

import (
	"context"
	"errors"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func writesSetupFile(step *pb.SetupJournalStep) bool {
	switch step.GetOperation() {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_FILE,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_WORKER_SKILL_POLICY,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_REVIEWED_SKILL_MARKER:
		return true
	default:
		return false
	}
}

func isReviewedMarkerStep(step *pb.SetupJournalStep) bool {
	switch step.GetOperation() {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_REVIEWED_SKILL_MARKER,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_REVIEWED_SKILL_MARKER:
		return true
	default:
		return false
	}
}

func completedStepOutcome(operation pb.SetupStepOperation) pb.SetupOutcome {
	switch operation {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_KEPT_FILE,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_REVIEWED_SKILL_MARKER,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_MANUAL_LINK:
		return pb.SetupOutcome_SETUP_OUTCOME_KEPT
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_RECORD_MANUAL_STEP:
		return pb.SetupOutcome_SETUP_OUTCOME_NEEDS_PERMISSION
	default:
		return pb.SetupOutcome_SETUP_OUTCOME_APPLIED
	}
}

func (s journalStore) stepPrerequisite(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep, steps map[string]*pb.SetupJournalStep) (func() error, error) {
	switch step.GetOperation() {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_REVIEWED_SKILL_MARKER,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_REVIEWED_SKILL_MARKER:
		i := slices.IndexFunc(journal.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == step.UnitId })
		if i < 0 || journal.Units[i].GetAcceptedPredecessor() == nil {
			return nil, ErrReviewChanged
		}
		return s.reviewedMarkerPrerequisite(ctx, journal.Units[i].AcceptedPredecessor, step)
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER:
		return func() error { return checkSkillMarkerPayloads(ctx, step, journal) }, nil
	default:
		if len(step.CompletionPrerequisites) == 0 {
			return nil, nil
		}
		return func() error { return validateCompletionPrerequisites(ctx, step, journal, steps) }, nil
	}
}

// An interrupted step requires the same prerequisite evidence as a writer
// before a published file can count as applied.
func (s journalStore) checkPublishedPrerequisites(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep, steps map[string]*pb.SetupJournalStep) error {
	check, err := s.stepPrerequisite(ctx, journal, step, steps)
	if err != nil || check == nil {
		return err
	}
	return check()
}

func (h *Host) executeJournalStep(ctx context.Context, writer fileWriter, step *pb.SetupJournalStep, item *pb.SetupResultItem, steps map[string]*pb.SetupJournalStep) error {
	store, journal := writer.store, writer.journal
	if step.FileReadRequired && !store.principal.CanReadFiles {
		return ErrFileReadRequired
	}
	operation := step.GetOperation()
	if (operation == pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_WORKER_SKILL_POLICY ||
		operation == pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_WORKER_SKILL_AUTHORIZATION) && incompleteSkillWork(journal, item) {
		return errors.New("the skill policy could not be saved because required file changes did not complete")
	}
	switch operation {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_KEPT_FILE:
		var current observedFile
		var err error
		if item.Key.GetCliDirectory() != pb.SetupDirectory_SETUP_DIRECTORY_UNSPECIFIED {
			current, err = observeCommand(ctx, step.Path)
		} else {
			current, err = observeRegular(ctx, step.Path, item.Key.GetStartupProfileId() != "")
		}
		if err != nil || current.revision() != step.BeforeIdentity {
			return errors.Join(ErrReviewChanged, err)
		}
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_CREATE_DIRECTORY:
		directory, err := parentForStep(step, journal, writer.persist, writer.afterDirectoryCreated)
		if err != nil {
			return err
		}
		directory.parent.close()
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_MANUAL_LINK:
		if err := h.revalidateManualReinspection(ctx, store.account, step, item); err != nil {
			return err
		}
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_REVIEWED_SKILL_MARKER:
		if err := store.checkPublishedPrerequisites(ctx, journal, step, steps); err != nil {
			return err
		}
		return store.checkPendingFile(ctx, journal, step)
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_PROFILE_CHOICES,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_SUGGESTIONS,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_SKILL_SELECTION,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_WORKER_SKILL_AUTHORIZATION,
		pb.SetupStepOperation_SETUP_STEP_OPERATION_RECORD_MANUAL_STEP:
		// The operation only records account metadata and a receipt.
	default:
		if !writesSetupFile(step) || step.Path == "" {
			return errors.New("the setup journal has an invalid operation")
		}
		if err := writer.publishJournalStep(ctx, step, item, steps); err != nil || isReviewedMarkerStep(step) {
			return err
		}
	}
	return commitMetadata(ctx, store.account, journal, step, item)
}

func (w fileWriter) publishJournalStep(ctx context.Context, step *pb.SetupJournalStep, item *pb.SetupResultItem, steps map[string]*pb.SetupJournalStep) error {
	switch step.GetOperation() {
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_WORKER_SKILL_POLICY:
		if err := finalizeSkillPolicy(ctx, step, w.journal); err != nil {
			return err
		}
	case pb.SetupStepOperation_SETUP_STEP_OPERATION_PUBLISH_SKILL_MARKER:
		if err := finalizeSkillMarker(ctx, step, w.journal, item.GetKey().GetSkillName()); err != nil {
			return err
		}
	default:
	}
	check, err := w.store.stepPrerequisite(ctx, w.journal, step, steps)
	if err != nil {
		return err
	}
	w.checkPrerequisite = check
	return w.write(ctx, step)
}
