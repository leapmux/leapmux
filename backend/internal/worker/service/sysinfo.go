package service

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/version"
)

func registerSysInfoHandlers(d ownerOnlyRegistrar, svc *Service) {
	d.Register(leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, sender channel.ResponseWriter) {
		_, sshErr := exec.LookPath("ssh")
		sendProtoResponse(sender, &leapmuxv1.GetWorkerSystemInfoResponse{
			Name: svc.Name,
			Os:   runtime.GOOS,
			Arch: runtime.GOARCH,
			// The configured home, which every path handler sanitizes against,
			// not a second read of the process environment that could disagree
			// with it. Empty when the entry point configured none.
			HomeDir: svc.HomeDir,
			// The same message the hub reports, commit time included.
			Build:           version.BuildInfoProto(),
			SshHostsEnabled: svc.SshEnabled,
			SshAvailable:    sshErr == nil,
		})
	})
	registerOwnerGuarded(d, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, dispatchPlain, svc.handleGetBrowserAvailability)
	registerSkillsHandlers(d, svc)
	registerDeveloperTools(d, svc)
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
