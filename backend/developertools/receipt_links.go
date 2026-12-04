package developertools

import pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

type repairReceiptKey struct {
	resource, revision string
}

type linkedOutcomes struct {
	repairs            map[repairReceiptKey]string
	verified           map[verificationLinkKey]bool
	staleManualParents map[manualReinspectionKey]staleManualLink
	staleManualChecks  map[verificationLinkKey]staleManualLink
}

func indexVerifiedOutcomes(journals []*pb.SetupJournal) map[verificationLinkKey]bool {
	verified := make(map[verificationLinkKey]bool)
	for _, journal := range journals {
		if check := journal.GetVerification(); check != nil && verificationSucceeded(journal, check.ResourceId, check.ResourceRevision) {
			verified[verificationLinkKey{check.ParentOperationId, check.ResourceId, check.ResourceRevision}] = true
		}
	}
	return verified
}

func indexLinkedOutcomes(journals []*pb.SetupJournal) linkedOutcomes {
	index := linkedOutcomes{
		repairs:            make(map[repairReceiptKey]string),
		verified:           indexVerifiedOutcomes(journals),
		staleManualParents: make(map[manualReinspectionKey]staleManualLink),
		staleManualChecks:  make(map[verificationLinkKey]staleManualLink),
	}
	for _, journal := range journals {
		repairs := journal.GetRequest().GetIntent().GetRepairs()
		if len(repairs) == 0 || journal.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		repairedResources := make(map[string]bool)
		for _, item := range journal.Receipt.Items {
			if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_KEPT || item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED {
				repairedResources[item.ResourceId] = true
			}
		}
		for _, repair := range repairs {
			key := repairReceiptKey{repair.ResourceId, repair.Revision}
			if _, exists := index.repairs[key]; !exists && repairedResources[repair.ResourceId] {
				// Preserve the first matching repair in the caller's order.
				index.repairs[key] = journal.Receipt.OperationId
			}
		}
	}
	for _, stale := range collectStaleManualLinks(journals, index.verified) {
		index.staleManualParents[manualReinspectionKey{stale.key.operation, stale.change}] = stale
		index.staleManualChecks[stale.key] = stale
	}
	return index
}

func (links linkedOutcomes) project(receipt *pb.SetupReceipt) {
	for _, item := range receipt.Items {
		switch item.NextAction {
		case pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT:
			if successor, ok := links.repairs[repairReceiptKey{item.ResourceId, item.ExpectedRevision}]; ok {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
				item.SuccessorOperationId = successor
			}
		case pb.SetupRecovery_SETUP_RECOVERY_VERIFY, pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK:
			if links.verified[verificationLinkKey{receipt.OperationId, item.ResourceId, item.ExpectedRevision}] {
				if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
					item.Detail = "Verified the externally installed command link."
					item.ManualCommand = ""
				}
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
				item.VerifiedRevision = item.ExpectedRevision
			}
		default:
		}
		stale, matched := links.staleManualParents[manualReinspectionKey{receipt.OperationId, item.ChangeId}]
		if !matched && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REINSPECT {
			stale, matched = links.staleManualChecks[verificationLinkKey{receipt.GetVerificationParentOperationId(), item.ResourceId, item.ExpectedRevision}]
		}
		if !matched {
			continue
		}
		item.ManualCommand = ""
		if stale.successor != "" {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
			item.SuccessorOperationId = stale.successor
		} else {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			item.Detail = "The reviewed manual command link changed. Review Command-line tools again."
		}
	}
}
