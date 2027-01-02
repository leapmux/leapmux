package service

import (
	"context"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/browser"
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

// handleReadBrowserRecording reads one page of one of the resolved tab's
// recordings. The session looks the recording up only among the tab's own,
// so the id of another tab's recording reads nothing.
func (svc *Service) handleReadBrowserRecording(ctx context.Context, caller channel.Caller, req *leapmuxv1.ReadBrowserRecordingRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
	if !ok {
		return
	}
	defer call.release()
	resp, err := call.session.ReadRecording(call.ctx, req.GetRead())
	if err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, resp)
}

// handleReadBrowserDownload reads a chunk of one of the resolved tab's
// downloads, which the session looks up only in its own list.
func (svc *Service) handleReadBrowserDownload(ctx context.Context, caller channel.Caller, req *leapmuxv1.ReadBrowserDownloadRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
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
// the active page. It is a user's method (SCOPE_BROWSER_WRITE), and the
// session refuses it unless the user controls. Direct human callers with
// SCOPE_ARTIFACT_READ may also attach Worker-local artifacts via artifact_files
// without an E2EE upload round-trip.
func (svc *Service) handleProvideBrowserFiles(ctx context.Context, caller channel.Caller, req *leapmuxv1.ProvideBrowserFilesRequest, sender channel.ResponseWriter) {
	if !requireBrowserUser(caller, sender) {
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()

	artifactFiles := req.GetArtifactFiles()
	var (
		resolver    browser.ProvidedFilesResolver
		artifactErr error
	)
	if len(artifactFiles) > 0 {
		if !isDirectArtifactCaller(caller) || !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) {
			sendArtifactError(sender, errArtifactAccess)
			return
		}
		resolver = func(resolveCtx context.Context, inlineBytes int64, reservedNames map[string]struct{}) ([]*leapmuxv1.BrowserProvidedFile, error) {
			totalBytes := inlineBytes
			resolved := make([]*leapmuxv1.BrowserProvidedFile, 0, len(artifactFiles))
			var derived []*leapmuxv1.BrowserProvidedFile
			for _, af := range artifactFiles {
				remaining := int64(contracts.BrowserProvidedBytesMax) - totalBytes
				addr := &leapmuxv1.ArtifactAddress{
					Ref: &leapmuxv1.ArtifactRef{
						ArtifactId: af.GetArtifactId(),
						RevisionId: af.GetRevisionId(),
					},
					Source: artifactLibrarySource(),
				}
				data, rev, err := svc.readDirectUserArtifactBytes(resolveCtx, caller, addr, remaining, nil)
				if err != nil {
					artifactErr = err
					return nil, err
				}
				totalBytes += int64(len(data))
				if override := af.GetFileName(); override != "" {
					resolved = append(resolved, &leapmuxv1.BrowserProvidedFile{
						FileName: override,
						Data:     data,
					})
					continue
				}
				fallbackExt := contracts.ArtifactKindDefaultExtension[rev.GetKind()]
				derivedName := browser.SanitizeDerivedProvidedFileName(rev.GetFileName(), rev.GetTitle(), fallbackExt, "artifact-"+af.GetArtifactId())
				pf := &leapmuxv1.BrowserProvidedFile{
					FileName: derivedName,
					Data:     data,
				}
				resolved = append(resolved, pf)
				derived = append(derived, pf)
			}
			browser.DeduplicateProvidedFileNames(derived, reservedNames)
			return resolved, nil
		}
	}

	endMutation, err := svc.beginBrowserMutation(call)
	if err != nil {
		call.sendError(sender, err)
		return
	}
	err = call.session.ProvideFiles(call.ctx, req, resolver)
	endMutation()
	if err != nil {
		if cause := context.Cause(call.ctx); cause != nil {
			call.sendError(sender, cause)
			return
		}
		if artifactErr != nil {
			sendArtifactError(sender, artifactErr)
			return
		}
		call.sendError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ProvideBrowserFilesResponse{})
}
