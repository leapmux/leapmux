package developertools

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"google.golang.org/protobuf/proto"
)

// LocalUnitReview is the OS account's view of an unfinished Worker unit. It
// carries only paths and local recovery evidence. The remote request stays private.
type LocalUnitReview struct {
	ID            string
	Revision      string
	Paths         []string
	RecoveryPaths []string
	CanReconcile  bool
	Reason        string
}

type localUnit struct {
	review  LocalUnitReview
	journal *pb.SetupJournal
	unit    *pb.SetupJournalUnit
}

func reservationID(k unitIdentity) string {
	return digestParts("local-unit-v1", k.authority, k.principal, k.operation, k.unit)
}

func sameBinding(a, b *pb.SetupPolicyBinding) bool {
	return a != nil && b != nil && a.AuthorityId != "" && a.WorkerId != "" && a.OwnerId != "" && a.StoreId != "" && proto.Equal(a, b)
}

func usableOrphanEvidence(unit *pb.SetupJournalUnit, bound *pb.SetupPolicyBinding) bool {
	e := unit.GetOrphanEvidence()
	if !sameBinding(e.GetOriginal(), bound) {
		return false
	}
	switch e.Reason {
	case pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED:
		return e.Replacement == nil
	case pb.SetupOrphanReason_SETUP_ORPHAN_REASON_OWNER_CHANGED, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_REPLACED:
		n := e.GetReplacement()
		return n.GetAuthorityId() == bound.AuthorityId && n.GetStoreId() == bound.StoreId && n.GetWorkerId() != "" && n.GetOwnerId() != "" && (n.WorkerId != bound.WorkerId || n.OwnerId != bound.OwnerId)
	default:
		return false
	}
}

func (h *Host) localUnits(ctx context.Context, a Account) ([]localUnit, error) {
	all, err := allAccountJournals(ctx, a)
	if err != nil {
		return nil, err
	}
	idx, err := recoverReservations(all)
	if err != nil {
		return nil, err
	}
	var results []localUnit
	for _, j := range all {
		if j.PolicyBinding == nil {
			continue
		}
		for _, u := range j.Units {
			k := unitIdentity{j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, u.UnitId}
			if _, ok := idx.successors[k]; ok || u.ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
				continue
			}
			r := LocalUnitReview{ID: reservationID(k), CanReconcile: usableOrphanEvidence(u, j.PolicyBinding)}
			if !r.CanReconcile {
				r.Reason = "The Worker has no confirmed deletion or replacement for this registration and policy directory."
			}
			inputs := []string{r.ID, j.Receipt.JournalRevision}
			for _, st := range j.Steps {
				if st.UnitId != u.UnitId {
					continue
				}
				if st.Path != "" {
					r.Paths = append(r.Paths, st.Path)
					current, e := observeCommand(ctx, st.Path)
					if e != nil {
						r.CanReconcile = false
						r.Reason = "The current file identity cannot be verified."
					} else {
						inputs = append(inputs, st.Path, current.revision())
					}
				}
				for _, path := range []string{st.BackupPath, st.CapturePath} {
					if path != "" {
						r.RecoveryPaths = append(r.RecoveryPaths, path)
					}
				}
			}
			r.Revision = digestParts(inputs...)
			results = append(results, localUnit{r, j, u})
		}
	}
	slices.SortFunc(results, func(a, b localUnit) int { return strings.Compare(a.review.ID, b.review.ID) })
	return results, nil
}

func (h *Host) ListLocalUnits(ctx context.Context) ([]LocalUnitReview, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	if p.Kind != "local" {
		return nil, errors.New("reconcile setup from the affected OS account")
	}
	found, err := h.localUnits(ctx, a)
	if err != nil {
		return nil, err
	}
	result := make([]LocalUnitReview, 0, len(found))
	for _, u := range found {
		result = append(result, u.review)
	}
	return result, nil
}

// RecordRegistrationChange is for the Worker's authenticated registration
// lifecycle. Missing local state and a failed discovery never produce evidence.
func (h *Host) RecordRegistrationChange(ctx context.Context, original, replacement *pb.SetupPolicyBinding, reason pb.SetupOrphanReason) error {
	a, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	evidence := &pb.SetupOrphanEvidence{Original: original, Replacement: replacement, Reason: reason}
	if !usableOrphanEvidence(&pb.SetupJournalUnit{OrphanEvidence: evidence}, original) {
		return errors.New("the registration change lacks verified evidence")
	}
	found, err := h.localUnits(ctx, a)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(found, func(u localUnit) bool { return sameBinding(u.journal.PolicyBinding, original) }) {
		return nil
	}
	return withAccountLock(ctx, a, func() error {
		found, err := h.localUnits(ctx, a)
		if err != nil {
			return err
		}
		for _, u := range found {
			if !sameBinding(u.journal.PolicyBinding, original) {
				continue
			}
			u.unit.OrphanEvidence = proto.CloneOf(evidence)
			if err := reviseJournal(u.journal); err != nil {
				return err
			}
			space, err := journalNamespace(a, u.journal)
			if err != nil {
				return err
			}
			path := filepath.Join(a.stateRoot(), "operations", space, u.journal.Receipt.OperationId+".pb")
			if err := savePrivateRecord(path, u.journal, false); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Host) ReconcileLocal(ctx context.Context, id, revision string) (*pb.SetupReceipt, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	if p.Kind != "local" {
		return nil, errors.New("reconcile setup from the affected OS account")
	}
	s := journalStore{a, p}
	var j *pb.SetupJournal
	err = withAccountLock(ctx, a, func() error {
		units, e := h.localUnits(ctx, a)
		if e != nil {
			return e
		}
		i := slices.IndexFunc(units, func(u localUnit) bool { return u.review.ID == id })
		if i < 0 {
			return ErrResultUnavailable
		}
		u := units[i]
		if !u.review.CanReconcile || u.review.Revision != revision {
			return ErrReviewChanged
		}
		j = s.newJournal(uuid.NewString(), h.config.Now().UnixMilli())
		j.Input = &pb.SetupJournal_LocalReconciliation{LocalReconciliation: &pb.SetupLocalReconciliation{ReservationId: id, ObservedRevision: revision}}
		j.Units = []*pb.SetupJournalUnit{{UnitId: id, PhysicalReservationKeys: slices.Clone(u.unit.PhysicalReservationKeys), AcceptedPredecessor: &pb.SetupPredecessor{OperationId: u.journal.Receipt.OperationId, UnitId: u.unit.UnitId, JournalRevision: u.journal.Receipt.JournalRevision}, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED, OrphanEvidence: proto.CloneOf(u.unit.OrphanEvidence)}}
		j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
		j.Receipt.Items = []*pb.SetupResultItem{{UnitId: id, ResourceId: id, Action: pb.SetupAction_SETUP_ACTION_KEEP_EDIT, Outcome: pb.SetupOutcome_SETUP_OUTCOME_KEPT, Paths: u.review.Paths, Detail: "Kept the current files and their retained recovery copies."}}
		return s.save(j, true)
	})
	if err != nil {
		return nil, err
	}
	return proto.CloneOf(j.Receipt), nil
}

// ObserveWorkerRegistration records positive evidence for held units even
// when an interrupted first setup never reached the Worker policy write.
func (h *Host) ObserveWorkerRegistration(ctx context.Context, current *pb.SetupPolicyBinding, deleted bool) error {
	a, err := h.config.Account(ctx)
	if err != nil {
		return err
	}
	if current.GetAuthorityId() == "" || current.GetWorkerId() == "" || current.GetStoreId() == "" {
		return errors.New("incomplete registration evidence")
	}
	if err := h.suspendPreviousPolicy(ctx, a, current, deleted); err != nil {
		return err
	}
	all, err := allAccountJournals(ctx, a)
	if err != nil {
		return err
	}
	observed := map[string]bool{}
	for _, j := range all {
		old := j.PolicyBinding
		if old == nil || old.AuthorityId != current.AuthorityId || old.StoreId != current.StoreId {
			continue
		}
		if !slices.ContainsFunc(j.Units, func(u *pb.SetupJournalUnit) bool {
			return u.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
		}) {
			continue
		}
		key := digestParts(old.WorkerId, old.OwnerId)
		if observed[key] {
			continue
		}
		observed[key] = true
		if deleted {
			if old.WorkerId == current.WorkerId && (current.OwnerId == "" || current.OwnerId == old.OwnerId) {
				if err := h.RecordRegistrationChange(ctx, old, nil, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED); err != nil {
					return err
				}
			}
		} else if old.WorkerId != current.WorkerId || old.OwnerId != current.OwnerId {
			reason := pb.SetupOrphanReason_SETUP_ORPHAN_REASON_OWNER_CHANGED
			if old.WorkerId != current.WorkerId {
				reason = pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_REPLACED
			}
			if err := h.RecordRegistrationChange(ctx, old, current, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Host) suspendPreviousPolicy(ctx context.Context, a Account, verified *pb.SetupPolicyBinding, deleted bool) error {
	if h.config.PolicyDirectory == "" {
		return nil
	}
	dataDir, err := filepath.EvalSymlinks(h.config.PolicyDirectory)
	if err != nil {
		return err
	}
	store, err := PolicyStoreIdentity(dataDir)
	if err != nil {
		return err
	}
	if store != verified.StoreId {
		return ErrReviewChanged
	}
	readPrevious := func() (*pb.SetupPolicyBinding, error) {
		st, e := skills.LoadWorkerState(dataDir)
		if e != nil {
			return nil, e
		}
		old := st.PolicyBinding
		if old == nil || old.AuthorityId != verified.AuthorityId || old.StoreId != verified.StoreId {
			return nil, nil
		}
		if deleted {
			if old.WorkerId != verified.WorkerId || verified.OwnerId != "" && old.OwnerId != verified.OwnerId {
				return nil, nil
			}
		} else if sameBinding(old, verified) {
			return nil, nil
		}
		return old, nil
	}
	old, err := readPrevious()
	if err != nil || old == nil {
		return err
	}
	return withAccountLock(ctx, a, func() error {
		old, e := readPrevious()
		if e != nil || old == nil {
			return e
		}
		state, e := readAccountState(a)
		if e != nil {
			return e
		}
		if policyIsSuspended(state, old) {
			return nil
		}
		state.SuspendedPolicies = append(state.SuspendedPolicies, proto.CloneOf(old))
		return savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
	})
}
func policyIsSuspended(state *pb.SetupAccountState, binding *pb.SetupPolicyBinding) bool {
	return slices.ContainsFunc(state.GetSuspendedPolicies(), func(p *pb.SetupPolicyBinding) bool { return sameBinding(p, binding) })
}
