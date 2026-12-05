package developertools

import (
	"context"
	"errors"
	"fmt"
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
	review        LocalUnitReview
	journal       *pb.SetupJournal
	unit          *pb.SetupJournalUnit
	evidence      *pb.SetupOrphanEvidence
	suspend       *pb.SetupPolicyBinding
	stateRevision string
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
	pending := make(map[unitIdentity]string)
	for _, journal := range all {
		input := journal.GetLocalReconciliation()
		if input == nil || journal.GetReceipt().GetState() == pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		for _, unit := range journal.GetUnits() {
			pending[journalUnitIdentity(journal, unit.UnitId)] = input.ReservationId
		}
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
			id := reservationID(k)
			successor, transferred := idx.successors[k]
			if transferred && pending[successor] != id || u.ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
				continue
			}
			r := LocalUnitReview{ID: id, CanReconcile: usableOrphanEvidence(u, j.PolicyBinding)}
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
				paths, revisions, err := orphanRecoveryEvidence(ctx, a, j, st)
				if err != nil {
					r.CanReconcile = false
					r.Reason = "A recovery copy is missing or its identity cannot be verified."
				} else {
					r.RecoveryPaths = append(r.RecoveryPaths, paths...)
					inputs = append(inputs, revisions...)
				}
			}
			suspend, err := reviewOrphanPolicy(ctx, state, j, evidence, &r)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				r.CanReconcile = false
				r.Reason = "The current startup refresh policy cannot be verified."
			}
			inputs = append(inputs, r.PolicyPath, r.PolicyRevision)
			stateRevision := digestParts(inputs...)
			r.Revision = digestParts(stateRevision, r.PolicyEffect)
			results = append(results, localUnit{review: r, journal: j, unit: u, evidence: evidence, suspend: suspend, stateRevision: stateRevision})
		}
	}
	slices.SortFunc(results, func(a, b localUnit) int { return strings.Compare(a.review.ID, b.review.ID) })
	return results, nil
}

func orphanRecoveryEvidence(ctx context.Context, account Account, j *pb.SetupJournal, step *pb.SetupJournalStep) ([]string, []string, error) {
	if step.BackupPath == "" && step.CapturePath == "" {
		return nil, nil, nil
	}
	principal, err := journalPrincipal(account, j)
	if err != nil {
		return nil, nil, err
	}
	store := journalStore{account, principal}
	if err := store.validateRecoveryOrigin(ctx, j, step); err != nil {
		return nil, nil, err
	}
	recovery, err := privateParent(store.recoveryPath(j, step), false)
	if err != nil {
		return nil, nil, err
	}
	defer recovery.parent.close()
	var paths, revisions []string
	if step.BackupPath != "" {
		path, err := verifiedBackup(ctx, recovery, step)
		if err != nil || path != step.BackupPath {
			return nil, nil, errors.Join(ErrReviewChanged, err)
		}
		saved, err := observedEntry(ctx, recovery.parent.dir, filepath.Base(path), recovery.parent.ancestry)
		if err != nil || saved.missing != "" || saved.digest != step.BeforeDigest {
			return nil, nil, errors.Join(ErrReviewChanged, err)
		}
		paths = append(paths, path)
		revisions = append(revisions, path, saved.revision())
	}
	if step.CapturePath != "" {
		if step.CapturePath != recovery.path {
			return nil, nil, ErrReviewChanged
		}
		saved, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
		if err != nil {
			return nil, nil, err
		}
		if captureMatches(saved, step) {
			paths = append(paths, recovery.path)
		} else if step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED ||
			(saved.missing == "" && !matchesCapturePlaceholder(saved, step)) {
			return nil, nil, ErrReviewChanged
		}
		revisions = append(revisions, recovery.path, saved.revision())
	}
	if err := recovery.check(); err != nil {
		return nil, nil, err
	}
	return paths, revisions, nil
}

func reviewOrphanPolicy(ctx context.Context, state *pb.SetupAccountState, j *pb.SetupJournal, evidence *pb.SetupOrphanEvidence, review *LocalUnitReview) (*pb.SetupPolicyBinding, error) {
	if j.PolicyDirectory == "" {
		return nil, ErrReviewChanged
	}
	review.PolicyPath = filepath.Join(j.PolicyDirectory, skills.WorkerStateFileName)
	observation, err := observeRegular(ctx, review.PolicyPath, true)
	if err != nil {
		return nil, err
	}
	review.PolicyRevision = observation.revision()
	if evidence.GetReason() == pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_DELETED &&
		observation.missing != "" && filepath.Dir(observation.missing) != "." {
		review.PolicyEffect = "The deleted Worker's policy directory is absent."
		return nil, nil
	}
	store, err := PolicyStoreIdentity(j.PolicyDirectory)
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
	if !sameBinding(policy.PolicyBinding, j.PolicyBinding) && !sameBinding(policy.PolicyBinding, evidence.GetReplacement()) {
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
	// The reservation identifies one local confirmation across process restarts.
	operation := uuid.NewSHA1(uuid.NameSpaceOID, []byte(digestParts("local-reconciliation", id))).String()
	var receipt *pb.SetupReceipt
	err = withAccountLock(ctx, a, func() error {
		pending, err := s.load(operation)
		if err != nil && !errors.Is(err, ErrResultUnavailable) {
			return err
		}
		if pending != nil &&
			(pending.GetLocalReconciliation().GetReservationId() != id || len(pending.Units) != 1 ||
				pending.Units[0].GetUnitId() != id || len(pending.Receipt.Items) != 1 ||
				pending.Receipt.Items[0].GetUnitId() != id) {
			return ErrOperationConflict
		}
		if pending != nil && pending.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			if pending.GetLocalReconciliation().GetObservedRevision() != revision {
				return ErrReviewChanged
			}
			receipt = pending.Receipt
			return nil
		}
		units, err := h.localUnits(ctx, a)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(units, func(u localUnit) bool { return u.review.ID == id })
		if i < 0 {
			return ErrResultUnavailable
		}
		u := units[i]
		if !u.review.CanReconcile {
			return ErrReviewChanged
		}
		input := pending.GetLocalReconciliation()
		resuming := input != nil && input.ObservedRevision == revision && input.ObservedStateRevision == u.stateRevision
		if !resuming {
			if u.review.Revision != revision {
				return ErrReviewChanged
			}
			fresh := pending == nil
			if fresh {
				pending = s.newJournal(operation, h.config.Now().UnixMilli())
				pending.Units = []*pb.SetupJournalUnit{{UnitId: id, PhysicalReservationKeys: slices.Clone(u.unit.PhysicalReservationKeys), AcceptedPredecessor: &pb.SetupPredecessor{
					OperationId: u.journal.Receipt.OperationId, UnitId: u.unit.UnitId, JournalRevision: u.journal.Receipt.JournalRevision,
				}, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD, OrphanEvidence: proto.CloneOf(u.evidence)}}
			}
			input = &pb.SetupLocalReconciliation{ReservationId: id, ObservedRevision: revision, ObservedStateRevision: u.stateRevision, SuspendPolicy: proto.CloneOf(u.suspend)}
			pending.Input = &pb.SetupJournal_LocalReconciliation{LocalReconciliation: input}
			pending.Receipt.Items = []*pb.SetupResultItem{{UnitId: id, ResourceId: id, Action: pb.SetupAction_SETUP_ACTION_KEEP_EDIT, Paths: u.review.Paths}}
			if err := s.save(pending, fresh); err != nil {
				return err
			}
		}
		if input.SuspendPolicy != nil {
			if err := suspendPolicy(a, input.SuspendPolicy); err != nil {
				return err
			}
			if h.afterLocalPolicySuspended != nil {
				h.afterLocalPolicySuspended()
			}
		}
		item := pending.Receipt.Items[0]
		item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
		item.Detail = "Kept the current files."
		if len(u.review.RecoveryPaths) != 0 {
			item.Detail = "Kept the current files and their verified recovery copies."
		}
		if input.SuspendPolicy != nil {
			item.Detail += " Suspended startup refresh."
		}
		pending.Units[0].ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED
		pending.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
		if err := s.save(pending, false); err != nil {
			return err
		}
		receipt = pending.Receipt
		return nil
	})
	return proto.CloneOf(receipt), err
}

var ErrWorkerSkillPolicyUnavailable = errors.New("the Worker skill policy needs review")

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
	policyErr := h.suspendPreviousPolicy(ctx, a, current, deleted)
	if policyErr != nil && (!errors.Is(policyErr, ErrWorkerSkillPolicyUnavailable) || deleted) {
		return policyErr
	}
	all, err := allAccountJournals(ctx, a)
	if err != nil {
		return err
	}
	if policyErr != nil {
		for _, journal := range all {
			old := journal.GetPolicyBinding()
			if old.GetAuthorityId() == current.AuthorityId && old.GetStoreId() == current.StoreId && !sameBinding(old, current) &&
				slices.ContainsFunc(journal.GetUnits(), func(unit *pb.SetupJournalUnit) bool {
					return unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
				}) {
				return fmt.Errorf("cannot verify the previous registration's skill policy: %v", policyErr)
			}
		}
	}
	if !deleted && slices.ContainsFunc(all, func(j *pb.SetupJournal) bool {
		return sameBinding(j.PolicyBinding, current) && slices.ContainsFunc(j.Units, clearableOrphanEvidence)
	}) {
		if err := clearReturnedRegistrationEvidence(ctx, a, current); err != nil {
			return err
		}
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
	return policyErr
}

func clearableOrphanEvidence(unit *pb.SetupJournalUnit) bool {
	switch unit.GetOrphanEvidence().GetReason() {
	case pb.SetupOrphanReason_SETUP_ORPHAN_REASON_OWNER_CHANGED, pb.SetupOrphanReason_SETUP_ORPHAN_REASON_REGISTRATION_REPLACED:
		return unit.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD
	default:
		return false
	}
}

func clearReturnedRegistrationEvidence(ctx context.Context, account Account, current *pb.SetupPolicyBinding) error {
	return withAccountLock(ctx, account, func() error {
		journals, err := allAccountJournals(ctx, account)
		if err != nil {
			return err
		}
		reservations, err := recoverReservations(journals)
		if err != nil {
			return err
		}
		for _, journal := range journals {
			if !sameBinding(journal.PolicyBinding, current) {
				continue
			}
			cleared := false
			for _, unit := range journal.Units {
				_, transferred := reservations.successors[journalUnitIdentity(journal, unit.UnitId)]
				if !transferred && clearableOrphanEvidence(unit) {
					unit.OrphanEvidence = nil
					cleared = true
				}
			}
			if cleared {
				if err := reviseJournal(journal); err != nil {
					return err
				}
				namespace, err := journalNamespace(account, journal)
				if err != nil {
					return err
				}
				path := filepath.Join(account.stateRoot(), "operations", namespace, journal.Receipt.OperationId+".pb")
				if err := savePrivateRecord(path, journal, false); err != nil {
					return err
				}
			}
		}
		return nil
	})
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
		old, e := skills.LoadWorkerPolicyBinding(dataDir)
		if e != nil {
			return nil, errors.Join(ErrWorkerSkillPolicyUnavailable, e)
		}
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
