package developertools

import (
	"context"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type verificationLinkKey struct {
	operation, resource, revision string
}

type staleManualLink struct {
	key       verificationLinkKey
	change    string
	successor string
}

type manualReinspectionKey struct {
	operation, change string
}

type completedManualReinspection struct {
	operation, resource string
}

func staleManualLinks(journals []*pb.SetupJournal) []staleManualLink {
	return collectStaleManualLinks(journals, indexVerifiedOutcomes(journals))
}

func collectStaleManualLinks(journals []*pb.SetupJournal, verified map[verificationLinkKey]bool) []staleManualLink {
	manualParents := make(map[verificationLinkKey]string)
	for _, journal := range journals {
		if journal.GetRequest() == nil {
			continue
		}
		for _, item := range journal.Receipt.Items {
			if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK {
				key := verificationLinkKey{journal.Receipt.OperationId, item.ResourceId, item.ExpectedRevision}
				if _, exists := manualParents[key]; !exists {
					manualParents[key] = item.ChangeId
				}
			}
		}
	}
	completed := make(map[manualReinspectionKey]completedManualReinspection)
	for _, journal := range journals {
		if journal.GetRequest() == nil || journal.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		items := make(map[string]*pb.SetupResultItem, len(journal.Receipt.Items))
		for _, item := range journal.Receipt.Items {
			items[item.ChangeId] = item
		}
		for _, step := range journal.Steps {
			link := step.GetManualLinkReinspection()
			item := items[step.ChangeId]
			if link != nil && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED &&
				item.GetAction() == pb.SetupAction_SETUP_ACTION_KEEP_EDIT && item.GetOutcome() == pb.SetupOutcome_SETUP_OUTCOME_KEPT {
				completed[manualReinspectionKey{link.OperationId, link.ChangeId}] = completedManualReinspection{
					operation: journal.Receipt.OperationId, resource: item.ResourceId,
				}
			}
		}
	}
	var stale []staleManualLink
	seen := make(map[verificationLinkKey]bool)
	for _, journal := range journals {
		check := journal.GetVerification()
		if check == nil || journal.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		key := verificationLinkKey{check.ParentOperationId, check.ResourceId, check.ResourceRevision}
		change, hasParent := manualParents[key]
		if seen[key] || verified[key] || !hasParent || !slices.ContainsFunc(journal.Receipt.Items, func(item *pb.SetupResultItem) bool {
			return item.Key.GetCliDirectory() != 0 && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_FAILED && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		}) {
			continue
		}
		link := staleManualLink{key: key, change: change}
		if done := completed[manualReinspectionKey{key.operation, change}]; done.resource == key.resource {
			link.successor = done.operation
		}
		stale = append(stale, link)
		seen[key] = true
	}
	return stale
}

func (h *Host) manualReinspectionProof(ctx context.Context, account Account, path, source string, directory pb.SetupDirectory) (string, string, error) {
	if !samePath(h.config.CommandSource, source) || directory == pb.SetupDirectory_SETUP_DIRECTORY_SYSTEM &&
		(!systemSourceTrusted(source) || !systemSourceTrusted(filepath.Dir(path))) {
		return "", "", ErrReviewChanged
	}
	name := "leapmux"
	if samePath(path, filepath.Join(filepath.Dir(path), commandFilename("lmx"))) {
		name = "lmx"
	}
	search := h.searchPath(account)
	winner := search.winningCommand(name, search.directories, nil)
	if !sameCommandEntry(winner, path) {
		return "", "", ErrReviewChanged
	}
	sourceFile, err := observeRegular(ctx, source, false)
	if err != nil || sourceFile.missing != "" {
		return "", "", ErrReviewChanged
	}
	current, err := executableEvidence(ctx, &inventory{}, winner)
	if err != nil || !samePath(current.resolved, source) && !externalLeapMux(current.resolved) {
		return "", "", ErrReviewChanged
	}
	return digestParts("manual-link-reinspection", winner, current.revision), sourceFile.commandSourceRevision(), nil
}

func (h *Host) addManualReinspection(ctx context.Context, plan *destinationPlan, account Account, row *pb.SetupResource, stale []staleManualLink) {
	for _, old := range stale {
		if old.key.resource != row.Id || old.successor != "" {
			continue
		}
		proof, sourceProof, err := h.manualReinspectionProof(ctx, account, row.Path, h.config.CommandSource, row.Key.GetCliDirectory())
		if err != nil {
			return
		}
		id := digestParts("manual-reinspection", old.key.operation, old.change)
		plan.add(&plannedChange{
			review: &pb.SetupChange{Id: id, UnitId: id, ResourceId: row.Id, Paths: []string{row.Path}, Key: row.Key,
				Action: pb.SetupAction_SETUP_ACTION_KEEP_EDIT, Actionable: true, Summary: "Acknowledge the current command after the manual link review changed."},
			step: &pb.SetupJournalStep{Operation: pb.SetupStepOperation_SETUP_STEP_OPERATION_VERIFY_MANUAL_LINK, ChangeId: id, UnitId: id, Path: row.Path,
				BeforeIdentity: proof, StableSource: h.config.CommandSource, SourceRevision: sourceProof,
				ManualLinkReinspection: &pb.SetupManualLinkReinspection{OperationId: old.key.operation, ChangeId: old.change}},
			outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED,
		})
	}
}

func (h *Host) revalidateManualReinspection(ctx context.Context, account Account, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	proof, sourceProof, err := h.manualReinspectionProof(ctx, account, step.Path, step.StableSource, item.Key.GetCliDirectory())
	if err != nil || proof != step.BeforeIdentity || sourceProof != step.SourceRevision {
		return ErrReviewChanged
	}
	return nil
}
