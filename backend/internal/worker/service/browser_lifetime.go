package service

import (
	"context"
	"database/sql"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var (
	errBrowserAccessRevoked = browserRefusal(codes.FailedPrecondition, errForeignBrowserTab+"; ask the user to bind it to you")
	errBrowserArchived      = browserRefusal(codes.FailedPrecondition, "browser tab belongs to an archived workspace")
	errBrowserClosed        = browserRefusal(codes.NotFound, "the browser tab is closed")
	errBrowserClosing       = browserRefusal(codes.FailedPrecondition, "the browser tab is closing")
)

// browserUse follows the authorization of a resolved call after it releases
// the tab lock. Binding changes can stop the former agent's use while an
// approval, a read, or a stream waits.
type browserUse struct {
	owner  userid.UserID
	actor  browser.Actor
	scope  leapmuxv1.Scope
	cancel context.CancelCauseFunc
}

// beginUse registers a call while it still holds the tab lock.
func (b *browserTabState) beginUse(ctx context.Context, owner userid.UserID, actor browser.Actor, tabID string, scope leapmuxv1.Scope) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	use := &browserUse{owner: owner, actor: actor, scope: scope, cancel: cancel}
	b.mu.Lock()
	if b.uses[tabID] == nil {
		b.uses[tabID] = make(map[*browserUse]struct{})
	}
	b.uses[tabID][use] = struct{}{}
	b.mu.Unlock()
	return ctx, func() {
		cancel(nil)
		b.mu.Lock()
		delete(b.uses[tabID], use)
		if len(b.uses[tabID]) == 0 {
			delete(b.uses, tabID)
		}
		b.mu.Unlock()
	}
}

// cancelUses invalidates calls while the caller holds the tab lock. A nil
// match invalidates every call of this user's tab.
func (b *browserTabState) cancelUses(owner userid.UserID, tabID string, reason error, match func(*browserUse) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for use := range b.uses[tabID] {
		if use.owner.MatchesUser(owner) && (match == nil || match(use)) {
			use.cancel(reason)
		}
	}
}

func sendBrowserCallError(sender channel.ResponseWriter, err error) {
	var refusal *browserStatus
	if errors.As(err, &refusal) {
		sendBrowserError(sender, refusal)
		return
	}
	sendBrowserSessionError(sender, err)
}

func (c *browserCall) sendError(sender channel.ResponseWriter, err error) {
	if cause := context.Cause(c.ctx); cause != nil {
		err = cause
	}
	sendBrowserCallError(sender, err)
}

func (c *browserCall) respond(sender channel.ResponseWriter, response proto.Message) {
	if cause := context.Cause(c.ctx); cause != nil {
		sendBrowserCallError(sender, cause)
		return
	}
	sendProtoResponse(sender, response)
}

// lockBrowserMutation excludes archive and retirement while a resolved call
// commits its write. A canceled creation refuses writes before retirement.
func (svc *Service) lockBrowserMutation(call *browserCall, sender channel.ResponseWriter) (func(), bool) {
	owner, ownerOK := userid.OwnerFilter(call.owner)
	if !ownerOK {
		call.sendError(sender, errCreationOwnerMissing)
		return nil, false
	}
	unlock := svc.browserTabs.lock(call.tabID)
	err := context.Cause(call.ctx)
	if err == nil {
		row, queryErr := svc.Queries.GetTabCreation(call.ctx, db.GetTabCreationParams{
			UserID: owner, WorkerID: svc.WorkerID, TabID: call.tabID,
		})
		switch {
		case queryErr == nil && (row.State == creationCancelRequested || row.State == creationCanceled):
			err = errBrowserClosing
		case queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows):
			err = queryErr
		}
	}
	if err != nil {
		unlock()
		call.sendError(sender, err)
		return nil, false
	}
	return unlock, true
}

// browserWatchSender suppresses all payloads after the caller loses access.
// A payload case may win the select over a ready cancellation, so every
// event needs this check even though the Watch loop also waits on Done.
type browserWatchSender struct {
	channel.ResponseWriter
	ctx context.Context
}

func (w browserWatchSender) SendStream(msg *leapmuxv1.InnerStreamMessage) error {
	if msg.GetEnd() {
		return w.ResponseWriter.SendStream(msg)
	}
	err := w.ctx.Err()
	if err == nil {
		if scoped, ok := w.ResponseWriter.(interface {
			SendStreamContext(context.Context, *leapmuxv1.InnerStreamMessage) error
		}); ok {
			err = scoped.SendStreamContext(w.ctx, msg)
		} else {
			err = w.ResponseWriter.SendStream(msg)
		}
	}
	if err != nil && w.ctx.Err() != nil {
		_ = w.ResponseWriter.SendStream(&leapmuxv1.InnerStreamMessage{End: true})
	}
	return err
}
