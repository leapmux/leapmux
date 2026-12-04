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
	ID             string
	Revision       string
	Paths          []string
	RecoveryPaths  []string
	CanReconcile   bool
	Reason         string
	PolicyPath     string
	PolicyRevision string
	PolicyEffect   string
}

type localUnit struct {
	review   LocalUnitReview
	journal  *pb.SetupJournal
	unit     *pb.SetupJournalUnit
	evidence *pb.SetupOrphanEvidence
	suspend  *pb.SetupPolicyBinding
}

func reservationID(k unitIdentity) string {
	return digestParts("local-unit-v1", k.authority, k.principal, k.operation, k.unit)
}

func sameBinding(a, b *pb.SetupPolicyBinding) bool {
	return completeRegistrationBinding(a) && proto.Equal(a, b)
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
	state, err := readAccountState(a)
	if err != nil {
		return nil, err
	}
	var results []localUnit
	for _, j := range all {
		if j.PolicyBinding == nil {
			continue
		}
		var savedDeletion *pb.SetupOrphanEvidence
		var loadedDeletion bool
		for _, u := range j.Units {
			k := unitIdentity{j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, u.UnitId}
			if _, ok := idx.successors[k]; ok || u.ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
				continue
			}
			r := LocalUnitReview{ID: reservationID(k), CanReconcile: usableOrphanEvidence(u, j.PolicyBinding)}
			evidence := u.GetOrphanEvidence()
			inputs := []string{r.ID, j.Receipt.JournalRevision}
			if !r.CanReconcile {
				if !loadedDeletion {
					savedDeletion, err = readRegistrationDeletion(a, j.PolicyBinding, j.GetRegistrationEpoch())
					if err != nil {
						return nil, err
					}
					loadedDeletion = true
				}
				if savedDeletion != nil {
					evidence = savedDeletion
					r.CanReconcile = true
					inputs = append(inputs, "verified-deletion", j.GetRegistrationEpoch())
				} else {
					r.Reason = "The Worker has no confirmed deletion or replacement for this registration and policy directory."
				}
			}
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
			suspend, err := reviewOrphanPolicy(ctx, state, j, u, &r)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				r.CanReconcile = false
				r.Reason = "The current startup refresh policy cannot be verified."
			}
			inputs = append(inputs, r.PolicyPath, r.PolicyRevision, r.PolicyEffect)
			r.Revision = digestParts(inputs...)
			results = append(results, localUnit{review: r, journal: j, unit: u, evidence: evidence, suspend: suspend})
		}
	}
	slices.SortFunc(results, func(a, b localUnit) int { return strings.Compare(a.review.ID, b.review.ID) })
	return results, nil
}

func reviewOrphanPolicy(ctx context.Context, state *pb.SetupAccountState, j *pb.SetupJournal, unit *pb.SetupJournalUnit, review *LocalUnitReview) (*pb.SetupPolicyBinding, error) {
	if j.PolicyDirectory == "" {
		return nil, ErrReviewChanged
	}
	store, err := PolicyStoreIdentity(j.PolicyDirectory)
	if err != nil || store != j.GetPolicyBinding().GetStoreId() {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	review.PolicyPath = filepath.Join(j.PolicyDirectory, skills.WorkerStateFileName)
	observation, err := observeRegular(ctx, review.PolicyPath, true)
	if err != nil {
		return nil, err
	}
	review.PolicyRevision = observation.revision()
	store, err = PolicyStoreIdentity(j.PolicyDirectory)
	if err != nil || store != j.GetPolicyBinding().GetStoreId() {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	review.PolicyEffect = "Startup refresh is off."
	if observation.missing != "" {
		return nil, nil
	}
	policy, err := skills.DecodeWorkerState(observation.content)
	if err != nil {
		return nil, err
	}
	if policy.PolicyBinding == nil && !policy.AutoSync {
		return nil, nil
	}
	if !sameBinding(policy.PolicyBinding, j.PolicyBinding) && !sameBinding(policy.PolicyBinding, unit.GetOrphanEvidence().GetReplacement()) {
		return nil, ErrReviewChanged
	}
	switch {
	case !policy.AutoSync:
		return nil, nil
	case policyIsSuspended(state, policy.PolicyBinding):
		review.PolicyEffect = "Startup refresh is already suspended."
	case orphanPolicyMatchesFiles(ctx, policy):
		review.PolicyEffect = "Keep the current startup refresh policy."
	default:
		review.PolicyEffect = "Suspend startup refresh because the enabled skills differ from the files being kept."
		return policy.PolicyBinding, nil
	}
	return nil, nil
}

func orphanPolicyMatchesFiles(ctx context.Context, policy skills.WorkerState) bool {
	if len(policy.Enabled) == 0 {
		return true
	}
	for _, target := range policy.Targets {
		pinned, found := policy.ResolvedRoots[target]
		if !found {
			return false
		}
		current, eligible, err := inspectSkillRootPin(pinned.Path)
		if err != nil || !eligible || current != pinned {
			return false
		}
		for _, name := range policy.Enabled {
			skill, ok := skills.Lookup(name)
			if !ok {
				return false
			}
			dir := filepath.Join(pinned.Path, name)
			observation, err := observeRegular(ctx, filepath.Join(dir, skills.MarkerFileName), true)
			if err != nil || observation.missing != "" {
				return false
			}
			marker, err := skills.DecodeMarker(observation.content, name)
			if err != nil {
				return false
			}
			for rel, digest := range marker.Files {
				file, err := observeRegular(ctx, filepath.Join(dir, filepath.FromSlash(rel)), false)
				if err != nil || file.missing != "" || file.digest != digest || file.identity.object != marker.FileIdentities[rel] {
					return false
				}
			}
			for _, bundled := range skill.Files {
				if _, managed := marker.Files[bundled.RelPath]; managed {
					continue
				}
				file, err := observeRegular(ctx, filepath.Join(dir, filepath.FromSlash(bundled.RelPath)), false)
				if err != nil || file.missing == "" {
					return false
				}
			}
		}
	}
	return true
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
		if u.suspend != nil {
			if err := suspendPolicy(a, u.suspend); err != nil {
				return err
			}
		}
		j = s.newJournal(uuid.NewString(), h.config.Now().UnixMilli())
		j.Input = &pb.SetupJournal_LocalReconciliation{LocalReconciliation: &pb.SetupLocalReconciliation{ReservationId: id, ObservedRevision: revision}}
		j.Units = []*pb.SetupJournalUnit{{UnitId: id, PhysicalReservationKeys: slices.Clone(u.unit.PhysicalReservationKeys), AcceptedPredecessor: &pb.SetupPredecessor{OperationId: u.journal.Receipt.OperationId, UnitId: u.unit.UnitId, JournalRevision: u.journal.Receipt.JournalRevision}, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED, OrphanEvidence: proto.CloneOf(u.evidence)}}
		j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
		j.Receipt.Items = []*pb.SetupResultItem{{UnitId: id, ResourceId: id, Action: pb.SetupAction_SETUP_ACTION_KEEP_EDIT, Outcome: pb.SetupOutcome_SETUP_OUTCOME_KEPT, Paths: u.review.Paths, Detail: "Kept the current files and their retained recovery copies."}}
		if u.suspend != nil {
			j.Receipt.Items[0].Detail += " Suspended startup refresh."
		}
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
		return suspendPolicy(a, old)
	})
}

// The account lock serializes this suspension with every startup writer.
func suspendPolicy(a Account, binding *pb.SetupPolicyBinding) error {
	state, err := readAccountState(a)
	if err != nil {
		return err
	}
	if policyIsSuspended(state, binding) {
		return nil
	}
	state.SuspendedPolicies = append(state.SuspendedPolicies, proto.CloneOf(binding))
	return savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
}

func policyIsSuspended(state *pb.SetupAccountState, binding *pb.SetupPolicyBinding) bool {
	return slices.ContainsFunc(state.GetSuspendedPolicies(), func(p *pb.SetupPolicyBinding) bool { return sameBinding(p, binding) })
}
