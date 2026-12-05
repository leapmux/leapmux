package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// handleAnswerBrowserApproval resolves a waiting approval of a tab. It is a
// user's method (SCOPE_BROWSER_CONTROL), so the registrar refuses an agent
// before it runs.
func (svc *Service) handleAnswerBrowserApproval(ctx context.Context, caller channel.Caller, req *leapmuxv1.AnswerBrowserApprovalRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "answer an approval"}, sender)
	if !ok {
		return
	}
	defer call.release()
	if err := call.session.AnswerApproval(req.GetApprovalId(), req.GetDecision()); err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, &leapmuxv1.AnswerBrowserApprovalResponse{})
}
