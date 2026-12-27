package service

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// controlResponseQueueID keeps application effects idempotent across response retries.
func controlResponseQueueID(agentID string, plan controlResponsePlan) string {
	queuesInput := plan.resolution.FollowUp.Text != "" || plan.exitPlanClearingContext() || plan.planRefusalFeedback() != "" ||
		plan.isPlanPrompt() && plan.behavior() == contracts.ControlAnswerBehaviorAllow
	if !queuesInput {
		return ""
	}
	key, _ := json.Marshal([]string{agentID, plan.requestMeta.RequestID, plan.requestMeta.ClaimToken})
	digest := sha256.Sum256(key)
	return "control-" + base64.RawURLEncoding.EncodeToString(digest[:])
}

func (svc *Service) executeControlResponse(agentID string, currentAgent db.Agent, plan controlResponsePlan) error {
	// A skip of a question that LeapMux owns sends nothing, so the session does
	// not matter: the user chose not to answer, and Codex keeps no pending
	// question state.
	if plan.resolution.LeapMuxOwned && plan.resolution.FollowUp == (agent.ControlFollowUp{}) && !plan.isPlanPrompt() {
		return nil
	}
	// A virtual child has no process of its own. Its root provider owns every
	// native child session, so the answer must use the root's process route.
	ownerID, err := svc.Queries.GetRootAgentID(bgCtx(), agentID)
	if err != nil {
		return fmt.Errorf("resolve the root provider process for a control response: %w", err)
	}
	// Lock the recipient before the child. Keep both session validation and
	// approval effects inside the recipient's lifecycle operation.
	unlockOwner := svc.Agents.LockAgent(ownerID)
	defer unlockOwner()
	if ownerID != agentID {
		unlockChild := svc.Agents.LockAgent(agentID)
		defer unlockChild()
	}
	latest, err := svc.Queries.GetAgentByID(bgCtx(), agentID)
	if err != nil {
		return fmt.Errorf("read the provider session before sending a control response: %w", err)
	}
	if latest.AgentSessionID != plan.requestMeta.AgentSessionID || latest.AgentProvider != currentAgent.AgentProvider {
		return errors.New("the control request belongs to a different provider session")
	}
	owner := latest
	currentOwnerID, err := svc.Queries.GetRootAgentID(bgCtx(), agentID)
	if err != nil {
		return fmt.Errorf("recheck the provider process for a control response: %w", err)
	}
	if currentOwnerID != ownerID {
		return errors.New("the control request belongs to a different provider process")
	}
	if ownerID != agentID {
		owner, err = svc.Queries.GetAgentByID(bgCtx(), ownerID)
		if err != nil {
			return fmt.Errorf("read the recipient provider before sending a control response: %w", err)
		}
		if owner.AgentProvider != latest.AgentProvider {
			return errors.New("the control request belongs to a different provider process")
		}
	}
	pending, found, err := svc.Output.LookupControlRequest(bgCtx(), agentID, plan.requestMeta.RequestID)
	if err != nil {
		return fmt.Errorf("recheck the pending control request before delivery: %w", err)
	}
	if !found {
		return agent.ErrControlRequestNotPending
	}
	if pending.ClaimToken != plan.requestMeta.ClaimToken || !bytes.Equal(pending.Payload, plan.requestMeta.Payload) || pending.Plan != plan.requestMeta.Plan {
		return agent.ErrControlInstanceReplaced
	}
	if pending.AgentSessionID != plan.requestMeta.AgentSessionID {
		return agent.ErrControlRequestNotPending
	}
	if mode := plan.settings.GetPermissionMode(); mode != "" {
		group := optionids.GroupByID(svc.optionGroupsForAgent(&latest), agent.OptionIDPermissionMode)
		if len(group.GetOptions()) == 0 || !optionValueInGroup(group, mode) {
			return errors.New("the selected permission mode is unavailable for this provider session")
		}
	}
	if plan.isPlanPrompt() {
		return svc.executePlanPromptResponse(agentID, latest, plan)
	}
	provider := svc.Agents.Registry().Plugin(latest.AgentProvider)
	if plan.exitPlanClearingContext() {
		message, err := svc.freshContextPlanMessage(agentID, plan.requestMeta.Plan)
		if err != nil {
			return err
		}
		// The queue carries the mode to the fresh session. The session that wrote the plan
		// keeps its own until then, so the stored settings stay as they are.
		return svc.enqueuePlanExecution(agentID, message, svc.planExitMode(agentID, provider, plan), controlResponseQueueID(agentID, plan))
	}
	// A question that LeapMux owns has no provider request waiting for an answer.
	// Its follow-up input carries the answer at dispatch.
	if plan.resolution.LeapMuxOwned {
		return nil
	}
	// The process of the owner serves a child too, so the owner takes the options.
	// An error here keeps the approval back, and the user can answer the plan again.
	if plan.optionsPrecedeExit(provider) {
		// The process can end after the lookup above. applyPlanOptionsLocked would then
		// store the options for the next launch, although the approval reaches nobody.
		if !svc.Agents.HasAgent(ownerID) {
			return fmt.Errorf("%w: %s", agent.ErrAgentNotFound, ownerID)
		}
		if _, err := svc.applyPlanOptionsLocked(owner, provider.PlanApprovalOptions(svc.planExitMode(ownerID, provider, plan))); err != nil {
			return planStillWaits(err)
		}
	}
	// processControlAnswer refuses a withheld resolution before it calls this
	// function, so every plan that arrives here forwards its content. The
	// check above leaves a window before the provider writes: the provider can
	// replace the request under the same ID in it. So the answer states the
	// instance that it answers, and the provider refuses it when that instance
	// is no longer current (agent.RawInput.ControlInstanceID).
	return svc.sendControlResponseFn(ownerID, agent.RawInput{Data: plan.resolution.Content, ControlInstanceID: plan.requestMeta.ClaimToken})
}

func (svc *Service) executePlanPromptResponse(agentID string, currentAgent db.Agent, plan controlResponsePlan) error {
	inputID := controlResponseQueueID(agentID, plan)
	if plan.behavior() == contracts.ControlAnswerBehaviorDeny {
		if feedback := plan.planRefusalFeedback(); feedback != "" {
			_, err := svc.InputQueue.Enqueue(bgCtx(), inputqueue.NewItem{
				ID: inputID, AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK, Text: feedback,
			})
			return err
		}
		return nil
	}
	var freshContextMessage string
	if plan.settings.GetClearContext() {
		// Build the message before the settings change, so a refused approval changes nothing.
		var err error
		if freshContextMessage, err = svc.freshContextPlanMessage(agentID, plan.requestMeta.Plan); err != nil {
			return err
		}
	}
	provider := svc.Agents.Registry().Plugin(currentAgent.AgentProvider)
	options := provider.PlanApprovalOptions(plan.settings.GetPermissionMode())
	updatedAgent, err := svc.applyPlanOptionsLocked(currentAgent, options)
	if err != nil {
		return planStillWaits(err)
	}
	if plan.settings.GetClearContext() {
		mode := loadOptions(svc.Agents.Registry(), updatedAgent.Options, updatedAgent.AgentProvider)[agent.OptionIDPermissionMode]
		mode = cmp.Or(mode, provider.PlanModePermissionMode(agent.PlanModeControlPrompt))
		return svc.enqueuePlanExecution(agentID, freshContextMessage, mode, inputID)
	}
	_, err = svc.InputQueue.Enqueue(bgCtx(), inputqueue.NewItem{
		ID: inputID, AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION, Text: planExecutionPromptText,
	})
	return err
}

// answersARetiredInstance reports that this answer identifies a request instance the
// worker no longer holds, because the stored claim token differs from the one the
// client sent.
//
// Its caller refuses the answer in SILENCE. See the gate in processControlAnswer
// for why that is the correct outcome rather than an error.
func (meta controlResponseRequestMetadata) answersARetiredInstance(claimToken string) bool {
	return meta.ClaimToken != claimToken
}
