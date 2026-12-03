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
	work           map[skills.Target]map[string]skillWork
	policy         *skills.WorkerState
	startup        bool
	policyRevision string
}

func (c *skillCommand) add(root skills.Target, names []string, remove bool, opts skills.Options) {
	if c.work[root] == nil {
		c.work[root] = map[string]skillWork{}
	}
	for _, name := range names {
		c.work[root][name] = skillWork{remove, opts}
	}
}

func (h *Host) runSkillCommand(ctx context.Context, dryRun bool) (*pb.SetupReceipt, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}}
	s := journalStore{a, p}
	plan, err := h.makePlan(ctx, s, intent)
	if err != nil {
		return nil, err
	}
	approvals, err := approvedChanges(plan.response.Changes)
	if err != nil {
		return nil, err
	}
	req := &pb.ApplySetupRequest{OperationId: uuid.NewString(), Intent: intent, Approved: approvals, ReviewDigest: plan.response.ReviewDigest}
	if dryRun || len(approvals) == 0 {
		j := s.newJournal(req.OperationId, h.config.Now().UnixMilli())
		admitReviewed(j, req, plan, nil, nil)
		return j.Receipt, nil
	}
	out, err := h.Apply(ctx, req)
	if err != nil {
		return nil, err
	}
	return out.Receipt, nil
}

// LocalSkills applies an explicit CLI install or uninstall to the resolved
// user, project or custom directories. These paths never enter a Worker RPC.
func (h *Host) LocalSkills(ctx context.Context, dirs, labels, names []string, remove, force, dryRun bool) (*pb.SetupReceipt, error) {
	scope, err := h.localSkillCommand(ctx, dirs, labels, names, remove, force)
	if err != nil {
		return nil, err
	}
	return scope.runSkillCommand(ctx, dryRun)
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

func (h *Host) LocalSkillOutcomes(ctx context.Context, dirs, labels, names []string, remove, force, dryRun bool) ([]skills.TargetOutcome, error) {
	scope, err := h.localSkillCommand(ctx, dirs, labels, names, remove, force)
	if err != nil {
		return nil, err
	}
	a, _, err := scope.destination(ctx)
	if err != nil {
		return nil, err
	}
	r, err := scope.runSkillCommand(ctx, dryRun)
	if err != nil {
		return nil, err
	}
	return scope.skillOutcomes(a.Home, r, dryRun)
}

func canonicalExplicitDir(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("the skill directory must be absolute and clean")
	}
	return path, nil
}

func (h *Host) WorkerSkillsUpdate(ctx context.Context, req skills.WorkerStateUpdate, dryRun bool) (skills.WorkerState, []skills.TargetOutcome, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return skills.WorkerState{}, nil, err
	}
	if p.WorkerID == "" || h.config.PolicyDirectory == "" || p.PolicyStoreID == "" {
		return skills.WorkerState{}, nil, errors.New("the Worker skill policy is unavailable")
	}
	previous, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	if err != nil {
		return previous, nil, err
	}
	update, err := skills.ReviewWorkerUpdate(previous, a.Home, req)
	if err != nil {
		return previous, nil, err
	}
	scope := *h
	scope.command = &skillCommand{work: map[skills.Target]map[string]skillWork{}, policy: &update.State}
	scope.extraTargets = slices.Clone(previous.Targets)
	for _, t := range update.State.Targets {
		if !slices.Contains(scope.extraTargets, t) {
			scope.extraTargets = append(scope.extraTargets, t)
		}
	}
	for _, work := range update.Remove {
		scope.command.add(work.Target, work.Skills, true, work.Options)
	}
	for _, work := range update.Install {
		scope.command.add(work.Target, work.Skills, false, work.Options)
	}
	r, err := scope.runSkillCommand(ctx, dryRun)
	if err != nil {
		return previous, nil, err
	}
	outcome, err := scope.skillOutcomes(a.Home, r, dryRun)
	if err != nil {
		return previous, outcome, err
	}
	if dryRun {
		return update.State, outcome, nil
	}
	actual, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	return actual, outcome, err
}

func (h *Host) skillOutcomes(home string, r *pb.SetupReceipt, dryRun bool) ([]skills.TargetOutcome, error) {
	var results []skills.TargetOutcome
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
				var err error
				dir, err = skills.UserTargetDir(home, t, h.config.Getenv)
				if err != nil {
					return nil, err
				}
			}
			var backup string
			for _, it := range r.Items {
				if len(it.Paths) == 0 || it.Key.GetSkillName() != name || dir != "" && !strings.HasPrefix(it.Paths[0], filepath.Join(dir, name)+string(filepath.Separator)) {
					continue
				}
				if it.BackupPath != "" {
					backup = it.BackupPath
				}
				switch it.Outcome {
				case pb.SetupOutcome_SETUP_OUTCOME_SKIPPED, pb.SetupOutcome_SETUP_OUTCOME_KEPT:
					if action == skills.ActionUnchanged {
						action = skills.ActionSkippedModified
					}
				case pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, pb.SetupOutcome_SETUP_OUTCOME_APPLIED:
					if work.remove {
						action = skills.ActionRemoved
					} else if it.BackupPath != "" {
						action = skills.ActionUpdated
					} else if action != skills.ActionUpdated {
						action = skills.ActionInstalled
					}
				default:
					// The top-level error reports a blocked or failed requested write.

				}
			}
			results = append(results, skills.TargetOutcome{Name: name, Target: t, Action: action, Path: filepath.Join(dir, name, "SKILL.md"), BackupPath: backup})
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
	if policyIsSuspended(saved, b) {
		return nil
	}
	if !state.AutoSync || !proto.Equal(state.PolicyBinding, b) || len(state.Targets) == 0 || len(state.Enabled) == 0 {
		return nil
	}
	raw, err := skills.RecordBytes(state)
	if err != nil {
		return err
	}
	scope := *h
	scope.command = &skillCommand{startup: true, work: map[skills.Target]map[string]skillWork{}, policyRevision: blockDigest(string(raw))}
	for _, root := range state.Targets {
		pin, ok := state.ResolvedRoots[root]
		if !ok {
			continue
		}
		actual, eligible, err := inspectSkillRootPin(pin.Path)
		if err != nil || !eligible || actual != pin {
			continue
		}
		scope.command.add(root, state.Enabled, false, skills.Options{SkipProtected: true})
	}
	if len(scope.command.work) == 0 {
		return nil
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
			return e
		})
		if e != nil {
			return e
		}
		if running != nil {
			e = scope.executeJournal(ctx, s, pending)
			releaseOperation(running)
			if e != nil {
				return e
			}
		}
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
		j.Input = &pb.SetupJournal_StartupRefresh{StartupRefresh: &pb.SetupStartupRefresh{Binding: b, PolicyRevision: scope.command.policyRevision}}
		admitReviewed(j, &pb.ApplySetupRequest{Approved: approvals}, plan, nil, nil)
		if err = reserveUnits(ctx, s, j); err != nil {
			return err
		}
		var ok bool
		lock, ok, err = s.operationLock(j.Receipt.OperationId)
		if err != nil {
			return err
		}
		if !ok {
			return ErrOperationConflict
		}
		return s.save(j, true)
	})
	if err != nil || j == nil {
		return err
	}
	return scope.executeJournal(ctx, s, j)
}
