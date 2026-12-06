package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"google.golang.org/protobuf/proto"
)

type skillWork struct {
	remove  bool
	options skills.Options
}
type skillCommand struct {
	work                map[skills.Target]map[string]skillWork
	policy              *skills.WorkerState
	startup             bool
	policyRevision      string
	reauthorizesStartup bool
	startupPins         map[skills.Target]skills.PinnedRoot
	paths               map[skills.Target]string
}

func (c *skillCommand) add(root skills.Target, names []string, remove bool, opts skills.Options) {
	if c.work[root] == nil {
		c.work[root] = map[string]skillWork{}
	}
	for _, name := range names {
		c.work[root][name] = skillWork{remove, opts}
	}
}

func (c *skillCommand) setupMode() pb.SetupMode {
	mode := pb.SetupMode_SETUP_MODE_CONFIGURE
	for _, workByName := range c.work {
		for _, work := range workByName {
			if !work.remove {
				return pb.SetupMode_SETUP_MODE_CONFIGURE
			}
			mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
		}
	}
	return mode
}

func (h *Host) runSkillCommand(ctx context.Context, dryRun bool) (*pb.SetupReceipt, map[string]skills.Action, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return nil, nil, err
	}
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: h.command.setupMode(), Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}}
	s := journalStore{a, p}
	plan, err := h.makePlan(ctx, s, intent)
	if err != nil {
		return nil, nil, err
	}
	approvals, err := approvedChanges(plan.response.Changes)
	if err != nil {
		return nil, nil, err
	}
	outcomes := make(map[string]skills.Action)
	for _, change := range plan.changes {
		if change.skillOutcome != "" {
			outcomes[change.review.Id] = change.skillOutcome
		} else if dryRun && change.step.GetBeforeObjectId() != "" && !change.step.RemoveFile &&
			change.review.GetKey().GetSkillName() != "" && filepath.Base(change.step.Path) != skills.MarkerFileName {
			outcomes[change.review.Id] = skills.ActionUpdated
		}
	}
	req := &pb.ApplySetupRequest{OperationId: uuid.NewString(), Intent: intent, Approved: approvals, ReviewDigest: plan.response.ReviewDigest, RecoveryScopeId: plan.response.RecoveryScopeId}
	if dryRun || len(approvals) == 0 {
		j := s.newJournal(req.OperationId, h.config.Now().UnixMilli())
		admitReviewed(j, req, plan, nil, nil)
		j.Receipt.RequestedMode = intent.Mode
		return j.Receipt, outcomes, nil
	}
	out, err := h.Apply(ctx, req)
	return out.GetReceipt(), outcomes, err
}

// LocalSkills applies an explicit CLI install or uninstall to the resolved
// user, project or custom directories. These paths never enter a Worker RPC.
func (h *Host) LocalSkills(ctx context.Context, dirs, labels, names []string, remove, force, dryRun bool) (*pb.SetupReceipt, error) {
	scope, err := h.localSkillCommand(ctx, dirs, labels, names, remove, force)
	if err != nil {
		return nil, err
	}
	receipt, _, err := scope.runSkillCommand(ctx, dryRun)
	return receipt, err
}

func (h *Host) localSkillCommand(ctx context.Context, dirs, labels, names []string, remove, force bool) (*Host, error) {
	_, p, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	if p.Kind != "local" || len(dirs) != len(labels) {
		return nil, errors.New("local skill installation requires local directories")
	}
	scope := *h
	scope.command = &skillCommand{work: map[skills.Target]map[string]skillWork{}}
	scope.extraTargets = nil
	scope.localSkillRoots = map[skills.Target]string{}
	for i, dir := range dirs {
		dir, err = canonicalExplicitDir(dir)
		if err != nil {
			return nil, err
		}
		t := skills.Target(labels[i])
		scope.extraTargets = append(scope.extraTargets, t)
		scope.localSkillRoots[t] = dir
		scope.command.add(t, names, remove, skills.Options{Force: force})
	}
	return &scope, nil
}

// SkillMutationResult keeps the target outcomes and the receipt for
// an admitted skill operation. A dry run has no durable receipt.
type SkillMutationResult struct {
	Outcomes []skills.TargetOutcome
	Receipt  *pb.SetupReceipt
}

func (h *Host) skillMutationResult(home string, receipt *pb.SetupReceipt, dryRun bool, planned map[string]skills.Action) (SkillMutationResult, error) {
	outcomes, err := h.skillOutcomes(home, receipt, dryRun, planned)
	result := SkillMutationResult{Outcomes: outcomes}
	if receipt.JournalRevision != "" {
		result.Receipt = receipt
	}
	return result, err
}

func (h *Host) LocalSkillOutcomes(ctx context.Context, dirs, labels, names []string, remove, force, dryRun bool) (SkillMutationResult, error) {
	scope, err := h.localSkillCommand(ctx, dirs, labels, names, remove, force)
	if err != nil {
		return SkillMutationResult{}, err
	}
	a, _, err := scope.destination(ctx)
	if err != nil {
		return SkillMutationResult{}, err
	}
	r, plannedOutcomes, err := scope.runSkillCommand(ctx, dryRun)
	if r == nil {
		return SkillMutationResult{}, err
	}
	result, outcomeErr := scope.skillMutationResult(a.Home, r, dryRun, plannedOutcomes)
	return result, errors.Join(err, outcomeErr)
}

func canonicalExplicitDir(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the skill directory must be absolute and clean")
	}
	return skills.ResolveSkillRoot(path)
}

func (h *Host) WorkerSkillsUpdate(ctx context.Context, req skills.WorkerStateUpdate, dryRun bool) (skills.WorkerState, SkillMutationResult, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return skills.WorkerState{}, SkillMutationResult{}, err
	}
	if p.WorkerID == "" || h.config.PolicyDirectory == "" || p.PolicyStoreID == "" {
		return skills.WorkerState{}, SkillMutationResult{}, errors.New("the Worker skill policy is unavailable")
	}
	previous, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	if err != nil {
		return previous, SkillMutationResult{}, err
	}
	update, err := skills.ReviewWorkerUpdate(previous, req)
	if err != nil {
		return previous, SkillMutationResult{}, err
	}
	revision, err := skillPolicyRevision(previous)
	if err != nil {
		return previous, SkillMutationResult{}, err
	}
	scope := *h
	scope.command = &skillCommand{work: map[skills.Target]map[string]skillWork{}, policy: &update.State, policyRevision: revision, reauthorizesStartup: req.AutoSync != nil && *req.AutoSync, paths: make(map[skills.Target]string)}
	scope.extraTargets = slices.Clone(previous.Targets)
	for _, t := range update.State.Targets {
		if !slices.Contains(scope.extraTargets, t) {
			scope.extraTargets = append(scope.extraTargets, t)
		}
	}
	for _, target := range scope.extraTargets {
		path, err := skills.UserTargetDir(a.Home, target, h.config.Getenv)
		if err != nil {
			return previous, SkillMutationResult{}, fmt.Errorf("%w: %w", skills.ErrInvalidWorkerStateUpdate, err)
		}
		if resolved, rErr := skills.ResolveSkillRoot(path); rErr == nil {
			path = resolved
		}
		scope.command.paths[target] = path
	}
	for _, work := range update.Remove {
		scope.command.add(work.Target, work.Skills, true, work.Options)
	}
	for _, work := range update.Install {
		scope.command.add(work.Target, work.Skills, false, work.Options)
	}
	r, plannedOutcomes, err := scope.runSkillCommand(ctx, dryRun)
	if r == nil {
		return previous, SkillMutationResult{}, err
	}
	result, outcomeErr := scope.skillMutationResult(a.Home, r, dryRun, plannedOutcomes)
	if dryRun {
		return update.State, result, errors.Join(err, outcomeErr)
	}
	actual, stateErr := skills.LoadWorkerState(h.config.PolicyDirectory)
	if stateErr != nil {
		actual = previous
	}
	return actual, result, errors.Join(err, outcomeErr, stateErr)
}

func (h *Host) skillOutcomes(home string, r *pb.SetupReceipt, dryRun bool, plannedOutcomes map[string]skills.Action) ([]skills.TargetOutcome, error) {
	results := make([]skills.TargetOutcome, 0)
	var failure error
	for _, it := range r.Items {
		switch it.Outcome {
		case pb.SetupOutcome_SETUP_OUTCOME_APPLIED, pb.SetupOutcome_SETUP_OUTCOME_KEPT, pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED, pb.SetupOutcome_SETUP_OUTCOME_SKIPPED:
		case pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED:
			if !dryRun {
				failure = errors.Join(failure, errors.New("the requested skill operation did not start"))
			}
		default:
			failure = errors.Join(failure, fmt.Errorf("skill setup %s: %s", it.Outcome, it.Detail))
		}
	}
	for t, rows := range h.command.work {
		for name, work := range rows {
			action := skills.ActionUnchanged
			dir, ok := h.localSkillRoots[t]
			if !ok {
				dir, ok = h.command.paths[t]
			}
			if !ok {
				var err error
				dir, err = skills.UserTargetDir(home, t, h.config.Getenv)
				if err != nil {
					return nil, err
				}
			}
			var backup string
			var steps []*pb.SetupResultItem
			failed, blocked := false, false
			for _, it := range r.Items {
				if len(it.Paths) == 0 || it.Key.GetSkillName() != name || dir != "" && !strings.HasPrefix(it.Paths[0], filepath.Join(dir, name)+string(filepath.Separator)) {
					continue
				}
				steps = append(steps, it)
				if it.BackupPath != "" && (backup == "" || filepath.Base(it.Paths[0]) == "SKILL.md") {
					backup = it.BackupPath
				}
				switch it.Outcome {
				case pb.SetupOutcome_SETUP_OUTCOME_SKIPPED, pb.SetupOutcome_SETUP_OUTCOME_KEPT:
					if action == skills.ActionUnchanged {
						action = plannedOutcomes[it.ChangeId]
						if action == "" {
							action = skills.ActionSkippedModified
						}
					}
				case pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED:
					if !dryRun {
						blocked = true
						continue
					}
					fallthrough
				case pb.SetupOutcome_SETUP_OUTCOME_APPLIED:
					if work.remove {
						action = skills.ActionRemoved
					} else if it.BackupPath != "" || plannedOutcomes[it.ChangeId] == skills.ActionUpdated {
						action = skills.ActionUpdated
					} else if action != skills.ActionUpdated {
						action = skills.ActionInstalled
					}
				case pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED:
					if plannedOutcomes[it.ChangeId] == skills.ActionNotInstalled {
						action = skills.ActionNotInstalled
					}
				default:
					failed = true
				}
			}
			if failed {
				action = skills.ActionFailed
			} else if blocked {
				action = skills.ActionNotStarted
			}
			results = append(results, skills.TargetOutcome{Name: name, Target: t, Action: action, Path: filepath.Join(dir, name, "SKILL.md"), BackupPath: backup, Steps: steps})
		}
	}
	slices.SortFunc(results, func(a, b skills.TargetOutcome) int {
		if a.Target != b.Target {
			return strings.Compare(string(a.Target), string(b.Target))
		}
		return strings.Compare(a.Name, b.Name)
	})
	return results, failure
}

var ErrStartupSkillRefreshInterrupted = errors.New("startup skill refresh has pending work")

// RefreshConfiguredSkills runs only for the verified registration that saved
// this policy. Startup uses clean-file updates and keeps the selection intact.
func (h *Host) RefreshConfiguredSkills(ctx context.Context) error {
	if h.config.EphemeralRegistration {
		return nil
	}
	a, p, err := h.destination(ctx)
	if err != nil {
		return err
	}
	if p.WorkerID == "" || p.PolicyStoreID == "" {
		return errors.New("startup refresh requires a bound Worker")
	}
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	if err != nil {
		return err
	}
	b := &pb.SetupPolicyBinding{AuthorityId: p.AuthorityID, WorkerId: p.WorkerID, OwnerId: p.UserID, StoreId: p.PolicyStoreID}
	saved, err := readAccountState(a)
	if err != nil {
		return err
	}
	if active, _ := workerStartupEligibility(state, b, saved); !active {
		return nil
	}
	revision, err := skillPolicyRevision(state)
	if err != nil {
		return err
	}
	scope := *h
	scope.command = &skillCommand{startup: true, work: map[skills.Target]map[string]skillWork{}, policyRevision: revision, startupPins: h.activeStartupSkillRoots(a, state)}
	for _, root := range state.Targets {
		if _, ok := scope.command.startupPins[root]; ok {
			scope.command.add(root, state.Enabled, false, skills.Options{SkipProtected: true})
		}
	}
	s := journalStore{a, p}
	all, err := s.all(ctx)
	if err != nil {
		return err
	}
	for _, pending := range all {
		st := pending.GetStartupRefresh()
		if st == nil || !proto.Equal(st.Binding, b) || st.PolicyRevision != scope.command.policyRevision || pending.BundleIdentity != bundleIdentity() || pending.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			continue
		}
		var running *os.File
		e := withAccountLock(ctx, a, func() error {
			var e error
			pending, e = s.load(pending.Receipt.OperationId)
			if e != nil {
				return e
			}
			if pending.Receipt.State == pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
				return nil
			}
			running, _, e = s.operationLock(pending.Receipt.OperationId)
			if e != nil || running == nil {
				return e
			}
			pending.Receipt.State = pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS
			return s.save(pending, false)
		})
		if e != nil {
			releaseOperation(running)
			return e
		}
		if running == nil && pending.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
			return ErrStartupSkillRefreshInterrupted
		}
		if running != nil {
			e = scope.executeJournal(ctx, s, pending)
			releaseOperation(running)
			if e != nil {
				return e
			}
			if pending.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
				return ErrStartupSkillRefreshInterrupted
			}
		}
	}
	if len(scope.command.work) == 0 {
		return nil
	}
	var j *pb.SetupJournal
	var lock *os.File
	defer func() { releaseOperation(lock) }()
	err = withAccountLock(ctx, a, func() error {
		intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}}
		plan, err := scope.makePlan(ctx, s, intent)
		if err != nil {
			return err
		}
		approvals, err := approvedChanges(plan.response.Changes)
		if err != nil {
			return err
		}
		if len(approvals) == 0 {
			return nil
		}
		j = s.newJournal(uuid.NewString(), h.config.Now().UnixMilli())
		j.BundleIdentity = bundleIdentity()
		j.PolicyDirectory = h.config.PolicyDirectory
		j.Input = &pb.SetupJournal_StartupRefresh{StartupRefresh: &pb.SetupStartupRefresh{Binding: b, PolicyRevision: scope.command.policyRevision}}
		admitReviewed(j, &pb.ApplySetupRequest{Approved: approvals}, plan, nil, nil)
		return scope.withAdmission(ctx, p, func() error {
			if err := reserveUnits(ctx, s, j); err != nil {
				return err
			}
			var acquired bool
			lock, acquired, err = s.operationLock(j.Receipt.OperationId)
			if err != nil {
				return err
			}
			if !acquired {
				return ErrOperationConflict
			}
			return s.save(j, true)
		})
	})
	if err != nil || j == nil {
		return err
	}
	if err := scope.executeJournal(ctx, s, j); err != nil {
		return err
	}
	if j.Receipt.State != pb.SetupRunState_SETUP_RUN_STATE_COMPLETE {
		return ErrStartupSkillRefreshInterrupted
	}
	return nil
}

func skillPolicyRevision(policy skills.WorkerState) (string, error) {
	raw, err := skills.RecordBytes(policy)
	if err != nil {
		return "", err
	}
	return blockDigest(string(raw)), nil
}
