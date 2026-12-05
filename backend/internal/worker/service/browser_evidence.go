package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// registerBrowserEvidenceHandlers registers the methods that read what a
// session kept (its recordings and its downloads), and the user's answer to a
// file chooser.
func registerBrowserEvidenceHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, dispatchTracked, svc.handleReadBrowserRecording)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, dispatchTracked, svc.handleReadBrowserDownload)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, dispatchTracked, svc.handleProvideBrowserFiles)
}

// handleReadBrowserRecording reads frames of one of the resolved tab's
// recordings. The session looks the recording up only among the tab's own,
// so the id of another tab's recording reads nothing.
func (svc *Service) handleReadBrowserRecording(ctx context.Context, caller channel.Caller, req *leapmuxv1.ReadBrowserRecordingRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ, summary: "play a recording"}, sender)
	if !ok {
		return
	}
	defer call.release()
	resp, err := call.session.ReadRecording(call.ctx, req)
	if err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, resp)
}

// handleReadBrowserDownload reads a chunk of one of the resolved tab's
// downloads, which the session looks up only in its own list.
func (svc *Service) handleReadBrowserDownload(ctx context.Context, caller channel.Caller, req *leapmuxv1.ReadBrowserDownloadRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ, summary: "downloads --save", approvalTimeoutMs: req.GetApprovalTimeoutMs()}, sender)
	if !ok {
		return
	}
	defer call.release()
	resp, err := call.session.ReadDownload(req)
	if err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, resp)
}

// handleProvideBrowserFiles gives the user's files to the open file chooser of
// the active page. It is a user's method (SCOPE_BROWSER_CONTROL), and the
// session refuses it unless the user controls.
func (svc *Service) handleProvideBrowserFiles(ctx context.Context, caller channel.Caller, req *leapmuxv1.ProvideBrowserFilesRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "give files to the page"}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	unlock, allowed := svc.lockBrowserMutation(call, sender)
	if !allowed {
		return
	}
	err := call.session.ProvideFiles(call.ctx, req)
	unlock()
	if err != nil {
		call.sendError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ProvideBrowserFilesResponse{})
}
