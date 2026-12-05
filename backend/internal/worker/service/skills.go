package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"

	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/grpc/codes"
)

func registerSkillsHandlers(d ownerOnlyRegistrar, svc *Service) {
	d = d.withMetadataOnlyPayloadLogs()
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, dispatchTracked, svc.handleGetWorkerSkills)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, dispatchTracked, svc.handleUpdateWorkerSkills)
}

func (svc *Service) handleUpdateWorkerSkills(ctx context.Context, caller channel.Caller, r *leapmuxv1.UpdateWorkerSkillsRequest, sender channel.ResponseWriter) {
	resp, code, err := svc.updateWorkerSkills(ctx, caller, r)
	if err != nil {
		_ = sender.SendError(int32(code), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

// SyncConfiguredSkills requires a currently verified registration and a matching saved policy.
func (svc *Service) SyncConfiguredSkills() {
	d, ok := svc.setupAssociation.Current()
	if !ok {
		return
	}
	h, err := svc.setupAssociation.Bind(d, "worker", d.OwnerID, "", false)
	if err != nil {
		return
	}
	if err := h.RefreshConfiguredSkills(context.Background()); err != nil {
		slog.Warn("cannot refresh configured skills", "error", err)
	}
}

func (svc *Service) requestedSkillTargets(raw []string) ([]skills.Target, error) {
	var targets []skills.Target
	for _, s := range raw {
		if s == string(skills.TargetAuto) {
			for _, t := range skills.DetectInstalledTargets(svc.HomeDir) {
				if !slices.Contains(targets, t) {
					targets = append(targets, t)
				}
			}
			continue
		}
		t, err := skills.NormalizeTarget(s)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}
	return targets, nil
}

func (svc *Service) workerSkillBinding() *leapmuxv1.SetupPolicyBinding {
	descriptor, ok := svc.setupAssociation.Current()
	if !ok {
		return nil
	}
	return setupPolicyBinding(descriptor)
}

func (svc *Service) readWorkerSkillStatus(ctx context.Context, targets []skills.Target, projected *skills.WorkerState) (*leapmuxv1.GetWorkerSkillsResponse, error) {
	var result *leapmuxv1.GetWorkerSkillsResponse
	err := svc.newSetupHost().ReadWorkerSkillPolicy(ctx, svc.workerSkillBinding(), projected, func(policy developertools.WorkerSkillPolicy) error {
		result = svc.buildWorkerSkillsResponseForState(ctx, policy, targets)
		return nil
	})
	return result, err
}

func (svc *Service) handleGetWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.GetWorkerSkillsRequest, sender channel.ResponseWriter) {
	targets, err := svc.requestedSkillTargets(req.GetTargets())
	if err != nil {
		_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	resp, err := svc.readWorkerSkillStatus(ctx, targets, nil)
	if err != nil {
		_ = sender.SendError(int32(workerSkillsErrorCode(err)), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) handleDiffWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.DiffWorkerSkillsRequest, sender channel.ResponseWriter) {
	targets, err := svc.requestedSkillTargets(req.GetTargets())
	if err != nil {
		_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	var reply *leapmuxv1.DiffWorkerSkillsResponse
	host := svc.newSetupHost()
	if targets == nil {
		err = host.ReadWorkerSkillPolicy(ctx, svc.workerSkillBinding(), nil, func(policy developertools.WorkerSkillPolicy) error {
			var err error
			reply, err = svc.workerSkillDiff(ctx, req, targets, policy.State)
			return err
		})
	} else {
		err = host.ReadWorkerSkillFiles(ctx, func() error {
			var err error
			reply, err = svc.workerSkillDiff(ctx, req, targets, skills.WorkerState{})
			return err
		})
	}
	if err != nil {
		_ = sender.SendError(int32(workerSkillsErrorCode(err)), err.Error())
		return
	}
	sendProtoResponse(sender, reply)
}

var errWorkerSkillDiffLimit = errors.New("compare fewer skill files at once")

func (svc *Service) workerSkillDiff(ctx context.Context, req *leapmuxv1.DiffWorkerSkillsRequest, targets []skills.Target, state skills.WorkerState) (*leapmuxv1.DiffWorkerSkillsResponse, error) {
	var pins map[skills.Target]skills.PinnedRoot
	if targets == nil {
		targets, pins = state.Targets, state.ResolvedRoots
	}
	reply := new(leapmuxv1.DiffWorkerSkillsResponse)
	total := 0
	for _, target := range targets {
		dir, err := skills.UserTargetDir(svc.HomeDir, target, os.Getenv)
		if err != nil {
			return nil, errors.Join(skills.ErrInvalidWorkerStateUpdate, err)
		}
		var pin *skills.PinnedRoot
		if saved, ok := pins[target]; ok {
			pin = &saved
		}
		rows, err := developertools.DiffSkillRoot(ctx, dir, pin, req.SkillNames, skills.DiffOptions{SkipNotInstalled: !req.IncludeMissing, ReviewPreview: true})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			total += len(row.Path) + len(row.Name) + len(row.State) + len(target) + 128
			if total > contracts.MaxMessageSize {
				return nil, errWorkerSkillDiffLimit
			}
			result := &leapmuxv1.SetupSkillDiff{
				Target: string(target), Name: row.Name, State: string(row.State), Path: row.Path,
			}
			for _, file := range row.Files {
				total += len(file.Diff) + len(file.RelPath) + 64
				if total > contracts.MaxMessageSize {
					return nil, errWorkerSkillDiffLimit
				}
				result.Files = append(result.Files, &leapmuxv1.SetupSkillFileDiff{
					RelativeFile: file.RelPath, UnifiedDiff: file.Diff, Truncated: file.Truncated,
				})
			}
			reply.Results = append(reply.Results, result)
		}
	}
	return reply, nil
}

func (svc *Service) buildWorkerSkillsResponseForState(ctx context.Context, policy developertools.WorkerSkillPolicy, targets []skills.Target) *leapmuxv1.GetWorkerSkillsResponse {
	st := policy.State
	if targets == nil {
		targets = st.Targets
	}
	configuredTargets := make([]string, 0, len(st.Targets))
	for _, target := range st.Targets {
		configuredTargets = append(configuredTargets, string(target))
	}

	type resolvedTarget struct {
		target   skills.Target
		dir      string
		statuses []skills.SkillStatus
		problem  error
	}
	resolved := make([]resolvedTarget, 0, len(targets))
	targetNames := make([]string, 0, len(targets))
	for _, t := range targets {
		targetNames = append(targetNames, string(t))
		var dir string
		var err error
		if svc.HomeDir != "" {
			dir, err = skills.UserTargetDir(svc.HomeDir, t, os.Getenv)
		}
		var statuses []skills.SkillStatus
		if dir != "" {
			var pin *skills.PinnedRoot
			if saved, ok := st.ResolvedRoots[t]; ok {
				pin = &saved
			}
			statuses, err = developertools.InspectSkillRoot(ctx, dir, pin)
		}
		resolved = append(resolved, resolvedTarget{
			target:   t,
			dir:      dir,
			statuses: statuses,
			problem:  err,
		})
	}

	primaryDir := ""
	if len(resolved) > 0 {
		primaryDir = resolved[0].dir
	}
	bundledVersion := skills.BundledVersion()
	cat := skills.Catalog()
	rows := make([]*leapmuxv1.WorkerSkillStatus, 0, len(cat))
	for i, s := range cat {
		states := make([]skills.State, 0, len(resolved))
		targetStatuses := make([]*leapmuxv1.WorkerSkillTargetStatus, 0, len(resolved))
		var primaryInstalledVersion, primaryPath string
		for idx, rt := range resolved {
			var disk skills.SkillStatus
			if i < len(rt.statuses) {
				disk = rt.statuses[i]
			} else {
				disk = skills.SkillStatus{
					Name:           s.Name,
					Description:    s.Description,
					State:          skills.StateNotInstalled,
					BundledVersion: bundledVersion,
				}
			}
			var reason string
			if rt.problem != nil {
				disk.State = skills.StateNeedsReview
				reason = rt.problem.Error()
			}
			states = append(states, disk.State)
			targetStatuses = append(targetStatuses, &leapmuxv1.WorkerSkillTargetStatus{
				Reason:           reason,
				Target:           string(rt.target),
				State:            string(disk.State),
				InstalledVersion: disk.InstalledVersion,
				Path:             disk.Path,
			})
			if idx == 0 {
				primaryInstalledVersion = disk.InstalledVersion
				primaryPath = disk.Path
			}
		}
		rows = append(rows, &leapmuxv1.WorkerSkillStatus{
			Name:             s.Name,
			Description:      s.Description,
			Enabled:          slices.Contains(st.Enabled, s.Name),
			State:            string(skills.AggregateState(states)),
			InstalledVersion: primaryInstalledVersion,
			BundledVersion:   bundledVersion,
			Path:             primaryPath,
			References:       s.References,
			Targets:          targetStatuses,
		})
	}
	return &leapmuxv1.GetWorkerSkillsResponse{
		AutoSync:             st.AutoSync,
		ConfiguredTargets:    configuredTargets,
		StartupUpdatesActive: policy.StartupActive,
		StartupUpdatesReason: policy.StartupReason,
		Targets:              targetNames,
		PrimarySkillsDir:     primaryDir,
		Skills:               rows,
	}
}

func workerSkillsErrorCode(err error) codes.Code {
	switch {
	case errors.Is(err, developertools.ErrSkillPolicyBusy):
		return codes.Unavailable
	case errors.Is(err, errWorkerSkillDiffLimit):
		return codes.ResourceExhausted
	case errors.Is(err, context.Canceled):
		return codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	case errors.Is(err, developertools.ErrFileReadRequired):
		return codes.PermissionDenied
	case errors.Is(err, skills.ErrUnknownSkill):
		return codes.NotFound
	case errors.Is(err, skills.ErrInvalidWorkerStateUpdate),
		errors.Is(err, skills.ErrInvalidTarget):
		return codes.InvalidArgument
	case errors.Is(err, developertools.ErrReviewChanged), errors.Is(err, skills.ErrSkillModified),
		errors.Is(err, skills.ErrSkillUnmanaged),
		errors.Is(err, skills.ErrUnsafeSymlink):
		return codes.Aborted
	default:
		return codes.Internal
	}
}

func (svc *Service) updateWorkerSkills(ctx context.Context, caller channel.Caller, r *leapmuxv1.UpdateWorkerSkillsRequest) (*leapmuxv1.UpdateWorkerSkillsResponse, codes.Code, error) {
	if svc.HomeDir == "" || svc.DataDir == "" {
		return nil, codes.FailedPrecondition, fmt.Errorf("worker home or data directory is not configured")
	}
	var autoSync *bool
	if r != nil {
		autoSync = r.AutoSync
	}
	svc.skillsMu.Lock()
	defer svc.skillsMu.Unlock()
	host, err := svc.setupForCaller(caller)
	if err != nil {
		return nil, codes.FailedPrecondition, fmt.Errorf("worker setup requires a verified registration: %w", err)
	}
	targets, err := svc.requestedSkillTargets(r.GetTargets())
	if err != nil {
		return nil, codes.InvalidArgument, err
	}
	addTargets, err := svc.requestedSkillTargets(r.GetAddTargets())
	if err != nil {
		return nil, codes.InvalidArgument, err
	}
	removeTargets, err := svc.requestedSkillTargets(r.GetRemoveTargets())
	if err != nil {
		return nil, codes.InvalidArgument, err
	}
	next, result, err := host.WorkerSkillsUpdate(ctx, skills.WorkerStateUpdate{
		AutoSync:            autoSync,
		UpdateEnabledSkills: r.GetUpdateEnabledSkills(),
		EnabledSkills:       r.GetEnabledSkills(),
		AddSkills:           r.GetAddSkills(),
		RemoveSkills:        r.GetRemoveSkills(),
		AddAllSkills:        r.GetAddAllSkills(),
		RemoveAllSkills:     r.GetRemoveAllSkills(),
		Targets:             targets,
		AddTargets:          addTargets,
		RemoveTargets:       removeTargets,
		SyncNow:             r.GetSyncNow(),
		Force:               r.GetForce(),
		StrictConflicts:     r.GetStrictConflicts(),
	}, r.GetDryRun())
	if err != nil && result.Outcomes == nil && result.Receipt == nil {
		return nil, workerSkillsErrorCode(err), err
	}
	protoOutcomes := make([]*leapmuxv1.WorkerSkillOutcome, 0, len(result.Outcomes))
	for _, o := range result.Outcomes {
		protoOutcomes = append(protoOutcomes, &leapmuxv1.WorkerSkillOutcome{
			BackupPath: o.BackupPath,
			Name:       o.Name,
			Target:     string(o.Target),
			Action:     string(o.Action),
			Path:       o.Path,
			Steps:      o.Steps,
		})
	}
	var projected *skills.WorkerState
	if r.GetDryRun() {
		projected = &next
	}
	status, statusErr := svc.readWorkerSkillStatus(ctx, nil, projected)
	resp := &leapmuxv1.UpdateWorkerSkillsResponse{State: status, Outcomes: protoOutcomes, Receipt: result.Receipt}
	if failure := errors.Join(err, statusErr); failure != nil {
		resp.Failure = failure.Error()
	}
	return resp, codes.OK, nil
}
