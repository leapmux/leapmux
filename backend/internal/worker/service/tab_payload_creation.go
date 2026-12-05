package service

import (
	"context"
	"database/sql"
	"errors"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

// handleRegisterTabPayload is the RPC entry of RegisterTabPayload. It checks
// the request and the caller, stamps a BROWSER payload's owner, and hands the
// rest to registerTabPayloadCreation.
//
// Recovery after a restart calls registerTabPayloadCreation, never this
// entry: the stored request already holds the owner, and a recovered caller
// carries no SourceTabID, so the checks that depend on the transport would
// refuse a creation that they already admitted.
func (svc *Service) handleRegisterTabPayload(ctx context.Context, caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest, sender channel.ResponseWriter) {
	kind, err := tabPayloadType(r.GetPayload())
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if !callerReadsTabType(caller, kind) {
		sendPermissionDenied(sender, "scope required for this tab kind")
		return
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		if err := svc.authorizeBrowserPayload(caller, r.GetPayload()); err != nil {
			sendBrowserError(sender, err)
			return
		}
		r = withBrowserOwner(caller, r)
	}
	svc.registerTabPayloadCreation(ctx, caller, r, kind, sender)
}

// registerTabPayloadCreation runs a payload tab's creation from an admitted
// request: the RPC entry's, or the stored one that recovery resumes.
func (svc *Service) registerTabPayloadCreation(ctx context.Context, caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest, kind leapmuxv1.TabType, sender channel.ResponseWriter) {
	svc.coordinateCreation(ctx, caller, r, r.GetCreation(), kind, sender, func(op *creationOperation, writer channel.ResponseWriter) { svc.preparePayloadCreation(op, writer) })
}
func (svc *Service) preparePayloadCreation(op *creationOperation, sender channel.ResponseWriter) {
	if op.record == nil {
		request := op.request.(*leapmuxv1.RegisterTabPayloadRequest)
		stored := proto.CloneOf(request.GetPayload())
		if payload := stored.GetBrowser(); payload != nil {
			if !svc.BrowserEnabled {
				sendFailedPrecondition(sender, msgBrowsersDisabled)
				return
			}
			if svc.refuseAgentBrowsersOff(browserActor(op.caller), sender) {
				return
			}
			if bound := payload.GetBoundAgentId(); bound != "" {
				if err := svc.checkBrowserBinding(op.coordinator.ctx, "bound_agent_id", bound); err != nil {
					sendBrowserError(sender, err)
					return
				}
			}
			payload.Revision = 1
		}
		workingDir, err := resolveTabPayloadWorkingDir(stored)
		if err != nil {
			sendInvalidArgument(sender, err.Error())
			return
		}
		stored.WorkingDir = workingDir
		release, err := svc.worktreeLifecycle.admit(workingDir, tabPayloadLinkDir(stored))
		if err != nil {
			sendFailedPrecondition(sender, err.Error())
			return
		}
		err = svc.persistPayloadCreation(op, stored)
		release()
		if err != nil {
			var refusal *browserStatus
			switch {
			case errors.As(err, &refusal):
				sendBrowserError(sender, err)
			case errors.Is(err, ErrInvalidTabPayload):
				sendInvalidArgument(sender, err.Error())
			default:
				sendInternalError(sender, err.Error())
			}
			return
		}
		if svc.afterPayloadPersistenceFn != nil {
			svc.afterPayloadPersistenceFn(op.coordinator.ctx)
		}
	}
	publication, err := op.publish()
	if err != nil {
		sendCreationError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RegisterTabPayloadResponse{Publication: publication})
}

// persistPayloadCreation orders registration before cancellation can revoke the payload.
//
// The insert transaction checks that no other tab uses the profile. The
// profile lock excludes competing claims and deletion through the commit.
func (svc *Service) persistPayloadCreation(op *creationOperation, stored *leapmuxv1.TabPayload) error {
	blob, err := proto.Marshal(stored)
	if err != nil {
		return err
	}
	unlock := op.coordinator.lock(op.key())
	defer unlock()
	if stored.GetBrowser() != nil {
		defer svc.browserTabs.lock(op.key().tabID)()
	}
	profile := stored.GetBrowser().GetProfile()
	if profile != "" {
		svc.browserTabs.profileRegistration.Lock()
		defer svc.browserTabs.profileRegistration.Unlock()
	}
	err = op.persistLocked(&payloadCreationRuntime{}, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
		if profile != "" {
			inUse, err := browserProfileInUseIn(ctx, q, profile, op.key().owner, op.key().tabID)
			if err != nil {
				return err
			}
			if inUse {
				return profileInUseRefusal(profile)
			}
		}
		if err := q.InsertWorkerTabPayload(ctx, db.InsertWorkerTabPayloadParams{UserID: op.key().owner, TabID: op.key().tabID, TabType: int64(op.publication.GetTabType()), Payload: blob, WorkingDir: stored.WorkingDir}); err != nil {
			return err
		}
		svc.TabPayloads.linkTabToWorktreeUsing(ctx, q, op.key().owner, tabPayloadLinkDir(stored), op.publication.GetTabType(), op.key().tabID)
		return nil
	})
	if err != nil {
		if stored.GetBrowser() != nil && sqlitedb.IsUniqueConstraint(err) {
			return browserRefusal(codes.FailedPrecondition, "the browser tab ID is already in use on this Worker")
		}
		return err
	}
	svc.TabPayloads.publishRegistered(op.caller.UserID, op.key().tabID, stored)
	return nil
}
