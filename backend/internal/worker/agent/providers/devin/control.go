package devin

import (
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinRequestToolCall returns the tool call that a request is about: the call of a permission, or the call that asks
// the questions of a form.
func devinRequestToolCall(line *providerkit.ParsedLine) string {
	params := providerkit.RawFields(line.Params)
	if toolCallID := providerkit.StringField(params["toolCall"], contracts.ACPSupplementIdentityToolCallID); toolCallID != "" {
		return toolCallID
	}
	return providerkit.StringField(params["_meta"], devinMetaToolCallID)
}

// devinControlRequestSpanID attributes a question to its tool call (Hooks.ControlRequestSpanID). The base does the same
// for a permission.
func devinControlRequestSpanID(line *providerkit.ParsedLine) string {
	if line.Method != contracts.MCPElicitationMethodACP {
		return ""
	}
	return devinRequestToolCall(line)
}

// controlOwner finds the agent that a request belongs to (Hooks.ControlOwner). Devin states the session of the main agent
// in every request, and the call of a subagent is in the transcript of that subagent. Its tab shows the request, because
// only there does the row of the call state what the request is about.
func (a *Agent) controlOwner(_ string, line *providerkit.ParsedLine, _ bool) (acp.ControlOwnerResolution, error) {
	toolCallID := devinRequestToolCall(line)
	if toolCallID == "" || a.HasOpenRootTool(toolCallID) {
		return acp.ControlOwnerResolution{}, nil
	}
	a.stateMu.Lock()
	agentIDs := make([]string, 0, len(a.children.running))
	for agentID := range a.children.running {
		agentIDs = append(agentIDs, agentID)
	}
	a.stateMu.Unlock()
	for _, agentID := range agentIDs {
		if owner, open := a.OpenToolSink(agentID, toolCallID); open {
			return acp.ControlOwnerResolution{SessionID: agentID, Sink: owner}, nil
		}
	}
	return acp.ControlOwnerResolution{}, nil
}

// devinPermissionAllowsBypass reports whether the Bypass preset answers a request (Hooks.PermissionAllowsBypass). It never
// answers a plan approval, which is a decision of the user in every mode.
func devinPermissionAllowsBypass(line *providerkit.ParsedLine) bool {
	return !isDevinPlanApproval(json.RawMessage(line.Raw))
}
