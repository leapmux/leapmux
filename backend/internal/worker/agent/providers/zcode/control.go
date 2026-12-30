package zcode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/jsonfield"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ZCode's control requests: a permission prompt, a plan approval, a question.
//
// Each request arrives on the event pipe and blocks the turn until an answer arrives.
// Bypass answers ordinary tool permissions with the offered one-time response.
// Questions and plan approvals remain manual.
//
// The stored payload is a HYBRID: ZCode's own params verbatim, plus the
// Claude-shaped `{request:{tool_name, tool_use_id, input}}` header. The header is
// what the SHARED readers read -- the service resolves the tool name from it
// (agent.ControlToolName), and the question answer keeps its input with the
// answers beside it (providerkit.AskUserQuestionAnswers) -- so ZCode reuses those
// readers instead of duplicating them.

// zcodeControlPlanApproval is the tool name recorded for a plan approval. It is not
// a ZCode tool: the app-server asks for plan approval through
// interaction/requestUserInput with a `plan_approval` schema, and LeapMux's plan
// machinery keys on a tool name. Spelled like ZCode's own plan tool so
// ReadControlRequest reads it as the plan approval.
const zcodeControlPlanApproval = contracts.ZCodeToolNameExitPlanMode

// zcodeControlAskUserQuestion is the tool name recorded for a question, which
// ReadControlRequest reads as a question.
const zcodeControlAskUserQuestion = contracts.ZCodeToolNameAskUserQuestion

// zcodeControlMCPElicitation is the tool name recorded for an MCP server's input
// form: ZCode's own name for the interaction (`toolName` of the request). It keeps
// the form off the question surface, because ReadControlRequest reads it as a
// typed MCP form instead. See zcodeMCPElicitationResult.
const zcodeControlMCPElicitation = "McpElicitation"

// zcodePermissionRequest is the interaction/requestPermission params.
type zcodePermissionRequest struct {
	TurnID     string                  `json:"turnId"`
	Origin     zcodeControlOrigin      `json:"origin"`
	RequestID  string                  `json:"requestId"`
	SessionID  string                  `json:"sessionId"`
	ToolCallID string                  `json:"toolCallId"`
	ToolName   string                  `json:"toolName"`
	RiskLevel  string                  `json:"riskLevel"`
	Reason     string                  `json:"reason"`
	Input      json.RawMessage         `json:"input"`
	Options    []zcodePermissionOption `json:"options"`
}

// zcodePermissionOption is one offered answer.
//
// `response` is the load-bearing field: the app-server embeds the COMPLETE reply
// for the option, including the permission-rule updates a "always allow" choice
// carries. Echoing it back is both simpler and more correct than rebuilding a
// decision object, which would drop those updates.
type zcodePermissionOption struct {
	OptionID string          `json:"optionId"`
	Kind     string          `json:"kind"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

func (a *Agent) zcodePermissionHandler(id, params json.RawMessage) func() {
	var req zcodePermissionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return func() {
			slog.Warn("zcode permission request unmarshal failed", "agent_id", a.AgentID(), "error", err)
			a.replyZCodeControlFailure(id, "leapmux could not read the permission request")
		}
	}
	ingress := a.reserveZCodeControlRequest(id, req.RequestID, req.SessionID)
	return func() { a.handlePreparedPermissionRequest(id, params, req, ingress) }
}

// handlePreparedPermissionRequest publishes the prompt. ResolveControlResponse
// sends the reply when the user answers.
func (a *Agent) handlePreparedPermissionRequest(id, params json.RawMessage, req zcodePermissionRequest, ingress zcodeControlIngress) {
	record := ingress.record
	if ingress.prepares {
		defer a.finishZCodeControlWork(req.RequestID, record)
	}
	if !a.isCurrentZCodeSession(req.SessionID) {
		a.replyZCodePermission(id, req.Options, contracts.ControlAnswerBehaviorDeny, "The session is no longer active.")
		slog.Debug("zcode declined a retired session permission request", "session_id", req.SessionID)
		return
	}
	requestID := req.RequestID
	if requestID == "" {
		// Without an id the answer cannot be routed back, and an unanswerable prompt
		// would stall the turn for good. Denying is the safe direction: it lets the
		// model report the refusal and continue.
		slog.Warn("zcode permission request carried no request id", "agent_id", a.AgentID(), "tool", req.ToolName)
		a.replyZCodePermission(id, req.Options, contracts.ControlAnswerBehaviorDeny, "leapmux could not route this permission request")
		return
	}
	if record == nil {
		a.replyZCodeControlFailure(id, "LeapMux cannot accept this interaction before the session is ready.")
		return
	}
	if !a.beginZCodeControlWork(req.RequestID, ingress) {
		return
	}
	id = record.wireID
	spanID := a.resolveZCodeControlSpan(record.ownerSessionID, req.TurnID, req.ToolCallID, req.Origin)
	if _, err := a.supplementZCodeControlInputForCurrentRequest(spanID, req.ToolName, req.Input, func() bool { return a.zcodeControlRequestCurrent(req.RequestID, record) }); err != nil {
		slog.Warn("recover permission tool input", "agent_id", a.AgentID(), "tool_call_id", req.ToolCallID, "error", err)
	}

	if !a.zcodeControlRequestCurrent(req.RequestID, record) {
		return
	}

	payload, err := json.Marshal(zcodeControlRequestPayload{
		Type:      "control_request",
		RequestID: requestID,
		WireID:    id,
		Method:    contracts.ZCodeMethodRequestPermission,
		Request: zcodeControlRequestHeader{
			ToolName:  req.ToolName,
			ToolUseID: spanID,
			Input:     req.Input,
		},
		Params: params,
	})
	if err != nil {
		slog.Error("zcode marshal permission control request", "agent_id", a.AgentID(), "error", err)
		a.replyZCodeControlFailure(id, "leapmux could not store the permission request")
		return
	}

	a.completeZCodeControlRequest(requestID, req.TurnID, record, payload)
}

// zcodeUserInputRequest is the interaction/requestUserInput params.
type zcodeUserInputRequest struct {
	TurnID     string             `json:"turnId"`
	Origin     zcodeControlOrigin `json:"origin"`
	RequestID  string             `json:"requestId"`
	SessionID  string             `json:"sessionId"`
	ToolCallID string             `json:"toolCallId"`
	ToolName   string             `json:"toolName"`
	Input      json.RawMessage    `json:"input"`
	Schema     struct {
		Interaction string               `json:"interaction"`
		Questions   []zcodeInputQuestion `json:"questions"`
	} `json:"schema"`
	Questions []zcodeInputQuestion `json:"questions"`
	Context   json.RawMessage      `json:"context"`
}

// zcodeInputQuestion is one question of a requestUserInput.
type zcodeInputQuestion struct {
	Question    string             `json:"question"`
	Header      string             `json:"header"`
	MultiSelect bool               `json:"multiSelect"`
	Options     []zcodeInputOption `json:"options"`
}

type zcodeInputOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// questions returns the question list from whichever field carried it. The
// app-server declares them under `schema.questions`, and a build that hoists them to
// the top level is accepted too, so one reader serves both.
func (r zcodeUserInputRequest) questions() []zcodeInputQuestion {
	if len(r.Schema.Questions) > 0 {
		return r.Schema.Questions
	}
	return r.Questions
}

// isPlanApproval reports whether this request is the plan-approval prompt rather
// than a question.
func (r zcodeUserInputRequest) isPlanApproval() bool {
	return r.Schema.Interaction == contracts.ZCodeInteractionPlanApproval
}

// isMCPElicitation reports whether this request is an MCP server's input form,
// which ZCode also states as questions.
func (r zcodeUserInputRequest) isMCPElicitation() bool {
	return r.Schema.Interaction == contracts.ZCodeInteractionMcpElicitation
}

// planText reads the plan of a plan approval: the native tool input's plan
// first, then the context's. It is the one rule for the canonical plan, the
// tool input that the transcript row shows, and the plan that
// ReadControlRequest shows. It returns "" when both are blank, because a blank
// plan states nothing to approve.
//
// The request's prompt is no source of the plan. ZCode states the permission
// reason there ("Tool ExitPlanMode requires user interaction"), so a fallback
// to it would show that sentence as the plan and run it as the canonical plan.
func (r zcodeUserInputRequest) planText() string {
	for _, data := range []json.RawMessage{r.Input, r.Context} {
		var content struct {
			Plan string `json:"plan"`
		}
		if json.Unmarshal(data, &content) == nil && strings.TrimSpace(content.Plan) != "" {
			return content.Plan
		}
	}
	return ""
}

// toolInput adds a missing plan field from the native context.
func (r zcodeUserInputRequest) toolInput() (json.RawMessage, error) {
	if !r.isPlanApproval() || r.planText() == "" {
		return r.Input, nil
	}
	var fields map[string]json.RawMessage
	if !zcodeInputIsAbsent(r.Input) && json.Unmarshal(r.Input, &fields) != nil {
		return r.Input, nil
	}
	if _, exists := fields["plan"]; exists {
		return r.Input, nil
	}
	if fields == nil {
		fields = make(map[string]json.RawMessage)
	}
	plan, err := json.Marshal(r.planText())
	if err != nil {
		return nil, err
	}
	fields["plan"] = plan
	return json.Marshal(fields)
}

func (a *Agent) zcodeUserInputHandler(id, params, original json.RawMessage) func() {
	var req zcodeUserInputRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return func() {
			slog.Warn("zcode user input request unmarshal failed", "agent_id", a.AgentID(), "error", err)
			a.replyZCodeControlFailure(id, "leapmux could not read the user-input request")
		}
	}
	ingress := a.reserveZCodeControlRequest(id, req.RequestID, req.SessionID)
	return func() { a.handlePreparedUserInputRequest(id, params, original, req, ingress) }
}

// handlePreparedUserInputRequest persists a plan approval or a question.
func (a *Agent) handlePreparedUserInputRequest(id, params, original json.RawMessage, req zcodeUserInputRequest, ingress zcodeControlIngress) {
	record := ingress.record
	if ingress.prepares {
		defer a.finishZCodeControlWork(req.RequestID, record)
	}
	if !a.isCurrentZCodeSession(req.SessionID) {
		a.replyZCodeUserInput(id, contracts.ControlAnswerBehaviorDeny, zcodeUserInputReply{PlanApproval: req.isPlanApproval()})
		slog.Debug("zcode declined a retired session input request", "session_id", req.SessionID)
		return
	}
	if req.RequestID == "" {
		// Without an id the answer cannot be routed back, and an unanswerable prompt
		// would stall the turn. LeapMux denies it, so the turn continues.
		slog.Warn("leapmux denied a zcode user-input request with no request id", "agent_id", a.AgentID())
		a.replyZCodeUserInput(id, contracts.ControlAnswerBehaviorDeny, zcodeUserInputReply{PlanApproval: req.isPlanApproval()})
		return
	}
	if record == nil {
		a.replyZCodeControlFailure(id, "LeapMux cannot accept this interaction before the session is ready.")
		return
	}
	if !a.beginZCodeControlWork(req.RequestID, ingress) {
		return
	}
	id = record.wireID
	nativeInput, err := req.toolInput()
	if err != nil {
		slog.Warn("encode interaction tool input", "agent_id", a.AgentID(), "error", err)
		a.replyZCodeControlFailure(id, "LeapMux could not read the tool input.")
		return
	}
	spanID := a.resolveZCodeControlSpan(record.ownerSessionID, req.TurnID, req.ToolCallID, req.Origin)
	carriesInput, sourceErr := a.supplementZCodeControlInputForCurrentRequest(spanID, req.ToolName, nativeInput, func() bool { return a.zcodeControlRequestCurrent(req.RequestID, record) })
	if sourceErr != nil {
		slog.Warn("recover interaction tool input", "agent_id", a.AgentID(), "tool_call_id", req.ToolCallID, "error", sourceErr)
	}

	if !a.zcodeControlRequestCurrent(req.RequestID, record) {
		return
	}

	// The transcript confirms no row that carries this plan, so this call writes one.
	// A read that FAILED confirms nothing either, and it is treated as "the row is
	// there": a second plan row over one already in the transcript draws it twice.
	// A request that states no plan gets no row, because the row exists to carry
	// the plan.
	var planText string
	if req.isPlanApproval() {
		planText = req.planText()
	}
	if planText != "" && !carriesInput && sourceErr == nil {
		if len(original) == 0 {
			a.replyZCodeControlFailure(id, "The original plan request is unavailable.")
			return
		}
		planSpanID := spanID
		if planSpanID == "" {
			planSpanID = req.RequestID
		}
		template := record.captured.FrozenContent().Clone()
		template.Original = original
		captured := agent.CaptureTranscript(a.sink, template, agent.SpanInfo{SpanID: planSpanID, SpanType: zcodeControlPlanApproval, NoSpan: true})
		// A source row that waits in the output queue behind another write
		// lands in order, so the plan approval goes on. A row that the queue
		// retains after its store refused it is a failure that the queue only
		// retries.
		if err := captured.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT); err != nil && !errors.Is(err, agent.ErrOutputInFlight) {
			slog.Error("persist plan control source", "agent_id", a.AgentID(), "request_id", req.RequestID, "error", err)
			a.replyZCodeControlFailure(id, "LeapMux could not store the plan.")
			return
		}
	}

	if !a.zcodeControlRequestCurrent(req.RequestID, record) {
		return
	}
	toolName := zcodeControlAskUserQuestion
	if req.isMCPElicitation() {
		toolName = zcodeControlMCPElicitation
	}
	if req.isPlanApproval() {
		toolName = zcodeControlPlanApproval
		if planText != "" {
			// The canonical copy gives the plan its file and its title. An approval with Clear
			// Context runs the plan of the request itself (agent.RequestedPlan).
			writer, err := a.sink.PlanWriterFor(record.captured)
			if err == nil {
				err = writer.UpdatePlan([]byte(planText), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, providerkit.ExtractPlanTitle(planText))
			}
			if err != nil {
				if a.zcodeControlRequestCurrent(req.RequestID, record) {
					slog.Error("The Worker could not store the canonical plan.", "agent_id", a.AgentID(), "error", err)
					a.replyZCodeControlFailure(id, "LeapMux could not store the plan.")
				}
				return
			}
		}
	}

	// The questions are re-encoded in the shared Claude question shape --
	// {question, header, multiSelect, options:[{value,label}]} -- so the answer
	// that providerkit.AskUserQuestionAnswers builds is keyed by question text,
	// which is exactly what the app-server's `content.answers` map expects. The
	// header holds nothing else. Every other reader reads ZCode's own request
	// (`params`): ReadControlRequest reads the plan of a plan approval and the
	// form of an MCP server there.
	input, err := json.Marshal(map[string]any{
		"questions": zcodeSharedQuestions(req),
	})
	if err != nil {
		slog.Error("zcode marshal user input questions", "agent_id", a.AgentID(), "error", err)
		a.replyZCodeControlFailure(id, "leapmux could not store the user-input request")
		return
	}

	payload, err := json.Marshal(zcodeControlRequestPayload{
		Type:      "control_request",
		RequestID: req.RequestID,
		WireID:    id,
		Method:    contracts.ZCodeMethodRequestUserInput,
		Request: zcodeControlRequestHeader{
			ToolName:  toolName,
			ToolUseID: spanID,
			Input:     input,
		},
		Params: params,
	})
	if err != nil {
		slog.Error("zcode marshal user input control request", "agent_id", a.AgentID(), "error", err)
		a.replyZCodeControlFailure(id, "leapmux could not store the user-input request")
		return
	}

	a.completeZCodeControlRequest(req.RequestID, req.TurnID, record, payload)
}

// zcodeSharedQuestions projects ZCode's questions into the shared Claude
// question shape.
//
// A plan approval needs no question: ReadControlRequest reads it as a plan,
// and zcodeUserInputResult answers it with `content.answer` alone.
func zcodeSharedQuestions(req zcodeUserInputRequest) []map[string]any {
	questions := req.questions()
	out := make([]map[string]any, 0, len(questions))
	for _, q := range questions {
		options := make([]map[string]any, 0, len(q.Options))
		for _, o := range q.Options {
			label := o.Label
			if label == "" {
				label = o.Value
			}
			value := o.Value
			if value == "" {
				value = o.Label
			}
			options = append(options, map[string]any{"value": value, "label": label})
		}
		out = append(out, map[string]any{
			"question":    q.Question,
			"header":      q.Header,
			"multiSelect": q.MultiSelect,
			"options":     options,
		})
	}
	return out
}

// zcodeControlRequestPayload is the stored control-request payload.
//
// It is the ONE place ZCode's request and the shared readers meet, so it
// carries both spellings deliberately:
//   - `request` is the Claude-shaped header that the service and the shared Go
//     readers read (tool name, tool-use id, tool input / questions).
//   - `params` is ZCode's own request verbatim, which the answer path reads the
//     option list off.
//   - `id` is the WIRE id of the app-server's request, which the reply must echo.
//     Spelled `id` so ExtractJSONRPCID finds it, like every other provider's stored
//     request.
type zcodeControlRequestPayload struct {
	Type      string                    `json:"type"`
	RequestID string                    `json:"request_id"`
	WireID    json.RawMessage           `json:"id,omitempty"`
	Method    string                    `json:"method"`
	Request   zcodeControlRequestHeader `json:"request"`
	Params    json.RawMessage           `json:"params,omitempty"`
}

type zcodeControlRequestHeader struct {
	ToolName  string          `json:"tool_name"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}

// --- replies LeapMux sends without asking the user ---

// replyZCodeControlFailure answers a request LeapMux could not even read.
//
// An ERROR is the right answer here, unlike a denial: a denial is a decision, and
// LeapMux made none. The app-server reports the failure to the model, which can
// then say what went wrong instead of claiming the user refused.
func (a *Agent) replyZCodeControlFailure(id json.RawMessage, message string) {
	if err := a.sendZCodeErrorReply(id, ErrInternal, message); err != nil {
		slog.Warn("zcode control failure reply failed", "agent_id", a.AgentID(), "error", err)
	}
}

// replyZCodePermission answers a permission request directly, for the paths where
// no user decision is possible. No reader picked an option, so no choice rides
// the answer and the decision word alone selects the reply.
func (a *Agent) replyZCodePermission(id json.RawMessage, options []zcodePermissionOption, behavior, reason string) {
	result, err := zcodePermissionResult(options, behavior, reason, "")
	if err != nil {
		a.replyZCodeControlFailure(id, err.Error())
		return
	}
	if err := a.sendZCodeReply(id, result); err != nil {
		slog.Warn("zcode permission reply failed", "agent_id", a.AgentID(), "error", err)
	}
}

// replyZCodeUserInput answers a user-input request directly.
//
// The reply carries a behavior and nothing else. ZCode's user-input result has no
// field for a reason, unlike the permission result, so the caller logs its reason
// rather than passing one here.
func (a *Agent) replyZCodeUserInput(id json.RawMessage, behavior string, reply zcodeUserInputReply) {
	if err := a.sendZCodeReply(id, zcodeUserInputResult(behavior, reply)); err != nil {
		slog.Warn("zcode user input reply failed", "agent_id", a.AgentID(), "error", err)
	}
}

// zcodeRuntimeHeaderState is where one registered runtime-headers answer is in
// its reply lifecycle.
type zcodeRuntimeHeaderState int

const (
	// zcodeRuntimeHeaderPending is an answer whose work may still be running.
	zcodeRuntimeHeaderPending zcodeRuntimeHeaderState = iota
	// zcodeRuntimeHeaderReplying is an answer that committed to its reply: the
	// cancellation that arrives now is too late.
	zcodeRuntimeHeaderReplying
	// zcodeRuntimeHeaderCancelled is a withdrawn answer. Its completion writes
	// nothing.
	zcodeRuntimeHeaderCancelled
)

// zcodeRuntimeHeaderAnswer is one registered interaction/requestProviderRuntimeHeaders.
//
// The two ids must never be confused. envelopeID is the JSON-RPC id of the
// request, only for sendZCodeReply. requestID is the LOGICAL
// `params.requestId` (`<session>:provider-runtime-headers:<uuid>`), the key a
// cancellation specifies. A cancellation must also match sessionID and workspace.
//
// The state transition is linearized under Agent.runtimeHeaderMu, never the
// blocking reply write itself: the write happens AFTER the lock is released, so
// a cancellation of another answer never waits for it.
type zcodeRuntimeHeaderAnswer struct {
	envelopeID json.RawMessage
	requestID  string
	sessionID  string
	workspace  json.RawMessage
	// ctx is the context the credential work runs on; cancel withdraws it.
	ctx    context.Context
	cancel context.CancelFunc
	state  zcodeRuntimeHeaderState
}

// prepareZCodeRuntimeHeaderAnswer registers the answer of one
// interaction/requestProviderRuntimeHeaders BEFORE its handler runs. The
// handler works on a goroutine of its own, and a cancellation that lands before
// it runs must already find the registration. It is synchronous bookkeeping --
// one decode and one map insert -- so the read loop absorbs it.
//
// It returns nil for a request LeapMux cannot register: malformed params take
// the existing error-response path, a request without a logical id cannot be
// cancelled by id, and a duplicate logical id must NOT replace the existing
// registration -- the answer that holds the key also holds the cancellation
// that specifies it.
func (a *Agent) prepareZCodeRuntimeHeaderAnswer(envelopeID, params json.RawMessage) *zcodeRuntimeHeaderAnswer {
	var req zcodeRuntimeHeadersRequest
	if err := json.Unmarshal(params, &req); err != nil || req.RequestID == "" {
		return nil
	}
	answer := &zcodeRuntimeHeaderAnswer{
		envelopeID: envelopeID,
		requestID:  req.RequestID,
		sessionID:  req.SessionID,
		workspace:  req.Workspace,
	}
	answer.ctx, answer.cancel = context.WithCancel(a.Context())
	a.runtimeHeaderMu.Lock()
	if a.runtimeHeaderAnswers == nil {
		a.runtimeHeaderAnswers = map[string]*zcodeRuntimeHeaderAnswer{}
	}
	if _, taken := a.runtimeHeaderAnswers[req.RequestID]; taken {
		a.runtimeHeaderMu.Unlock()
		answer.cancel()
		return nil
	}
	a.runtimeHeaderAnswers[req.RequestID] = answer
	a.runtimeHeaderMu.Unlock()
	return answer
}

// replyZCodeRuntimeHeader answers one runtime-headers request. A registered
// answer is written only when its completion wins the state transition: a
// cancelled answer writes nothing, and a reply that already committed cannot be
// withdrawn. An unregistered answer (malformed params, no logical request id, or
// a duplicate id) writes directly.
func (a *Agent) replyZCodeRuntimeHeader(envelopeID json.RawMessage, answer *zcodeRuntimeHeaderAnswer, result any) {
	if answer == nil {
		if err := a.sendZCodeReply(envelopeID, result); err != nil {
			slog.Warn("zcode provider runtime headers reply failed", "agent_id", a.AgentID(), "error", err)
		}
		return
	}
	if !a.beginZCodeRuntimeHeaderReply(answer) {
		return
	}
	if err := a.sendZCodeReply(answer.envelopeID, result); err != nil {
		slog.Warn("zcode provider runtime headers reply failed", "agent_id", a.AgentID(), "error", err)
	}
	a.finishZCodeRuntimeHeaderReply(answer)
}

// beginZCodeRuntimeHeaderReply commits the answer to its reply: `pending` to
// `replying`, under the lock and never across the write. It reports false when
// the answer is gone (a cancellation won) or a newer answer owns the key now;
// the reply must then not start.
func (a *Agent) beginZCodeRuntimeHeaderReply(answer *zcodeRuntimeHeaderAnswer) bool {
	a.runtimeHeaderMu.Lock()
	defer a.runtimeHeaderMu.Unlock()
	if a.runtimeHeaderAnswers[answer.requestID] != answer || answer.state != zcodeRuntimeHeaderPending {
		return false
	}
	answer.state = zcodeRuntimeHeaderReplying
	return true
}

// finishZCodeRuntimeHeaderReply removes the answer's own registration after the
// write. It removes ONLY its own: a request id that a newer answer reused after
// a cancellation must keep that answer's registration.
func (a *Agent) finishZCodeRuntimeHeaderReply(answer *zcodeRuntimeHeaderAnswer) {
	a.runtimeHeaderMu.Lock()
	if a.runtimeHeaderAnswers[answer.requestID] == answer {
		delete(a.runtimeHeaderAnswers, answer.requestID)
	}
	a.runtimeHeaderMu.Unlock()
	answer.cancel()
}

// zcodeRuntimeHeaderCancellation is the params of
// NotifyProviderRuntimeHeadersCancelled: the identity of one withdrawn request.
type zcodeRuntimeHeaderCancellation struct {
	RequestID string          `json:"requestId"`
	SessionID string          `json:"sessionId"`
	Workspace json.RawMessage `json:"workspace"`
}

// handleZCodeRuntimeHeadersCancelled withdraws the answer of one
// providerRuntimeHeadersCancelled notification. All three identifiers must
// match -- the logical request id, the session AND the workspace -- so a stale
// or mismatched notification never cancels a newer answer that happens to reuse
// the id.
func (a *Agent) handleZCodeRuntimeHeadersCancelled(params json.RawMessage) {
	var note zcodeRuntimeHeaderCancellation
	if err := json.Unmarshal(params, &note); err != nil {
		slog.Warn("zcode provider runtime headers cancellation unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.cancelZCodeRuntimeHeaderAnswers(func(answer *zcodeRuntimeHeaderAnswer) bool {
		return answer.requestID == note.RequestID &&
			answer.sessionID == note.SessionID &&
			zcodeJSONEqual(answer.workspace, note.Workspace)
	})
}

// cancelZCodeRuntimeHeaderAnswers cancels every pending answer the matcher
// selects. A `replying` answer is never cancelled: it already committed to its
// reply. The state change, the removal and the cancel run under one lock, so an
// answer this sweep removes can never start a reply afterwards.
func (a *Agent) cancelZCodeRuntimeHeaderAnswers(match func(*zcodeRuntimeHeaderAnswer) bool) {
	a.runtimeHeaderMu.Lock()
	defer a.runtimeHeaderMu.Unlock()
	for id, answer := range a.runtimeHeaderAnswers {
		if answer.state != zcodeRuntimeHeaderPending || !match(answer) {
			continue
		}
		answer.state = zcodeRuntimeHeaderCancelled
		delete(a.runtimeHeaderAnswers, id)
		answer.cancel()
	}
}

// cancelZCodeRuntimeHeaderAnswersForSession cancels the pending answers of one
// session. A context clear calls it for the session it replaced.
func (a *Agent) cancelZCodeRuntimeHeaderAnswersForSession(sessionID string) {
	a.cancelZCodeRuntimeHeaderAnswers(func(answer *zcodeRuntimeHeaderAnswer) bool {
		return answer.sessionID == sessionID
	})
}

// cancelAllZCodeRuntimeHeaderAnswers cancels every pending answer. Stop and
// Wait call it: nothing outlives the process.
func (a *Agent) cancelAllZCodeRuntimeHeaderAnswers() {
	a.cancelZCodeRuntimeHeaderAnswers(func(*zcodeRuntimeHeaderAnswer) bool { return true })
}

// zcodeJSONEqual compares two JSON values semantically: whitespace and object
// key order do not matter.
func zcodeJSONEqual(left, right json.RawMessage) bool {
	return jsonfield.SemanticEqual(left, right)
}

// answerProviderRuntimeHeaders answers the app-server's request for freshly-minted
// provider credentials.
//
// The current app-server keeps account credentials in the host and requests
// requestAuth for each model request. Credential minting leaves the event reader free.
//
// The answer is the registration prepareZCodeRuntimeHeaderAnswer made; every
// reply goes through it, so a withdrawn answer writes nothing.
func (a *Agent) answerProviderRuntimeHeaders(id, params json.RawMessage, answer *zcodeRuntimeHeaderAnswer) {
	var request zcodeRuntimeHeadersRequest
	if err := json.Unmarshal(params, &request); err != nil {
		slog.Warn("zcode provider runtime headers unmarshal failed", "agent_id", a.AgentID(), "error", err)
		a.replyZCodeRuntimeHeader(id, answer, map[string]any{"headersApplied": false, "errorMessage": "LeapMux could not read the provider runtime headers request"})
		return
	}
	// Credential minting must leave the event reader free to receive native frames.
	go a.answerAccountRuntimeHeaders(id, answer, request)
}

// answerAccountRuntimeHeaders answers a runtime headers request of an account
// build with the credential that accountRequestAuth resolves, or with the reason
// that it has none.
func (a *Agent) answerAccountRuntimeHeaders(id json.RawMessage, answer *zcodeRuntimeHeaderAnswer, req zcodeRuntimeHeadersRequest) {
	// The answer's context is the cancellation scope: a withdrawn answer ends the
	// credential work instead of letting it run out its timeout.
	parent := a.Context()
	if answer != nil {
		parent = answer.ctx
	}
	ctx, cancel := context.WithTimeout(parent, zcodeProjectTokenTimeout)
	auth, err := a.accountRequestAuth(ctx, req)
	cancel()
	var result any = map[string]any{"headersApplied": true, "requestAuth": auth}
	if err != nil {
		slog.Warn("zcode provider credential unavailable", "agent_id", a.AgentID(), "provider", req.ProviderID, "error", err)
		result = map[string]any{"headersApplied": false, "errorMessage": err.Error()}
	}
	a.replyZCodeRuntimeHeader(id, answer, result)
}

// answerOfficialMcpAuthHeaders answers the request for credentials to ZCode's
// hosted MCP servers, which LeapMux does not hold.
//
// It is answered rather than ignored: the app-server blocks the tool behind it, and
// a declared unavailability lets it fall through to the servers it can reach.
func (a *Agent) answerOfficialMcpAuthHeaders(id json.RawMessage) {
	if err := a.sendZCodeReply(id, map[string]any{"ok": false, "reason": OfficialAuthUnavailable}); err != nil {
		slog.Warn("zcode official mcp auth reply failed", "agent_id", a.AgentID(), "error", err)
	}
}

const (
	zcodeCredentialPlaintextMaxBytes  = 1 << 20
	zcodeCredentialCiphertextMaxChars = ((zcodeCredentialPlaintextMaxBytes + 2) / 3 * 4) + 128
)

type zcodeCredentialCipherRequest struct {
	RequestID string `json:"requestId"`
	Operation string `json:"operation"`
	Value     string `json:"value"`
}

// answerCredentialCipher answers ZCode 3.18+'s credential cipher bridge requests.
// LeapMux serves decrypt requests using the same read-only credential store and
// refuses encrypt requests so it never mutates or migrates ZCode's store.
func (a *Agent) answerCredentialCipher(id, params json.RawMessage) {
	var req zcodeCredentialCipherRequest
	if err := json.Unmarshal(params, &req); err != nil || req.RequestID == "" ||
		(req.Operation != "decrypt" && req.Operation != "encrypt") || len(req.Value) > zcodeCredentialCiphertextMaxChars {
		if err := a.sendZCodeErrorReply(id, -32602, "Credential cipher request is invalid"); err != nil {
			slog.Warn("zcode credential cipher error reply failed", "agent_id", a.AgentID(), "error", err)
		}
		return
	}
	replyErr := func(code, message string) map[string]any {
		return map[string]any{
			"requestId": req.RequestID,
			"result": map[string]any{
				"ok":    false,
				"error": map[string]string{"code": code, "message": message},
			},
		}
	}
	var payload map[string]any
	if req.Operation == "encrypt" {
		payload = replyErr("CREDENTIAL_SECURE_STORAGE_UNAVAILABLE", "LeapMux has read-only access to ZCode credential storage.")
	} else {
		plain, err := a.credentials.decryptRaw(a.Context(), req.Value)
		switch {
		case err == nil && len(plain) > zcodeCredentialPlaintextMaxBytes:
			payload = replyErr("CREDENTIAL_CIPHER_INVALID_PAYLOAD", "Invalid credential cipher payload")
		case err == nil:
			payload = map[string]any{
				"requestId": req.RequestID,
				"result":    map[string]any{"ok": true, "value": plain},
			}
		case errors.Is(err, errZCodeCredentialDecryptFailed):
			payload = replyErr("ZCODE_CREDENTIAL_DECRYPT_FAILED", "ZCODE_CREDENTIAL_DECRYPT_FAILED: Invalid encrypted credential")
		default:
			payload = replyErr("CREDENTIAL_SECURE_STORAGE_UNAVAILABLE", "System credential storage is unavailable. Unlock the OS credential store and restart to retry.")
		}
	}
	if err := a.sendZCodeReply(id, payload); err != nil {
		slog.Warn("zcode credential cipher reply failed", "agent_id", a.AgentID(), "error", err)
	}
}

// --- reply construction, shared with ResolveControlResponse ---

// zcodePermissionResult builds the reply to a permission request.
//
// The chosen option's OWN embedded response wins, because it carries the
// permission-rule updates that an "always allow" option implies -- rebuilding a
// bare decision object would silently drop them and re-prompt next time.
//
// When no option matches, a bare decision is synthesized. For a DENIAL that is
// always correct. For an ALLOW it is the honest fallback, and it is why the
// option-matching is fail-safe: an option list that offers no allow at all cannot
// produce one.
// zcodePermissionResult builds the app-server's reply from the reader's answer.
//
// The CHOICE names the option the reader picked in the pill group, and that
// option's embedded response is the exact native reply -- an "always allow"
// option carries permissionUpdates a bare decision would drop. The choice must
// name an OFFERED option: an id no option states changes nothing, so a stale
// pill cannot invent a grant. Without a choice, the decision word picks the
// first option whose response carries it.
func zcodePermissionResult(options []zcodePermissionOption, behavior, reason, choice string) (json.RawMessage, error) {
	want := contracts.ZCodeDecisionAllow
	if behavior != contracts.ControlAnswerBehaviorAllow {
		want = contracts.ZCodeDecisionDeny
	}
	if choice != "" {
		for i := range options {
			if options[i].OptionID != choice {
				continue
			}
			var body struct {
				Decision string `json:"decision"`
			}
			if len(options[i].Response) == 0 || json.Unmarshal(options[i].Response, &body) != nil {
				break
			}
			if body.Decision != want {
				break
			}
			return zcodeOptionResponse(options[i], want, reason)
		}
	}
	if option := zcodeOptionForDecision(options, want); option != nil {
		return zcodeOptionResponse(*option, want, reason)
	}
	if want == contracts.ZCodeDecisionAllow && len(options) > 0 {
		// The app-server offered options and none of them allows. Answering "allow"
		// anyway would grant something no offered option covers, so the request is
		// denied and the reason says why.
		return zcodeDecisionResult(contracts.ZCodeDecisionDeny, "no offered option allows this tool call")
	}
	return zcodeDecisionResult(want, reason)
}

// zcodeOptionForDecision finds the offered option whose embedded response carries
// the wanted decision. Returns nil when none does.
func zcodeOptionForDecision(options []zcodePermissionOption, decision string) *zcodePermissionOption {
	for i := range options {
		var body struct {
			Decision string `json:"decision"`
		}
		if len(options[i].Response) == 0 {
			continue
		}
		if err := json.Unmarshal(options[i].Response, &body); err != nil {
			continue
		}
		if body.Decision == decision {
			return &options[i]
		}
	}
	return nil
}

// zcodeOptionResponse returns an option's embedded response, with the user's
// rejection reason attached when they typed one.
func zcodeOptionResponse(option zcodePermissionOption, decision, reason string) (json.RawMessage, error) {
	if reason == "" {
		return option.Response, nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(option.Response, &body); err != nil || body == nil {
		return zcodeDecisionResult(decision, reason)
	}
	encoded, err := json.Marshal(reason)
	if err != nil {
		return option.Response, nil
	}
	body["reason"] = encoded
	out, err := json.Marshal(body)
	if err != nil {
		return option.Response, nil
	}
	return out, nil
}

// zcodeDecisionResult builds a bare decision object.
func zcodeDecisionResult(decision, reason string) (json.RawMessage, error) {
	body := map[string]any{"decision": decision}
	if reason != "" {
		body["reason"] = reason
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal permission decision: %w", err)
	}
	return encoded, nil
}

// zcodeUserInputReply is everything the reply to one requestUserInput depends on.
//
// The two interactions the app-server multiplexes over requestUserInput read their
// answer through DIFFERENT readers, so one reply shape cannot serve both -- see
// zcodeUserInputResult.
type zcodeUserInputReply struct {
	// PlanApproval selects the plan reader rather than the question reader.
	PlanApproval bool
	// Questions is the request's question text, IN ORDER. It is what the question
	// reader derives its `content.answers` keys from, so the reply's keys must be
	// these strings and the positional fallback must follow this order.
	Questions []string
	// Answers maps question text to the answer the user gave.
	Answers map[string]string
}

// zcodeUserInputResult builds the reply to a requestUserInput.
//
// The app-server has TWO readers for the `content` object, and which one runs is
// decided by the interaction, not by the reply:
//
//   - A QUESTION reads `content.answers[<question text>]`, falling back to
//     `content.answer_<index>` and then to `content.answer` for a single question.
//     The keys come from the REQUEST's questions, so an answer under any other key
//     is discarded.
//   - A PLAN APPROVAL reads `content.answers["Review this implementation plan."]`,
//     then `content.answer_0`, then `content.answer`. The default prompt uses that
//     question text, but a plan approval that carries a reason states the REASON as
//     its question text -- so only the positional forms are dependable.
//
// Both readers treat "no answer found" as a DENIAL, silently. That is why the reply
// carries the keyed map and the positional `answer_<index>` form together: the keyed
// map is exact when the question text survived the round trip, and the positional
// form is what answers a plan approval or a question whose text was empty.
//
// Rejection always uses decline. The native mapper discards rejection reasons.
// Plan answer text cannot carry rejection safely because the approval sentinel would approve the plan.
func zcodeUserInputResult(behavior string, reply zcodeUserInputReply) map[string]any {
	if behavior != contracts.ControlAnswerBehaviorAllow {
		return map[string]any{contracts.ZCodeReplyFieldAction: contracts.ZCodeActionDecline}
	}

	if reply.PlanApproval {
		// The sentinel is the ONLY value the plan reader accepts as approval; any other
		// non-empty answer is read back as reviewer feedback, which is a denial.
		return map[string]any{
			contracts.ZCodeReplyFieldAction: contracts.ZCodeActionAccept,
			contracts.ZCodeReplyFieldContent: map[string]any{
				contracts.ZCodeAnswerFieldSingle: contracts.ZCodePlanControlApprove,
			},
		}
	}
	return map[string]any{
		contracts.ZCodeReplyFieldAction:  contracts.ZCodeActionAccept,
		contracts.ZCodeReplyFieldContent: zcodeAnswerContent(reply),
	}
}

// zcodeAnswerContent builds the `content` object of an accepted question reply.
//
// The keyed map is emitted only for a question whose text is non-empty, because an
// empty key matches nothing the reader looks for. The positional form covers every
// question the request declared, in its order, so an answer still lands when the
// text did not survive. An answer that is blank after trimming is omitted from both:
// the reader discards a blank answer, and sending one would only make the map look
// answered.
//
// `answers` is omitted entirely when it would be empty. An EMPTY answers object is
// not the same as an absent one to the reader -- it short-circuits to "answered with
// nothing" and suppresses the positional fallback.
func zcodeAnswerContent(reply zcodeUserInputReply) map[string]any {
	content := map[string]any{}
	keyed := map[string]string{}
	for i, question := range reply.Questions {
		answer := strings.TrimSpace(reply.Answers[question])
		if answer == "" {
			continue
		}
		if trimmed := strings.TrimSpace(question); trimmed != "" {
			keyed[trimmed] = answer
		}
		content[fmt.Sprintf("%s%d", contracts.ZCodeAnswerFieldIndexedPrefix, i)] = answer
	}
	// An answer whose question the request never declared cannot be placed
	// positionally, but its key can still match. Adding it is strictly better than
	// dropping the user's answer.
	for question, answer := range reply.Answers {
		trimmed, value := strings.TrimSpace(question), strings.TrimSpace(answer)
		if trimmed == "" || value == "" {
			continue
		}
		if _, ok := keyed[trimmed]; !ok {
			keyed[trimmed] = value
		}
	}
	if len(keyed) > 0 {
		content[contracts.ZCodeAnswerFieldMap] = keyed
	}
	return content
}

// --- permission bookkeeping ---

// zcodeControlIngress gives the first handler exclusive ownership of preparation.
// A retransmission can request publication while that handler captures or stores the source.
type zcodeControlIngress struct {
	record   *pendingControl
	prepares bool
}

func (a *Agent) beginZCodeControlWork(requestID string, ingress zcodeControlIngress) bool {
	if ingress.prepares {
		// The startup FIFO can dispatch a tool event into a replay gap.
		// Resolve its span only after the ordered stream catches up. This
		// handler runs off the reader so it can wait for session/events.
		record := ingress.record
		if a.resumeOutput != nil && a.zcodeControlRequestCurrent(requestID, record) {
			if err := a.ensureZCodeReplayThrough(a.Context(), record.ownerSessionID, 0, record.epoch); err != nil {
				if a.zcodeControlRequestCurrent(requestID, record) {
					a.replyZCodeControlFailure(record.wireID, "LeapMux could not recover earlier session events.")
				}
				return false
			}
		}
		return a.zcodeControlRequestCurrent(requestID, record)
	}
	a.publishRegisteredControl(requestID, ingress.record)
	return false
}

// zcodeControlPublisher remains registered until its sink call and compensation finish.
// One pending pointer is enough because each logical ID has one current instance.
type zcodeControlPublisher struct{ pending *pendingControl }

func (a *Agent) finishZCodeControlWork(requestID string, record *pendingControl) {
	a.Mu.Lock()
	owned := a.pendingControls[requestID] == record
	current := owned && a.zcodeControlLifetimeCurrentLocked(record) && record.prepared
	if !current {
		if owned {
			delete(a.pendingControls, requestID)
		}
		record.publicationOnce.Do(func() { close(record.publicationDone) })
		cancel := owned && record.published
		if cancel {
			record.published = false
		}
		a.Mu.Unlock()
		if cancel {
			a.sink.CancelControlRequestInstance(requestID, record.instanceID)
		}
		return
	}
	publisher, start := a.queueZCodeControlPublicationLocked(requestID, record)
	a.Mu.Unlock()
	if start {
		a.drainZCodeControlPublications(requestID, publisher)
	}
}

// queueZCodeControlPublicationLocked requires Mu and a validated current instance.
func (a *Agent) queueZCodeControlPublicationLocked(requestID string, record *pendingControl) (*zcodeControlPublisher, bool) {
	if a.controlPublishers == nil {
		a.controlPublishers = make(map[string]*zcodeControlPublisher)
	}
	publisher := a.controlPublishers[requestID]
	start := publisher == nil
	if start {
		publisher = &zcodeControlPublisher{}
		a.controlPublishers[requestID] = publisher
	}
	publisher.pending = record
	return publisher, start
}

func (a *Agent) drainZCodeControlPublications(requestID string, publisher *zcodeControlPublisher) {
	for {
		a.Mu.Lock()
		record := publisher.pending
		if record == nil {
			if a.controlPublishers[requestID] == publisher {
				delete(a.controlPublishers, requestID)
			}
			a.Mu.Unlock()
			return
		}
		if a.pendingControls[requestID] != record || !a.zcodeControlLifetimeCurrentLocked(record) || !record.prepared || record.announcements == 0 {
			publisher.pending = nil
			a.Mu.Unlock()
			continue
		}
		record.announcements--
		if record.announcements == 0 {
			publisher.pending = nil
		}
		a.Mu.Unlock()
		a.publishZCodeControlInstanceNow(requestID, record)
	}
}

// reserveZCodeControlRequest reserves a validated request before its handler runs.
func (a *Agent) reserveZCodeControlRequest(wireID json.RawMessage, requestID, sessionID string) zcodeControlIngress {
	if requestID == "" {
		return zcodeControlIngress{}
	}
	identity, valid := agent.NewControlRequestIdentity(wireID)
	if !valid {
		return zcodeControlIngress{}
	}
	a.Mu.Lock()
	session := a.captureZCodeObservationIdentityLocked()
	if !a.zcodeSessionLifetimeCurrentLocked(session) || sessionID != "" && sessionID != session.sessionID {
		a.Mu.Unlock()
		return zcodeControlIngress{}
	}
	if record := a.pendingControls[requestID]; record != nil {
		a.Mu.Unlock()
		return zcodeControlIngress{record: record}
	}
	record := newPendingControl(nil)
	record.ownerSessionID, record.sessionID, record.epoch = session.sessionID, session.sessionID, session.epoch
	record.wireID, record.wireKey = identity.Native, identity.Key
	record.announcements = 1
	if a.pendingControls == nil {
		a.pendingControls = make(map[string]*pendingControl)
	}
	a.pendingControls[requestID] = record
	a.Mu.Unlock()
	record.captured = agent.CaptureTranscript(a.sink, agent.MessageContent{AgentSessionID: session.sessionID}, agent.SpanInfo{})
	return zcodeControlIngress{record: record, prepares: true}
}

func (a *Agent) zcodeControlLifetimeCurrentLocked(record *pendingControl) bool {
	return record != nil && record.ownerSessionID == a.sessionID && record.epoch == a.sessionEpoch && !a.sessionChanging && !a.StoppedLocked()
}

func (a *Agent) zcodeControlRequestCurrent(requestID string, record *pendingControl) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return record != nil && a.pendingControls[requestID] == record && a.zcodeControlLifetimeCurrentLocked(record)
}

func (a *Agent) completeZCodeControlRequest(requestID, turnID string, record *pendingControl, payload json.RawMessage) bool {
	prepared := newPendingControl(payload)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.pendingControls[requestID] != record || !a.zcodeControlLifetimeCurrentLocked(record) {
		return false
	}
	if record.prepared {
		return true
	}
	record.payload = prepared.payload
	record.automaticReply = prepared.automaticReply
	record.nativeTurnID = turnID
	record.spanID = prepared.spanID
	record.prepared = true
	return true
}

// publishRegisteredControl queues another publication. Preparation drains any
// announcements that arrive before the payload is ready.
func (a *Agent) publishRegisteredControl(requestID string, record *pendingControl) {
	a.Mu.Lock()
	if a.pendingControls[requestID] != record || !a.zcodeControlLifetimeCurrentLocked(record) {
		a.Mu.Unlock()
		return
	}
	record.announcements++
	if !record.prepared {
		a.Mu.Unlock()
		return
	}
	publisher, start := a.queueZCodeControlPublicationLocked(requestID, record)
	a.Mu.Unlock()
	if start {
		a.drainZCodeControlPublications(requestID, publisher)
	}
}

func (a *Agent) publishZCodeControlInstanceNow(requestID string, record *pendingControl) {
	a.Mu.Lock()
	if a.pendingControls[requestID] != record || !a.zcodeControlLifetimeCurrentLocked(record) || record.answering {
		a.Mu.Unlock()
		return
	}
	bypass := a.canBypassControlLocked(record)
	if bypass {
		record.ready = true
		record.publicationOnce.Do(func() { close(record.publicationDone) })
	}
	a.Mu.Unlock()
	if bypass {
		a.queuePermissionApprovals()
		return
	}
	a.publishZCodeControlInstanceToSink(requestID, record)
}

func (a *Agent) publishZCodeControlInstanceToSink(requestID string, record *pendingControl) {
	a.Mu.Lock()
	current := a.pendingControls[requestID] == record && a.zcodeControlLifetimeCurrentLocked(record) && record.prepared
	automaticFailed := record.automaticFailed
	a.Mu.Unlock()
	if !current {
		return
	}
	err := a.sink.PublishControlRequest(agent.ControlRequest{
		AgentSessionID: record.ownerSessionID, NativeTurnID: record.nativeTurnID,
		RequestID: requestID, InstanceID: record.instanceID, Payload: record.payload, SpanID: record.spanID,
		AutomaticAnswerFailed: automaticFailed,
	})
	a.Mu.Lock()
	current = a.pendingControls[requestID] == record && a.zcodeControlLifetimeCurrentLocked(record)
	if err == nil && !record.answered {
		record.published = true
	}
	record.ready = true
	record.publicationOnce.Do(func() { close(record.publicationDone) })
	refuse := current && err != nil && !record.answering
	cancel := err == nil && (!current || record.answered) || refuse && record.published
	if refuse {
		delete(a.pendingControls, requestID)
	}
	bypass := current && err == nil && a.canBypassControlLocked(record)
	if cancel {
		record.published = false
	}
	a.Mu.Unlock()
	if cancel {
		a.sink.CancelControlRequestInstance(requestID, record.instanceID)
	}
	if bypass {
		a.queuePermissionApprovals()
	}
	if refuse {
		slog.Error("ZCode could not publish a control request", "request_id", requestID, "error", err)
		if len(record.wireID) > 0 {
			a.replyZCodeControlFailure(record.wireID, providerkit.ControlPublicationFailure)
		}
	}
}

// forgetZCodeControlRequest consumes native settlement and retires an undecided or automatic card.
func (a *Agent) forgetZCodeControlRequest(requestID string) bool {
	a.Mu.Lock()
	record := a.pendingControls[requestID]
	if record == nil {
		a.Mu.Unlock()
		return false
	}
	delete(a.pendingControls, requestID)
	record.publicationOnce.Do(func() { close(record.publicationDone) })
	cancel := record.published && (!record.answering || record.automatic)
	a.Mu.Unlock()
	if cancel {
		a.sink.CancelControlRequestInstance(requestID, record.instanceID)
	}
	return true
}

// zcodeReplyForAnswer builds the `result` of the reply for one answered request.
func zcodeReplyForAnswer(stored zcodeControlRequestPayload, behavior, message string, responseContent []byte) (any, error) {
	switch stored.Method {
	case contracts.ZCodeMethodRequestPermission:
		var req zcodePermissionRequest
		if len(stored.Params) > 0 {
			if err := json.Unmarshal(stored.Params, &req); err != nil {
				return nil, fmt.Errorf("read stored permission request: %w", err)
			}
		}
		result, err := zcodePermissionResult(req.Options, behavior, message, agent.DecodeControlChoice(responseContent))
		if err != nil {
			return nil, err
		}
		return result, nil
	case contracts.ZCodeMethodRequestUserInput:
		return zcodeUserInputResult(behavior, zcodeUserInputReply{
			PlanApproval: stored.Request.ToolName == zcodeControlPlanApproval,
			Questions:    zcodeStoredQuestionTexts(stored.Request.Input),
			Answers:      zcodeAnswersFromResponse(responseContent),
		}), nil
	default:
		return nil, fmt.Errorf("stored control request has no reply shape: method %q", stored.Method)
	}
}

// zcodeStoredQuestionTexts reads the question texts, IN ORDER, out of the stored
// control request's input.
//
// The order is what makes the positional `answer_<index>` fallback line up with the
// app-server's own question list, so it must be the order the request declared and
// not a map iteration.
func zcodeStoredQuestionTexts(input json.RawMessage) []string {
	if len(input) == 0 {
		return nil
	}
	var body struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(input, &body); err != nil {
		return nil
	}
	out := make([]string, 0, len(body.Questions))
	for _, q := range body.Questions {
		out = append(out, q.Question)
	}
	return out
}

// zcodeAnswersFromResponse reads the AskUserQuestion answers that
// providerkit.AskUserQuestionAnswers attached to its allow envelope: `response.response.updatedInput.answers`, a map of
// question text to the joined labels the user picked.
func zcodeAnswersFromResponse(content []byte) map[string]string {
	var env struct {
		Response struct {
			Response struct {
				UpdatedInput struct {
					Answers map[string]string `json:"answers"`
				} `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(content, &env); err != nil {
		return nil
	}
	return env.Response.Response.UpdatedInput.Answers
}

// --- MCP input forms ---

// zcodeResolveMCPElicitation answers an MCP server's input form with the
// neutral MCP form answer (agent.AnswerElicitation). ZCode states the form as a user-input request, so the reply is
// the user-input reply that ZCode turns back into the form's content.
func zcodeResolveMCPElicitation(stored zcodeControlRequestPayload, responseContent []byte, res agent.ControlResponseResolution) agent.ControlResponseResolution {
	var response providerkit.MCPElicitationControlResponse
	if json.Unmarshal(responseContent, &response) != nil {
		res.Refuse(agent.RefusalUnreadableAnswer)
		return res
	}
	if len(stored.WireID) == 0 {
		res.Refuse(agent.RefusalUnreadableRequest)
		return res
	}
	answer := response.Response.Response
	if len(answer.Meta) > 0 {
		// ZCode's form offers no choice that an answer persists.
		res.Refuse("the answer persists a choice the request did not offer")
		return res
	}
	reply, err := zcodeMCPElicitationResult(stored.Params, answer.Action, answer.Content)
	if err != nil {
		slog.Warn("zcode build MCP form reply failed", "request_id", stored.RequestID, "error", err)
		res.Refuse(agent.RefusalUnreadableAnswer)
		return res
	}
	encoded, err := json.Marshal(zcodeReplyFrame{ID: stored.WireID, Result: reply})
	if err != nil {
		res.Refuse(agent.RefusalUnencodableReply)
		return res
	}
	res.Content = encoded
	return res
}

// zcodeMCPElicitationResult builds the user-input reply to an MCP form from the
// answer's action and content.
//
// ZCode reads an accepted form positionally: `answer_<i>` is the text of the i-th
// field that it carries (zcodeElicitationFields), and it types the text from the
// field (a boolean is "true", a number is parsed). So each value goes out as that
// text, and a value that ZCode cannot carry (null, an array, an object) is left
// out. Decline and cancel carry no content.
func zcodeMCPElicitationResult(params json.RawMessage, action string, content json.RawMessage) (map[string]any, error) {
	switch action {
	case contracts.MCPElicitationActionDecline:
		return map[string]any{contracts.ZCodeReplyFieldAction: contracts.ZCodeActionDecline}, nil
	case contracts.MCPElicitationActionCancel:
		return map[string]any{contracts.ZCodeReplyFieldAction: contracts.ZCodeActionCancel}, nil
	case contracts.MCPElicitationActionAccept:
	default:
		return nil, fmt.Errorf("the MCP form answer states the action %q", action)
	}
	values := map[string]json.RawMessage{}
	if len(content) > 0 && string(content) != "null" {
		if err := json.Unmarshal(content, &values); err != nil {
			return nil, fmt.Errorf("read the MCP form content: %w", err)
		}
	}
	var request struct {
		Schema struct {
			RequestedSchema json.RawMessage `json:"requestedSchema"`
		} `json:"schema"`
		Input struct {
			RequestedSchema json.RawMessage `json:"requestedSchema"`
		} `json:"input"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, fmt.Errorf("read the stored MCP form request: %w", err)
	}
	schema := zcodeElicitationSchema(request.Schema.RequestedSchema, request.Input.RequestedSchema)
	answers := map[string]any{}
	for i, field := range zcodeElicitationFields(schema) {
		if text, ok := zcodeElicitationAnswerText(values[field]); ok {
			answers[fmt.Sprintf("%s%d", contracts.ZCodeAnswerFieldIndexedPrefix, i)] = text
		}
	}
	return map[string]any{
		contracts.ZCodeReplyFieldAction:  contracts.ZCodeActionAccept,
		contracts.ZCodeReplyFieldContent: answers,
	}, nil
}

// zcodeElicitationFields lists the fields of a form schema that ZCode carries, in
// the order of `properties`: a property with an `enum` array, or of the type
// number, integer, boolean or string. ZCode skips every other property, and its
// positional answers count only these fields (readMcpElicitationFields in
// zcode.cjs 3.16.3). A property that the object states twice keeps its first
// place and its last definition, as a JavaScript object does.
func zcodeElicitationFields(schema json.RawMessage) []string {
	var root struct {
		Properties json.RawMessage `json:"properties"`
	}
	if len(schema) == 0 || json.Unmarshal(schema, &root) != nil || len(root.Properties) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(root.Properties))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	var order []string
	carried := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil
		}
		name, _ := token.(string)
		var property json.RawMessage
		if err := decoder.Decode(&property); err != nil {
			return nil
		}
		if _, seen := carried[name]; !seen {
			order = append(order, name)
		}
		carried[name] = zcodeElicitationCarries(property)
	}
	var fields []string
	for _, name := range order {
		if carried[name] {
			fields = append(fields, name)
		}
	}
	return fields
}

// zcodeElicitationCarries reports whether ZCode carries a value for one property
// of a form schema.
func zcodeElicitationCarries(property json.RawMessage) bool {
	var definition map[string]json.RawMessage
	if json.Unmarshal(property, &definition) != nil || definition == nil {
		return false
	}
	if enum := bytes.TrimSpace(definition["enum"]); len(enum) > 0 && enum[0] == '[' {
		return true
	}
	var kind string
	if json.Unmarshal(definition["type"], &kind) != nil {
		return false
	}
	switch kind {
	case "number", "integer", "boolean", "string":
		return true
	default:
		return false
	}
}

// zcodeElicitationAnswerText is the text that ZCode reads back as the value: a
// string as it is, a number as its JSON text, and a boolean as "true" or
// "false". Any other value cannot pass through ZCode's text answer.
func zcodeElicitationAnswerText(value json.RawMessage) (string, bool) {
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	var decoded any
	if len(bytes.TrimSpace(value)) == 0 || decoder.Decode(&decoded) != nil {
		return "", false
	}
	switch typed := decoded.(type) {
	case string:
		return typed, true
	case json.Number:
		return typed.String(), true
	case bool:
		return strconv.FormatBool(typed), true
	default:
		return "", false
	}
}
