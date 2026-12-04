package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/grpc/codes"
)

func registerSkillsHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, dispatchTracked, svc.handleGetWorkerSkills)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, dispatchTracked, svc.handleUpdateWorkerSkills)
}

func (svc *Service) handleUpdateWorkerSkills(ctx context.Context, caller channel.Caller, r *leapmuxv1.UpdateWorkerSkillsRequest, sender channel.ResponseWriter) {
	resp, code, err := svc.updateWorkerSkills(ctx, caller, r)
	if err != nil {
		_ = sender.SendError(int32(code), err.Error())
		return
	}
	sendMetadataOnlyResponse(sender, resp)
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

func (svc *Service) handleGetWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.GetWorkerSkillsRequest, sender channel.ResponseWriter) {
	state, err := skills.LoadWorkerState(svc.DataDir)
	if err != nil {
		_ = sender.SendError(int32(codes.Internal), err.Error())
		return
	}
	targets, err := svc.requestedSkillTargets(req.GetTargets())
	if err != nil {
		_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	filtered := state
	if len(targets) > 0 {
		filtered.Targets = targets
	}
	resp := svc.buildWorkerSkillsResponseForState(ctx, filtered)
	if len(targets) > 0 {
		resp.Targets = nil
		for _, t := range state.Targets {
			resp.Targets = append(resp.Targets, string(t))
		}
	}
	sendMetadataOnlyResponse(sender, resp)
}

func (svc *Service) handleDiffWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.DiffWorkerSkillsRequest, sender channel.ResponseWriter) {
	targets, err := svc.requestedSkillTargets(req.GetTargets())
	if err != nil {
		_ = sender.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	if len(targets) == 0 {
		st, e := skills.LoadWorkerState(svc.DataDir)
		if e != nil {
			_ = sender.SendError(int32(codes.Internal), e.Error())
			return
		}
		targets = st.Targets
	}
	reply := new(leapmuxv1.DiffWorkerSkillsResponse)
	total := 0
	for _, target := range targets {
		dir, e := skills.UserTargetDir(svc.HomeDir, target, os.Getenv)
		if e != nil {
			_ = sender.SendError(int32(codes.InvalidArgument), e.Error())
			return
		}
		rows, e := developertools.DiffSkillRoot(ctx, dir, req.SkillNames, skills.DiffOptions{SkipNotInstalled: !req.IncludeMissing})
		if e != nil {
			_ = sender.SendError(int32(workerSkillsErrorCode(e)), e.Error())
			return
		}
		for _, row := range rows {
			for _, file := range row.Files {
				diff := file.Diff
				truncated := len(diff) > 64<<10
				if truncated {
					diff = diff[:64<<10]
					for !utf8.ValidString(diff) && len(diff) > 0 {
						diff = diff[:len(diff)-1]
					}
				}
				total += len(diff) + len(file.RelPath) + len(row.Path) + len(row.Name) + 128
				if total > contracts.MaxMessageSize {
					_ = sender.SendError(int32(codes.ResourceExhausted), "compare fewer skill files at once")
					return
				}
				reply.Files = append(reply.Files, &leapmuxv1.SetupSkillDiff{Target: string(target), Name: row.Name, Path: filepath.Join(dir, row.Name, filepath.FromSlash(file.RelPath)), State: string(row.State), RelativeFile: file.RelPath, UnifiedDiff: strings.ToValidUTF8(diff, ""), Truncated: truncated})
			}
		}
	}
	sendMetadataOnlyResponse(sender, reply)
}

func (svc *Service) buildWorkerSkillsResponseForState(ctx context.Context, st skills.WorkerState) *leapmuxv1.GetWorkerSkillsResponse {
	targets := st.Targets
	if targets == nil {
		targets = []skills.Target{skills.TargetAgents}
	}

	type resolvedTarget struct {
		target      skills.Target
		dir         string
		statuses    []skills.SkillStatus
		needsReview bool
	}
	resolved := make([]resolvedTarget, 0, len(targets))
	targetNames := make([]string, 0, len(targets))
	for _, t := range targets {
		targetNames = append(targetNames, string(t))
		var dir string
		if svc.HomeDir != "" {
			if d, err := skills.UserTargetDir(svc.HomeDir, t, os.Getenv); err == nil {
				dir = d
			}
		}
		var statuses []skills.SkillStatus
		var err error
		if dir != "" {
			var pin *skills.PinnedRoot
			if saved, ok := st.ResolvedRoots[t]; ok {
				pin = &saved
			}
			statuses, err = developertools.InspectSkillRoot(ctx, dir, pin)
		}
		resolved = append(resolved, resolvedTarget{
			target:      t,
			dir:         dir,
			statuses:    statuses,
			needsReview: err != nil,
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
			if rt.needsReview {
				disk.State = skills.StateNeedsReview
			}
			states = append(states, disk.State)
			targetStatuses = append(targetStatuses, &leapmuxv1.WorkerSkillTargetStatus{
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
		AutoSync:         st.AutoSync,
		Targets:          targetNames,
		PrimarySkillsDir: primaryDir,
		Skills:           rows,
	}
}

func workerSkillsErrorCode(err error) codes.Code {
	switch {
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
	next, outcomes, err := host.WorkerSkillsUpdate(ctx, skills.WorkerStateUpdate{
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
	if err != nil && outcomes == nil {
		return nil, workerSkillsErrorCode(err), err
	}
	protoOutcomes := make([]*leapmuxv1.WorkerSkillOutcome, 0, len(outcomes))
	for _, o := range outcomes {
		protoOutcomes = append(protoOutcomes, &leapmuxv1.WorkerSkillOutcome{
			BackupPath: o.BackupPath,
			Name:       o.Name,
			Target:     string(o.Target),
			Action:     string(o.Action),
			Path:       o.Path,
			Steps:      o.Steps,
		})
	}
	resp := &leapmuxv1.UpdateWorkerSkillsResponse{
		State:    svc.buildWorkerSkillsResponseForState(ctx, next),
		Outcomes: protoOutcomes,
	}
	if err != nil {
		resp.Failure = err.Error()
	}
	return resp, codes.OK, nil
}
