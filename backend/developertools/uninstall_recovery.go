package developertools

import (
	"context"
	"errors"
	"fmt"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"google.golang.org/protobuf/proto"
)

func (s journalStore) planUninstallRecovery(ctx context.Context, scan *inventory, state *pb.SetupAccountState, out *destinationPlan, applying bool) error {
	intent := out.intent
	if len(intent.Predecessors) != 1 || len(intent.Tools) != 0 || len(intent.Changes) != 0 ||
		len(intent.CompareResourceIds) != 0 || len(intent.Repairs) > 1 || intent.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
		return errors.New("review one interrupted uninstall unit without additional setup choices")
	}
	var repair *pb.SetupRepair
	if len(intent.Repairs) != 0 {
		repair = intent.Repairs[0]
		if intent.Mode != pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION || repair.Decision != pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
			return errors.New("fresh uninstall review accepts only an explicit keep decision for the selected completion resource")
		}
	}
	predecessor := intent.Predecessors[0]
	prior, err := s.load(predecessor.OperationId)
	if err != nil {
		return err
	}
	if prior.GetRequest().GetIntent().GetMode() != intent.Mode || prior.Receipt.JournalRevision != predecessor.JournalRevision {
		return ErrReviewChanged
	}
	if !slices.ContainsFunc(prior.Units, func(unit *pb.SetupJournalUnit) bool {
		return unit.UnitId == predecessor.UnitId && unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
	}) {
		return ErrReviewChanged
	}
	journals, err := allAccountJournals(ctx, s.account)
	if err != nil {
		return err
	}
	reservations, err := recoverReservations(journals)
	if err != nil {
		return err
	}
	if !applying {
		view, err := s.projectReceipt(ctx, prior, []*pb.SetupJournal{prior}, reservations)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(view.Items, func(item *pb.SetupResultItem) bool {
			return item.UnitId == predecessor.UnitId && item.CanSupersede
		}) {
			return ErrReviewChanged
		}
	}

	items := make(map[string]*pb.SetupResultItem)
	for _, item := range prior.Receipt.Items {
		if item.UnitId == predecessor.UnitId {
			items[item.ChangeId] = item
		}
	}
	var blocked bool
	for _, step := range prior.Steps {
		if step.UnitId != predecessor.UnitId || step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
			continue
		}
		item := items[step.ChangeId]
		if item == nil || repair != nil && repair.ResourceId != item.ResourceId {
			return ErrReviewChanged
		}
		change, err := s.reviewUninstallStep(ctx, scan, state, prior, step, item, repair)
		if err != nil {
			return err
		}
		if item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && predecessorSkillWorkPending(prior, item.UnitId, reservations) {
			change.step = nil
			change.review.Actionable = false
			change.needsReview("Finish the pending skill file removals before saving the new skill selection.")
		}
		blocked = blocked || !change.review.Actionable
		out.add(change)
	}
	if len(out.changes) == 0 {
		return ErrReviewChanged
	}
	if blocked {
		for _, change := range out.changes {
			if change.step != nil {
				change.step = nil
				change.review.Actionable = false
				change.review.Summary = "Finish reviewing the other changes in this uninstall unit before applying this change."
				change.outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
				change.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
			}
		}
	}
	return nil
}

func predecessorSkillWorkPending(prior *pb.SetupJournal, policyUnit string, index *reservations) bool {
	pending := make(map[string]bool)
	for _, item := range prior.Receipt.Items {
		if item.UnitId != policyUnit && skillWorkIncomplete(item) {
			pending[item.UnitId] = true
		}
	}
	for _, unit := range prior.Units {
		if !pending[unit.UnitId] {
			continue
		}
		old := journalUnitIdentity(prior, unit.UnitId)
		if _, transferred := index.successors[old]; !transferred || len(unit.PhysicalReservationKeys) == 0 {
			continue
		}
		// A successor retains every predecessor key until it reconciles.
		// A live key still blocks the policy update.
		if !slices.ContainsFunc(unit.PhysicalReservationKeys, func(key string) bool {
			_, held := index.held[key]
			return held
		}) {
			delete(pending, unit.UnitId)
		}
	}
	return len(pending) > 0
}

func (s journalStore) reviewUninstallStep(ctx context.Context, scan *inventory, state *pb.SetupAccountState, prior *pb.SetupJournal, step *pb.SetupJournalStep, item *pb.SetupResultItem, repair *pb.SetupRepair) (*plannedChange, error) {
	if step.FileReadRequired && !s.principal.CanReadFiles {
		return nil, ErrFileReadRequired
	}
	resource := scan.files[item.ResourceId]
	completion := prior.GetRequest().GetIntent().GetMode() == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	if completion && (resource == nil || resource.row.Path != step.Path || resource.shell == nil || !step.RemoveManagedRecord) {
		return nil, ErrReviewChanged
	}

	if step.Path == "" {
		return reviewUninstallMetadata(scan, state, step, item)
	}
	if resource == nil || resource.row.Path != step.Path {
		// Only a step in the admitted journal can supply a path missing from
		// current inventory, such as a skill marker or Worker policy file.
		resource = &fileResource{row: &pb.SetupResource{Id: item.ResourceId, Key: item.Key, Path: step.Path}}
	}
	current, err := observeRegular(ctx, step.Path, false)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || current.ancestor != step.ParentIdentity {
		change := uninstallStepChange(resource, item)
		change.needsReview("The uninstall path changed. Inspect the original location before continuing.")
		return change, nil
	}
	if repair != nil {
		if resource.row.Revision != repair.Revision || !resource.observed || resource.file.revision() != current.revision() {
			return nil, ErrReviewChanged
		}
		return keepFile(resource), nil
	}

	evidence, evidenceErr := s.fileEvidence(ctx, prior, step)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if evidenceErr == nil && evidence.published || step.RemoveFile && current.missing != "" {
		change := uninstallStepChange(resource, item)
		change.review.Action = pb.SetupAction_SETUP_ACTION_KEEP_EDIT
		change.review.Summary = "Record the uninstall change that is already complete."
		change.prepare(&fileResource{row: resource.row, file: current}, nil, nil, "", "")
		// The predecessor receipt still displays its captured backup.
		change.step.RemoveManagedRecord = step.RemoveManagedRecord
		change.step.PhysicalKeys = slices.Clone(step.PhysicalKeys)
		return change, nil
	}
	if completion && !step.RemoveFile {
		change, err := planProfile(ctx, resource, nil, true, nil)
		if err != nil {
			return nil, err
		}
		if change != nil && change.review.Actionable {
			change.recovery = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
			return change, nil
		}
	}

	change := uninstallStepChange(resource, item)
	if current.missing == "" && (current.identity.object != step.BeforeObjectId || current.digest != step.BeforeDigest || current.identity.links != 1) ||
		current.missing != "" && step.BeforeObjectId != "" {
		change.needsReview("The uninstall file changed. Review the file manually before continuing.")
		return change, nil
	}
	if completion {
		currentResource := *resource
		currentResource.file = current
		return planCompletion(&currentResource, nil, true, nil), nil
	}
	if step.FileReadRequired {
		file, err := observeRegular(ctx, step.Path, true)
		if err != nil || file.revision() != current.revision() {
			return nil, errors.Join(ErrReviewChanged, err)
		}
		change.review.Diff = skills.UnifiedDiff("a/"+resource.row.Name, "b/"+resource.row.Name, string(file.content), string(step.ReviewedPayload))
	}
	change.prepare(&fileResource{row: resource.row, file: current}, step.ReviewedPayload, proto.CloneOf(step.ManagedAfter), "", "")
	change.step.RemoveFile = step.RemoveFile
	change.step.RemoveManagedRecord = step.RemoveManagedRecord
	change.step.PhysicalKeys = slices.Clone(step.PhysicalKeys)
	change.step.FileReadRequired = step.FileReadRequired
	change.step.ConfirmPolicy = proto.CloneOf(step.ConfirmPolicy)
	if item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION {
		next, err := skills.DecodeWorkerState(step.ReviewedPayload)
		if err != nil {
			return nil, err
		}
		if scan.skills.suspended && step.GetConfirmPolicy() == nil {
			next.AutoSync = false
		}
		removedObjects := make(map[string]bool)
		for _, removal := range prior.Steps {
			if removal.RemoveFile {
				removedObjects[removal.BeforeObjectId] = true
			}
		}
		if len(next.Enabled) < len(scan.skills.policy.Enabled) {
			change.review.Summary = "Stop managing these skills in all selected directories on this Worker."
		}
		change.review.Before = skillPolicyReviewText(scan.skills.policy)
		change.review.After = skillPolicyReviewText(next)
		setSkillSelectionDetails(change.review, scan.skills, next, removedObjects, nil)
	}
	return change, nil
}

func uninstallStepChange(resource *fileResource, item *pb.SetupResultItem) *plannedChange {
	summary := "Finish removing the reviewed file."
	switch {
	case item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION:
		summary = "Save the remaining change to the skill selection."
	case item.Action == pb.SetupAction_SETUP_ACTION_KEEP_EDIT:
		summary = "Keep the reviewed local file."
	case item.GetKey().GetSkillName() != "" && item.Action == pb.SetupAction_SETUP_ACTION_INSTALL_SKILL:
		summary = "Finish updating the skill ownership marker."
	}
	change := fileChange(resource, item.Action, summary)
	change.review.Id = item.ChangeId
	change.review.UnitId = item.UnitId
	return change
}

func reviewUninstallMetadata(scan *inventory, state *pb.SetupAccountState, step *pb.SetupJournalStep, item *pb.SetupResultItem) (*plannedChange, error) {
	if item.Action != pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION {
		return nil, ErrReviewChanged
	}
	if step.StandaloneSelection == nil && (step.ConfirmPolicy == nil || scan.skills.policyFile == nil ||
		!proto.Equal(scan.skills.policy.PolicyBinding, step.ConfirmPolicy)) {
		return nil, ErrReviewChanged
	}
	observed, err := revision(state)
	if err != nil {
		return nil, err
	}
	change := uninstallStepChange(&fileResource{row: &pb.SetupResource{Id: item.ResourceId, Key: item.Key}}, item)
	change.review.Paths = nil
	if next := step.StandaloneSelection; next != nil {
		change.review.Before = fmt.Sprintf("Skills %v. Directories %v.", scan.skills.policy.Enabled, scan.skills.policy.Targets)
		change.review.After = fmt.Sprintf("Skills %v. Directories %v.", next.SelectedSkills, next.SelectedTargets)
	}
	change.review.Actionable = true
	change.step = proto.CloneOf(step)
	change.step.BeforeIdentity = observed
	change.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
	return change, nil
}
