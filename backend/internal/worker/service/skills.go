package service

import (
	"context"
	"errors"

	"github.com/leapmux/leapmux/devtools"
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

func rawTargetsToSlice(raw []string) []skills.Target {
	if len(raw) == 0 {
		return nil
	}
	out := make([]skills.Target, len(raw))
	for i, s := range raw {
		out[i] = skills.Target(s)
	}
	return out
}

func (svc *Service) handleGetWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.GetWorkerSkillsRequest, sender channel.ResponseWriter) {
	resp, err := svc.newSetupHost().GetWorkerSkills(ctx, req.GetTargets())
	if err != nil {
		_ = sender.SendError(int32(workerSkillsErrorCode(err)), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

var errWorkerSkillDiffLimit = errors.New("compare fewer skill files at once")

func (svc *Service) handleDiffWorkerSkills(ctx context.Context, _ channel.Caller, req *leapmuxv1.DiffWorkerSkillsRequest, sender channel.ResponseWriter) {
	reply, err := svc.newSetupHost().DiffSkills(ctx, req)
	if err != nil {
		_ = sender.SendError(int32(workerSkillsErrorCode(err)), err.Error())
		return
	}
	total := 0
	for _, row := range reply.GetResults() {
		total += len(row.GetPath()) + len(row.GetName()) + len(row.GetState()) + len(row.GetTarget()) + 128
		for _, file := range row.GetFiles() {
			total += len(file.GetUnifiedDiff()) + len(file.GetRelativeFile()) + 64
		}
		if total > contracts.MaxMessageSize {
			_ = sender.SendError(int32(codes.ResourceExhausted), errWorkerSkillDiffLimit.Error())
			return
		}
	}
	sendProtoResponse(sender, reply)
}

func (svc *Service) handleUpdateWorkerSkills(ctx context.Context, _ channel.Caller, r *leapmuxv1.UpdateWorkerSkillsRequest, sender channel.ResponseWriter) {
	resp, code, err := svc.updateWorkerSkills(ctx, r)
	if err != nil {
		_ = sender.SendError(int32(code), err.Error())
		return
	}
	sendProtoResponse(sender, resp)
}

func workerSkillsErrorCode(err error) codes.Code {
	switch {
	case errors.Is(err, errWorkerSkillDiffLimit):
		return codes.ResourceExhausted
	case errors.Is(err, context.Canceled):
		return codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	case errors.Is(err, skills.ErrUnknownSkill):
		return codes.NotFound
	case errors.Is(err, devtools.ErrInvalidArgument),
		errors.Is(err, devtools.ErrEphemeral),
		errors.Is(err, skills.ErrInvalidWorkerStateUpdate),
		errors.Is(err, skills.ErrInvalidTarget):
		return codes.InvalidArgument
	case errors.Is(err, skills.ErrSkillModified),
		errors.Is(err, skills.ErrSkillUnmanaged),
		errors.Is(err, skills.ErrUnsafeSymlink):
		return codes.Aborted
	default:
		return codes.Internal
	}
}

func (svc *Service) updateWorkerSkills(ctx context.Context, r *leapmuxv1.UpdateWorkerSkillsRequest) (*leapmuxv1.UpdateWorkerSkillsResponse, codes.Code, error) {
	var autoSync *bool
	if r != nil {
		autoSync = r.AutoSync
	}
	svc.skillsMu.Lock()
	defer svc.skillsMu.Unlock()

	resp, err := svc.newSetupHost().UpdateWorkerSkills(ctx, skills.WorkerStateUpdate{
		AutoSync:            autoSync,
		UpdateEnabledSkills: r.GetUpdateEnabledSkills(),
		EnabledSkills:       r.GetEnabledSkills(),
		AddSkills:           r.GetAddSkills(),
		RemoveSkills:        r.GetRemoveSkills(),
		AddAllSkills:        r.GetAddAllSkills(),
		RemoveAllSkills:     r.GetRemoveAllSkills(),
		Targets:             rawTargetsToSlice(r.GetTargets()),
		AddTargets:          rawTargetsToSlice(r.GetAddTargets()),
		RemoveTargets:       rawTargetsToSlice(r.GetRemoveTargets()),
		SyncNow:             r.GetSyncNow(),
		Force:               r.GetForce(),
		StrictConflicts:     r.GetStrictConflicts(),
	}, r.GetDryRun())
	if err != nil {
		return nil, workerSkillsErrorCode(err), err
	}
	if !r.GetDryRun() {
		svc.invalidateAgentCommandsCache()
		if owner := svc.RegisteredBy(); svc.PrivateEvents != nil && !owner.IsZero() {
			svc.PrivateEvents.PublishAgentCommandsRevision(owner, "", svc.nextAgentCommandsRevision())
		}
	}
	return resp, codes.OK, nil
}
