package service

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func registerDeveloperTools(d ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceInspectSetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Inspect))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServicePreviewSetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Preview))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceApplySetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Apply))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetSetupResultProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Result))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceListSetupResultsProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).ListResults))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceResumeSetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Resume))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceRetireSetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Retire))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceVerifySetupProcedure, dispatchTracked, setupRPC(svc, (*developertools.Host).Verify))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, dispatchTracked, svc.handleDiffWorkerSkills)
}

func setupRPC[Req, Resp proto.Message](svc *Service, run func(*developertools.Host, context.Context, Req) (Resp, error)) func(context.Context, channel.Caller, Req, channel.ResponseWriter) {
	return func(ctx context.Context, caller channel.Caller, req Req, sender channel.ResponseWriter) {
		bound, err := svc.setupForCaller(caller)
		if err != nil {
			_ = sender.SendError(int32(codes.FailedPrecondition), "the Worker registration is unavailable for setup")
			return
		}
		resp, err := run(bound, ctx, req)
		if err != nil {
			sendSetupError(sender, err)
			return
		}
		sendMetadataOnlyResponse(sender, resp)
	}
}

func (svc *Service) setupForCaller(caller channel.Caller) (*developertools.Host, error) {
	a := &svc.setupAssociation
	d, ok := a.Current()
	if !ok {
		return nil, developertools.ErrReviewChanged
	}
	return a.Bind(d, "worker", caller.UserID.String(), "", caller.Allows(pb.Scope_SCOPE_FILE_READ))
}

func sendSetupError(sender channel.ResponseWriter, err error) {
	code := codes.FailedPrecondition
	switch {
	case errors.Is(err, developertools.ErrFileReadRequired):
		code = codes.PermissionDenied
	case errors.Is(err, developertools.ErrResultUnavailable):
		code = codes.NotFound
	case errors.Is(err, developertools.ErrReviewChanged) || errors.Is(err, developertools.ErrOperationConflict):
		code = codes.Aborted
	case errors.Is(err, context.Canceled):
		code = codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		code = codes.DeadlineExceeded
	}
	_ = sender.SendError(int32(code), err.Error())
}

func sensitiveSetupProcedure(proc string) bool {
	switch proc {
	case leapmuxv1connect.WorkerSystemServiceInspectSetupProcedure, leapmuxv1connect.WorkerSystemServicePreviewSetupProcedure,
		leapmuxv1connect.WorkerSystemServiceApplySetupProcedure, leapmuxv1connect.WorkerSystemServiceGetSetupResultProcedure,
		leapmuxv1connect.WorkerSystemServiceListSetupResultsProcedure, leapmuxv1connect.WorkerSystemServiceResumeSetupProcedure,
		leapmuxv1connect.WorkerSystemServiceRetireSetupProcedure, leapmuxv1connect.WorkerSystemServiceVerifySetupProcedure,
		leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure:
		return true
	}
	return false
}

func (svc *Service) SetupAssociation() *developertools.SetupAssociation { return &svc.setupAssociation }
func (svc *Service) newSetupHost() *developertools.Host {
	return developertools.New(developertools.Config{EphemeralRegistration: svc.EphemeralSetup, WorkerID: svc.WorkerID, Generator: svc.ControlCLI, CommandSource: svc.SetupCommandSource, PolicyDirectory: svc.DataDir, Account: svc.SetupAccount})
}

// RecoverInterruptedSetup runs before the Hub authenticates the Worker.
// This Worker can restore a verified original from an interrupted write.
func (svc *Service) RecoverInterruptedSetup(ctx context.Context) error {
	if runtime.GOOS != "windows" || svc.EphemeralSetup {
		return nil
	}
	return svc.newSetupHost().RecoverInterruptedFiles(ctx)
}

func (svc *Service) AcceptSetupIdentity(ctx context.Context, owner string) {
	svc.setupLifecycle.Lock()
	if svc.shuttingDown.Load() || svc.SetupAuthority == "" || svc.WorkerID == "" || svc.DataDir == "" || owner == "" {
		svc.setupLifecycle.Unlock()
		return
	}
	svc.setupRefresh.Add()
	svc.setupLifecycle.Unlock()
	defer svc.setupRefresh.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(svc.setupContext, cancel)
	defer stop()
	h := svc.newSetupHost()
	current, changed, err := svc.setupAssociation.PublishVerified(ctx, h, svc.SetupAuthority, owner, func(next developertools.SetupDescriptor) error {
		return h.ObserveWorkerRegistration(ctx, setupPolicyBinding(next), false)
	})
	if err != nil {
		slog.Warn("developer tools registration unavailable", "error", err)
		return
	}
	if !changed {
		return
	}
	state, err := skills.LoadWorkerState(current.PolicyDirectory)
	if err != nil {
		slog.Warn("cannot inspect saved skill policy", "error", err)
		return
	}
	b := setupPolicyBinding(current)
	key := strings.Join([]string{b.AuthorityId, b.WorkerId, b.OwnerId, b.StoreId}, "\x00")
	svc.setupLifecycle.Lock()
	defer svc.setupLifecycle.Unlock()
	active, ok := svc.setupAssociation.Current()
	if svc.shuttingDown.Load() || !ok || active != current {
		return
	}
	if svc.setupRefreshBinding == key {
		return
	}
	svc.setupRefreshBinding = key
	if !state.AutoSync || !proto.Equal(state.PolicyBinding, b) {
		return
	}
	bound, e := svc.setupAssociation.Bind(current, "worker", owner, "", false)
	if e != nil {
		return
	}
	svc.setupRefresh.Add()
	go func() {
		defer svc.setupRefresh.Done()
		if err := bound.RefreshConfiguredSkills(svc.setupContext); err != nil {
			slog.Warn("could not refresh configured skills", "error", err)
		}
	}()
}

func setupPolicyBinding(d developertools.SetupDescriptor) *pb.SetupPolicyBinding {
	return &pb.SetupPolicyBinding{AuthorityId: d.AuthorityID, WorkerId: d.WorkerID, OwnerId: d.OwnerID, StoreId: d.PolicyStoreID}
}
func (svc *Service) RetireSetupRegistration(ctx context.Context) {
	descriptor, epoch, admitted := svc.setupAssociation.Retire()
	deadline := svc.ShutdownDeadline
	deadline.Start()
	if svc.EphemeralSetup {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	recorded := make(chan struct{})
	go func() {
		defer close(recorded)
		h := svc.newSetupHost()
		binding := setupPolicyBinding(descriptor)
		if descriptor.WorkerID == "" {
			if svc.SetupAuthority == "" || svc.WorkerID == "" {
				return
			}
			store, err := developertools.PolicyStoreIdentity(svc.DataDir)
			if err != nil {
				slog.Warn("cannot establish policy directory for deleted registration", "error", err)
				return
			}
			binding = &pb.SetupPolicyBinding{AuthorityId: svc.SetupAuthority, WorkerId: svc.WorkerID, StoreId: store}
		}
		if epoch != "" {
			pendingEpoch := epoch
			select {
			case <-admitted:
				pendingEpoch = ""
			default:
			}
			if err := h.PersistWorkerDeletion(ctx, binding, pendingEpoch); err != nil {
				slog.Warn("cannot persist verified Worker deletion evidence", "error", err)
			}
		}
		select {
		case <-admitted:
		case <-ctx.Done():
			return
		}
		if ctx.Err() != nil {
			return
		}
		if err := h.ObserveWorkerRegistration(ctx, binding, true); err != nil {
			slog.Warn("cannot record the deleted Worker registration", "error", err)
		}
	}()
	deadline.Wait(recorded, "Worker setup deletion reconciliation did not finish before the shutdown deadline")
}

// SetupRefreshDone closes when the currently admitted skill refresh work finishes.
func (svc *Service) SetupRefreshDone() <-chan struct{} {
	return svc.setupRefresh.DoneChan()
}

func (svc *Service) DisconnectSetup() {
	svc.setupAssociation.Disconnect()
}
