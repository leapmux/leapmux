package copilot

import (
	"encoding/json"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Copilot's native control answers.
//
// AnswerControlRequest builds the neutral approve/reject envelope from the decision.
// This file turns one of those into the exact object the runtime's
// own remote procedure call takes, so the native vocabulary stays inside the provider
// and the browser states a decision rather than a wire value.
//
// Every decision word comes from a verified probe. CP-007 recorded what the installed
// runtime accepts, and it also recorded what it REFUSES: the completion value
// `approved` is in the schema and the permission processor rejects it, so
// `approve-once` is the word an approval sends. The four live in
// `contracts/copilot-protocol.json`, because the browser reads the same words back
// out of a saved answer to say what the reader decided.
const (
	copilotDecisionApproveOnce        = contracts.CopilotDecisionApproveOnce
	copilotDecisionApproveForSession  = contracts.CopilotDecisionApproveForSession
	copilotDecisionApproveForLocation = contracts.CopilotDecisionApproveForLocation
	copilotDecisionReject             = contracts.CopilotDecisionReject
)

// copilotLocationKeyField is the native field that identifies the project an
// approval applies to. Only the running agent can fill it, because only the runtime
// can resolve a working directory into its own key. See completeNativeControlAnswer.
const copilotLocationKeyField = "locationKey"

// The kinds of a promptRequest that LeapMux tells apart.
const (
	copilotPromptKindPath     = "path"
	copilotPromptKindCommands = "commands"
)

// copilotPermissionRequest is the part of a permission request that decides which
// session-wide approval rule an "allow for this session" answer may carry.
type copilotPermissionRequest struct {
	Kind string
	// Paths are the paths of a path question, and nil for any other request. Copilot asks it
	// before the question about the operation itself, when the operation reaches a path that the
	// session may not access yet. Both questions carry the same permissionRequest, and only the
	// promptRequest beside it tells them apart.
	Paths                   []string
	CanOfferSessionApproval bool
	ServerName              string
	ToolName                string
	CommandIdentifiers      []string
	HasInvalidCommand       bool
}

// readCopilotPermissionRequest extracts the approval-rule fields from the data of
// a permission.requested event tolerantly so prompt option availability and
// response resolution agree even when sibling fields are mistyped.
func readCopilotPermissionRequest(data map[string]json.RawMessage) copilotPermissionRequest {
	fields, _ := providerkit.RawObject(data["permissionRequest"])
	if fields == nil {
		return copilotPermissionRequest{}
	}
	req := copilotPermissionRequest{
		Kind:                    providerkit.ObjectString(fields, "kind"),
		CanOfferSessionApproval: providerkit.RawBool(fields["canOfferSessionApproval"]),
		ServerName:              providerkit.ObjectString(fields, "serverName"),
		ToolName:                providerkit.ObjectString(fields, "toolName"),
	}
	if commands, ok := providerkit.RawArray(fields["commands"]); ok {
		req.CommandIdentifiers = make([]string, 0, len(commands))
		for _, command := range commands {
			cmdFields, ok := providerkit.RawObject(command)
			identifier := providerkit.ObjectString(cmdFields, "identifier")
			if !ok || identifier == "" {
				req.HasInvalidCommand = true
				break
			}
			req.CommandIdentifiers = append(req.CommandIdentifiers, identifier)
		}
	}
	prompt, _ := providerkit.RawObject(data["promptRequest"])
	switch providerkit.ObjectString(prompt, "kind") {
	case copilotPromptKindPath:
		req.Paths = append([]string{}, providerkit.RawStrings(prompt["paths"])...)
	case copilotPromptKindCommands:
		// The permissionRequest can offer a session rule that the runtime refuses for this
		// command, as it does for a command that it identifies by an absolute path.
		if offered := providerkit.RawOptionalBool(prompt["canOfferSessionApproval"]); offered != nil {
			req.CanOfferSessionApproval = *offered
		}
	}
	return req
}

// copilotSessionApproval builds the approval rule for a session-wide allow.
//
// A bare `approve-for-session` did not retain the read approval in CP-007, so the
// rule is required rather than optional. A request whose rule this build cannot
// construct answers nil, and the caller then sends a single approval instead of
// claiming a scope the runtime would not apply.
//
// A path question takes no rule: see copilotNativeAnswer.
func copilotSessionApproval(request copilotPermissionRequest) map[string]any {
	if request.Paths != nil {
		return nil
	}
	switch request.Kind {
	case "read":
		return map[string]any{"kind": "read"}
	case "write":
		if !request.CanOfferSessionApproval {
			return nil
		}
		return map[string]any{"kind": "write"}
	case "shell":
		if !request.CanOfferSessionApproval || request.HasInvalidCommand || len(request.CommandIdentifiers) == 0 {
			return nil
		}
		return map[string]any{"kind": "commands", "commandIdentifiers": request.CommandIdentifiers}
	case "mcp":
		if request.ServerName == "" {
			return nil
		}
		return map[string]any{"kind": "mcp", "serverName": request.ServerName, "toolName": request.ToolName}
	default:
		return nil
	}
}

// copilotControlDecision is the answer that AnswerControlRequest built, as the neutral
// envelope carries it.
type copilotControlDecision struct {
	allow bool
	// message is the rejection reason, already normalized: the placeholder that a
	// bare deny carries collapses to empty, so an untyped refusal stays untyped.
	message string
	// scope states how long an approval lasts. Empty is a single approval.
	scope string
	// answer is the text of a question's answer (copilotQuestionAnswer), and
	// wasFreeform states whether the user typed it or selected one of the offered
	// choices.
	answer      string
	wasFreeform bool
}

// copilotNativeAnswer maps one neutral decision onto the native response value for
// the control kind that the stored request states.
//
// The second result is the reason the reader sees when this build cannot express
// the decision. A non-empty answer withholds the forward, which leaves the runtime
// waiting and the request answerable rather than sending it a value it would refuse.
func copilotNativeAnswer(eventType string, data json.RawMessage, decision copilotControlDecision) (any, string) {
	switch eventType {
	case contracts.CopilotEventSamplingRequested:
		decisionWord := contracts.CopilotSamplingDecisionDeny
		if decision.allow {
			decisionWord = contracts.CopilotSamplingDecisionAllow
		}
		return map[string]any{"decision": decisionWord}, ""
	case contracts.CopilotEventAutoModeSwitchRequested:
		if !decision.allow {
			return contracts.CopilotAutoModeSwitchResponseNo, ""
		}
		if decision.scope == contracts.CopilotApprovalScopeSession || decision.scope == contracts.CopilotApprovalScopeProject {
			return contracts.CopilotAutoModeSwitchResponseYesAlways, ""
		}
		return contracts.CopilotAutoModeSwitchResponseYes, ""
	case contracts.CopilotEventPermissionRequested:
		if !decision.allow {
			// The feedback rides the decision. An empty message stays empty rather
			// than becoming a sentence the user did not write.
			answer := map[string]any{"kind": copilotDecisionReject}
			if decision.message != "" {
				answer["feedback"] = decision.message
			}
			return answer, ""
		}
		scoped := decision.scope == contracts.CopilotApprovalScopeSession || decision.scope == contracts.CopilotApprovalScopeProject
		if !scoped {
			return map[string]any{"kind": copilotDecisionApproveOnce}, ""
		}
		dataFields, ok := providerkit.RawObject(data)
		if !ok {
			return nil, agent.RefusalUnreadableRequest
		}
		request := readCopilotPermissionRequest(dataFields)
		if request.Paths != nil && decision.scope == contracts.CopilotApprovalScopeSession {
			// The runtime remembers the paths of its own question, and it takes no rule for them.
			return map[string]any{"kind": copilotDecisionApproveForSession}, ""
		}
		approval := copilotSessionApproval(request)
		if approval == nil {
			return nil, agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, decision.scope+" scope")
		}
		if decision.scope == contracts.CopilotApprovalScopeSession {
			return map[string]any{"kind": copilotDecisionApproveForSession, "approval": approval}, ""
		}
		// The project key is absent here on purpose. This resolution is pure, and only
		// the runtime can turn a working directory into its own location key, so the
		// running agent fills the field before it sends the answer.
		return map[string]any{"kind": copilotDecisionApproveForLocation, "approval": approval}, ""

	case contracts.CopilotEventUserInputRequested:
		// A question has one native answer field, and no decline. A refusal is the
		// text the user typed instead of an answer, because an invented decline
		// would answer a question the user refused to answer. An explicit empty
		// answer stays empty: the runtime accepts it, and the user chose it.
		if decision.allow {
			return map[string]any{"answer": decision.answer, "wasFreeform": decision.wasFreeform}, ""
		}
		return map[string]any{"answer": decision.message, "wasFreeform": true}, ""

	case contracts.CopilotEventExitPlanModeRequested:
		if !decision.allow {
			answer := map[string]any{"approved": false}
			if decision.message != "" {
				answer["feedback"] = decision.message
			}
			return answer, ""
		}
		var request struct {
			RecommendedAction string `json:"recommendedAction"`
		}
		answer := map[string]any{"approved": true}
		if json.Unmarshal(data, &request) == nil && request.RecommendedAction != "" {
			answer["selectedAction"] = request.RecommendedAction
		}
		return answer, ""

	case contracts.CopilotEventElicitationRequested:
		// A refusal declines rather than submitting an empty form. An acceptance
		// carries the form's own content, which copilotElicitationAnswer reads.
		if !decision.allow {
			return map[string]any{"action": contracts.MCPElicitationActionDecline}, ""
		}
		return nil, agent.RefusalUnreadableAnswer

	default:
		return nil, agent.RefusalUnreadableRequest
	}
}

// copilotControlResponseContent rewrites one neutral control response into the
// envelope that Agent.SendRawInput forwards.
//
// The outer shape stays the shared one, so the request identity and the storage path
// are unchanged. Only the inner value becomes native.
func copilotControlResponseContent(requestID string, answer any) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   answer,
		},
	})
}

// copilotResolveControlAnswer translates the neutral answer for one stored
// request. It reports false when the stored request is not a Copilot control event,
// so the caller can leave the response alone.
func copilotResolveControlAnswer(ctx agent.ControlResponseContext) (agent.ControlResponseResolution, bool) {
	eventType, data, ok := copilotControlEvent(ctx.RequestPayload)
	if !ok {
		return agent.ControlResponseResolution{}, false
	}
	result := agent.DefaultControlResponseResolution(ctx)
	if eventType == contracts.CopilotEventElicitationRequested {
		if native, ok := copilotElicitationAnswer(ctx.ResponseContent, copilotElicitationMode(providerkit.RawFields(data))); ok {
			content, err := copilotControlResponseContent(ctx.RequestID, native)
			if err != nil {
				result.Refuse(agent.RefusalUnencodableReply)
				return result, true
			}
			result.Content = content
			return result, true
		}
	}
	_, behavior, message, decoded := agent.DecodeControlBehavior(ctx.ResponseContent)
	if !decoded || (behavior != contracts.ControlAnswerBehaviorAllow && behavior != contracts.ControlAnswerBehaviorDeny) {
		// Not a decision this build can read. Withholding leaves the runtime waiting
		// and the request answerable, which a frame it cannot parse would not.
		slog.Warn("Copilot control response carried no decision", "request_id", ctx.RequestID)
		result.Refuse(agent.RefusalNoDecision)
		return result, true
	}
	decision := copilotControlDecision{allow: behavior == contracts.ControlAnswerBehaviorAllow, message: message}
	copilotReadDecisionFields(ctx.ResponseContent, &decision)
	native, refusal := copilotNativeAnswer(eventType, data, decision)
	if refusal != "" {
		slog.Warn("Copilot cannot express this control decision", "event", eventType, "request_id", ctx.RequestID, "reason", refusal)
		result.Refuse(refusal)
		return result, true
	}
	content, err := copilotControlResponseContent(ctx.RequestID, native)
	if err != nil {
		result.Refuse(agent.RefusalUnencodableReply)
		return result, true
	}
	result.Content = content
	if eventType == contracts.CopilotEventExitPlanModeRequested {
		result.PlanModeControl = agent.PlanModeControlExit
	}
	return result, true
}

// copilotControlEvent reports the event type and data of a stored Copilot control request.
func copilotControlEvent(payload json.RawMessage) (string, json.RawMessage, bool) {
	var frame copilotSessionEventFrame
	if json.Unmarshal(payload, &frame) != nil || frame.Method != copilotMethodSessionEvent {
		return "", nil, false
	}
	if copilotControlSpecForRequest(frame.Params.Event.Type) == nil {
		return "", nil, false
	}
	return frame.Params.Event.Type, frame.Params.Event.Data, true
}

// copilotElicitationMode is the MCP mode of an elicitation.requested: its
// `mode`, or a form when it states none, as copilotElicitationPrompt reads it.
func copilotElicitationMode(fields map[string]json.RawMessage) string {
	if mode, ok := providerkit.RawString(fields["mode"]); ok {
		return mode
	}
	return contracts.MCPElicitationModeForm
}

// copilotElicitationAnswer reads the elicitation answer, which is already
// the native shape: an action, and for the accept of a form the content
// that the form produced. An accept in any other mode, such as a URL that
// the user visited, carries no content, as MCP defines it.
func copilotElicitationAnswer(content []byte, mode string) (any, bool) {
	var envelope struct {
		Response struct {
			Response struct {
				Action  string          `json:"action"`
				Content json.RawMessage `json:"content"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(content, &envelope) != nil {
		return nil, false
	}
	answer := envelope.Response.Response
	switch answer.Action {
	case contracts.MCPElicitationActionAccept:
		if mode != contracts.MCPElicitationModeForm {
			if len(answer.Content) != 0 {
				return nil, false
			}
			return map[string]any{"action": answer.Action}, true
		}
		if len(answer.Content) == 0 {
			return nil, false
		}
		return map[string]any{"action": answer.Action, "content": answer.Content}, true
	case contracts.MCPElicitationActionDecline, contracts.MCPElicitationActionCancel:
		return map[string]any{"action": answer.Action}, true
	default:
		return nil, false
	}
}

// copilotReadDecisionFields reads the fields that AnswerControlRequest adds beside the
// neutral behavior: the approval scope, and a question's own answer.
//
// Every field is optional, so an answer that states none leaves the decision as its
// behavior alone.
func copilotReadDecisionFields(content []byte, decision *copilotControlDecision) {
	var envelope struct {
		Response struct {
			Response struct {
				Scope       string `json:"scope"`
				Answer      string `json:"answer"`
				WasFreeform bool   `json:"wasFreeform"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(content, &envelope) != nil {
		return
	}
	decision.scope = envelope.Response.Response.Scope
	decision.answer = envelope.Response.Response.Answer
	decision.wasFreeform = envelope.Response.Response.WasFreeform
}
