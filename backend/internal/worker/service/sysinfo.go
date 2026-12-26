package service

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/validate"
	"github.com/leapmux/leapmux/util/version"
)

func registerSysInfoHandlers(d ownerOnlyRegistrar, svc *Service) {
	d.Register(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, func(_ context.Context, caller channel.Caller, _ *leapmuxv1.InnerRpcRequest, sender channel.ResponseWriter) {
		_, sshErr := exec.LookPath("ssh")
		name, icon, color := svc.Identity()
		sendProtoResponse(sender, &leapmuxv1.GetWorkerSystemInfoResponse{
			Name:                       name,
			Icon:                       icon,
			Color:                      color,
			ReviewableLifecycleActions: svc.reviewableLifecycleActions(caller),
			LaunchKind:                 svc.WorkerControl.LaunchKind,
			AttemptId:                  svc.WorkerControl.AttemptID,
			RestartOperationId:         svc.WorkerControl.RestartOperationID,
			Os:                         runtime.GOOS,
			Arch:                       runtime.GOARCH,
			// The configured home, which every path handler sanitizes against,
			// not a second read of the process environment that could disagree
			// with it. Empty when the entry point configured none.
			HomeDir: svc.HomeDir,
			// The same message the hub reports, commit time included.
			Build:           version.BuildInfoProto(),
			SshHostsEnabled: svc.SshEnabled,
			SshAvailable:    sshErr == nil,
			SshManaged:      svc.WorkerControl.SshManaged,
		})
	})
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, dispatchPlain, svc.handleGetBrowserAvailability)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, dispatchTracked, svc.handleRenameWorker)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, dispatchTracked, svc.handleUpdateWorkerAppearance)
	registerOwnerGuarded(d.withMetadataOnlyPayloadLogs(), leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, dispatchTracked, svc.handleReviewHermesGatewayRestart)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceReviewWorkerLifecycleProcedure, dispatchTracked, svc.handleReviewWorkerLifecycle)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceApplyWorkerLifecycleProcedure, dispatchTracked, svc.handleApplyWorkerLifecycle)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceStageSshWorkerRefreshProcedure, dispatchTracked, svc.handleStageSshWorkerRefresh)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, dispatchTracked, svc.handleDiscardSshWorkerRefresh)
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceApplySshWorkerLifecycleProcedure, dispatchTracked, svc.handleApplySshWorkerLifecycle)
	registerOwnerGuarded(d.withMetadataOnlyPayloadLogs(), leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, dispatchTracked, svc.handleRestartHermesGateway)
	registerSkillsHandlers(d, svc)
	registerDevtools(d, svc)
}

// ErrEmptyDisplayName reports a rename request whose cleaned display name is empty.
var ErrEmptyDisplayName = errors.New("worker name cannot be empty")

// ErrWorkerDBUnavailable reports that worker.db queries are not configured on the Service.
var ErrWorkerDBUnavailable = errors.New("worker database is not configured")

// RenameDisplayName validates, persists, and applies name under svc.renameMu
// and broadcasts WorkerIdentityState to connected clients of the Worker's owner.
func (svc *Service) RenameDisplayName(ctx context.Context, name string) (string, error) {
	return svc.renameDisplayName(ctx, name, "", 0)
}

func (svc *Service) renameDisplayName(ctx context.Context, name, clientID string, clientSeq uint64) (string, error) {
	if svc.Queries == nil {
		return "", ErrWorkerDBUnavailable
	}
	cleaned := validate.CleanName(name)
	if cleaned == "" {
		return "", ErrEmptyDisplayName
	}
	svc.renameMu.Lock()
	defer svc.renameMu.Unlock()
	if err := svc.Queries.SetWorkerDisplayName(ctx, cleaned); err != nil {
		return "", err
	}
	svc.setDisplayName(cleaned)
	if owner := svc.RegisteredBy(); !owner.IsZero() && svc.PrivateEvents != nil {
		name, icon, color := svc.Identity()
		unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO, "identity")
		svc.PrivateEvents.PublishWorkerIdentity(owner, name, icon, color, clientID, clientSeq)
		unlock()
	}
	return cleaned, nil
}

// ErrInvalidWorkerAppearance reports an UpdateWorkerAppearance request with an
// invalid icon identifier or theme palette color.
var ErrInvalidWorkerAppearance = errors.New("invalid worker appearance")

// UpdateAppearance validates, persists, and applies icon and color under
// svc.renameMu and broadcasts WorkerIdentityState to connected clients of the
// Worker's owner.
func (svc *Service) UpdateAppearance(ctx context.Context, icon string, color leapmuxv1.WorkerColor) (string, leapmuxv1.WorkerColor, error) {
	return svc.updateAppearance(ctx, icon, color, "", 0)
}

func (svc *Service) updateAppearance(ctx context.Context, icon string, color leapmuxv1.WorkerColor, clientID string, clientSeq uint64) (string, leapmuxv1.WorkerColor, error) {
	if svc.Queries == nil {
		return "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, ErrWorkerDBUnavailable
	}
	if err := workerdb.ValidateWorkerIcon(icon); err != nil {
		return "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, errors.Join(ErrInvalidWorkerAppearance, err)
	}
	if err := workerdb.ValidateWorkerColor(color); err != nil {
		return "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, errors.Join(ErrInvalidWorkerAppearance, err)
	}
	svc.renameMu.Lock()
	defer svc.renameMu.Unlock()
	c := color
	if err := svc.Queries.SetWorkerAppearance(ctx, db.SetWorkerAppearanceParams{
		Icon:  icon,
		Color: &c,
	}); err != nil {
		return "", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, err
	}
	svc.setAppearance(icon, color)
	if owner := svc.RegisteredBy(); !owner.IsZero() && svc.PrivateEvents != nil {
		name, curIcon, curColor := svc.Identity()
		unlock := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO, "identity")
		svc.PrivateEvents.PublishWorkerIdentity(owner, name, curIcon, curColor, clientID, clientSeq)
		unlock()
	}
	return icon, color, nil
}

func (svc *Service) handleUpdateWorkerAppearance(ctx context.Context, _ channel.Caller, req *leapmuxv1.UpdateWorkerAppearanceRequest, sender channel.ResponseWriter) {
	if err := validatePrivateClientMeta(req.GetClientId(), req.GetClientSeq()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	icon, color, err := svc.updateAppearance(ctx, req.GetIcon(), req.GetColor(), req.GetClientId(), req.GetClientSeq())
	if err != nil {
		switch {
		case errors.Is(err, ErrWorkerDBUnavailable):
			sendFailedPrecondition(sender, err.Error())
		case errors.Is(err, ErrInvalidWorkerAppearance):
			sendInvalidArgument(sender, err.Error())
		case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
			_ = sender.SendError(int32(codes.Canceled), "worker appearance update was canceled")
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			_ = sender.SendError(int32(codes.DeadlineExceeded), "worker appearance update timed out")
		default:
			sendInternalError(sender, "failed to save worker appearance")
		}
		return
	}
	sendProtoResponse(sender, &leapmuxv1.UpdateWorkerAppearanceResponse{
		Icon:  icon,
		Color: color,
	})
}

func (svc *Service) handleRenameWorker(ctx context.Context, _ channel.Caller, req *leapmuxv1.RenameWorkerRequest, sender channel.ResponseWriter) {
	if err := validatePrivateClientMeta(req.GetClientId(), req.GetClientSeq()); err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	cleaned, err := svc.renameDisplayName(ctx, req.GetName(), req.GetClientId(), req.GetClientSeq())
	if err != nil {
		switch {
		case errors.Is(err, ErrWorkerDBUnavailable):
			sendFailedPrecondition(sender, err.Error())
		case errors.Is(err, ErrEmptyDisplayName):
			sendInvalidArgument(sender, err.Error())
		case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
			_ = sender.SendError(int32(codes.Canceled), "worker rename was canceled")
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			_ = sender.SendError(int32(codes.DeadlineExceeded), "worker rename timed out")
		default:
			sendInternalError(sender, "failed to save worker name")
		}
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RenameWorkerResponse{Name: cleaned})
}

const browserAvailabilityTimeout = 10 * time.Second

func (svc *Service) handleGetBrowserAvailability(ctx context.Context, _ channel.Caller, _ *leapmuxv1.GetBrowserAvailabilityRequest, sender channel.ResponseWriter) {
	ctx, cancel := context.WithTimeout(ctx, browserAvailabilityTimeout)
	defer cancel()
	availability := svc.browserAvailability(ctx)
	switch ctx.Err() {
	case context.DeadlineExceeded:
		_ = sender.SendError(int32(codes.DeadlineExceeded), "the browser availability check timed out")
	case context.Canceled:
		_ = sender.SendError(int32(codes.Canceled), "the browser availability check was canceled")
	default:
		sendProtoResponse(sender, availability)
	}
}

// browserAvailability reports whether browser tabs are enabled and whether
// the manager found a browser. The manager's probe never downloads.
func (svc *Service) browserAvailability(ctx context.Context) *leapmuxv1.GetBrowserAvailabilityResponse {
	out := &leapmuxv1.GetBrowserAvailabilityResponse{Enabled: svc.BrowserEnabled}
	if svc.Browsers == nil {
		out.Reason = "This Worker runs no browser manager."
	} else {
		availability := svc.Browsers.Availability(ctx)
		out.Available = availability.Available
		out.Executable = availability.Executable
		out.Version = availability.Version
		out.Reason = availability.Reason
		out.InstallCommand = availability.InstallCommand
	}
	if !out.Enabled {
		out.Reason = "Browser tabs are turned off on this Worker (--browser-enabled=false)."
	}
	return out
}
