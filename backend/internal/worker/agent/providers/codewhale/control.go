package codewhale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Codewhale's control requests: an approval, and a question.
//
// The runtime emits each request on the thread's stream and reads its answer from a REST route.
// Full Access approves tool requests immediately. Questions keep their own answers.
// Manual answers pass through ResolveControlResponse and SendRawInput.
//
// The stored payload is a HYBRID. The Claude-shaped `{request:{tool_name,
// tool_use_id, input}}` header is what the SHARED readers read: the service
// takes the tool name from it, and ReadControlRequest reads the input into the
// prompt. The runtime's own event rides beside it, whole, under the `event` key.
//
// An approval states no tool arguments up to 0.10.0, only the tool name and the
// call id, so the header takes the input from the call's own start event, which
// the stream delivered first.
//
// `remember` is never sent. Up to 0.10.0 a remembered approval switches the
// whole thread to full access, and on 0.9.13 it failed the very call it
// approved. No released version has the scoped session grant that fixes it, and
// the runtime states no capability that would tell LeapMux when one does.
//
// The runtime answers for the reader when nobody answers in time: it denies an
// approval, and it fails the call of a question. `[tools]
// user_input_timeout_seconds` in the user's Codewhale configuration sets the
// wait, 300 s by default and 0 for no limit. LeapMux cannot set it for its own
// sessions. The key exists in the configuration file alone: no environment
// variable and no `--set` key reaches it, `POST /v1/config` changes nothing in
// the running runtime, and CODEWHALE_CONFIG_PATH would replace the user's whole
// configuration. Nothing on the wire states the wait either. So the card goes
// when the runtime answered, and a row states why: `approval.timeout` for an
// approval, and the runtime's own status item for a question.

// codewhaleControlType is the `type` of a stored control request, as the
// Claude-shaped envelope spells it.
const codewhaleControlType = "control_request"

// codewhalePendingControl is one control request LeapMux published and nothing
// resolved yet.
type codewhalePendingControl struct {
	turnID          string
	threadID        string
	approvalID      string
	spanID          string
	payload         []byte
	ready           bool
	published       bool
	answering       bool
	automaticFailed bool
	publicationDone chan struct{}
	publicationOnce sync.Once
}

// codewhaleControlHeader is the shared header of a stored control request.
type codewhaleControlHeader struct {
	ToolName  string          `json:"tool_name"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Input     json.RawMessage `json:"input"`
}

// codewhaleReplyFrame is what ResolveControlResponse builds and SendRawInput
// posts. contract_tags_test.go pins its tags to contracts/codewhale-protocol.json,
// which the browser reads the saved answer back from.
type codewhaleReplyFrame struct {
	Frame      string            `json:"frame"`
	ApprovalID string            `json:"approval_id,omitempty"`
	Decision   string            `json:"decision,omitempty"`
	Remember   bool              `json:"remember,omitempty"`
	ThreadID   string            `json:"thread_id,omitempty"`
	InputID    string            `json:"input_id,omitempty"`
	Answers    []userInputAnswer `json:"answers,omitempty"`
	Declined   bool              `json:"declined,omitempty"`
}

// userInputAnswer is one answer to one question. A multiple choice sends one
// answer for each chosen option, with the same id.
type userInputAnswer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// approvalRequestID keys an approval's control request.
func approvalRequestID(approvalID string) string {
	return contracts.CodewhaleReplyFrameApproval + ":" + approvalID
}

// userInputRequestID keys a question's control request.
func userInputRequestID(inputID string) string {
	return contracts.CodewhaleReplyFrameUserInput + ":" + inputID
}

// buildControlPayload builds the stored payload of one control request.
func buildControlPayload(requestID string, header codewhaleControlHeader, event []byte) ([]byte, error) {
	if len(header.Input) == 0 {
		header.Input = json.RawMessage(`{}`)
	}
	return json.Marshal(map[string]any{
		"type":                                 codewhaleControlType,
		"request_id":                           requestID,
		"request":                              header,
		contracts.CodewhaleControlPayloadEvent: json.RawMessage(event),
	})
}

// storedControlEvent reads the runtime's event back out of a stored payload.
func storedControlEvent(payload []byte) (codewhaleEnvelope, bool) {
	return parseEnvelope(providerkit.RawFields(payload)[contracts.CodewhaleControlPayloadEvent])
}

// --- approvals ---

// approvalEventPayload is the payload of approval.required and approval.decided.
type approvalEventPayload struct {
	ID         string `json:"id"`
	ApprovalID string `json:"approval_id"`
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
}

func (p approvalEventPayload) approvalID() string {
	if p.ApprovalID != "" {
		return p.ApprovalID
	}
	return p.ID
}

func parseApprovalEventPayload(raw json.RawMessage) (approvalEventPayload, bool) {
	var payload approvalEventPayload
	if json.Unmarshal(raw, &payload) != nil || payload.approvalID() == "" {
		return approvalEventPayload{}, false
	}
	return payload, true
}

// handleApprovalRequired publishes an approval as a control request.
func (a *Agent) handleApprovalRequired(env codewhaleEnvelope) {
	var payload approvalEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.approvalID() == "" {
		// Without an id nothing can answer it. The runtime denies it after its
		// own timeout, which is the only outcome left.
		slog.Warn("codewhale approval carried no id", "agent_id", a.AgentID(), "error", err)
		return
	}
	approvalID := payload.approvalID()
	name, input := a.toolCallInput(payload.ToolCallID)
	if name == "" {
		name = payload.ToolName
	}
	requestID := approvalRequestID(approvalID)
	content, err := buildControlPayload(requestID, codewhaleControlHeader{
		ToolName: name, ToolUseID: payload.ToolCallID, Input: input,
	}, env.raw)
	if err != nil {
		slog.Error("codewhale marshal approval", "agent_id", a.AgentID(), "error", err)
		a.denyUnpublishedApproval(approvalID)
		return
	}
	if !a.publishControl(requestID, env.TurnID, content, approvalID, payload.ToolCallID) {
		a.denyUnpublishedApproval(approvalID)
	}
}

// denyUnpublishedApproval denies an approval that no reader will ever see, so
// the turn goes on with the refusal instead of waiting for the runtime's own
// timeout.
func (a *Agent) denyUnpublishedApproval(approvalID string) {
	go func() {
		if err := a.postApproval(approvalID, approvalBody(contracts.CodewhaleDecisionDeny)); err != nil {
			slog.Warn("codewhale deny an unpublished approval", "agent_id", a.AgentID(), "approval_id", approvalID, "error", err)
		}
	}()
}

// handleApprovalDecided retires the card of an approval the runtime settled
// without LeapMux: its own timeout, an auto posture, or the end of the turn.
// An answer LeapMux sent retired its card already, so it finds nothing here.
func (a *Agent) handleApprovalDecided(env codewhaleEnvelope) {
	var payload approvalEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.approvalID() == "" {
		return
	}
	a.withdrawControl(approvalRequestID(payload.approvalID()))
}

// approvalBody is the body of POST /v1/approvals/{id}. `remember` stays false;
// see the file comment.
func approvalBody(decision string) map[string]any {
	return map[string]any{
		contracts.CodewhaleReplyFieldDecision: decision,
		contracts.CodewhaleReplyFieldRemember: false,
	}
}

// --- questions ---

// userInputEventPayload is the payload of the user_input.* events.
type userInputEventPayload struct {
	ID      string          `json:"id"`
	InputID string          `json:"input_id"`
	Request json.RawMessage `json:"request"`
}

func (p userInputEventPayload) inputID() string {
	if p.InputID != "" {
		return p.InputID
	}
	return p.ID
}

func parseUserInputEventPayload(raw json.RawMessage) (userInputEventPayload, bool) {
	var payload userInputEventPayload
	if json.Unmarshal(raw, &payload) != nil || payload.inputID() == "" {
		return userInputEventPayload{}, false
	}
	return payload, true
}

// handleUserInputRequired publishes a question as a control request.
func (a *Agent) handleUserInputRequired(env codewhaleEnvelope) {
	var payload userInputEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.inputID() == "" {
		slog.Warn("codewhale question carried no id", "agent_id", a.AgentID(), "error", err)
		return
	}
	inputID := payload.inputID()
	// The question is the proof that its call runs, so the call's own row goes
	// in before the card that asks it.
	a.releaseHeldCall(inputID)
	requestID := userInputRequestID(inputID)
	content, err := buildControlPayload(requestID, codewhaleControlHeader{
		ToolName: contracts.CodewhaleToolRequestUserInput, ToolUseID: inputID, Input: payload.Request,
	}, env.raw)
	if err != nil {
		slog.Error("codewhale marshal question", "agent_id", a.AgentID(), "error", err)
		a.declineUnpublishedQuestion(inputID, payload.Request)
		return
	}
	if !a.publishControl(requestID, env.TurnID, content, "", inputID) {
		a.declineUnpublishedQuestion(inputID, payload.Request)
	}
}

// declineUnpublishedQuestion answers a question no reader will ever see, so
// the turn does not wait for it.
func (a *Agent) declineUnpublishedQuestion(inputID string, request json.RawMessage) {
	threadID := a.currentThreadID()
	answers := declinedAnswers(request, "LeapMux could not show this question to the user.")
	go func() {
		if err := a.postUserInput(threadID, inputID, userInputBody(answers)); err != nil {
			slog.Warn("codewhale decline an unpublished question", "agent_id", a.AgentID(), "input_id", inputID, "error", err)
		}
	}()
}

// handleUserInputSettled retires the card of a question the runtime settled:
// answered through another client, or cancelled when its turn ended.
func (a *Agent) handleUserInputSettled(env codewhaleEnvelope) {
	var payload userInputEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.inputID() == "" {
		return
	}
	a.withdrawControl(userInputRequestID(payload.inputID()))
}

// withdrawQuestionOfCall retires the card of the question that a call asked,
// once the call ended. The question's id is its call's id.
//
// The call ends when the reader answered, which retired the card already, and
// also when the runtime's wait for an answer ran out (`[tools]
// user_input_timeout_seconds`, 300 s by default). The runtime then fails the
// call and states the timeout in a status item, but it keeps the question's
// registration until the turn ends: a late answer returns 200 and reaches no
// model. Without this the card would take that answer and report it delivered.
func (a *Agent) withdrawQuestionOfCall(callID string) {
	a.withdrawControl(userInputRequestID(callID))
}

// userInputBody is the body of POST /v1/user-input/{thread}/{id}.
func userInputBody(answers []userInputAnswer) map[string]any {
	return map[string]any{contracts.CodewhaleReplyFieldAnswers: answers}
}

// questionRecord is one question of a user_input request, decoded using the
// contract field constants in requestQuestions.
type questionRecord struct {
	ID          string
	Header      string
	Question    string
	Options     json.RawMessage
	MultiSelect bool
}

// requestQuestions reads the questions of one user_input request object, in
// the runtime's order. ok reports whether the request carried a JSON array
// under `questions` (including an empty array). Non-object entries are skipped.
func requestQuestions(request json.RawMessage) ([]questionRecord, bool) {
	elements, ok := providerkit.RawArray(providerkit.RawFields(request)[contracts.CodewhaleQuestionFieldQuestions])
	if !ok {
		return nil, false
	}
	questions := make([]questionRecord, 0, len(elements))
	for _, element := range elements {
		record, ok := providerkit.RawObject(element)
		if !ok {
			continue
		}
		questions = append(questions, questionRecord{
			ID:          providerkit.ObjectString(record, contracts.CodewhaleQuestionFieldID),
			Header:      providerkit.ObjectString(record, contracts.CodewhaleQuestionFieldHeader),
			Question:    providerkit.ObjectString(record, contracts.CodewhaleQuestionFieldQuestion),
			Options:     record[contracts.CodewhaleQuestionFieldOptions],
			MultiSelect: providerkit.RawBool(record[contracts.CodewhaleQuestionFieldMultiSelect]),
		})
	}
	return questions, true
}

// storedRequestQuestions reads the question records of a stored user_input
// control request, in the runtime's order. The shared header's
// `request.input.questions` wins whenever it holds a JSON array, even an empty
// one; the stored event's `payload.request.questions` is the fallback.
func storedRequestQuestions(payload []byte, eventRequest json.RawMessage) []questionRecord {
	if questions, ok := requestQuestions(agent.ControlToolInput(payload)); ok {
		return questions
	}
	questions, _ := requestQuestions(eventRequest)
	return questions
}

// declinedAnswers answers every question in request with the same free-text refusal.
func declinedAnswers(request json.RawMessage, text string) []userInputAnswer {
	questions, _ := requestQuestions(request)
	return declinedAnswersForQuestions(questions, text)
}

// declinedAnswersForQuestions answers every question with a non-blank ID using
// the same free-text refusal.
func declinedAnswersForQuestions(questions []questionRecord, text string) []userInputAnswer {
	answers := make([]userInputAnswer, 0, len(questions))
	for _, question := range questions {
		if strings.TrimSpace(question.ID) == "" {
			continue
		}
		answers = append(answers, userInputAnswer{ID: question.ID, Label: contracts.CodewhaleAnswerLabelOther, Value: text})
	}
	return answers
}

// --- publication ---

// publishControl stores and broadcasts one control request, and reports whether
// it did. A request already published keeps its card: the stream can deliver an
// event twice across a reconnect.
func (a *Agent) publishControl(requestID, turnID string, payload []byte, approvalID, spanID string) bool {
	a.Mu.Lock()
	if _, pending := a.controls[requestID]; pending {
		a.Mu.Unlock()
		return true
	}
	if a.controls == nil {
		a.controls = make(map[string]*codewhalePendingControl)
	}
	bypass := approvalID != "" && a.settings.posture == contracts.CodewhalePostureFullAccess && !a.StoppedLocked()
	control := &codewhalePendingControl{turnID: turnID, threadID: a.threadID, approvalID: approvalID, spanID: spanID,
		payload: append([]byte(nil), payload...), ready: bypass, publicationDone: make(chan struct{})}
	a.controls[requestID] = control
	a.Mu.Unlock()
	if bypass {
		a.approvalWork.Run("permissions", a.approvePendingPermissions)
		return true
	}
	return a.publishRegisteredControl(requestID, control)
}

func (a *Agent) publishRegisteredControl(requestID string, control *codewhalePendingControl) bool {
	a.Mu.Lock()
	if a.controls[requestID] != control || a.StoppedLocked() {
		if a.controls[requestID] == control {
			delete(a.controls, requestID)
		}
		control.publicationOnce.Do(func() { close(control.publicationDone) })
		a.Mu.Unlock()
		return true
	}
	a.Mu.Unlock()
	err := a.sink.PublishControlRequest(agent.ControlRequest{
		RequestID:      requestID,
		Payload:        control.payload,
		AgentSessionID: control.threadID,
		NativeTurnID:   control.turnID,
		SpanID:         control.spanID,
	})
	a.Mu.Lock()
	control.ready, control.published = true, err == nil
	current := a.controls[requestID] == control && !a.StoppedLocked()
	if (err != nil || !current) && a.controls[requestID] == control {
		delete(a.controls, requestID)
	}
	bypass := a.settings.posture == contracts.CodewhalePostureFullAccess && !control.automaticFailed
	control.publicationOnce.Do(func() { close(control.publicationDone) })
	a.Mu.Unlock()
	if err != nil {
		slog.Error("codewhale publish control request", "agent_id", a.AgentID(), "request_id", requestID, "error", err)
		return false
	}
	if !current {
		a.sink.CancelControlRequest(requestID)
	} else if bypass && control.approvalID != "" {
		a.approvalWork.Run("permissions", a.approvePendingPermissions)
	}
	return true
}

// forgetControl drops a pending request and reports whether its card existed. The
// answer path and the event path both retire a request, and only the one that
// took the record acts.
func (a *Agent) forgetControl(requestID string) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	control := a.controls[requestID]
	delete(a.controls, requestID)
	if control == nil {
		return false
	}
	control.publicationOnce.Do(func() { close(control.publicationDone) })
	return control.published
}

// withdrawControl retires the card of one request that the runtime settled.
func (a *Agent) withdrawControl(requestID string) {
	if a.forgetControl(requestID) {
		a.sink.CancelControlRequest(requestID)
	}
}

// withdrawControlsOfTurn retires every card that belongs to a turn that ended.
func (a *Agent) withdrawControlsOfTurn(turnID string) {
	a.Mu.Lock()
	var stale []string
	for requestID, control := range a.controls {
		if turnID == "" || control.turnID == "" || control.turnID == turnID {
			if control.published {
				stale = append(stale, requestID)
			}
			delete(a.controls, requestID)
			control.publicationOnce.Do(func() { close(control.publicationDone) })
		}
	}
	a.Mu.Unlock()
	for _, requestID := range stale {
		a.sink.CancelControlRequest(requestID)
	}
}

// withdrawAllControls retires every card, for a process that exited.
func (a *Agent) withdrawAllControls() {
	a.withdrawControlsOfTurn("")
}

// --- answers ---

// SendRawInput posts a reply frame to its route, or runs an interrupt frame.
//
// ResolveControlResponse built the frame from the stored request, so the frame
// carries every id its route needs. A frame whose request is no longer pending
// is refused: the runtime settled it already, and its card is gone.
func (a *Agent) SendRawInput(input agent.RawInput) error {
	raw, stop := input.Data, input.Stop
	a.Mu.Lock()
	stopped := a.StoppedLocked()
	a.Mu.Unlock()
	if stopped {
		return fmt.Errorf("agent is stopped")
	}
	var frame codewhaleReplyFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return fmt.Errorf("decode the Codewhale reply frame: %w", err)
	}
	switch frame.Frame {
	case contracts.CodewhaleReplyFrameInterrupt:
		return a.Interrupt(stop)
	case contracts.CodewhaleReplyFrameApproval:
		return a.sendApprovalReply(frame)
	case contracts.CodewhaleReplyFrameUserInput:
		return a.sendUserInputReply(frame)
	default:
		return fmt.Errorf("the Codewhale runtime takes no raw input of the frame %q", frame.Frame)
	}
}

// errControlNotPending reports an answer to a request the runtime already
// settled.
var errControlNotPending = errors.New("the Codewhale control request is no longer pending")

func (a *Agent) sendApprovalReply(frame codewhaleReplyFrame) error {
	if frame.ApprovalID == "" {
		return fmt.Errorf("the Codewhale approval reply identifies no approval")
	}
	requestID := approvalRequestID(frame.ApprovalID)
	return a.sendControlReply(requestID, "", func() error { return a.postApproval(frame.ApprovalID, approvalBody(frame.Decision)) })
}

func (a *Agent) sendUserInputReply(frame codewhaleReplyFrame) error {
	if frame.ThreadID == "" || frame.InputID == "" {
		return fmt.Errorf("the Codewhale answer identifies no question")
	}
	requestID := userInputRequestID(frame.InputID)
	answers := frame.Answers
	if answers == nil {
		answers = []userInputAnswer{}
	}
	return a.sendControlReply(requestID, frame.ThreadID, func() error { return a.postUserInput(frame.ThreadID, frame.InputID, userInputBody(answers)) })
}

func (a *Agent) sendControlReply(requestID, threadID string, send func() error) error {
	a.Mu.Lock()
	control := a.controls[requestID]
	unpublished := control != nil && control.ready && !control.published
	a.Mu.Unlock()
	if control == nil || unpublished {
		return errControlNotPending
	}
	ctx := a.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-control.publicationDone:
	case <-ctx.Done():
		return ctx.Err()
	}
	a.Mu.Lock()
	if a.controls[requestID] != control || control.answering || !control.published {
		a.Mu.Unlock()
		return errControlNotPending
	}
	if control.threadID != a.threadID || threadID != "" && threadID != control.threadID {
		a.Mu.Unlock()
		return agent.ErrInputSessionChanged
	}
	control.answering = true
	a.Mu.Unlock()
	err := providerkit.ClassifyHTTPDeliveryError("Codewhale control answer", send())
	a.finishControlReply(requestID, control, err, false)
	if providerkit.IsHTTPStatus(err, httpStatusNotFound) {
		return errControlNotPending
	}
	return err
}

func (a *Agent) approvePendingPermissions() {
	a.Mu.Lock()
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return
	}
	claimed := make(map[string]*codewhalePendingControl)
	toPublish := make(map[string]*codewhalePendingControl)
	for requestID, control := range a.controls {
		if control.threadID != a.threadID || !control.ready || control.answering {
			continue
		}
		if a.settings.posture == contracts.CodewhalePostureFullAccess && control.approvalID != "" && !control.automaticFailed {
			control.answering = true
			claimed[requestID] = control
		} else if !control.published {
			control.ready = false
			toPublish[requestID] = control
		}
	}
	a.Mu.Unlock()
	for requestID, control := range toPublish {
		if !a.publishRegisteredControl(requestID, control) {
			a.denyUnpublishedApproval(control.approvalID)
		}
	}
	for requestID, control := range claimed {
		err := providerkit.ClassifyHTTPDeliveryError("Codewhale automatic approval", a.postApproval(control.approvalID, approvalBody(contracts.CodewhaleDecisionAllow)))
		a.finishControlReply(requestID, control, err, true)
		if err != nil {
			slog.Warn("codewhale could not approve a pending tool", "request_id", requestID, "error", err)
		}
	}
}

func (a *Agent) finishControlReply(requestID string, control *codewhalePendingControl, err error, automatic bool) {
	a.Mu.Lock()
	current := a.controls[requestID] == control
	uncertain := errors.Is(err, agent.ErrDeliveryUncertain)
	gone := providerkit.IsHTTPStatus(err, httpStatusNotFound) || a.StoppedLocked()
	retire := err == nil || uncertain || gone
	published := control.published
	if current {
		if retire {
			delete(a.controls, requestID)
			control.publicationOnce.Do(func() { close(control.publicationDone) })
		} else {
			control.answering = false
			control.automaticFailed = control.automaticFailed || automatic
			if !published {
				control.ready = false
			}
		}
	}
	a.Mu.Unlock()
	if !current {
		return
	}
	if retire {
		if published && (automatic || uncertain || gone) {
			a.sink.CancelControlRequest(requestID)
		}
	} else if !published && !a.publishRegisteredControl(requestID, control) {
		a.denyUnpublishedApproval(control.approvalID)
	}
}

// controlPending reports whether a request is still waiting for an answer.
func (a *Agent) controlPending(requestID string) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	_, pending := a.controls[requestID]
	return pending
}

// --- resolution (pure) ---

// resolveControlReply turns the reader's neutral answer into the reply frame
// for the stored request requestPayload. It reads nothing but its arguments.
// The Worker resolves only a stored request that agrees with its key
// (agent.StoredControlRequestAgrees), so the key needs no check here.
//
// feedback is a deny reason the runtime's approval route cannot carry. The
// service queues it as the reader's next message instead. refusal is the reason
// the reader sees when no reply can be built, empty when one can.
func resolveControlReply(requestPayload, response []byte) (frame codewhaleReplyFrame, feedback string, refusal string) {
	_, behavior, message, decoded := agent.DecodeControlBehavior(response)
	if !decoded || (behavior != contracts.ControlAnswerBehaviorAllow && behavior != contracts.ControlAnswerBehaviorDeny) {
		return codewhaleReplyFrame{}, "", agent.RefusalNoDecision
	}
	env, found := storedControlEvent(requestPayload)
	if !found {
		return codewhaleReplyFrame{}, "", agent.RefusalUnreadableRequest
	}
	switch env.Event {
	case contracts.CodewhaleEventApprovalRequired:
		payload, ok := parseApprovalEventPayload(env.Payload)
		if !ok {
			return codewhaleReplyFrame{}, "", agent.RefusalUnreadableRequest
		}
		frame = codewhaleReplyFrame{Frame: contracts.CodewhaleReplyFrameApproval, ApprovalID: payload.approvalID()}
		if behavior == contracts.ControlAnswerBehaviorAllow {
			frame.Decision = contracts.CodewhaleDecisionAllow
			return frame, "", ""
		}
		frame.Decision = contracts.CodewhaleDecisionDeny
		if message != "" {
			// The RAW reason, not the trimmed one: it becomes the reader's own
			// message, and LeapMux delivers a typed message byte for byte. The
			// trimmed value only decides whether a reason exists.
			var original agent.ControlBehaviorEnvelope
			if json.Unmarshal(response, &original) == nil {
				feedback = original.Response.Response.Message
			}
		}
		return frame, feedback, ""
	case contracts.CodewhaleEventUserInputRequired:
		if agent.ControlToolName(requestPayload) != contracts.CodewhaleToolRequestUserInput {
			return codewhaleReplyFrame{}, "", agent.RefusalUnreadableRequest
		}
		payload, ok := parseUserInputEventPayload(env.Payload)
		if !ok || env.ThreadID == "" {
			return codewhaleReplyFrame{}, "", agent.RefusalUnreadableRequest
		}
		frame = codewhaleReplyFrame{Frame: contracts.CodewhaleReplyFrameUserInput, ThreadID: env.ThreadID, InputID: payload.inputID()}
		if behavior == contracts.ControlAnswerBehaviorDeny {
			// The runtime has no decline route, so every question is answered with a
			// free-text refusal the model can read and act on. The contract holds the
			// default, which the browser reads back as a bare decline.
			text := contracts.CodewhaleAnswerTextDeclined
			if message != "" {
				text = message
			}
			frame.Answers = declinedAnswersForQuestions(storedRequestQuestions(requestPayload, payload.Request), text)
			frame.Declined = true
			return frame, "", ""
		}
		answers, valid := answersFromResponse(response)
		if !valid {
			return codewhaleReplyFrame{}, "", agent.RefusalAnswersDoNotFit
		}
		frame.Answers = answers
		return frame, "", ""
	default:
		return codewhaleReplyFrame{}, "", agent.RefusalUnreadableRequest
	}
}

// answersFromResponse reads the answers the reader chose: the runtime's own
// answer list under `updatedInput.answers`, which codewhaleQuestionAnswer
// builds. Any other shape fails, and so does an answer with no question id,
// because the runtime matches an answer to its question by that id.
func answersFromResponse(response []byte) ([]userInputAnswer, bool) {
	inner := providerkit.RawFields(agent.DecodeControlInnerResponse(response))
	updated := providerkit.RawFields(inner["updatedInput"])
	raw := updated[codewhaleUpdatedInputAnswers]
	if _, ok := providerkit.RawArray(raw); !ok {
		return nil, false
	}
	var list []userInputAnswer
	if json.Unmarshal(raw, &list) != nil {
		return nil, false
	}
	answers := make([]userInputAnswer, 0, len(list))
	for _, answer := range list {
		if strings.TrimSpace(answer.ID) == "" {
			return nil, false
		}
		answers = append(answers, answer)
	}
	return answers, true
}
