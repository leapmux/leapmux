package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// The agent policy of this Worker's browsers (browser.PolicyStore): OFF
// refuses every agent's browser call and BROWSER payload, ASK makes an
// agent's first call in a session wait for the user's OPEN approval, and ON
// lets agents work.

func registerBrowserPolicyHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerSystemServiceGetWorkerBrowserPolicyProcedure, dispatchPlain, svc.handleGetWorkerBrowserPolicy)
	// The update requires SCOPE_BROWSER_CONTROL, which no agent holds, so an
	// agent cannot lift its own restriction.
	registerOwnerGuarded(o, leapmuxv1connect.WorkerSystemServiceUpdateWorkerBrowserPolicyProcedure, dispatchTracked, svc.handleUpdateWorkerBrowserPolicy)
}

func (svc *Service) handleGetWorkerBrowserPolicy(_ context.Context, _ channel.Caller, _ *leapmuxv1.GetWorkerBrowserPolicyRequest, sender channel.ResponseWriter) {
	sendProtoResponse(sender, &leapmuxv1.GetWorkerBrowserPolicyResponse{AgentPolicy: svc.browserPolicy.Get()})
}

// handleUpdateWorkerBrowserPolicy writes the policy. It applies to the next
// call: a call that already waits for an approval keeps waiting. OFF also
// closes every raw CDP endpoint and its clients before it answers, because a
// raw client acts outside the calls that the policy refuses.
func (svc *Service) handleUpdateWorkerBrowserPolicy(_ context.Context, _ channel.Caller, req *leapmuxv1.UpdateWorkerBrowserPolicyRequest, sender channel.ResponseWriter) {
	if err := svc.browserPolicy.Set(req.GetAgentPolicy()); err != nil {
		sendBrowserSessionError(sender, err)
		return
	}
	policy := svc.browserPolicy.Get()
	if policy == leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF && svc.Browsers != nil {
		svc.Browsers.CloseCDPEndpoints(browser.MsgAgentBrowsersOff)
	}
	sendProtoResponse(sender, &leapmuxv1.UpdateWorkerBrowserPolicyResponse{AgentPolicy: policy})
}

// agentBrowsersOff reports whether the policy OFF refuses actor: an agent,
// while the user turned off browser use for agents. A user always passes.
func (svc *Service) agentBrowsersOff(actor browser.Actor) bool {
	return !actor.User && svc.browserPolicy.Get() == leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF
}

// refuseAgentBrowsersOff answers an agent's call under the policy OFF, and
// reports whether it answered.
func (svc *Service) refuseAgentBrowsersOff(actor browser.Actor, sender channel.ResponseWriter) bool {
	if !svc.agentBrowsersOff(actor) {
		return false
	}
	sendFailedPrecondition(sender, browser.MsgAgentBrowsersOff)
	return true
}
