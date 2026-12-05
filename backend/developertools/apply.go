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

func matchAdmitted(ctx context.Context, s journalStore, j *pb.SetupJournal, req *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
	if !identicalAdmission(j.GetRequest(), req) {
		return nil, ErrOperationConflict
	}
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &pb.ApplySetupResponse{Receipt: r}, nil
}

// Private setup state can share an ancestor with a reviewed target. An
// approved missing parent matches only if setup created that exact directory
// for this operation.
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
	adjusted.VerificationProjection = now.VerificationProjection
	if paths, changed := startupPathsThroughCreatedParent(adjusted.ProfilePaths, before.ParentIdentity, now.ParentIdentity); changed {
		adjusted.ProfilePaths = paths
		adjusted.PhysicalKeys = now.PhysicalKeys
	}
	return proto.Equal(adjusted, now)
}

func (h *Host) Apply(ctx context.Context, raw *pb.ApplySetupRequest) (*pb.ApplySetupResponse, error) {
	s, req, err := h.prepareApplyRequest(ctx, raw)
	if err != nil {
		return nil, err
	}
	return h.applyPrepared(ctx, s, req, applyDirectoryEvidence{})
}

func (h *Host) prepareApplyRequest(ctx context.Context, raw *pb.ApplySetupRequest) (journalStore, *pb.ApplySetupRequest, error) {
	intent := raw.GetIntent()
	s, err := h.journalStore(ctx, intent.GetDestinationId())
	if err != nil {
		return s, nil, err
	}
	if err := s.requireRecoveryScope(raw.GetRecoveryScopeId()); err != nil {
		return s, nil, err
	}
	if !canonicalUUID(raw.GetOperationId()) {
		return s, nil, errors.New("setup requires a canonical operation UUID")
	}
	canonical, err := canonicalIntent(intent, s.account.destinationID())
	if err != nil {
		return s, nil, err
	}
	if len(canonical.CompareResourceIds) > 0 {
		return s, nil, errors.New("comparisons are preview-only")
	}
	req := proto.CloneOf(raw)
	req.Intent = canonical
	return s, req, nil
}

type applyDirectoryEvidence struct {
	prior   *destinationPlan
	created []*pb.SetupCreatedDirectory
}

func (e *applyDirectoryEvidence) recordCreatedDirectory(directory *pb.SetupCreatedDirectory) {
	e.created = append(e.created, directory)
}

func (h *Host) planBeforeCreatingSetupDirectory(ctx context.Context, s journalStore, intent *pb.SetupIntent, directory string) (*destinationPlan, error) {
	if _, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return h.planDestination(ctx, s, intent, planOptions{rebuildingReview: true})
	}
	return nil, nil
}

func (h *Host) applyPrepared(ctx context.Context, s journalStore, req *pb.ApplySetupRequest, directories applyDirectoryEvidence) (*pb.ApplySetupResponse, error) {
	if j, e := s.load(req.OperationId); e == nil {
		return matchAdmitted(ctx, s, j, req)
	} else if !errors.Is(e, ErrResultUnavailable) {
		return nil, e
	}
	if len(req.Approved) == 0 {
		return nil, errors.New("there are no reviewed changes to apply")
	}
	sig, err := reviewSignature(h.signingKey[:], s.principal.namespace(s.account), s.principal.DesktopSession, bundleIdentity(), req.Intent, req.Approved)
	if err != nil {
		return nil, err
	}
	if !reviewMatches(sig, req.ReviewDigest) {
		return nil, ErrReviewChanged
	}
	// Creating the private account store can also create an ancestor of an
	// approved user tool directory. Collect the original observations first.
	if directories.prior == nil {
		directories.prior, err = h.planBeforeCreatingSetupDirectory(ctx, s, req.Intent, s.account.stateRoot())
		if err != nil {
			return nil, err
		}
	}
	directories.created = slices.Clone(directories.created)
	var j *pb.SetupJournal
	var opLock *os.File
	defer func() { releaseOperation(opLock) }()
	err = h.withAdmission(ctx, s.principal, func() error {
		return withTrackedAccountLock(ctx, s.account, directories.recordCreatedDirectory, func() error {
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
			plan, e := h.planDestination(ctx, s, req.Intent, planOptions{rebuildingReview: true})
			if e != nil {
				return e
			}
			j = s.newJournal(req.OperationId, h.config.Now().UnixMilli())
			j.Input = &pb.SetupJournal_Request{Request: req}
			j.BundleIdentity = bundleIdentity()
			j.PolicyDirectory = h.config.PolicyDirectory
			j.CreatedDirectories = directories.created
			admitReviewed(j, req, plan, directories.prior, directories.created)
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
			if h.command != nil {
				return &pb.ApplySetupResponse{Receipt: receiptForDisplay(j)}, err
			}
			return nil, err
		}
	}
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &pb.ApplySetupResponse{Receipt: r}, nil
}

func admitReviewed(j *pb.SetupJournal, req *pb.ApplySetupRequest, plan, prior *destinationPlan, created []*pb.SetupCreatedDirectory) {
	approved := map[string]*pb.SetupApproval{}
	for _, a := range req.Approved {
		approved[a.ChangeId] = a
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
		approval, asked := approved[r.Id]
		delete(approved, r.Id)
		if r.Actionable && !asked {
			continue
		}
		item := &pb.SetupResultItem{ChangeId: r.Id, UnitId: r.UnitId, Action: r.Action, Outcome: c.outcome, Paths: slices.Clone(r.Paths), Detail: r.Summary, ResourceId: r.ResourceId, Key: r.Key, NextAction: c.recovery, ManualCommand: c.manual, ExpectedRevision: c.expectedRevision}
		j.Receipt.Items = append(j.Receipt.Items, item)
		if asked {
			u := unitFor(r.UnitId)
			if approval.UnitId != r.UnitId {
				unitFor(approval.UnitId).ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
				u.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
				item.UnitId = approval.UnitId
				staleItem(item)
				continue
			}
			pre, projection, _ := strings.Cut(approval.Precondition, ":")
			current, _, _ := strings.Cut(r.Precondition, ":")
			valid := r.Actionable && pre == current
			if old := before[r.Id]; !valid && old != nil && r.Actionable {
				priorPrecondition, _, _ := strings.Cut(old.review.Precondition, ":")
				valid = priorPrecondition == pre && matchesCreatedParents(old.step, c.step, created)
				if valid && !slices.Equal(old.step.PhysicalKeys, c.step.PhysicalKeys) {
					c.step.PhysicalKeys = append(c.step.PhysicalKeys, old.step.PhysicalKeys...)
				}
			}
			if !valid {
				u.ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
				staleItem(item)
				continue
			}
			c.step.VerificationProjection = projection
			if item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_VERIFY && projection == "" {
				item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REINSPECT
			}
			j.Steps = append(j.Steps, c.step)
		}
	}
	for _, a := range req.Approved {
		if _, missing := approved[a.ChangeId]; missing {
			item := &pb.SetupResultItem{ChangeId: a.ChangeId, UnitId: a.UnitId}
			for _, repair := range req.GetIntent().GetRepairs() {
				if digestParts("change-v1", repair.ResourceId) == a.ChangeId {
					item.ResourceId = repair.ResourceId
					break
				}
			}
			staleItem(item)
			j.Receipt.Items = append(j.Receipt.Items, item)
			unitFor(a.UnitId).ReservationState = pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED
		}
	}
	for _, item := range j.Receipt.Items {
		if u := units[item.UnitId]; u != nil && u.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_REJECTED {
			staleItem(item)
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
	steps := make(map[string]*pb.SetupJournalStep, len(j.Steps))
	for _, step := range j.Steps {
		steps[step.ChangeId] = step
	}
	writer := fileWriter{afterCapture: h.afterCapture, afterPrepared: h.afterPrepared, beforePublication: h.beforePublication, afterPublication: h.afterPublication, beforeInPlaceMutation: h.beforeInPlaceMutation, afterInPlaceMutation: h.afterInPlaceMutation, afterInPlaceWrite: h.afterInPlaceWrite, store: s, journal: j, persist: func() error { return s.save(j, false) }}
	for unitIndex, unit := range j.Units {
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
					for _, pending := range j.Units[unitIndex:] {
						if pending.ReservationState == pb.SetupReservationState_SETUP_RESERVATION_STATE_HELD {
							reviewPendingItems(j, pending.UnitId, err)
						}
					}
					return writer.persist()
				})
			}
		}
		err := withAccountLock(ctx, s.account, func() error {
			all, e := allAccountJournals(ctx, s.account)
			if e != nil {
				return e
			}
			idx, e := recoverReservations(all)
			if e != nil {
				return e
			}
			if _, transferred := idx.successors[journalUnitIdentity(j, unit.UnitId)]; transferred {
				return nil
			}
			if j.GetStartupRefresh() != nil {
				if err := h.preflightStartupUnit(ctx, s, j, unit); err != nil {
					if !errors.Is(err, ErrReviewChanged) {
						return err
					}
					reviewPendingItems(j, unit.UnitId, err)
					return writer.persist()
				}
			}
			for _, step := range j.Steps {
				if step.UnitId == unit.UnitId && step.GetWindowsInPlace().GetResolution() != pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_UNSPECIFIED {
					reviewPendingItems(j, unit.UnitId, ErrReviewChanged)
					return writer.persist()
				}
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
				err := h.executeJournalStep(ctx, writer, step, item, steps)
				item.BackupPath = step.BackupPath
				if step.BackupPath != "" {
					item.BackupResourceId = backupResourceID(j, step.ChangeId)
				}
				if err != nil {
					item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_FAILED
					if errors.Is(err, errUncertainCapture) || errors.Is(err, errUnverifiedStage) {
						item.Outcome = pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
					}
					item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
					item.Detail = err.Error()
					reviewPendingItems(j, unit.UnitId, err)
					if step.BackupPath != "" || step.CapturePath != "" {
						evidence, _ := s.fileEvidence(ctx, j, step)
						item.BackupPath = evidence.backupPath
						if evidence.backupPath == "" {
							item.BackupResourceId = ""
						}
						if evidence.capturePath != "" {
							item.Detail += ". Recovery file: " + evidence.capturePath
						} else if evidence.unverifiedCapturePath != "" {
							item.Detail += ". Recovery file with a different identity: " + evidence.unverifiedCapturePath
						}
					}
					done = false
					break
				}
				step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
				item.Outcome = completedStepOutcome(step.GetOperation())
				if err := writer.persist(); err != nil {
					return err
				}
				if step.WindowsInPlace != nil || len(step.WindowsStagedAccess) != 0 {
					if err := writer.clearSettledWindowsWrite(); err != nil {
						return err
					}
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
	return withAccountLock(ctx, s.account, func() error {
		h.finalizeVerificationEvidence(ctx, s, j)
		j.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_COMPLETE
		return writer.persist()
	})
}

// The account lock protects the policy and every file precondition until the
// first write. Each file writer checks its precondition again at publication.
func (h *Host) preflightStartupUnit(ctx context.Context, s journalStore, j *pb.SetupJournal, unit *pb.SetupJournalUnit) error {
	policy, err := h.validateStartupPolicy(s, j)
	if err != nil {
		return err
	}
	if !h.startupSkillUnitRootEligible(s.account, policy, unit.UnitId) {
		return ErrReviewChanged
	}
	for _, step := range j.Steps {
		if step.UnitId == unit.UnitId && step.Progress != pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED {
			if err := s.checkPendingFile(ctx, j, step); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				return fmt.Errorf("%w while rechecking %s: %w", ErrReviewChanged, step.Path, err)
			}
		}
	}
	return nil
}

func (h *Host) validateStartupPolicy(s journalStore, j *pb.SetupJournal) (skills.WorkerState, error) {
	startup := j.GetStartupRefresh()

	policy, e := skills.LoadWorkerState(h.config.PolicyDirectory)
	if e != nil {
		return skills.WorkerState{}, e
	}
	data, e := skills.RecordBytes(policy)
	if e != nil {
		return skills.WorkerState{}, e
	}
	accountState, e := readAccountState(s.account)
	if e != nil {
		return skills.WorkerState{}, e
	}
	if policyIsSuspended(accountState, startup.Binding) {
		return skills.WorkerState{}, ErrReviewChanged
	}
	if !policy.AutoSync || !proto.Equal(startup.Binding, policy.PolicyBinding) || blockDigest(string(data)) != startup.PolicyRevision {
		return skills.WorkerState{}, ErrReviewChanged
	}
	return policy, nil
}

func reviewPendingItems(j *pb.SetupJournal, unitID string, reason error) {
	for _, item := range j.Receipt.Items {
		if item.UnitId == unitID && item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED {
			item.NextAction = pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
			item.Detail = reason.Error()
		}
	}
}

func incompleteSkillWork(journal *pb.SetupJournal, policy *pb.SetupResultItem) bool {
	return slices.ContainsFunc(journal.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item != policy && skillWorkIncomplete(item)
	})
}

func skillWorkIncomplete(item *pb.SetupResultItem) bool {
	if item.Key.GetSkillName() == "" && item.Key.GetSkillTarget() == "" {
		return false
	}
	switch item.Outcome {
	case pb.SetupOutcome_SETUP_OUTCOME_APPLIED, pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED, pb.SetupOutcome_SETUP_OUTCOME_KEPT, pb.SetupOutcome_SETUP_OUTCOME_SKIPPED:
		return false
	default:
		return true
	}
}

func commitMetadata(ctx context.Context, a Account, j *pb.SetupJournal, step *pb.SetupJournalStep, item *pb.SetupResultItem) error {
	state, err := readAccountState(a)
	if err != nil {
		return err
	}
	if step.ConfirmPolicy != nil && sameBinding(step.ConfirmPolicy, j.PolicyBinding) {
		if step.GetOperation() == pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_WORKER_SKILL_AUTHORIZATION {
			policy, err := observeRegular(ctx, filepath.Join(j.PolicyDirectory, skills.WorkerStateFileName), false)
			if err != nil || policy.missing != "" || policy.revision() != step.BeforeIdentity {
				return errors.Join(ErrReviewChanged, err)
			}
		}
		state.SuspendedPolicies = slices.DeleteFunc(state.SuspendedPolicies, func(p *pb.SetupPolicyBinding) bool { return sameBinding(p, step.ConfirmPolicy) })
	}
	if step.StandaloneSelection != nil {
		state.StandaloneSkills = proto.CloneOf(step.StandaloneSelection)
	}
	if step.GetOperation() == pb.SetupStepOperation_SETUP_STEP_OPERATION_SAVE_SUGGESTIONS {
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
	if err := advanceConfirmedProfiles(ctx, state, step); err != nil {
		return err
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
	if err := s.requireRecoveryScope(req.GetRecoveryScopeId()); err != nil {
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
			if j.GetStartupRefresh() != nil {
				journals, err := allAccountJournals(ctx, s.account)
				if err != nil {
					return err
				}
				index, err := recoverReservations(journals)
				if err != nil {
					return err
				}
				if slices.ContainsFunc(j.Units, func(unit *pb.SetupJournalUnit) bool {
					_, transferred := index.successors[journalUnitIdentity(j, unit.UnitId)]
					return transferred
				}) {
					return nil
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
	r, err := s.linkedReceipt(ctx, j)
	if err != nil {
		return nil, err
	}
	return &pb.ResumeSetupResponse{Receipt: r}, nil
}
