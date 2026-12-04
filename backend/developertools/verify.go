package developertools

import (
	"context"
	"errors"
	"os"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

func (h *Host) checkTarget(ctx context.Context, s journalStore, resource string) (shellVerification, error) {
	state, err := readAccountState(s.account)
	if err != nil {
		return shellVerification{}, err
	}
	scan, err := h.newInventory(ctx, s.account, state)
	if err != nil {
		return shellVerification{}, err
	}
	return h.verificationTarget(ctx, scan, resource, nil)
}

// ErrVerificationNotAdmitted identifies a rejection before journal creation.
var ErrVerificationNotAdmitted = errors.New("verification was not admitted")

// A verification UUID owns exactly one sequence of fresh shell processes.
// Once the start record exists, another request may read it but cannot launch it again.
func (h *Host) Verify(ctx context.Context, req *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error) {
	s, err := h.journalStore(ctx, req.GetDestinationId())
	if err != nil {
		return nil, err
	}
	if req.GetParentOperationId() != "" || req.GetRecoveryScopeId() != "" {
		if err := s.requireRecoveryScope(req.GetRecoveryScopeId()); err != nil {
			return nil, err
		}
	}
	if h.config.EphemeralRegistration {
		return nil, errPersistentWorker
	}
	if !canonicalUUID(req.OperationId) || req.ResourceId == "" || req.ResourceRevision == "" || req.ParentOperationId != "" && !canonicalUUID(req.ParentOperationId) {
		return nil, errors.New("verification requires a resource revision and canonical operation UUIDs")
	}
	var j *pb.SetupJournal
	var target shellVerification
	var manualParent *pb.SetupJournal
	var manualItem *pb.SetupResultItem
	var lock *os.File
	defer func() { releaseOperation(lock) }()
	if existing, e := s.load(req.OperationId); e == nil {
		return verifiedReplay(ctx, s, existing, req)
	} else if !errors.Is(e, ErrResultUnavailable) {
		return nil, e
	}
	release := func() {}
	if h.config.AdmitUnit != nil {
		release, err = h.config.AdmitUnit(ctx, s.principal)
		if err != nil {
			return nil, err
		}
	}
	defer release()
	err = withAccountLock(ctx, s.account, func() error {
		var e error
		j, e = s.load(req.OperationId)
		if e == nil {
			if !identicalAdmission(j.GetVerification(), req) {
				return ErrOperationConflict
			}
			return nil
		}
		if !errors.Is(e, ErrResultUnavailable) {
			return e
		}
		if req.ParentOperationId != "" {
			parent, e := s.load(req.ParentOperationId)
			if e != nil {
				return e
			}
			if parent.GetRequest() == nil {
				return errors.New("verification requires a matching Apply receipt")
			}
			found := false
			for _, it := range parent.Receipt.Items {
				if it.ResourceId == req.ResourceId && (it.NextAction == pb.SetupRecovery_SETUP_RECOVERY_VERIFY || it.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK) && it.ExpectedRevision == req.ResourceRevision {
					if it.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK {
						manualParent, manualItem = parent, it
					}
					found = true
					break
				}
			}
			if !found {
				return ErrReviewChanged
			}
			all, e := s.all(ctx)
			if e != nil {
				return e
			}
			for _, other := range all {
				if verificationSucceeded(other, req.ResourceId, req.ResourceRevision) && other.GetVerification().GetParentOperationId() == req.ParentOperationId {
					return errors.New("the receipt already has a completed verification")
				}
			}
		}
		if manualItem == nil {
			target, e = h.checkTarget(ctx, s, req.ResourceId)
			if e != nil {
				return errors.Join(ErrVerificationNotAdmitted, e)
			}
			if target.revision != req.ResourceRevision {
				return errors.Join(ErrVerificationNotAdmitted, ErrReviewChanged)
			}
		}

		var ok bool
		lock, ok, e = s.operationLock(req.OperationId)
		if e != nil {
			return e
		}
		if !ok {
			return ErrOperationConflict
		}
		j = s.newJournal(req.OperationId, h.config.Now().UnixMilli())
		j.Input = &pb.SetupJournal_Verification{Verification: proto.CloneOf(req)}
		j.Receipt.VerificationParentOperationId = proto.String(req.ParentOperationId)
		j.Receipt.Items = []*pb.SetupResultItem{{ChangeId: req.OperationId, ResourceId: req.ResourceId, Action: pb.SetupAction_SETUP_ACTION_VERIFY_SHELL, Outcome: pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, ExpectedRevision: req.ResourceRevision}}
		if manualItem != nil {
			j.Receipt.Items[0].Key = proto.CloneOf(manualItem.Key)
			j.Receipt.Items[0].Paths = slices.Clone(manualItem.Paths)
		}
		return s.save(j, true)
	})
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return verifiedReplay(ctx, s, j, req)
	}
	probe := h.verifySpelling
	if probe == nil {
		probe = verifySpelling
	}
	confirm := h.verifyManualLink
	if confirm == nil {
		confirm = confirmManualLink
	}
	var failure error
	if manualItem != nil {
		failure = confirm(ctx, manualParent, manualItem)
	} else {
		for _, name := range []string{"lmx", "leapmux"} {
			if failure = target.recheck(ctx); failure != nil {
				break
			}
			if failure = probe(ctx, h, s.account, target, name); failure != nil {
				break
			}
		}
	}

	err = withAccountLock(context.WithoutCancel(ctx), s.account, func() error {
		inputChanged := errors.Is(failure, ErrReviewChanged)
		if manualItem == nil {
			if ctx.Err() != nil {
				failure = ctx.Err()
			} else if e := target.recheck(ctx); e != nil {
				inputChanged = true
				failure = ErrReviewChanged
			}
		} else if failure == nil {
			failure = confirm(ctx, manualParent, manualItem)
		}

		item := j.Receipt.Items[0]
		if failure == nil {
			item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
			item.VerifiedRevision = req.ResourceRevision
			item.Detail = "A fresh shell offered completion for both lmx and leapmux."
			if manualItem != nil {
				item.Detail = "The command link points to the reviewed CLI."
			}
		} else {
			item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_FAILED
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_VERIFY
			if inputChanged || errors.Is(failure, ErrReviewChanged) {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			}
			item.Detail = verificationFailureDetail(failure)
			if manualItem != nil {
				item.Detail = "The manual command link does not match the reviewed directory and CLI. Complete the reviewed link before retrying."
				if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REINSPECT {
					item.Detail = "The reviewed manual command link changed. Review Command-line tools again."
				}
			}
		}
		j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
		return s.save(j, false)
	})
	if err != nil {
		return nil, err
	}
	return &pb.VerifySetupResponse{Receipt: proto.CloneOf(j.Receipt)}, nil
}

func verifiedReplay(ctx context.Context, s journalStore, j *pb.SetupJournal, req *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error) {
	if !identicalAdmission(j.GetVerification(), req) {
		return nil, ErrOperationConflict
	}
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &pb.VerifySetupResponse{Receipt: r}, nil
}

func verificationSucceeded(j *pb.SetupJournal, resource, revision string) bool {
	v := j.GetVerification()
	if v == nil || v.ResourceId != resource || v.ResourceRevision != revision || j.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
		return false
	}
	for _, item := range j.Receipt.Items {
		if item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED && item.VerifiedRevision == revision {
			return true
		}
	}
	return false
}

func projectLinkedOutcomes(r *pb.SetupReceipt, all []*pb.SetupJournal) {
	for _, later := range all {
		if later.GetRequest() == nil || later.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		for _, repair := range later.GetRequest().GetIntent().GetRepairs() {
			didRepair := false
			for _, it := range later.Receipt.Items {
				if it.ResourceId == repair.ResourceId && (it.Outcome == pb.SetupOutcome_SETUP_OUTCOME_KEPT || it.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED) {
					didRepair = true
					break
				}
			}
			if !didRepair {
				continue
			}
			for _, it := range r.Items {
				if it.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_EDIT && it.ResourceId == repair.ResourceId && it.ExpectedRevision == repair.Revision {
					it.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
					it.SuccessorOperationId = later.Receipt.OperationId
				}
			}
		}
	}
	for _, verified := range all {
		if verified.GetVerification().GetParentOperationId() != r.OperationId {
			continue
		}
		for _, item := range r.Items {
			if (item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_VERIFY || item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK) && verificationSucceeded(verified, item.ResourceId, item.ExpectedRevision) {
				if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
					item.Detail = "Verified the externally installed command link."
					item.ManualCommand = ""
				}
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
				item.VerifiedRevision = item.ExpectedRevision
			}
		}
	}
	projectManualReinspection(r, all)
}

func verificationFailureDetail(failure error) string {
	switch {
	case errors.Is(failure, ErrReviewChanged):
		return "The completion inputs changed during verification. Refresh the destination to verify the current files."
	case errors.Is(failure, context.DeadlineExceeded):
		return "Shell verification timed out."
	case errors.Is(failure, errBashScriptMissing):
		return "The expected Bash completion script is missing."
	case errors.Is(failure, errBashLoaderUnavailable):
		return "Bash autoload support is unavailable. Initialize bash-completion or use a Bash version that supports it."
	case errors.Is(failure, errBashCandidateMissing):
		return "Bash did not offer the expected completion candidate."
	default:
		return "The shell could not verify both command names. Reinspect the destination and try again."
	}
}
