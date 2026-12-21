package service

import (
	"context"

	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/sshworker"
)

func (svc *Service) reviewedSshCaller(c channel.Caller, w channel.ResponseWriter) (sshworker.ReviewChannel, bool) {
	if !svc.lifecycleOwner(c) {
		sendPermissionDenied(w, "only the connected gateway owner can manage this SSH Worker")
		return sshworker.ReviewChannel{}, false
	}
	if !svc.requireSshEnabled(w) {
		return sshworker.ReviewChannel{}, false
	}
	return sshworker.ReviewChannel{Owner: c.UserID.String(), Hub: svc.sshHubScopeURL(), Lifetime: c.ChannelLifetime, Live: func() bool { return svc.lifecycleOwner(c) }}, true
}

func (svc *Service) withReviewedHost(ctx context.Context, c channel.Caller, t *v1.SshWorkerLifecycleTarget, w channel.ResponseWriter, apply func(sshworker.HostSpec, sshworker.ReviewChannel)) {
	caller, ok := svc.reviewedSshCaller(c, w)
	if !ok {
		return
	}
	if t.GetHostId() == "" || t.WorkerId == "" || t.Config == nil || t.Generation == 0 || t.RuntimeId == "" || !lifecycleID.MatchString(t.AttemptId) {
		sendInvalidArgument(w, "a complete SSH Worker target is required")
		return
	}
	if t.WorkerId == svc.WorkerID {
		sendFailedPrecondition(w, "a gateway cannot manage itself")
		return
	}
	release := svc.sshHostAccess.tryExclusive(t.HostId)
	if release == nil {
		sendFailedPrecondition(w, "another operation owns this SSH host")
		return
	}
	defer release()
	row, ok := svc.loadOwnedSshHost(ctx, c.UserID, t.HostId, w)
	if !ok {
		return
	}
	host := svc.sshHostToProto(&row)
	status := host.GetStatus()
	if row.WorkerID != t.WorkerId || host.WorkerId != t.WorkerId || !proto.Equal(host.Config, t.Config) || status.GetGeneration() != t.Generation || status.GetRuntimeId() != t.RuntimeId || status.GetState() != v1.SshHostState_SSH_HOST_STATE_CONNECTED {
		sendFailedPrecondition(w, "the SSH host changed during review")
		return
	}
	apply(svc.sshHostSpec(ctx, &row), caller)
}

func (svc *Service) handleStageSshWorkerRefresh(ctx context.Context, c channel.Caller, r *v1.StageSshWorkerRefreshRequest, w channel.ResponseWriter) {
	svc.withReviewedHost(ctx, c, r.Target, w, func(spec sshworker.HostSpec, caller sshworker.ReviewChannel) {
		build, err := svc.sshSupervisor.StageSshWorkerRefresh(ctx, spec, caller, r.Target, r.StageId)
		if err != nil && sshworker.ErrorCodeOf(err) == 0 {
			sendFailedPrecondition(w, "the replacement could not be prepared")
			return
		}
		sendProtoResponse(w, &v1.StageSshWorkerRefreshResponse{Build: build, SshError: sshworker.ErrorCodeOf(err)})
	})
}

func (svc *Service) handleDiscardSshWorkerRefresh(ctx context.Context, c channel.Caller, r *v1.DiscardSshWorkerRefreshRequest, w channel.ResponseWriter) {
	caller, ok := svc.reviewedSshCaller(c, w)
	if !ok {
		return
	}
	if err := svc.sshSupervisor.DiscardSshWorkerRefresh(ctx, caller, r.HostId, r.StageId); err != nil {
		sendFailedPrecondition(w, "could not confirm removal of the temporary SSH files")
		return
	}
	sendProtoResponse(w, &v1.DiscardSshWorkerRefreshResponse{})
}

func (svc *Service) handleApplySshWorkerLifecycle(ctx context.Context, c channel.Caller, r *v1.ApplySshWorkerLifecycleRequest, w channel.ResponseWriter) {
	svc.withReviewedHost(ctx, c, r.Target, w, func(spec sshworker.HostSpec, caller sshworker.ReviewChannel) {
		reply := svc.sshSupervisor.ApplyReviewedLifecycle(ctx, spec, caller, r)
		sendProtoResponse(w, reply)
	})
}
