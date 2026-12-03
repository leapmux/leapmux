package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/version"
	"google.golang.org/protobuf/proto"
)

func bundleIdentity() string {
	b := version.BuildInfoProto()
	return digestParts(b.Version, b.CommitHash, b.CommitTime, b.BuildTime, b.Branch)
}

func matchAdmitted(s journalStore, j *pb.SetupJournal, req *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
	if !identicalAdmission(j.GetRequest(), req) {
		return nil, ErrOperationConflict
	}
	r, err := s.publicReceipt(j)
	if err != nil {
		return nil, err
	}
	return &pb.ApplySetupResponse{Receipt: r}, nil
}

// When admission itself creates ~/.local, the caller's reviewed ~/.local/bin
// still refers to the same approved ancestor. Only directories this call just
// created may account for that difference.
func matchesCreatedParents(before, now *pb.SetupJournalStep, created []*pb.SetupCreatedDirectory) bool {
	if before == nil || now == nil || before.BeforeObjectId != "" || now.BeforeObjectId != "" || len(now.MissingParentComponents) >= len(before.MissingParentComponents) {
		return false
	}
	dir := filepath.Dir(before.Path)
	for range before.MissingParentComponents {
		dir = filepath.Dir(dir)
	}
	ancestry := before.ParentIdentity
	n := len(before.MissingParentComponents) - len(now.MissingParentComponents)
	if !slices.Equal(before.MissingParentComponents[n:], now.MissingParentComponents) {
		return false
	}
	for _, name := range before.MissingParentComponents[:n] {
		dir = filepath.Join(dir, name)
		i := slices.IndexFunc(created, func(d *pb.SetupCreatedDirectory) bool { return d.Path == dir && d.ParentIdentity == ancestry })
		if i < 0 {
			return false
		}
		ancestry = digestParts(ancestry, created[i].ObjectId)
	}
	if ancestry != now.ParentIdentity {
		return false
	}
	adjusted := proto.CloneOf(before)
	adjusted.ParentIdentity = now.ParentIdentity
	adjusted.BeforeIdentity = now.BeforeIdentity
	adjusted.MissingParentComponents = slices.Clone(now.MissingParentComponents)
	return proto.Equal(adjusted, now)
}

func (h *Host) Apply(ctx context.Context, raw *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
	intent := raw.GetIntent()
	s, err := h.journalStore(ctx, intent.GetDestinationId())
	if err != nil {
		return nil, err
	}
	if !canonicalUUID(raw.GetOperationId()) {
		return nil, errors.New("setup requires a canonical operation UUID")
	}
	canonical, err := canonicalIntent(intent, s.account.destinationID())
	if err != nil {
		return nil, err
	}
	req := proto.CloneOf(raw)
	req.Intent = canonical
	if len(canonical.CompareResourceIds) > 0 {
		return nil, errors.New("comparisons are preview-only")
	}
	if j, e := s.load(req.OperationId); e == nil {
		return matchAdmitted(s, j, req)
	} else if !errors.Is(e, ErrResultUnavailable) {
		return nil, e
	}
	if len(req.Approved) == 0 {
		return nil, errors.New("there are no reviewed changes to apply")
	}
	sig, err := reviewSignature(h.signingKey[:], s.principal.namespace(s.account), s.principal.DesktopSession, bundleIdentity(), canonical, req.Approved)
	if err != nil {
		return nil, err
	}
	if !reviewMatches(sig, req.ReviewDigest) {
		return nil, ErrReviewChanged
	}
	var before *destinationPlan
	// Creating the private account store can also create an ancestor of an
	// approved user tool directory. Collect the original observations first.
	if _, e := os.Lstat(s.account.stateRoot()); errors.Is(e, os.ErrNotExist) {
		before, err = h.makePlan(ctx, s, canonical)
		if err != nil {
			return nil, err
		}
	}
	var created []*pb.SetupCreatedDirectory
	var j *pb.SetupJournal
	var opLock *os.File
	defer func() { releaseOperation(opLock) }()
	err = h.withAdmission(ctx, s.principal, func() error {
		return withTrackedAccountLock(ctx, s.account, func(d *pb.SetupCreatedDirectory) { created = append(created, d) }, func() error {
			var e error
			j, e = s.load(req.OperationId)
			if e == nil {
				if !identicalAdmission(j.GetRequest(), req) {
					return ErrOperationConflict
				}
				return nil
			}
			if !errors.Is(e, ErrResultUnavailable) {
				return e
			}
			plan, e := h.makePlan(ctx, s, canonical)
			if e != nil {
				return e
			}
			j = s.newJournal(req.OperationId, h.config.Now().UnixMilli())
			j.Input = &pb.SetupJournal_Request{Request: req}
			j.BundleIdentity = bundleIdentity()
			j.CreatedDirectories = created
			admitReviewed(j, req, plan, before, created)
			if err := reserveUnits(ctx, s, j); err != nil {
				return err
			}
			var locked bool
			opLock, locked, e = s.operationLock(req.OperationId)
			if e != nil {
				return e
			}
			if !locked {
				return ErrOperationConflict
			}
			if e := s.save(j, true); e != nil {
				return e
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if opLock != nil {
		if err := h.executeJournal(ctx, s, j); err != nil {
			return nil, err
		}
	}
	r, err := s.publicReceipt(j)
	if err != nil {
		return nil, err
	}
	return &pb.ApplySetupResponse{Receipt: r}, nil
}

func admitReviewed(j *pb.SetupJournal, req *pb.ApplySetupRequest, plan, prior *destinationPlan, created []*pb.SetupCreatedDirectory) {
	approved := map[string]string{}
	for _, a := range req.Approved {
		approved[a.ChangeId] = a.Precondition
	}
	units := make(map[string]*pb.SetupJournalUnit)
	unitFor := func(id string) *pb.SetupJournalUnit {
		u := units[id]
		if u == nil {
			u = &pb.SetupJournalUnit{UnitId: id, ReservationState: pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD}
			units[id] = u
			j.Units = append(j.Units, u)
		}
		return u
	}
	before := map[string]*plannedChange{}
	if prior != nil {
		for _, c := range prior.changes {
			before[c.review.Id] = c
		}
	}
	for _, c := range plan.changes {
		r := c.review
		pre, asked := approved[r.Id]
		delete(approved, r.Id)
		if r.Actionable && !asked {
			continue
		}
		item := &pb.SetupResultItem{ChangeId: r.Id, UnitId: r.UnitId, Action: r.Action, Outcome: c.outcome, Paths: slices.Clone(r.Paths), Detail: r.Summary, ResourceId: r.ResourceId, Key: r.Key, NextAction: c.recovery, ManualCommand: c.manual, ExpectedRevision: c.expectedRevision}
		j.Receipt.Items = append(j.Receipt.Items, item)
		if asked {
			u := unitFor(r.UnitId)
			valid := r.Actionable && pre == r.Precondition
			if old := before[r.Id]; !valid && old != nil && old.review.Precondition == pre && r.Actionable {
				valid = matchesCreatedParents(old.step, c.step, created)
			}
			if !valid {
				u.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
				staleItem(item)
				continue
			}
			j.Steps = append(j.Steps, c.step)
		}
	}
	for _, a := range req.Approved {
		if _, missing := approved[a.ChangeId]; missing {
			item := &pb.SetupResultItem{ChangeId: a.ChangeId, UnitId: a.ChangeId}
			staleItem(item)
			j.Receipt.Items = append(j.Receipt.Items, item)
			unitFor(a.ChangeId).ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
		}
	}
}

func staleItem(item *pb.SetupResultItem) {
	item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
	item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
	item.Detail = "The destination changed after review."
}

func (h *Host) executeJournal(ctx context.Context, s journalStore, j *pb.SetupJournal) error {
	items := make(map[string]*pb.SetupResultItem)
	for _, it := range j.Receipt.Items {
		items[it.ChangeId] = it
	}
	writer := fileWriter{afterCapture: h.afterCapture, afterPrepared: h.afterPrepared, beforePublication: h.beforePublication, store: s, journal: j, persist: func() error { return s.save(j, false) }}
	for _, unit := range j.Units {
		if unit.ReservationState != pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
			continue
		}
		release := func() {}
		if h.config.AdmitUnit != nil {
			var err error
			release, err = h.config.AdmitUnit(ctx, s.principal)
			if err != nil {
				return withAccountLock(context.WithoutCancel(ctx), s.account, func() error {
					j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
					for _, it := range j.Receipt.Items {
						if it.UnitId == unit.UnitId && it.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
							it.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
							it.Detail = err.Error()
						}
					}
					return writer.persist()
				})
			}
		}
		err := withAccountLock(ctx, s.account, func() error {
			if startup := j.GetStartupRefresh(); startup != nil {
				policy, e := skills.LoadWorkerState(h.config.PolicyDirectory)
				if e != nil {
					return e
				}
				data, e := skills.RecordBytes(policy)
				if e != nil {
					return e
				}
				accountState, e := readAccountState(s.account)
				if e != nil {
					return e
				}
				if policyIsSuspended(accountState, startup.Binding) {
					return ErrReviewChanged
				}
				if !policy.AutoSync || !proto.Equal(startup.Binding, policy.PolicyBinding) || blockDigest(string(data)) != startup.PolicyRevision {
					return ErrReviewChanged
				}
			}
			all, e := allAccountJournals(ctx, s.account)
			if e != nil {
				return e
			}
			idx, e := recoverReservations(all)
			if e != nil {
				return e
			}
			if successor, ok := idx.successors[unitIdentity{j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, unit.UnitId}]; ok {
				for _, it := range j.Receipt.Items {
					if it.UnitId == unit.UnitId {
						it.SuccessorOperationId = successor.operation
						it.Detail = "A later review owns this unit."
						it.NextAction = pb.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
					}
				}
				return writer.persist()
			}
			done := true
			for _, step := range j.Steps {
				if step.UnitId != unit.UnitId || step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
					continue
				}
				item := items[step.ChangeId]
				if item == nil {
					return errors.New("the journal step has no receipt item")
				}
				if err := ctx.Err(); err != nil {
					j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED
					item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_RESUME
					return writer.persist()
				}
				var err error
				switch {
				case step.FileReadRequired && !s.principal.CanReadFiles:
					err = ErrFileReadRequired
				case step.CreateSkillRoot != "":
					var directory *reviewedDirectory
					directory, err = parentForStep(step, j, writer.persist)
					if err == nil {
						directory.parent.close()
					}
				case item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && step.Path != "":
					err = finalizeSkillPolicy(step, j)
					if err == nil {
						err = writer.write(ctx, step)
					}
				case step.Path != "" && item.Action != pb.SetupAction_SETUP_ACTION_KEEP_EDIT && item.Action != pb.SetupAction_SETUP_ACTION_MANUAL_STEP:
					err = writer.write(ctx, step)
				}
				if err == nil {
					err = commitMetadata(s.account, j, step, item)
				}
				item.BackupPath = step.BackupPath
				if step.BackupPath != "" {
					item.BackupResourceId = digestParts("backup-v1", j.AuthorityId, j.PrincipalId, j.Receipt.OperationId, step.ChangeId)
				}
				if err != nil {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_FAILED
					item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
					item.Detail = err.Error()
					if step.CapturePath != "" {
						item.Detail += ". Recovery file: " + step.CapturePath
					}
					done = false
					break
				}
				step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
				item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_APPLIED
				if item.Action == pb.SetupAction_SETUP_ACTION_MANUAL_STEP {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_PERMISSION
				}
				if item.Action == pb.SetupAction_SETUP_ACTION_KEEP_EDIT {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
				}
				if err := writer.persist(); err != nil {
					return err
				}
			}
			if done {
				unit.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_RECONCILED
			}
			return writer.persist()
		})
		release()
		if err != nil {
			return err
		}
		if j.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED {
			return nil
		}
	}
	return withAccountLock(ctx, s.account, func() error { j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE; return writer.persist() })
}

func commitMetadata(a Account, j *pb.SetupJournal, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	state, err := readAccountState(a)
	if err != nil {
		return err
	}
	if step.ConfirmPolicy != nil && sameBinding(step.ConfirmPolicy, j.PolicyBinding) {
		state.SuspendedPolicies = slices.DeleteFunc(state.SuspendedPolicies, func(p *pb.SetupPolicyBinding) bool { return sameBinding(p, step.ConfirmPolicy) })
	}
	if step.StandaloneSelection != nil {
		state.StandaloneSkills = proto.CloneOf(step.StandaloneSelection)
	}
	if item.Action == pb.SetupAction_SETUP_ACTION_SUGGESTIONS {
		state.Suggestions = j.GetRequest().GetIntent().GetSetSuggestions()
	}
	for _, choice := range step.SavedChoices {
		id := choice.GetKey().GetStartupProfileId()
		if id == "" {
			return fmt.Errorf("unknown saved setup choice for %s", step.ChangeId)
		}
		state.DeclinedProfileIds = slices.DeleteFunc(state.DeclinedProfileIds, func(v string) bool { return v == id })
		if !choice.Selected {
			state.DeclinedProfileIds = append(state.DeclinedProfileIds, id)
		}
	}
	if step.RemoveManagedRecord || step.ManagedAfter != nil {
		state.ManagedFiles = slices.DeleteFunc(state.ManagedFiles, func(m *pb.SetupManagedFile) bool { return m.ResourceId == item.ResourceId })
		if !step.RemoveManagedRecord {
			state.ManagedFiles = append(state.ManagedFiles, proto.CloneOf(step.ManagedAfter))
		}
	}
	slices.Sort(state.DeclinedProfileIds)
	slices.SortFunc(state.ManagedFiles, func(a, b *pb.SetupManagedFile) int { return strings.Compare(a.ResourceId, b.ResourceId) })
	return savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
}

func (h *Host) Resume(ctx context.Context, req *pb.ResumeSetupRequest) (*pb.ResumeSetupResponse, error) {
	s, err := h.journalStore(ctx, req.GetDestinationId())
	if err != nil {
		return nil, err
	}
	var j *pb.SetupJournal
	var opLock *os.File
	defer func() { releaseOperation(opLock) }()
	err = h.withAdmission(ctx, s.principal, func() error {
		return withAccountLock(ctx, s.account, func() error {
			var e error
			j, e = s.load(req.OperationId)
			if e != nil {
				return e
			}
			for _, st := range j.Steps {
				if st.FileReadRequired && !s.principal.CanReadFiles {
					return ErrFileReadRequired
				}
			}
			if j.GetRequest() == nil {
				return errors.New("only an admitted Apply can be resumed")
			}
			if j.DesktopSessionBinding != s.principal.DesktopSession || j.BundleIdentity != bundleIdentity() {
				return ErrReviewChanged
			}
			if j.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
				return nil
			}
			opLock, _, e = s.operationLock(req.OperationId)
			if e == nil && opLock != nil {
				j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS
				e = s.save(j, false)
			}
			return e
		})
	})
	if err != nil {
		return nil, err
	}
	if opLock != nil {
		if err := h.executeJournal(ctx, s, j); err != nil {
			return nil, err
		}
	}
	return &pb.ResumeSetupResponse{Receipt: proto.CloneOf(j.Receipt)}, nil
}
