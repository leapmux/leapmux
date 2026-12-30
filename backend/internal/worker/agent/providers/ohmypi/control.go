package ohmypi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ControlRequestKey reads the key that the agent publishes a request under:
// the `id` that omp's dialog states (publishRegisteredDialog), exactly as omp
// states it. It is no JSON-RPC id, so it takes no canonical form.
func (ompProvider) ControlRequestKey(payload []byte, _ string) (string, bool) {
	id := providerkit.StringField(payload, "id")
	return id, id != ""
}

// dialogHeader takes the routing fields of an extension_ui_request frame.
//
// Every dialog blocks omp until the host answers it with an extension_ui_response
// that echoes `id`. The whole frame is what the control request publishes, so
// ReadControlRequest can read every method-specific field.
type dialogHeader struct {
	ID       string   `json:"id"`
	Method   string   `json:"method"`
	Title    string   `json:"title"`
	TargetID string   `json:"targetId"`
	Options  []string `json:"options"`
	// Timeout is the wait in milliseconds after which omp answers the dialog
	// itself, with its default. Zero states no limit.
	Timeout float64 `json:"timeout"`
	// HTML is the form that a `form` dialog asks.
	HTML string `json:"html"`
	// PlanFilePath is the file of the plan that a plan approval asks about.
	PlanFilePath string `json:"planFilePath"`
	// ToolCallID is the call that a tool approval asks about, when omp states it.
	ToolCallID string `json:"toolCallId"`
}

type pendingDialog struct {
	header dialogHeader
	raw    []byte
	// payload is what the control request publishes: omp's frame, with the
	// pictures that the Worker loaded for the cards of a form
	// (ask_picture_load.go). A.Mu guards it.
	payload      []byte
	replyReceipt agent.NativeInputReceipt
	// callID is the tool call that the published request states, or "" while
	// it states none (attachLateCall).
	callID          string
	ready           bool
	published       bool
	answering       bool
	automaticFailed bool
	publicationDone chan struct{}
	publicationOnce sync.Once
	// attachMu orders the publications of the dialog (publishRegisteredDialog,
	// attachDialogToCall) with each other and with the reader's answer
	// (SendRawInput): a late call never misses a publication in progress, and a
	// publication never announces a request that the reader already answered.
	attachMu sync.Mutex
}

func (h dialogHeader) approvalTool() string {
	if h.Method != contracts.OhMyPiDialogMethodSelect || !strings.HasPrefix(h.Title, contracts.OhMyPiApprovalDialogTitlePrefix) {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(h.Title, contracts.OhMyPiApprovalDialogTitlePrefix), "\n")
	return strings.TrimSpace(name)
}

func (h dialogHeader) isToolApproval() bool {
	return h.approvalTool() != "" && slices.Contains(h.Options, contracts.OhMyPiApprovalDialogApprove) &&
		slices.Contains(h.Options, contracts.OhMyPiApprovalDialogDeny)
}

func (h dialogHeader) isPlanApproval() bool {
	return isPlanApprovalDialog(h.Method, h.Title, h.PlanFilePath, h.Options)
}

// deadline returns the wait after which omp answers the dialog itself, or zero
// when omp waits with no limit.
func (h dialogHeader) deadline() time.Duration {
	return providerkit.DialogTimeoutDuration(h.Timeout)
}

func blockingDialog(method string) bool {
	switch method {
	case contracts.OhMyPiDialogMethodSelect, contracts.OhMyPiDialogMethodConfirm,
		contracts.OhMyPiDialogMethodInput, contracts.OhMyPiDialogMethodEditor,
		contracts.OhMyPiDialogMethodForm:
		return true
	}
	return false
}

// handleExtensionUIRequest routes one extension_ui_request frame.
//
// The dialog methods block omp until the host answers. Every dialog -- the form
// of the `ask` tool (ask.go), a tool approval, or a dialog an extension raised
// -- is published as it is. `cancel` withdraws a dialog omp no longer waits
// for. The fire-and-forget methods drive omp's own terminal display.
func (a *Agent) handleExtensionUIRequest(raw []byte) {
	var head dialogHeader
	if err := json.Unmarshal(raw, &head); err != nil {
		slog.Warn("omp extension_ui_request decode failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	if blockingDialog(head.Method) {
		if head.ID == "" {
			slog.Warn("omp dialog without an id", "agent_id", a.AgentID(), "method", head.Method)
			return
		}
		a.publishDialog(head, raw)
		return
	}
	switch head.Method {
	case contracts.OhMyPiExtensionMethodCancel:
		a.withdrawDialog(head.TargetID)
	case contracts.OhMyPiExtensionMethodNotify, contracts.OhMyPiExtensionMethodOpenURL:
		// A notice the reader must see, and a URL the reader must open. omp sends
		// the second only for a `login` command, which LeapMux never sends, so it
		// persists rather than disappearing if a later build sends it for more.
		if _, err := a.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}); agent.OutputFailed(err) {
			slog.Error("omp persist extension notification", "agent_id", a.AgentID(), "method", head.Method, "error", err)
		}
	case contracts.OhMyPiExtensionMethodSetStatus, contracts.OhMyPiExtensionMethodSetWidget,
		contracts.OhMyPiExtensionMethodSetTitle, contracts.OhMyPiExtensionMethodSetEditorText:
		// omp's own terminal display: a status line, a widget, the terminal title,
		// the editor text. LeapMux has no surface for them. The bundled
		// autoresearch extension sends an empty widget around every run.
	default:
		// A method this build does not know. It reaches the transcript as an
		// inspectable card rather than disappearing.
		if _, err := a.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}); agent.OutputFailed(err) {
			slog.Error("omp persist unknown extension request", "agent_id", a.AgentID(), "method", head.Method, "error", err)
		}
	}
}

// publishDialog publishes one dialog as a control request.
//
// A dialog that cannot be published would block omp for good, because nothing
// else answers it, so a failed publish answers it with a cancellation.
//
// omp answers a dialog whose deadline passes itself, with its default, and sends
// no `cancel` for it (`requestRpcDialog`), so the worker withdraws the card when
// that deadline passes. The deadline is armed when the dialog arrives, as
// omp's own deadline starts, and the dialog recorded as open, BEFORE the
// publish, so an answer that the reader sends at once finds both to clear.
//
// A form whose cards show pictures at an address is published once the Worker
// loaded them (loadFormPictures). Its deadline or omp's withdrawal during the
// load leaves it unpublished.
func (a *Agent) publishDialog(head dialogHeader, raw []byte) {
	a.Mu.Lock()
	if a.openDialogs[head.ID] != nil || a.StoppedLocked() {
		a.Mu.Unlock()
		return
	}
	if a.openDialogs == nil {
		a.openDialogs = make(map[string]*pendingDialog)
	}
	bypass := a.approvalMode == contracts.OhMyPiApprovalModeYolo && head.isToolApproval()
	needPlanRefresh := head.isPlanApproval() && !a.planMode
	frame := append([]byte(nil), raw...)
	pending := &pendingDialog{header: head, raw: frame, payload: frame, ready: bypass, publicationDone: make(chan struct{})}
	if reply := a.replyOutputLocked(); reply != nil {
		pending.replyReceipt = reply.receipt
	}
	a.openDialogs[head.ID] = pending
	a.Mu.Unlock()
	if needPlanRefresh {
		a.stateRefresh.schedule(a)
	}
	a.dialogDeadlines.Arm(a.Clock(), head.ID, head.deadline(), func() { a.withdrawDialog(head.ID) })
	if bypass {
		a.approvalWork.Run("permissions", a.approvePendingDialogs)
		return
	}
	if head.Method == contracts.OhMyPiDialogMethodForm {
		if sources := askCardPictureSources(head.HTML); len(sources) > 0 {
			go a.loadFormPictures(pending, sources)
			return
		}
	}
	a.publishRegisteredDialog(pending)
}

// loadFormPictures loads the pictures at an address on the cards of a form,
// then publishes the form with them (ask_picture_load.go). A picture that does
// not load states why in the payload, and its card shows a note in its place.
func (a *Agent) loadFormPictures(pending *pendingDialog, sources []string) {
	ctx, cancel := context.WithTimeout(a.Context(), askPictureLoadTimeout)
	loaded := newAskPictureLoader(a.workingDir).load(ctx, sources, (contracts.MaxMessageSize-len(pending.raw))/2)
	cancel()
	if len(loaded) > 0 {
		payload, err := askPayloadWithPictures(pending.raw, loaded)
		if err != nil {
			slog.Warn("omp add the loaded pictures to a form", "agent_id", a.AgentID(), "request_id", pending.header.ID, "error", err)
		} else {
			a.Mu.Lock()
			pending.payload = payload
			a.Mu.Unlock()
		}
	}
	a.publishRegisteredDialog(pending)
}

func (a *Agent) publishRegisteredDialog(pending *pendingDialog) {
	head := pending.header
	pending.attachMu.Lock()
	defer pending.attachMu.Unlock()
	a.Mu.Lock()
	if a.openDialogs[head.ID] != pending || a.StoppedLocked() {
		if a.openDialogs[head.ID] == pending {
			delete(a.openDialogs, head.ID)
		}
		pending.publicationOnce.Do(func() { close(pending.publicationDone) })
		a.Mu.Unlock()
		return
	}
	payload, automaticFailed := pending.payload, pending.automaticFailed
	a.Mu.Unlock()
	sourceSeq, spanID := a.dialogSource(head)
	var err error
	if head.Method == contracts.OhMyPiDialogMethodForm {
		prompt := (ompProvider{}).ReadControlRequest(agent.NewControlRequestInput(payload))
		if prompt.GetUnreadable() != leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNSPECIFIED || len(payload)+proto.Size(prompt) > contracts.MaxMessageSize {
			err = errors.New("the Worker cannot display this form")
		}
	}
	if err == nil {
		var planText string
		if head.isPlanApproval() {
			planText = a.recordPlanApproval(head)
		}
		err = a.sink.PublishControlRequest(agent.ControlRequest{
			RequestID:      head.ID,
			Payload:        payload,
			Plan:           planText,
			SourceSeq:      sourceSeq,
			SpanID:         spanID,
			AgentSessionID: pending.replyReceipt.SessionID,
			NativeTurnID:   pending.replyReceipt.TurnID,

			AutomaticAnswerFailed: automaticFailed,
		})
	}
	a.Mu.Lock()
	pending.ready = true
	pending.published = err == nil
	if err == nil {
		pending.callID = spanID
	}
	current := a.openDialogs[head.ID] == pending && !a.StoppedLocked()
	if (err != nil || !current) && a.openDialogs[head.ID] == pending {
		delete(a.openDialogs, head.ID)
	}
	bypass := a.approvalMode == contracts.OhMyPiApprovalModeYolo && !pending.automaticFailed
	pending.publicationOnce.Do(func() { close(pending.publicationDone) })
	a.Mu.Unlock()
	if err == nil {
		if !current {
			a.sink.CancelControlRequest(head.ID)
		} else if bypass {
			a.approvalWork.Run("permissions", a.approvePendingDialogs)
		}
		return
	}
	a.dialogDeadlines.Disarm(head.ID)
	slog.Error("omp publish dialog", "agent_id", a.AgentID(), "request_id", head.ID, "error", err)
	if current {
		a.cancelDialog(head.ID)
	}
}

// recordPlanApproval reads the full plan file of a plan-approval dialog (falling
// back to the body snippet inside the dialog title), saves it on the session, and
// persists an assembled plan row in the transcript. Returns the plan text so the
// published control request carries it for Clear Context execution.
func (a *Agent) recordPlanApproval(head dialogHeader) string {
	var plan string
	if strings.TrimSpace(head.PlanFilePath) != "" {
		var err error
		plan, err = providerkit.ReadPlanFile(head.PlanFilePath)
		if err != nil {
			slog.Warn("omp plan file not readable", "agent_id", a.AgentID(), "error", err)
		}
	}
	if strings.TrimSpace(plan) == "" {
		plan = planBodyFromTitle(head.Title)
	}
	if strings.TrimSpace(plan) == "" {
		return ""
	}
	providerkit.SavePlan(a.sink, plan)
	raw, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindPlan, plan, agent.MessageCompletionComplete)
	if err == nil {
		err = a.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}, agent.SpanInfo{})
	}
	if agent.OutputFailed(err) {
		slog.Error("omp persist plan", "agent_id", a.AgentID(), "error", err)
	}
	return plan
}

// forgetOpenDialog drops a dialog that omp no longer waits on: the reader answered
// it, omp withdrew it, or the worker cancelled it.
func (a *Agent) forgetOpenDialog(id string) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if pending := a.openDialogs[id]; pending != nil {
		pending.publicationOnce.Do(func() { close(pending.publicationDone) })
	}
	delete(a.openDialogs, id)
}

// approvePendingDialogs claims native tool approvals under the current policy.
// Extension dialogs and the question bridge keep their own answers.
func (a *Agent) approvePendingDialogs() {
	a.Mu.Lock()
	if a.StoppedLocked() {
		a.Mu.Unlock()
		return
	}
	claimed := make(map[string]*pendingDialog)
	var publish []*pendingDialog
	for id, pending := range a.openDialogs {
		if !pending.ready || pending.answering {
			continue
		}
		if a.approvalMode == contracts.OhMyPiApprovalModeYolo && pending.header.isToolApproval() && !pending.automaticFailed {
			pending.answering = true
			claimed[id] = pending
		} else if !pending.published {
			pending.ready = false
			publish = append(publish, pending)
		}
	}
	a.Mu.Unlock()
	for _, pending := range publish {
		a.publishRegisteredDialog(pending)
	}
	for id, pending := range claimed {
		err := a.answerDialog(id, contracts.OhMyPiApprovalDialogApprove)
		a.finishDialogAnswer(pending, err, true)
		if err != nil {
			slog.Warn("omp could not approve a pending tool", "request_id", id, "error", err)
		}
	}
}

func (a *Agent) finishDialogAnswer(pending *pendingDialog, err error, automatic bool) {
	id := pending.header.ID
	a.Mu.Lock()
	current := a.openDialogs[id] == pending
	retire := err == nil || errors.Is(err, agent.ErrDeliveryUncertain) || a.StoppedLocked()
	published := pending.published
	if current {
		if retire {
			delete(a.openDialogs, id)
			pending.publicationOnce.Do(func() { close(pending.publicationDone) })
		} else {
			pending.answering = false
			pending.automaticFailed = pending.automaticFailed || automatic
			if !published {
				pending.ready = false
			}
		}
	}
	a.Mu.Unlock()
	if !current {
		return
	}
	if retire {
		a.dialogDeadlines.Disarm(id)
		if automatic && published {
			a.sink.CancelControlRequest(id)
		}
	} else if !published {
		a.publishRegisteredDialog(pending)
	}
}

// settleOpenDialogs answers each dialog that omp still waits on with a
// cancellation, and withdraws its card.
//
// Interrupt calls it, for a user stop and for a preemption alike. omp's abort
// settles each dialog of the run that it stops, and withdraws each one with a
// `cancel` frame. omp runs the handler of an extension command outside any run and
// with no abort signal (omp's `AgentSession.#tryExecuteExtensionCommand`), so the
// abort leaves a dialog of that handler waiting. A user stop withdraws every card
// of the agent, and a preemption waits for the turn to end. Without this answer,
// omp waits on a dialog that nobody can answer, the command never ends, and the
// turn that the command armed keeps the agent busy.
func (a *Agent) settleOpenDialogs() {
	a.Mu.Lock()
	if a.StoppedLocked() {
		// A stopped process answers nothing, and its own path withdraws the cards.
		a.Mu.Unlock()
		return
	}
	ids := make([]string, 0, len(a.openDialogs))
	for id, pending := range a.openDialogs {
		if !pending.answering {
			ids = append(ids, id)
		}
		pending.publicationOnce.Do(func() { close(pending.publicationDone) })
	}
	clear(a.openDialogs)
	a.Mu.Unlock()
	// Answer in a stable order, so one interrupt always writes the same frames.
	slices.Sort(ids)
	for _, id := range ids {
		a.cancelDialog(id)
		a.withdrawDialog(id)
	}
}

// cancelDialog answers one dialog with a cancellation.
func (a *Agent) cancelDialog(id string) {
	answer, err := cancelResponse(id)
	if err != nil {
		slog.Error("omp encode dialog cancellation", "agent_id", a.AgentID(), "error", err)
		return
	}
	if err := a.Process.SendRawInput(answer.Content, agent.StopContext{}); err != nil {
		slog.Warn("omp send dialog cancellation", "agent_id", a.AgentID(), "request_id", id, "error", err)
	}
}

// answerDialog answers one dialog with a value, as the yolo mode does for a
// tool approval.
func (a *Agent) answerDialog(id, value string) error {
	answer, err := valueResponse(id, value)
	if err != nil {
		return err
	}
	return a.Process.SendRawInput(answer.Content, agent.StopContext{})
}

// withdrawDialog cancels the control request of a dialog omp no longer waits for.
// omp sends `cancel` when the run was aborted, the dialog's deadline answers a
// dialog that omp timed out itself (see publishDialog), and an interrupt answers a
// dialog that the abort left open (see settleOpenDialogs).
func (a *Agent) withdrawDialog(targetID string) {
	if targetID == "" {
		return
	}
	a.Mu.Lock()
	wasPlanApproval := a.openDialogs[targetID] != nil && a.openDialogs[targetID].header.isPlanApproval()
	a.Mu.Unlock()
	a.dialogDeadlines.Disarm(targetID)
	a.forgetOpenDialog(targetID)
	a.sink.CancelControlRequest(targetID)
	if wasPlanApproval {
		a.stateRefresh.schedule(a)
	}
}

// takePlanApprovalPendingRefresh reports and clears whether a plan-approval
// answer is waiting for a post-tool get_state refresh.
func (a *Agent) takePlanApprovalPendingRefresh() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.planApprovalPendingRefresh {
		return false
	}
	a.planApprovalPendingRefresh = false
	a.planApprovalRefreshCallID = ""
	return true
}

// takePlanApprovalPendingRefreshForTool consumes the pending refresh only when the
// ended tool matches the plan-approval dialog's tool call ID (or when no call ID
// was associated with the dialog). Other concurrent tool calls leave it armed for
// the matching tool or the agent_end fallback.
func (a *Agent) takePlanApprovalPendingRefreshForTool(callID string) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.planApprovalPendingRefresh {
		return false
	}
	if a.planApprovalRefreshCallID != "" && callID != a.planApprovalRefreshCallID {
		return false
	}
	a.planApprovalPendingRefresh = false
	a.planApprovalRefreshCallID = ""
	return true
}

// dialogSource returns the transcript row sequence and span ID of the tool call
// that a dialog belongs to (dialogCall). The control request carries the
// call's row so that the prompt can read the call's arguments: an approval
// shows them (approvalArgs), and a form shows the call's instruction
// (askInstruction).
//
// It returns (0, "") for any other dialog, and for a call that it cannot tell
// apart from another. It returns (0, callID) when the call's row cannot be
// read (callRow).
func (a *Agent) dialogSource(head dialogHeader) (int64, string) {
	callID := a.dialogCall(head)
	if callID == "" {
		return 0, ""
	}
	return a.callRow(callID), callID
}

// dialogCall returns the id of the tool call that a dialog belongs to: the
// `ask` call that a form asks for (formCall), or the call that a tool approval
// asks about (approvalCall). It returns "" for any other dialog, and for a
// call that it cannot tell apart from another.
func (a *Agent) dialogCall(head dialogHeader) string {
	if head.Method == contracts.OhMyPiDialogMethodForm {
		return a.formCall(head.HTML)
	}
	return a.approvalCall(head)
}

// callRow returns the transcript row sequence of the start frame of a call
// that runs. A model can use the ID of an earlier call again, so the last row
// of the ID counts, and only when it holds this start frame. Otherwise it
// returns 0, as for a start that the output queue still holds, so a request
// states no row rather than a wrong one.
func (a *Agent) callRow(callID string) int64 {
	a.Mu.Lock()
	tool := a.rootConversationLocked().tools[callID]
	a.Mu.Unlock()
	stored, err := a.sink.ReadToolResult(callID)
	if err != nil {
		slog.Warn("omp read the tool call of a dialog", "agent_id", a.AgentID(), "tool_call_id", callID, "error", err)
		return 0
	}
	if tool == nil || stored == nil || !bytes.Equal(stored.Content.Original, tool.StartFrame) {
		return 0
	}
	return stored.Seq
}

// attachLateCall states a call on the dialog that it belongs to, when the
// dialog arrived before the call started. omp 19.6.0 sends the form of an
// `ask` call before the call's tool_execution_start, and an approval can also
// arrive first, so publishRegisteredDialog finds no call and publishes the
// dialog with none. When the call starts, the dialog is published again with
// the call and its row, which the prompt reads (askInstruction,
// approvalArgs). A repeated announcement of the same request keeps its claim
// (agent.ControlServices).
//
// The call goes only to a dialog that it certainly belongs to:
//
//   - A form: exactly one call in progress asks its markup (formCall), and
//     exactly one open form that states no call shows the markup.
//   - An approval that states the ID of its call: the call with that ID.
//   - Any other approval states only the name of its tool, so exactly one call of
//     that tool runs (approvalCall), and exactly one such approval of that
//     tool is open without a call.
//
// Any other dialog keeps no call: a call that starts later can belong to
// another dialog.
func (a *Agent) attachLateCall(callID string) {
	for _, dialog := range a.lateCallDialogs(callID) {
		a.attachDialogToCall(dialog, callID)
	}
}

// lateCallKey is the group of dialogs that one late call can belong to: the
// forms of one markup, the approval that states one call, or the approvals of one
// tool that state no call. It reports false for any other dialog.
func lateCallKey(head dialogHeader) (string, bool) {
	if head.Method == contracts.OhMyPiDialogMethodForm {
		return "form\x00" + head.HTML, true
	}
	tool := head.approvalTool()
	switch {
	case tool == "":
		return "", false
	case head.ToolCallID != "":
		return "call\x00" + head.ToolCallID, true
	default:
		return "approval\x00" + tool, true
	}
}

// lateCallDialogs returns each open dialog that states no call and that
// callID belongs to: the one dialog of its group (lateCallKey), whose one
// call in progress (dialogCall) is callID. A group of two or more dialogs
// gets no call.
func (a *Agent) lateCallDialogs(callID string) []*pendingDialog {
	a.Mu.Lock()
	groups := make(map[string][]*pendingDialog)
	for _, pending := range a.openDialogs {
		// A dialog whose publication has not run yet counts too: the
		// publication, which attachMu orders after this one, finds the call.
		if pending.callID != "" {
			continue
		}
		if key, ok := lateCallKey(pending.header); ok {
			groups[key] = append(groups[key], pending)
		}
	}
	a.Mu.Unlock()
	var dialogs []*pendingDialog
	for _, group := range groups {
		if len(group) == 1 && a.dialogCall(group[0].header) == callID {
			dialogs = append(dialogs, group[0])
		}
	}
	return dialogs
}

// attachDialogToCall publishes a dialog again with the call that it belongs
// to (attachLateCall). attachMu orders the publication with the reader's
// answer, so an answered dialog is never announced again, and omp's
// withdrawal during the publication cancels the new announcement.
func (a *Agent) attachDialogToCall(dialog *pendingDialog, callID string) {
	dialog.attachMu.Lock()
	defer dialog.attachMu.Unlock()
	id := dialog.header.ID
	a.Mu.Lock()
	waiting := a.openDialogs[id] == dialog && dialog.published && !dialog.answering && dialog.callID == "" && !a.StoppedLocked()
	payload := dialog.payload
	a.Mu.Unlock()
	if !waiting {
		return
	}
	err := a.sink.PublishControlRequest(agent.ControlRequest{
		RequestID:      id,
		Payload:        payload,
		SourceSeq:      a.callRow(callID),
		SpanID:         callID,
		AgentSessionID: dialog.replyReceipt.SessionID,
		NativeTurnID:   dialog.replyReceipt.TurnID,
	})
	if err != nil {
		// The service keeps the first announcement when a publication fails,
		// so the reader can still answer the dialog, which states no call.
		slog.Warn("omp state the call of a dialog", "agent_id", a.AgentID(), "request_id", id, "tool_call_id", callID, "error", err)
		return
	}
	a.Mu.Lock()
	current := a.openDialogs[id] == dialog && !a.StoppedLocked()
	if current {
		dialog.callID = callID
	}
	a.Mu.Unlock()
	if !current {
		// omp withdrew the dialog, or an automatic answer settled it, during
		// the publication, after it cancelled the first announcement.
		a.sink.CancelControlRequest(id)
	}
}

// formCall returns the id of the `ask` call that asks a form: the one call of
// the root conversation in progress whose `html` argument is the form. omp
// passes that argument to the form dialog unchanged (`AskTool.execute`). It
// returns "" when no call or more than one call asks the form, as for a form
// that an extension raised.
func (a *Agent) formCall(markup string) string {
	return a.uniqueRootCall(func(tool *toolState) bool {
		if tool.ToolName != contracts.OhMyPiToolAsk {
			return false
		}
		var args contracts.OhMyPiAskArguments
		return json.Unmarshal(tool.Args, &args) == nil && args.HTML == markup
	})
}

// approvalCall returns the id of the tool call that a tool approval dialog
// asks about, or "" for a dialog that is no approval.
//
// A dialog that states the ID of its call decides alone: while that call does not run, or runs
// another tool, it returns "".
//
// Otherwise omp's approval dialog states only the tool NAME in its title ("Allow tool: bash").
// omp sends it after the call's tool_execution_start, so the
// call is one of the calls in progress: when exactly one call of that name
// runs, it is the one. With two or more, it returns "".
func (a *Agent) approvalCall(head dialogHeader) string {
	name := head.approvalTool()
	if name == "" {
		return ""
	}
	if head.ToolCallID != "" {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		if tool := a.rootConversationLocked().tools[head.ToolCallID]; tool != nil && tool.ToolName == name {
			return head.ToolCallID
		}
		return ""
	}
	return a.uniqueRootCall(func(tool *toolState) bool { return tool.ToolName == name })
}

// uniqueRootCall returns the id of the one call in progress of the root
// conversation that matches, or "" when no call or more than one call matches.
func (a *Agent) uniqueRootCall(matches func(*toolState) bool) string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	callID := ""
	for id, tool := range a.rootConversationLocked().tools {
		if tool == nil || !matches(tool) {
			continue
		}
		if callID != "" {
			return ""
		}
		callID = id
	}
	return callID
}

// SendRawInput writes one answer to omp.
//
// An answer to a dialog reaches omp only while omp still waits on that dialog.
// Every other frame reaches omp unchanged.
func (a *Agent) SendRawInput(input agent.RawInput) error {
	data, stop := input.Data, input.Stop
	var head struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(data, &head) == nil {
		switch head.Type {
		case contracts.OhMyPiEventExtensionUIResponse:
			a.Mu.Lock()
			pending := a.openDialogs[head.ID]
			unpublished := pending != nil && pending.ready && !pending.published
			a.Mu.Unlock()
			if pending == nil || unpublished {
				return fmt.Errorf("%w: the omp dialog no longer waits for a manual answer", agent.ErrControlRequestNotPending)
			}
			select {
			case <-pending.publicationDone:
			case <-a.Context().Done():
				return a.Context().Err()
			}
			pending.attachMu.Lock()
			a.Mu.Lock()
			if a.openDialogs[head.ID] != pending || pending.answering || !pending.published {
				a.Mu.Unlock()
				pending.attachMu.Unlock()
				return fmt.Errorf("%w: the omp dialog no longer waits for a manual answer", agent.ErrControlRequestNotPending)
			}
			pending.answering = true
			isPlanApproval := pending.header.isPlanApproval()
			planCallID := pending.callID
			if planCallID == "" {
				planCallID = pending.header.ToolCallID
			}
			a.Mu.Unlock()
			pending.attachMu.Unlock()
			err := a.Process.SendRawInput(data, stop)
			a.finishDialogAnswer(pending, err, false)
			if err == nil && isPlanApproval {
				a.Mu.Lock()
				active := a.activityStateLocked().Active
				if active {
					a.planApprovalPendingRefresh = true
					a.planApprovalRefreshCallID = planCallID
				}
				a.Mu.Unlock()
				if !active {
					a.stateRefresh.schedule(a)
				}
			}
			return err
		}
	}
	return a.Process.SendRawInput(data, stop)
}
