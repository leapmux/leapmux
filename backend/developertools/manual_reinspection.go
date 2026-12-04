package developertools

import (
	"context"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

type manualVerificationKey struct {
	operation, resource, revision string
}

type staleManualLink struct {
	key       manualVerificationKey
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
	byOperation := make(map[string]*pb.SetupJournal, len(journals))
	verified := make(map[manualVerificationKey]bool)
	for _, journal := range journals {
		byOperation[journal.Receipt.OperationId] = journal
		if check := journal.GetVerification(); check != nil && verificationSucceeded(journal, check.ResourceId, check.ResourceRevision) {
			verified[manualVerificationKey{check.ParentOperationId, check.ResourceId, check.ResourceRevision}] = true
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
	seen := make(map[manualVerificationKey]bool)
	for _, journal := range journals {
		check := journal.GetVerification()
		if check == nil || journal.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		key := manualVerificationKey{check.ParentOperationId, check.ResourceId, check.ResourceRevision}
		parent := byOperation[key.operation]
		if seen[key] || verified[key] || parent.GetRequest() == nil || !slices.ContainsFunc(journal.Receipt.Items, func(item *pb.SetupResultItem) bool {
			return item.Key.GetCliDirectory() != 0 && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_FAILED && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
		}) {
			continue
		}
		for _, item := range parent.Receipt.Items {
			if item.ResourceId == key.resource && item.ExpectedRevision == key.revision && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK {
				link := staleManualLink{key: key, change: item.ChangeId}
				if done := completed[manualReinspectionKey{key.operation, item.ChangeId}]; done.resource == key.resource {
					link.successor = done.operation
				}
				stale = append(stale, link)
				seen[key] = true
				break
			}
		}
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
			step: &pb.SetupJournalStep{ChangeId: id, UnitId: id, Path: row.Path,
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

func projectManualReinspection(receipt *pb.SetupReceipt, journals []*pb.SetupJournal) {
	for _, old := range staleManualLinks(journals) {
		for _, item := range receipt.Items {
			parentItem := receipt.OperationId == old.key.operation && item.ChangeId == old.change
			verificationItem := receipt.GetVerificationParentOperationId() == old.key.operation &&
				item.ResourceId == old.key.resource && item.ExpectedRevision == old.key.revision &&
				item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			if !parentItem && !verificationItem {
				continue
			}
			item.ManualCommand = ""
			if old.successor != "" {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
				item.SuccessorOperationId = old.successor
			} else {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
				item.Detail = "The reviewed manual command link changed. Review Command-line tools again."
			}
		}
	}
}
