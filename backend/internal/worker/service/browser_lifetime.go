package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var (
	errBrowserArchived = browserRefusalWithReason(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, "browser tab belongs to an archived workspace")
	errBrowserClosed   = browserRefusal(codes.NotFound, "the browser tab is closed")
	errBrowserClosing  = browserRefusal(codes.FailedPrecondition, "the browser tab is closing")
)

const defaultBrowserWatchEndTimeout = 250 * time.Millisecond

// browserUse tracks a resolved call so closure, archive, or shutdown can cancel it.
type browserUse struct {
	owner           userid.UserID
	cancelOnArchive bool
	cancel          context.CancelCauseFunc
}

// beginUse registers a call while it still holds the tab lock.
func (b *browserTabState) beginUse(ctx context.Context, owner userid.UserID, tabID string, scope leapmuxv1.Scope, refuseArchivedRead bool) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	use := &browserUse{
		owner:           owner,
		cancelOnArchive: scope != leapmuxv1.Scope_SCOPE_BROWSER_READ || refuseArchivedRead,
		cancel:          cancel,
	}
	b.mu.Lock()
	if b.stopping {
		b.mu.Unlock()
		cancel(browser.ErrShutdown)
		return ctx, func() { cancel(nil) }
	}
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

// beginFastInputUse atomically validates the cached input metadata and
// registers a write use under browserTabState.mu, avoiding browserTabs.lock and
// SQLite queries on the interactive input hot path.
func (b *browserTabState) beginFastInputUse(ctx context.Context, owner userid.UserID, tabID string) (browserInputMeta, context.Context, func(), bool) {
	b.mu.Lock()
	if b.stopping || b.closing[tabID] > 0 {
		b.mu.Unlock()
		return browserInputMeta{}, nil, nil, false
	}
	meta, ok := b.inputMeta[tabID]
	if !ok || !meta.owner.MatchesUser(owner) {
		b.mu.Unlock()
		return browserInputMeta{}, nil, nil, false
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	use := &browserUse{
		owner:           owner,
		cancelOnArchive: true,
		cancel:          cancel,
	}
	if b.uses[tabID] == nil {
		b.uses[tabID] = make(map[*browserUse]struct{})
	}
	b.uses[tabID][use] = struct{}{}
	b.mu.Unlock()
	return meta, callCtx, func() {
		cancel(nil)
		b.mu.Lock()
		delete(b.uses[tabID], use)
		if len(b.uses[tabID]) == 0 {
			delete(b.uses, tabID)
		}
		b.mu.Unlock()
	}, true
}

func (b *browserTabState) stopUses() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopping = true
	clear(b.inputMeta)
	for _, uses := range b.uses {
		for use := range uses {
			use.cancel(browser.ErrShutdown)
		}
	}
}

// cancelUses invalidates calls while the caller holds the tab lock. A nil
// match invalidates every call of this user's tab.
func (b *browserTabState) cancelUses(owner userid.UserID, tabID string, reason error, match func(*browserUse) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.inputMeta, tabID)
	for use := range b.uses[tabID] {
		if use.owner.MatchesUser(owner) && (match == nil || match(use)) {
			use.cancel(reason)
		}
	}
}

func (c *browserCall) sendError(sender channel.ResponseWriter, err error) {
	if cause := context.Cause(c.ctx); cause != nil {
		err = cause
	}
	sendBrowserError(sender, err)
}

func (c *browserCall) respond(sender channel.ResponseWriter, response proto.Message) {
	if cause := context.Cause(c.ctx); cause != nil {
		sendBrowserError(sender, cause)
		return
	}
	sendProtoResponse(sender, response)
}

// lockBrowserMutationErr excludes archive and retirement while a resolved call
// commits a short non-blocking write that never acquires session.actionMu
// (such as SetBrowserControl or OpenCDPEndpoint).
func (svc *Service) lockBrowserMutationErr(call *browserCall) (func(), error) {
	unlock := svc.browserTabs.lock(call.tabID)
	err := context.Cause(call.ctx)
	if err == nil {
		err = svc.checkBrowserClosing(call.ctx, call.owner, call.tabID)
	}
	if err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// lockBrowserMutation excludes archive and retirement while a resolved call
// commits its write. A canceled creation refuses writes before retirement.
func (svc *Service) lockBrowserMutation(call *browserCall, sender channel.ResponseWriter) (func(), bool) {
	unlock, err := svc.lockBrowserMutationErr(call)
	if err != nil {
		call.sendError(sender, err)
		return nil, false
	}
	return unlock, true
}

// beginBrowserMutation validates that a resolved call is still live and not
// closing under browserTabs.lock, registers an in-flight mutation so tab close
// and archive wait before deleting files or suspending, and releases
// browserTabs.lock BEFORE the caller acquires session.actionMu or does disk I/O.
// This prevents browserTabs.lock -> actionMu deadlocks against SetBrowserControl,
// CloseTab, and Archive.
func (svc *Service) beginBrowserMutation(call *browserCall) (func(), error) {
	unlock, err := svc.lockBrowserMutationErr(call)
	if err != nil {
		return nil, err
	}
	endMutation := svc.browserTabs.beginMutation(call.tabID)
	unlock()
	return endMutation, nil
}

// browserCreationStatus checks whether a tab's creation is closing and whether
// it still has a pending creation record. The caller must hold the tab lock.
func (svc *Service) browserCreationStatus(ctx context.Context, owner userid.UserID, tabID string) (closing bool, pending bool, err error) {
	if svc.browserTabs.isClosing(tabID) {
		return true, true, nil
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return false, false, errCreationOwnerMissing
	}
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: ownerID, WorkerID: svc.WorkerID, TabID: tabID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if row.State == creationCancelRequested || row.State == creationCanceled {
		return true, true, nil
	}
	return false, row.State != creationCommitted, nil
}

// checkBrowserClosing requires the caller to hold the tab lock.
func (svc *Service) checkBrowserClosing(ctx context.Context, owner userid.UserID, tabID string) error {
	closing, _, err := svc.browserCreationStatus(ctx, owner, tabID)
	if err != nil {
		return err
	}
	if closing {
		return errBrowserClosing
	}
	return nil
}

// browserWatchSender suppresses all payloads after the caller loses access.
// A payload case may win the select over a ready cancellation, so every
// event needs this check even though the Watch loop also waits on Done.
type browserWatchSender struct {
	channel.ResponseWriter
	ctx        context.Context
	endTimeout time.Duration
}

func (w browserWatchSender) sendEnd(msg *leapmuxv1.InnerStreamMessage) error {
	if scoped, ok := w.ResponseWriter.(interface {
		SendStreamContext(context.Context, *leapmuxv1.InnerStreamMessage) error
	}); ok {
		timeout := w.endTimeout
		if timeout <= 0 {
			timeout = defaultBrowserWatchEndTimeout
		}
		base := w.ctx
		if base == nil || base.Err() != nil {
			base = context.Background()
		}
		endCtx, cancel := context.WithTimeout(base, timeout)
		defer cancel()
		return scoped.SendStreamContext(endCtx, msg)
	}
	return w.ResponseWriter.SendStream(msg)
}

func (w browserWatchSender) SendStream(msg *leapmuxv1.InnerStreamMessage) error {
	if msg.GetEnd() {
		return w.sendEnd(msg)
	}
	err := sendStreamWhileActive(w.ctx, w.ResponseWriter, msg)
	if err != nil && w.ctx.Err() != nil {
		_ = w.sendEnd(&leapmuxv1.InnerStreamMessage{End: true})
	}
	return err
}

func sendStreamWhileActive(ctx context.Context, writer channel.ResponseWriter, msg *leapmuxv1.InnerStreamMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if scoped, ok := writer.(interface {
		SendStreamContext(context.Context, *leapmuxv1.InnerStreamMessage) error
	}); ok {
		return scoped.SendStreamContext(ctx, msg)
	}
	return writer.SendStream(msg)
}
