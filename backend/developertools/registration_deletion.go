package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

func completeRegistrationBinding(binding *pb.SetupPolicyBinding) bool {
	return binding.GetAuthorityId() != "" && binding.GetWorkerId() != "" && binding.GetOwnerId() != "" && binding.GetStoreId() != ""
}

func deletedRegistrationPath(a Account, binding *pb.SetupPolicyBinding, epoch string) string {
	id := digestParts("deleted-registration-v1", binding.GetAuthorityId(), binding.GetWorkerId(), binding.GetOwnerId(), binding.GetStoreId(), epoch)
	return filepath.Join(a.stateRoot(), "registration-deletions", id+".pb")
}

func readRegistrationDeletion(a Account, binding *pb.SetupPolicyBinding, epoch string) (*pb.SetupOrphanEvidence, error) {
	if !canonicalUUID(epoch) || !completeRegistrationBinding(binding) {
		return nil, nil
	}
	evidence := new(pb.SetupOrphanEvidence)
	err := readPrivateRecord(deletedRegistrationPath(a, binding, epoch), evidence)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if evidence.GetReason() != pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED ||
		!usableOrphanEvidence(&pb.SetupJournalUnit{OrphanEvidence: evidence}, binding) {
		return nil, errors.New("the saved Worker deletion evidence does not match its registration")
	}
	return evidence, nil
}

func writeRegistrationDeletion(ctx context.Context, a Account, evidence *pb.SetupOrphanEvidence, epoch string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := deletedRegistrationPath(a, evidence.Original, epoch)
	err := savePrivateRecord(path, evidence, true)
	if errors.Is(err, os.ErrExist) {
		recorded, readErr := readRegistrationDeletion(a, evidence.Original, epoch)
		if readErr == nil && proto.Equal(recorded, evidence) {
			return nil
		}
		return errors.Join(err, readErr)
	}
	return err
}

// PersistWorkerDeletion records positive evidence before the shutdown drain.
// An immutable record can be saved while an earlier admission holds the account
// lock. A pending epoch covers a journal that the admission saves later.
func (h *Host) PersistWorkerDeletion(ctx context.Context, binding *pb.SetupPolicyBinding, pendingEpoch string) error {
	if binding.GetAuthorityId() == "" || binding.GetWorkerId() == "" || binding.GetStoreId() == "" ||
		pendingEpoch != "" && (!canonicalUUID(pendingEpoch) || !completeRegistrationBinding(binding)) {
		return errors.New("incomplete Worker deletion evidence")
	}
	a, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	if !checkAccount(a) {
		return errors.New("cannot identify the Worker OS account")
	}
	dir, err := filepath.EvalSymlinks(h.config.PolicyDirectory)
	if err != nil {
		return err
	}
	storeID, err := PolicyStoreIdentity(dir)
	if err != nil || storeID != binding.StoreId {
		return errors.Join(ErrReviewChanged, err)
	}
	evidence := &pb.SetupOrphanEvidence{Original: binding, Reason: pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED}
	if pendingEpoch != "" {
		if err := writeRegistrationDeletion(ctx, a, evidence, pendingEpoch); err != nil {
			return err
		}
	}
	all, err := allAccountJournals(ctx, a)
	if err != nil {
		return err
	}
	seen := map[string]bool{pendingEpoch: true}
	for _, journal := range all {
		priorEpoch := journal.GetRegistrationEpoch()
		prior := journal.GetPolicyBinding()
		if seen[priorEpoch] || !canonicalUUID(priorEpoch) || !completeRegistrationBinding(prior) ||
			prior.AuthorityId != binding.AuthorityId || prior.WorkerId != binding.WorkerId || prior.StoreId != binding.StoreId ||
			binding.OwnerId != "" && prior.OwnerId != binding.OwnerId ||
			!slices.ContainsFunc(journal.GetUnits(), func(unit *pb.SetupJournalUnit) bool {
				return unit.GetReservationState() == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
			}) {
			continue
		}
		historical := &pb.SetupOrphanEvidence{Original: prior, Reason: pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED}
		if err := writeRegistrationDeletion(ctx, a, historical, priorEpoch); err != nil {
			return err
		}
		seen[priorEpoch] = true
	}
	return nil
}
