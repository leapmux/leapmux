package developertools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"google.golang.org/protobuf/proto"
)

// skillRecoveryUnits identifies units whose admitted steps describe skill work.
// A configure operation can contain both those units and unrelated tools.
func skillRecoveryUnits(j *pb.SetupJournal) map[string]bool {
	switch j.GetRequest().GetIntent().GetMode() {
	case pb.SetupMode_SETUP_MODE_CONFIGURE, pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT:
	default:
		return nil
	}
	result := make(map[string]bool)
	for _, item := range j.GetReceipt().GetItems() {
		isSkill := item.Key.GetSkillName() != "" || item.Key.GetSkillTarget() != "" ||
			item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION
		if valid, known := result[item.UnitId]; !known || valid {
			result[item.UnitId] = isSkill
		}
	}
	for _, step := range j.GetSteps() {
		if isReviewedMarkerStep(step) {
			// These steps can publish only through the startup marker proof.
			delete(result, step.UnitId)
		}
	}
	return result
}

func (s journalStore) planUninstallRecovery(ctx context.Context, scan *inventory, state *pb.SetupAccountState, out *destinationPlan, applying bool) error {
	intent := out.intent
	skillsOnly := intent.Mode == pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
	if len(intent.Predecessors) != 1 || len(intent.Tools) != 0 || len(intent.Changes) != 0 ||
		len(intent.CompareResourceIds) != 0 || intent.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED ||
		(!skillsOnly && len(intent.Repairs) > 1) {
		return errors.New("review one interrupted unit without additional setup choices")
	}
	repairs := make(map[string]*pb.SetupRepair, len(intent.Repairs))
	for _, repair := range intent.Repairs {
		if !skillsOnly && (intent.Mode != pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION || repair.Decision != pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP) {
			return errors.New("fresh uninstall review accepts only an explicit keep decision for the selected completion resource")
		}
		repairs[repair.ResourceId] = repair
	}
	predecessor := intent.Predecessors[0]
	prior, err := s.load(predecessor.OperationId)
	if err != nil {
		return err
	}
	if prior.Receipt.JournalRevision != predecessor.JournalRevision ||
		(skillsOnly && !skillRecoveryUnits(prior)[predecessor.UnitId]) ||
		(!skillsOnly && prior.GetRequest().GetIntent().GetMode() != intent.Mode) {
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
	if _, superseded := reservations.successors[journalUnitIdentity(prior, predecessor.UnitId)]; superseded {
		return ErrReviewChanged
	}
	if !applying {
		view, err := s.projectReceipt(ctx, prior, indexLinkedOutcomes([]*pb.SetupJournal{prior}), reservations)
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
	kept := make(map[string]bool)
	markers := make(map[string]*pb.SetupJournalStep)
	for _, step := range prior.Steps {
		if step.UnitId != predecessor.UnitId {
			continue
		}
		item := items[step.ChangeId]
		if item == nil {
			return ErrReviewChanged
		}
		settledWindowsReview := item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW &&
			step.GetWindowsInPlace().GetResolution() != pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED
		if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED && !settledWindowsReview {
			continue
		}
		repair := repairs[item.ResourceId]
		if repair != nil && skillsOnly && (item.Key.GetSkillName() == "" || filepath.Base(step.Path) == skills.MarkerFileName || step.Path == "") {
			return ErrReviewChanged
		}
		delete(repairs, item.ResourceId)
		change, err := s.reviewUninstallStep(ctx, scan, state, prior, step, item, repair)
		if err != nil {
			return err
		}
		if item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && predecessorSkillWorkPending(prior, item.UnitId, reservations) {
			change.step = nil
			change.review.Actionable = false
			change.needsReview("Finish reviewing the pending skill files before saving the selection.")
		}
		if skillsOnly && change.step != nil && repair != nil && repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
			kept[step.Path] = true
		}
		if skillsOnly && item.Key.GetSkillName() != "" && filepath.Base(step.Path) == skills.MarkerFileName {
			markers[step.ChangeId] = step
		}
		blocked = blocked || !change.review.Actionable
		out.add(change)
	}
	if len(out.changes) == 0 || len(repairs) != 0 {
		return ErrReviewChanged
	}
	if skillsOnly && !blocked {
		for _, change := range out.changes {
			if marker := markers[change.review.Id]; marker != nil {
				if err := s.reviewRecoveryMarker(ctx, prior, marker, change, kept); err != nil {
					return err
				}
			}
			if change.review.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && len(kept) > 0 {
				retained := append(change.review.RetainedFiles, slices.Collect(maps.Keys(kept))...)
				slices.Sort(retained)
				change.review.RetainedFiles = slices.Compact(retained)
			}
		}
	}
	if blocked {
		for _, change := range out.changes {
			if change.step != nil {
				change.step = nil
				change.review.Actionable = false
				change.review.Summary = "Finish reviewing the other changes in this unit before applying this change."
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
	if step.Path == "" {
		return reviewUninstallMetadata(scan, state, step, item)
	}
	resource := scan.files[item.ResourceId]
	completion := prior.GetRequest().GetIntent().GetMode() == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	if completion && (resource == nil || resource.row.Path != step.Path || resource.shell == nil || !step.RemoveManagedRecord) {
		return nil, ErrReviewChanged
	}

	if resource == nil || resource.row.Path != step.Path {
		// Only a step in the admitted journal can supply a path missing from
		// current inventory, such as a skill marker or Worker policy file.
		resource = &fileResource{row: &pb.SetupResource{Id: item.ResourceId, Key: item.Key, Path: step.Path}}
	}
	parent, err := parentForStep(step, prior, nil, nil)
	if err != nil {
		change := uninstallStepChange(resource, item)
		change.needsReview("The reviewed directory changed. Inspect the original location before continuing.")
		return change, nil
	}
	ancestry := parent.parent.ancestry
	parent.parent.close()
	current, err := observeRegular(ctx, step.Path, false)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || current.ancestor != ancestry {
		change := uninstallStepChange(resource, item)
		change.needsReview("The uninstall path changed. Inspect the original location before continuing.")
		return change, nil
	}
	evidence, evidenceErr := s.fileEvidence(ctx, prior, step)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if inPlace := step.GetWindowsInPlace(); inPlace != nil &&
		inPlace.GetResolution() == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED &&
		(evidenceErr != nil || !evidence.published) {
		change := uninstallStepChange(resource, item)
		change.needsReview("Resolve the interrupted Windows file write before reviewing this file.")
		return change, nil
	}
	resourceRevision := current.revision()
	if repair != nil {
		inspectedRevision := resource.observed && resource.row.Revision == repair.Revision && resource.file.revision() == resourceRevision
		if repair.Revision != resourceRevision && !inspectedRevision {
			return nil, ErrReviewChanged
		}
		if repair.Decision == pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP {
			if current.missing != "" {
				return nil, ErrReviewChanged
			}
			change := uninstallStepChange(resource, item)
			change.review.Action = pb.SetupAction_SETUP_ACTION_KEEP_EDIT
			change.review.Summary = "Keep the reviewed local file."
			change.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_KEPT_FILE, &fileResource{row: resource.row, file: current}, nil, nil, "", "")
			change.step.RemoveManagedRecord = step.RemoveManagedRecord
			change.step.PhysicalKeys = slices.Clone(step.PhysicalKeys)
			return change, nil
		}
		if !s.principal.CanReadFiles {
			return nil, ErrFileReadRequired
		}
		if current.missing == "" && current.identity.links != 1 {
			return nil, ErrReviewChanged
		}
	}

	if evidenceErr == nil && evidence.published || step.RemoveFile && current.missing != "" {
		change := uninstallStepChange(resource, item)
		change.review.Action = pb.SetupAction_SETUP_ACTION_KEEP_EDIT
		change.review.Summary = "Record the uninstall change that is already complete."
		change.prepare(pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_KEPT_FILE, &fileResource{row: resource.row, file: current}, nil, nil, "", "")
		// The predecessor receipt still displays its captured backup.
		change.step.RemoveManagedRecord = step.RemoveManagedRecord
		change.step.PhysicalKeys = slices.Clone(step.PhysicalKeys)
		return change, nil
	}
	if repair == nil && current.missing != "" && !step.RemoveFile && step.BeforeObjectId != "" &&
		evidenceErr == nil && evidence.capturePath != "" && evidence.backupPath != "" {
		if err := s.checkPendingFile(ctx, prior, step); err != nil {
			return nil, err
		}
		change := uninstallStepChange(resource, item)
		change.review.Actionable = true
		change.review.Summary = "Publish the reviewed replacement using the verified original in recovery."
		change.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
		change.step = proto.CloneOf(step)
		change.step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED
		if change.step.RecoveryOperationId == "" {
			change.step.RecoveryOperationId = prior.Receipt.OperationId
		}
		return change, nil
	}
	if completion && !step.RemoveFile {
		change, err := s.planProfile(ctx, resource, nil, true, nil)
		if err != nil {
			return nil, err
		}
		if change != nil && change.review.Actionable {
			change.recovery = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
			return change, nil
		}
	}

	change := uninstallStepChange(resource, item)
	if repair == nil && (current.missing == "" &&
		(current.identity.object != step.BeforeObjectId || current.digest != step.BeforeDigest || current.identity.links != 1) ||
		current.missing != "" && step.BeforeObjectId != "") {
		change.needsReview("The reviewed file changed. Review the current file before continuing.")
		if item.Key.GetSkillName() != "" && filepath.Base(step.Path) != skills.MarkerFileName && current.missing == "" {
			change.recovery = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT
			change.review.ResourceRevision = resourceRevision
		}
		return change, nil
	}
	if completion {
		currentResource := *resource
		currentResource.file = current
		return planCompletion(&currentResource, nil, true, nil), nil
	}
	if repair != nil {
		change.review.Action = pb.SetupAction_SETUP_ACTION_BACK_UP_AND_REPLACE
		change.review.Summary = "Back up and replace the reviewed local file."
		if step.RemoveFile {
			change.review.Summary = "Back up and remove the reviewed local file."
		}
	}
	if step.FileReadRequired || repair != nil {
		file, err := observeRegular(ctx, step.Path, true)
		if err != nil || file.revision() != current.revision() {
			return nil, errors.Join(ErrReviewChanged, err)
		}
		change.review.Diff, change.review.DiffTruncated = skills.ReviewUnifiedDiff("a/"+resource.row.Name, "b/"+resource.row.Name, string(file.content), string(step.ReviewedPayload))
	}
	change.prepare(step.GetOperation(), &fileResource{row: resource.row, file: current}, step.ReviewedPayload, proto.CloneOf(step.ManagedAfter), "", "")
	change.step.RemoveFile = step.RemoveFile
	change.step.RemoveManagedRecord = step.RemoveManagedRecord
	change.step.PhysicalKeys = slices.Clone(step.PhysicalKeys)
	change.step.FileReadRequired = step.FileReadRequired || repair != nil
	change.step.CreateSkillRoot = step.CreateSkillRoot
	change.step.SkillMarkerPayloads = proto.CloneOf(step).SkillMarkerPayloads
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

func (s journalStore) reviewRecoveryMarker(ctx context.Context, prior *pb.SetupJournal, marker *pb.SetupJournalStep, change *plannedChange, kept map[string]bool) error {
	if change.step == nil || change.review.Action == pb.SetupAction_SETUP_ACTION_KEEP_EDIT || change.step.RecoveryOperationId != "" {
		return nil
	}
	dir := filepath.Dir(marker.Path)
	desired, err := markerFromStep(change.step, filepath.Base(dir))
	if err != nil {
		return err
	}
	if desired.FileIdentities == nil {
		desired.FileIdentities = map[string]string{}
	}
	if len(kept) != 0 {
		onDisk, err := observeRegular(ctx, marker.Path, true)
		if err != nil {
			return err
		}
		baseline, err := s.reviewedMarkerBaseline(ctx, prior, marker, onDisk)
		if err != nil {
			return err
		}
		if marker.RemoveFile {
			copy := *baseline
			desired = &copy
			desired.Files = map[string]string{}
			desired.FileIdentities = map[string]string{}
		}
		for rel, digest := range baseline.Files {
			if kept[filepath.Join(dir, filepath.FromSlash(rel))] {
				desired.Files[rel] = digest
				desired.FileIdentities[rel] = baseline.FileIdentities[rel]
			}
		}
	}
	for _, priorFile := range prior.Steps {
		if priorFile.UnitId != marker.UnitId || priorFile == marker || priorFile.RemoveFile {
			continue
		}
		rel, err := filepath.Rel(dir, priorFile.Path)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		if desired.Files[rel] == "" || desired.FileIdentities[rel] != "" {
			continue
		}
		evidence, err := s.fileEvidence(ctx, prior, priorFile)
		if err == nil && evidence.published {
			file, err := observeRegular(ctx, priorFile.Path, false)
			if err != nil || !newContentMatches(file, priorFile) || file.digest != desired.Files[rel] {
				return errors.Join(ErrReviewChanged, err)
			}
			desired.FileIdentities[rel] = file.identity.object
			change.step.SkillMarkerPayloads = append(change.step.SkillMarkerPayloads, &pb.SetupSkillFileEvidence{Path: priorFile.Path, Revision: file.revision()})
		}
	}
	if len(desired.Files) == 0 {
		return nil
	}
	payload, err := skills.RecordBytes(desired)
	if err != nil {
		return err
	}
	change.step.RemoveFile = false
	change.step.ReviewedPayload = payload
	change.step.ExpectedDigest = blockDigest(string(payload))
	return nil
}

func (s journalStore) validateRecoveryOrigin(ctx context.Context, journal *pb.SetupJournal, step *pb.SetupJournalStep) error {
	origin := step.RecoveryOperationId
	if origin == "" {
		return nil
	}
	if !canonicalUUID(origin) || origin == journal.GetReceipt().GetOperationId() {
		return ErrReviewChanged
	}
	unitID := step.UnitId
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := journal.GetReceipt().GetOperationId()
		if seen[id] {
			return ErrReviewChanged
		}
		seen[id] = true
		index := slices.IndexFunc(journal.Units, func(unit *pb.SetupJournalUnit) bool { return unit.UnitId == unitID })
		if index < 0 {
			return ErrReviewChanged
		}
		link := journal.Units[index].GetAcceptedPredecessor()
		if link == nil {
			return ErrReviewChanged
		}
		prior, err := s.load(link.OperationId)
		if err != nil {
			return errors.Join(ErrReviewChanged, err)
		}
		matching := slices.ContainsFunc(prior.Steps, func(source *pb.SetupJournalStep) bool {
			return source.UnitId == link.UnitId && source.ChangeId == step.ChangeId && source.Path == step.Path &&
				source.BeforeIdentity == step.BeforeIdentity && source.BeforeObjectId == step.BeforeObjectId &&
				source.AfterIdentity == step.AfterIdentity && source.ExpectedDigest == step.ExpectedDigest &&
				source.StagedPath == step.StagedPath && source.CapturePath == step.CapturePath &&
				(source.RecoveryOperationId == origin || source.RecoveryOperationId == "" && link.OperationId == origin)
		})
		if !matching {
			return ErrReviewChanged
		}
		if link.OperationId == origin {
			return nil
		}
		journal, unitID = prior, link.UnitId
	}
}

func uninstallStepChange(resource *fileResource, item *pb.SetupResultItem) *plannedChange {
	summary := "Finish the reviewed file change."
	if item.Action == pb.SetupAction_SETUP_ACTION_REMOVE_OWNED {
		summary = "Finish removing the reviewed file."
	}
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
	if item.Action == pb.SetupAction_SETUP_ACTION_EDIT_PROFILE {
		id := item.Key.GetStartupProfileId()
		if id == "" || len(step.SavedChoices) != 1 || step.SavedChoices[0].GetKey().GetStartupProfileId() != id {
			return nil, ErrReviewChanged
		}
		index := slices.IndexFunc(scan.profiles, func(profile shellProfile) bool {
			return profile.installation.ProfileId == id
		})
		if index < 0 {
			return nil, ErrReviewChanged
		}
		change := uninstallStepChange(&fileResource{row: &pb.SetupResource{Id: item.ResourceId, Key: item.Key}}, item)
		change.review.Paths = nil
		change.review.Summary = "Save the startup-file preference for " + scan.profiles[index].installation.Edition
		change.review.Before = fmt.Sprint(!slices.Contains(state.DeclinedProfileIds, id))
		change.review.After = fmt.Sprint(step.SavedChoices[0].Selected)
		change.review.Actionable = true
		change.step = proto.CloneOf(step)
		change.outcome = pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED
		return change, nil
	}
	if item.Action != pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION {
		return nil, ErrReviewChanged
	}
	if step.StandaloneSelection == nil && (step.ConfirmPolicy == nil || scan.skills.policyFile == nil ||
		!proto.Equal(scan.skills.policy.PolicyBinding, step.ConfirmPolicy)) {
		return nil, ErrReviewChanged
	}
	var observed string
	if step.StandaloneSelection != nil {
		var err error
		observed, err = revision(state)
		if err != nil {
			return nil, err
		}
	} else {
		observed = scan.skills.policyFile.file.revision()
		if observed != step.BeforeIdentity {
			return nil, ErrReviewChanged
		}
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
