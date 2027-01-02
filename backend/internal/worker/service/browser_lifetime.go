package service

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

var (
	errBrowserArchived = browserRefusalWithReason(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, "browser tab belongs to an archived workspace")
	errBrowserClosed   = browserRefusal(codes.NotFound, "the browser tab is closed")
	errBrowserClosing  = browserRefusal(codes.FailedPrecondition, "the browser tab is closing")
)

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

// checkBrowserClosing requires the caller to hold the tab lock.
func (svc *Service) checkBrowserClosing(ctx context.Context, owner userid.UserID, tabID string) error {
	closing, _, err := svc.tabCreationStatus(ctx, &svc.browserTabs.tabLifetime, owner, tabID)
	if err != nil {
		return err
	}
	if closing {
		return errBrowserClosing
	}
	return nil
}
