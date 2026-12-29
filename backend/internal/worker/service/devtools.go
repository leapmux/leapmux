package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func registerDevtools(d ownerOnlyRegistrar, svc *Service) {
	d = d.withMetadataOnlyPayloadLogs()
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetDevtoolsProcedure, dispatchTracked, setupRPC(svc, (*devtools.Host).Get))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceSetDevtoolsProcedure, dispatchTracked, setupRPC(svc, (*devtools.Host).Set))
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, dispatchTracked, svc.handleDiffWorkerSkills)
}

func setupRPC[Req, Resp proto.Message](svc *Service, run func(*devtools.Host, context.Context, Req) (Resp, error)) func(context.Context, channel.Caller, Req, channel.ResponseWriter) {
	return func(ctx context.Context, _ channel.Caller, req Req, sender channel.ResponseWriter) {
		// The first status check can arrive while startup replaces outdated files.
		if !svc.setupStartupReady() {
			select {
			case <-svc.SetupStartupDone():
			case <-ctx.Done():
				sendSetupError(sender, ctx.Err())
				return
			}
		}
		resp, err := run(svc.newSetupHost(), ctx, req)
		if err != nil {
			sendSetupError(sender, err)
			return
		}
		sendProtoResponse(sender, resp)
	}
}

func sendSetupError(sender channel.ResponseWriter, err error) {
	code := codes.FailedPrecondition
	switch {
	case errors.Is(err, devtools.ErrInvalidArgument), errors.Is(err, devtools.ErrEphemeral):
		code = codes.InvalidArgument
	case errors.Is(err, context.Canceled):
		code = codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		code = codes.DeadlineExceeded
	}
	_ = sender.SendError(int32(code), err.Error())
}

func (svc *Service) newSetupHost() *devtools.Host {
	return devtools.New(devtools.Config{
		Ephemeral:     svc.WorkerControl.EphemeralSetup,
		SSHManaged:    svc.WorkerControl.SshManaged,
		WorkerID:      svc.WorkerID,
		Generator:     svc.ControlCLI,
		CommandSource: svc.SetupCommandSource,
		Account:       svc.SetupAccount,
	})
}

// StartSetupRefresh arms the startup handoff gate and refreshes managed shell
// scripts and unmodified skills in the background. It always closes
// setupStartupDone on both early shutdown return and goroutine completion so
// AgentResumer never deadlocks.
func (svc *Service) StartSetupRefresh(ctx context.Context) {
	svc.setupStartupArmed.Store(true)
	svc.setupLifecycle.Lock()
	if svc.shuttingDown.Load() {
		svc.setupLifecycle.Unlock()
		svc.setupStartupOnce.Do(func() { close(svc.setupStartupDone) })
		return
	}
	opCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(svc.setupContext, cancel)
	svc.setupRefresh.Add()
	svc.setupLifecycle.Unlock()

	go func() {
		defer svc.setupRefresh.Done()
		defer svc.setupStartupOnce.Do(func() { close(svc.setupStartupDone) })
		defer stop()
		defer cancel()
		if err := svc.runSetupRefresh(opCtx, svc.newSetupHost()); err != nil && opCtx.Err() == nil {
			slog.Warn("could not refresh developer tools on startup")
		}
	}()
}

// SetupStartupDone closes after the startup developer tools refresh finishes.
func (svc *Service) SetupStartupDone() <-chan struct{} { return svc.setupStartupDone }

func (svc *Service) setupStartupReady() bool {
	if !svc.setupStartupArmed.Load() {
		return true
	}
	select {
	case <-svc.setupStartupDone:
		return true
	default:
		return false
	}
}

func (svc *Service) runSetupRefresh(ctx context.Context, host *devtools.Host) error {
	if svc.refreshSetupSkills != nil {
		return svc.refreshSetupSkills(ctx, host)
	}
	return host.RefreshOnStartup(ctx)
}
