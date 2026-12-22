package devin

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// In the Plan mode, Devin writes its plan to one file, `~/.devin/plans/plan-<id>.md`, and it then
// asks to leave the mode. The request states no plan. Devin reports the path of the file in each
// session reply, and it gives the model the file as it is on disk when the user approves. The model can
// also state a summary of the plan in the call itself, which stands in for a file that it never wrote.

// devinExitPlanTool asks to leave the Plan mode.
const devinExitPlanTool = "exit_plan_mode"

// devinPlan is what one call to leave the Plan mode states about its plan.
type devinPlan struct {
	path    string
	summary string
}

// text returns the plan: the file, or else the summary of the model. Devin states no path when the model wrote no file.
func (p devinPlan) text() (string, error) {
	plan, err := providerkit.ReadPlanFile(p.path)
	if strings.TrimSpace(plan) == "" && strings.TrimSpace(p.summary) != "" {
		return p.summary, nil
	}
	return plan, err
}

// planExitState holds the mode that the user chose for the implementation of an approved plan. Guarded by Agent.stateMu.
//
// The approval itself offers only the Code mode and the Bypass mode, and Devin selects that mode after the answer. Any other
// mode must wait for this change, or the change replaces it.
type planExitState struct {
	// waiting records that the Plan mode did not end since the last request for an approval.
	waiting bool
	// mode is the mode to select when the Plan mode ends, or "".
	mode string
	// settled reports the outcome of mode (agent.PlanExitModeDeferrer). It is nil without a mode.
	settled func(refusal error)
}

// errDevinPlanModeKept settles an approved plan whose turn ended before Devin left the Plan mode.
var errDevinPlanModeKept = errors.New("the turn ended before Devin left the Plan mode")

// endTurn settles an approved plan whose turn ends in the Plan mode: that turn implements no plan. The caller holds
// Agent.stateMu.
func (s *planExitState) endTurn() {
	if s.settled != nil {
		go s.settled(errDevinPlanModeKept)
	}
	*s = planExitState{}
}

// observeControlRequest reads each control request right before its publication
// (Hooks.ControlRequestObserver). A plan approval shows the plan above itself, and LeapMux keeps
// the plan for its title and for an implementation in a fresh context. The request states no plan, so the result does.
func (a *Agent) observeControlRequest(_ string, line *providerkit.ParsedLine) string {
	if !isDevinPlanApproval(line.Raw) {
		return ""
	}
	toolCallID := providerkit.StringField(providerkit.RawFields(line.Params)["toolCall"], contracts.ACPSupplementIdentityToolCallID)
	a.stateMu.Lock()
	a.planExit = planExitState{waiting: true}
	stated := a.calls.plans[toolCallID]
	delete(a.calls.plans, toolCallID)
	a.stateMu.Unlock()
	plan, err := stated.text()
	if err != nil {
		slog.Warn("devin plan file not readable", "agent_id", a.AgentID(), "error", err)
		return ""
	}
	if strings.TrimSpace(plan) == "" {
		return ""
	}
	providerkit.SavePlan(a.Sink(), plan)
	raw, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindPlan, plan, agent.MessageCompletionComplete)
	if err == nil {
		err = a.Sink().PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}, agent.SpanInfo{})
	}
	if agent.OutputFailed(err) {
		slog.Error("devin persist plan", "agent_id", a.AgentID(), "error", err)
	}
	return plan
}

// DeferPlanExitMode selects the mode that the user chose with the approval of a plan (agent.PlanExitModeDeferrer). The
// Worker calls it after the answer, so Devin can have left the Plan mode before.
func (a *Agent) DeferPlanExitMode(mode string, settled func(refusal error)) {
	if mode == "" || mode == contracts.DevinModePlan {
		return
	}
	a.stateMu.Lock()
	waiting := a.planExit.waiting
	if waiting {
		a.planExit.mode, a.planExit.settled = mode, settled
	}
	a.stateMu.Unlock()
	if !waiting {
		go a.settlePlanExit(mode, settled)
	}
}

// observeMode reads a mode that Devin reports. The first one behind an approval ends the Plan mode.
func (a *Agent) observeMode(raw json.RawMessage) {
	var update struct {
		CurrentModeID string `json:"currentModeId"`
	}
	if json.Unmarshal(raw, &update) != nil || update.CurrentModeID == "" || update.CurrentModeID == contracts.DevinModePlan {
		return
	}
	a.stateMu.Lock()
	exit := a.planExit
	a.planExit = planExitState{}
	a.stateMu.Unlock()
	if exit.mode != "" {
		// The base records the reported mode after this handler. A write that overlaps it would lose its reply.
		a.AfterSessionUpdate(func() { a.settlePlanExit(exit.mode, exit.settled) })
	}
}

// settlePlanExit brings the session into the mode of an approved plan, and reports the outcome. It waits for the reply
// of Devin, so the reader must not run it. The base sends nothing when Devin already runs the mode.
func (a *Agent) settlePlanExit(mode string, settled func(refusal error)) {
	wanted := optionmap.Map{agent.OptionIDPermissionMode: mode}
	var refusal error
	if len(a.Base.UpdateSettings(wanted).UnconfirmedOptions(wanted)) > 0 {
		refusal = errors.New("the reply of Devin did not confirm the mode")
	}
	if !a.IsStopped() {
		settled(refusal)
	}
}

// rememberPlan records the plan that a call to leave the Plan mode states. Devin announces the call twice, and only the
// second frame states the plan file. The second frame replaces what the first one stated.
func (a *Agent) rememberPlan(update devinToolUpdate) {
	if providerkit.ObjectString(update.Meta, contracts.DevinMetaInferenceToolName) != devinExitPlanTool {
		return
	}
	path, summary := providerkit.ObjectString(update.Meta, devinMetaPlanFilePath), providerkit.StringField(update.RawInput, "plan")
	if path == "" && summary == "" {
		return
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.calls.plans == nil {
		a.calls.plans = make(map[string]devinPlan)
	}
	a.calls.plans[update.ToolCallID] = devinPlan{path: path, summary: summary}
}

// resolveDevinPlanApproval answers a plan approval. Devin offers the Code mode and the Bypass mode
// for the implementation. The service applies any other mode that the reader chose after the answer.
func resolveDevinPlanApproval(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	return acp.ResolvePlanPermission(ctx, acp.PlanPermissionResolver{
		AllowOption: func(ctx agent.ControlResponseContext) string {
			if ctx.PlanApproval.GetPermissionMode() == contracts.DevinModeBypass {
				return devinPlanBypass
			}
			return devinPlanAcceptEdits
		},
		DenyOption: devinRejectOnce,
		ValidateOption: func(ctx agent.ControlResponseContext, optionID string, result *agent.ControlResponseResolution) bool {
			for _, option := range acp.PermissionOptions(ctx.RequestPayload) {
				if option.GetOptionId() == optionID {
					return true
				}
			}
			result.Refuse(agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, optionID))
			return false
		},
	})
}
