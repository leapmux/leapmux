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
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceVerifySetupProcedure, dispatchTracked, setupRPC(svc, verifySetupResponse))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, dispatchTracked, svc.handleDiffWorkerSkills)
}

func verifySetupResponse(host *developertools.Host, ctx context.Context, request *pb.VerifySetupRequest) (*pb.VerifySetupResponse, error) {
	reply, err := host.Verify(ctx, request)
	if errors.Is(err, developertools.ErrVerificationNotAdmitted) {
		return &pb.VerifySetupResponse{PreAdmissionRejection: developertools.ErrReviewChanged.Error()}, nil
	}
	return reply, err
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
	config := developertools.Config{
		EphemeralRegistration: svc.EphemeralSetup, WorkerID: svc.WorkerID, Generator: svc.ControlCLI,
		CommandSource: svc.SetupCommandSource, PolicyDirectory: svc.DataDir, Account: svc.SetupAccount,
	}
	if svc.HubEndpoint != nil {
		config.HubURL = svc.HubEndpoint.URL()
	}
	return developertools.New(config)
}

// RecoverInterruptedSetup runs before the Hub authenticates the Worker.
// This Worker can restore a verified original from an interrupted write.
func (svc *Service) RecoverInterruptedSetup(ctx context.Context) error {
	if runtime.GOOS != "windows" || svc.EphemeralSetup {
		return nil
	}
	return svc.newSetupHost().RecoverInterruptedFiles(ctx)
}

type setupIdentityWork struct {
	authority, owner, directory string
	context                     context.Context
	cancel                      context.CancelFunc
	verified                    chan struct{}
	done                        chan struct{}
}

// AcceptSetupIdentity waits for publication for native callers that need to
// bind the result immediately. The Hub callback uses QueueSetupIdentity.
func (svc *Service) AcceptSetupIdentity(ctx context.Context, owner string) {
	if verified := svc.QueueSetupIdentity(ctx, svc.SetupAuthority, owner); verified != nil {
		select {
		case <-verified:
		case <-ctx.Done():
		}
	}
}

// QueueSetupIdentity defers registration and skill I/O beyond the greeting.
func (svc *Service) QueueSetupIdentity(ctx context.Context, authority, owner string) <-chan struct{} {
	svc.setupLifecycle.Lock()
	defer svc.setupLifecycle.Unlock()
	if svc.shuttingDown.Load() || authority == "" || authority != svc.SetupAuthority ||
		svc.WorkerID == "" || svc.DataDir == "" || owner == "" {
		return nil
	}
	previous := svc.setupWork
	if previous != nil && previous.context.Err() == nil && previous.authority == authority &&
		previous.owner == owner && previous.directory == svc.DataDir {
		return previous.verified
	}
	current, online := svc.setupAssociation.Current()
	h := svc.newSetupHost()
	if online && current.AuthorityID == authority && current.OwnerID == owner &&
		current.WorkerID == svc.WorkerID && current.PolicyDirectory == svc.DataDir {
		return nil
	}
	if previous != nil {
		previous.cancel()
	}
	svc.setupAssociation.Disconnect()
	publication, err := svc.setupAssociation.BeginVerified(h, authority, owner)
	if err != nil {
		return nil
	}
	operationContext, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(svc.setupContext, cancel)
	work := &setupIdentityWork{
		authority: authority, owner: owner, directory: svc.DataDir, context: operationContext, cancel: cancel,
		verified: make(chan struct{}), done: make(chan struct{}),
	}
	svc.setupWork = work
	svc.setupRefresh.Add()
	go func() {
		defer svc.setupRefresh.Done()
		defer close(work.done)
		defer stop()
		defer cancel()
		defer func() {
			svc.setupLifecycle.Lock()
			defer svc.setupLifecycle.Unlock()
			if svc.setupWork == work {
				svc.setupWork = nil
				if work.context.Err() == nil {
					svc.setupStartupOnce.Do(func() { close(svc.setupStartupDone) })
				}
			}
		}()
		svc.publishSetupIdentity(work, previous, publication, h, current)
	}()
	return work.verified
}

func (svc *Service) publishSetupIdentity(work, previous *setupIdentityWork, publication developertools.SetupPublication, h *developertools.Host, prior developertools.SetupDescriptor) {
	ctx := work.context
	if previous != nil {
		select {
		case <-previous.done:
		case <-ctx.Done():
			close(work.verified)
			return
		}
	}
	current, _, err := publication.Publish(ctx, func(next developertools.SetupDescriptor) error {
		err := h.ObserveWorkerRegistration(ctx, setupPolicyBinding(next), false)
		if errors.Is(err, developertools.ErrWorkerSkillPolicyUnavailable) &&
			(prior.WorkerID == "" || proto.Equal(setupPolicyBinding(prior), setupPolicyBinding(next))) {
			slog.Warn("the Worker skill policy needs review", "error", err)
			return nil
		}
		return err
	})
	close(work.verified)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("developer tools registration unavailable", "error", err)
		}
		return
	}
	binding := setupPolicyBinding(current)
	key := strings.Join([]string{binding.AuthorityId, binding.WorkerId, binding.OwnerId, binding.StoreId}, "\x00")
	svc.setupLifecycle.Lock()
	completed := svc.setupRefreshCompleted[key]
	svc.setupLifecycle.Unlock()
	if completed {
		return
	}
	bound, err := svc.setupAssociation.Bind(current, "worker", current.OwnerID, "", false)
	if err != nil {
		return
	}
	if err := svc.runSetupRefresh(ctx, bound); err != nil {
		if ctx.Err() == nil {
			slog.Warn("could not refresh configured skills", "error", err)
		}
		return
	}
	svc.setupLifecycle.Lock()
	defer svc.setupLifecycle.Unlock()
	active, online := svc.setupAssociation.Current()
	if ctx.Err() == nil && online && active == current {
		svc.setupRefreshCompleted[key] = true
	}
}

// SetupStartupDone closes after the initial verified setup reaches a result.
func (svc *Service) SetupStartupDone() <-chan struct{} { return svc.setupStartupDone }

func (svc *Service) setupStartupReady() bool {
	if svc.SetupAuthority == "" {
		return true
	}
	select {
	case <-svc.setupStartupDone:
		return true
	default:
		return false
	}
}

func (svc *Service) runSetupRefresh(ctx context.Context, host *developertools.Host) error {
	if svc.refreshSetupSkills != nil {
		return svc.refreshSetupSkills(ctx, host)
	}
	return host.RefreshConfiguredSkills(ctx)
}

func setupPolicyBinding(d developertools.SetupDescriptor) *pb.SetupPolicyBinding {
	return &pb.SetupPolicyBinding{AuthorityId: d.AuthorityID, WorkerId: d.WorkerID, OwnerId: d.OwnerID, StoreId: d.PolicyStoreID}
}
func (svc *Service) RetireSetupRegistration(ctx context.Context) {
	svc.setupLifecycle.Lock()
	descriptor, epoch, admitted := svc.setupAssociation.Retire()
	if svc.setupWork != nil {
		svc.setupWork.cancel()
	}
	svc.setupLifecycle.Unlock()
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
		pendingEpoch := epoch
		select {
		case <-admitted:
			pendingEpoch = ""
		default:
		}
		if err := h.PersistWorkerDeletion(ctx, binding, pendingEpoch); err != nil {
			slog.Warn("cannot persist verified Worker deletion evidence", "error", err)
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
	svc.setupLifecycle.Lock()
	defer svc.setupLifecycle.Unlock()
	svc.setupAssociation.Disconnect()
	if svc.setupWork != nil {
		svc.setupWork.cancel()
	}
}
