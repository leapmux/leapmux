package grok

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/internal/util/optionmap"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// grokProvider is the wire-format plugin for Grok Build. It is an ACP provider,
// and it adds what only Grok knows: where its session store lives, and the
// replies of Grok's own dialogs.
//
// AnswerControlRequest answers each dialog in a shared shape: a plan approval
// with the neutral allow and deny envelope, an MCP form with the neutral
// elicitation envelope, and folder trust with the selected option of a
// permission reply. This type rewrites each into the reply that Grok reads. A
// question and a tool permission need no rewrite: AnswerControlRequest already
// builds Grok's own reply.
type grokProvider struct {
	acp.Provider
	// locator overrides the launch locator of the process that lists the
	// stored sessions. Nil on the registration instance; a test states a
	// controlled peer here.
	locator *launch.Locator
}

// Classify identifies a native retrying frame as the API-retry notification.
// The worker stores the frame byte for byte, so the classification reads the
// whole line.
func (grokProvider) Classify(content json.RawMessage) agent.NotificationClassification {
	var line struct {
		Method string `json:"method"`
		Params struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Type          string `json:"type"`
			} `json:"update"`
		} `json:"params"`
	}
	if json.Unmarshal(content, &line) != nil || line.Method != contracts.GrokMethodSessionNotification {
		return agent.NotificationClassification{}
	}
	switch line.Params.Update.SessionUpdate {
	case contracts.GrokNotificationRetryState:
		if line.Params.Update.Type == "retrying" {
			return agent.APIRetryNotification()
		}
	case contracts.GrokNotificationAutoCompactCompleted:
		return agent.CompactionBoundaryNotification()
	case contracts.GrokNotificationAutoCompactFailed,
		contracts.GrokNotificationAutoCompactCancelled:
		return agent.IncompleteCompactionBoundaryNotification()
	}
	return agent.NotificationClassification{}
}

// ListStoredSessions lists Grok's own sessions through its session/list; see
// sessions.go.
func (p grokProvider) ListStoredSessions(ctx context.Context, q agent.StoredSessionQuery) ([]agent.StoredSession, error) {
	return grokStoredSessions(ctx, q, p.locator)
}

// PlanModePermissionMode gives Grok's own two modes. An approved plan leaves
// plan mode for the default mode, which Grok then reports itself.
func (grokProvider) PlanModePermissionMode(kind agent.PlanModeControlKind) string {
	switch kind {
	case agent.PlanModeControlEnter:
		return contracts.GrokModePlan
	case agent.PlanModeControlExit:
		return contracts.GrokModeDefault
	default:
		return ""
	}
}

// ResolveControlResponse rewrites the answer of one of Grok's own dialogs, and
// forwards every other answer through the shared ACP resolution.
func (p grokProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	var request struct {
		Method string `json:"method"`
	}
	if len(ctx.RequestPayload) == 0 || json.Unmarshal(ctx.RequestPayload, &request) != nil {
		return p.Provider.ResolveControlResponse(ctx)
	}
	switch request.Method {
	case contracts.GrokMethodExitPlanMode:
		return resolveGrokPlanApproval(ctx)
	case contracts.GrokMethodMcpElicit:
		return resolveGrokElicitation(ctx)
	case contracts.GrokMethodFolderTrust:
		return resolveGrokFolderTrust(ctx)
	default:
		return p.Provider.ResolveControlResponse(ctx)
	}
}

// grokReply wraps one result as the JSON-RPC reply to the stored request.
func grokReply(ctx agent.ControlResponseContext, result any) ([]byte, bool) {
	id, _, ok := agent.ExtractJSONRPCID(ctx.RequestPayload)
	if !ok {
		return nil, false
	}
	content, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: result})
	if err != nil {
		return nil, false
	}
	return content, true
}

// withheld is the resolution of an answer that Grok could not read. The service
// refuses it with the reason and keeps the request open for another answer.
func withheld(ctx agent.ControlResponseContext, reason string) agent.ControlResponseResolution {
	result := agent.DefaultControlResponseResolution(ctx)
	result.Refuse(reason)
	return result
}

// decisionFor reads the neutral allow and deny envelope, and checks that the
// stored request has the id that the reply needs. refusal states why the
// answer stands unread, for the reader.
func decisionFor(ctx agent.ControlResponseContext) (behavior, message, refusal string) {
	_, behavior, message, ok := agent.DecodeControlBehavior(ctx.ResponseContent)
	if !ok {
		return "", "", agent.RefusalNoDecision
	}
	if _, _, found := agent.ExtractJSONRPCID(ctx.RequestPayload); !found {
		return "", "", agent.RefusalUnreadableRequest
	}
	return behavior, message, ""
}

// resolveGrokPlanApproval answers a plan approval.
//
//   - Approve: `approved`. Grok leaves plan mode and implements the plan.
//   - Reject: `cancelled`, with the reason as `feedback` when the reader typed
//     one. Grok stays in plan mode and revises the plan, and its turn goes on.
//
// Grok's third answer, `abandoned`, leaves plan mode without implementing. The
// shared approval has no such button: a reader who wants it rejects the plan and
// changes the mode.
func resolveGrokPlanApproval(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	behavior, message, refusal := decisionFor(ctx)
	if refusal != "" {
		return withheld(ctx, refusal)
	}
	result := agent.DefaultControlResponseResolution(ctx)
	reply := map[string]any{}
	switch behavior {
	case contracts.ControlAnswerBehaviorAllow:
		reply[contracts.GrokReplyFieldOutcome] = contracts.GrokPlanOutcomeApproved
		result.PlanModeControl = agent.PlanModeControlExit
	case contracts.ControlAnswerBehaviorDeny:
		reply[contracts.GrokReplyFieldOutcome] = contracts.GrokPlanOutcomeCancelled
		if message != "" {
			reply[contracts.GrokReplyFieldFeedback] = message
		}
	default:
		return withheld(ctx, agent.RefusalNoDecision)
	}
	content, ok := grokReply(ctx, reply)
	if !ok {
		return withheld(ctx, agent.RefusalUnencodableReply)
	}
	result.Content = content
	return result
}

// resolveGrokElicitation answers an MCP form or URL. Grok reads MCP's answer
// under `outcome` rather than MCP's own `action`, so the shared MCP resolution
// builds the reply and this renames the one field.
func resolveGrokElicitation(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	result, _ := providerkit.ResolveMCPElicitationResponse(ctx, contracts.GrokMethodMcpElicit, nil)
	if result.Withhold {
		return result
	}
	var reply struct {
		JSONRPC string                     `json:"jsonrpc"`
		ID      json.RawMessage            `json:"id"`
		Result  map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(result.Content, &reply); err != nil || reply.Result == nil {
		slog.Warn("grok elicitation reply unreadable", "error", err)
		return withheld(ctx, agent.RefusalUnencodableReply)
	}
	action, found := reply.Result["action"]
	if !found {
		return withheld(ctx, agent.RefusalUnencodableReply)
	}
	delete(reply.Result, "action")
	reply.Result[contracts.GrokReplyFieldOutcome] = action
	content, err := json.Marshal(reply)
	if err != nil {
		return withheld(ctx, agent.RefusalUnencodableReply)
	}
	result.Content = content
	return result
}

// resolveGrokFolderTrust answers the question whether the repository's own
// configuration may load. ReadControlRequest states it as a permission with
// two options, and AnswerControlRequest selects the id of the one the reader
// chose. Those ids are Grok's own two reply words.
//
// Grok reads any word but `trust` as a rejection. It keeps a rejection for the
// rest of the process and asks about that repository no more, and it stores
// only a grant for the workspace. So an answer this cannot read is withheld,
// never sent as reject.
func resolveGrokFolderTrust(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	if _, _, found := agent.ExtractJSONRPCID(ctx.RequestPayload); !found {
		return withheld(ctx, agent.RefusalUnreadableRequest)
	}
	outcome, ok := grokFolderTrustOutcome(ctx.ResponseContent)
	if !ok {
		return withheld(ctx, agent.RefusalUnreadableAnswer)
	}
	content, ok := grokReply(ctx, map[string]string{contracts.GrokReplyFieldOutcome: outcome})
	if !ok {
		return withheld(ctx, agent.RefusalUnencodableReply)
	}
	result := agent.DefaultControlResponseResolution(ctx)
	result.Content = content
	return result
}

// grokFolderTrustOutcome reads the reader's choice from the permission reply
// content: the option that it selects, when the option is one of Grok's two
// words.
func grokFolderTrustOutcome(content []byte) (string, bool) {
	var reply struct {
		Result struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		} `json:"result"`
	}
	if json.Unmarshal(content, &reply) != nil || reply.Result.Outcome.Outcome != contracts.ACPPermissionOutcomeSelected {
		return "", false
	}
	switch reply.Result.Outcome.OptionID {
	case contracts.GrokTrustOutcomeTrust, contracts.GrokTrustOutcomeReject:
		return reply.Result.Outcome.OptionID, true
	default:
		return "", false
	}
}

// ChildCapabilities permits text input and interruption from a subagent tab.
// See SteerChildInput and InterruptChild in subagent.go.
func (grokProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}
}

func (grokProvider) SupportsFork() bool { return true }
