package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"runtime"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// LeapMux answers the prompt of a plain memory command in place of the user (memory.PlainCommand).
// Such a prompt stays hidden: no list, no activity, no Needs Attention, and no journal shows it. The
// result of the answer decides what comes next:
//
//   - The program took the answer: the chat gets the row of the answer, with its source. The Worker
//     tries again while it cannot write that row, because no client sees the request.
//   - The program did not get the answer: the request becomes visible, and the user answers it.
//   - Nobody knows: the request stays hidden, because the program perhaps has the answer. When the
//     program asks again, it still waits, so the user answers (controlRequestStore.noteAnswered).

// automaticAnswer is one answer of LeapMux in place of the user.
type automaticAnswer struct {
	agentID, requestID, claimToken string
	// optionID is the option that allows the command once.
	optionID string
}

// SetAutomaticAnswerFuncs lets the handler answer the prompt of a plain memory command. answer runs
// outside of every lock of the handler, and it must not wait for the program: a provider can hold the
// answer until the publication of the request returned. Call it before output processing starts.
func (h *OutputHandler) SetAutomaticAnswerFuncs(sharedMemoryOn func() bool, answer func(automaticAnswer)) {
	h.sharedMemoryOn, h.answerAutomatically = sharedMemoryOn, answer
}

// automaticOption returns the option that answers a request in place of the user, or "" for a request
// that the user must answer. A shell of Windows can read a command in another way.
func (s *agentOutputSink) automaticOption(request agent.ControlRequest, prompt *leapmuxv1.ControlPrompt) string {
	if runtime.GOOS == "windows" || request.NonBlocking || request.AutomaticAnswerFailed || s.h.answerAutomatically == nil {
		return ""
	}
	optionID := soleAllowOnce(prompt.GetPermission().GetOptions())
	if optionID == "" {
		return ""
	}
	command, ok := s.plugin.ShellCommandOf(s.h.automaticAnswerInput(s.plugin, s.agentID, request))
	if !ok || !memory.PlainCommand(command) || !s.h.sharedMemoryOn() {
		return ""
	}
	return optionID
}

// automaticAnswerInput is controlRequestInput for an answer in place of the user. It returns the row of
// a call only while the ID of the call has exactly one row. A model can give a later call the ID of an
// earlier one, and the user answers each request about such an ID.
func (h *OutputHandler) automaticAnswerInput(plugin agent.Provider, agentID string, request agent.ControlRequest) agent.ControlRequestInput {
	input := controlRequestInput(h.queries, plugin, agentID, request)
	// The count comes after the read, so it also sees a row that arrived meanwhile.
	onlyRow := func(spanID string, read func() (agent.MessageContent, bool)) (agent.MessageContent, bool) {
		row, found := read()
		if !found || spanID == "" {
			return agent.MessageContent{}, false
		}
		count, err := h.queries.CountAgentMessagesBySpanIDAndSource(bgCtx(), db.CountAgentMessagesBySpanIDAndSourceParams{
			AgentID: agentID, AgentSessionID: request.AgentSessionID, SpanID: spanID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		})
		if err != nil {
			slog.Warn("count the rows of a tool call", "agent_id", agentID, "span_id", spanID, "error", err)
		}
		if err != nil || count != 1 {
			return agent.MessageContent{}, false
		}
		return row, true
	}
	source, spanRequest := input.Source, input.SpanRequest
	input.Source = func() (agent.MessageContent, bool) { return onlyRow(request.SpanID, source) }
	input.SpanRequest = func(spanID string) (agent.MessageContent, bool) {
		return onlyRow(spanID, func() (agent.MessageContent, bool) { return spanRequest(spanID) })
	}
	return input
}

// soleAllowOnce returns the one option that allows the request once, or "" when none or several do.
func soleAllowOnce(options []*leapmuxv1.PermissionOption) string {
	found := ""
	for _, option := range options {
		if option.GetKind() != leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE {
			continue
		}
		if found != "" {
			return ""
		}
		found = option.GetOptionId()
	}
	return found
}

// putControl records a request that waits for an answer: a hidden one for LeapMux, and every other one
// for the user.
func (st *agentActivity) putControl(requestID string, control ownedControlRequest, hidden bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	into, from := &st.pendingControl, st.hiddenControl
	if hidden {
		into, from = &st.hiddenControl, st.pendingControl
	}
	delete(from, requestID)
	if *into == nil {
		*into = make(map[string]ownedControlRequest)
	}
	(*into)[requestID] = control
}

// showsControl reports whether the user sees this instance of a request.
func (st *agentActivity) showsControl(requestID, claimToken string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	control, ok := st.pendingControl[requestID]
	return ok && control.claimToken == claimToken
}

// forgetHiddenControl removes this instance of a hidden request, and reports whether it was there.
func (st *agentActivity) forgetHiddenControl(requestID, claimToken string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	control, ok := st.hiddenControl[requestID]
	if !ok || control.claimToken != claimToken {
		return false
	}
	delete(st.hiddenControl, requestID)
	return true
}

// revealControl shows a hidden request that LeapMux could not answer, so that the user answers it. It
// does nothing for a request that ended meanwhile.
func (h *OutputHandler) revealControl(answer automaticAnswer) {
	st, scope, release := h.lockControlMutation(answer.agentID, "")
	publication := controlPublication{}
	defer func() { h.finishControlPublication(st, answer.agentID, "", publication, release) }()
	record, ok := h.controls.reveal(answer.agentID, answer.requestID, answer.claimToken)
	if !ok {
		return
	}
	h.showControl(st, st.controlScope(answer.requestID, scope), record, &publication)
}

// controlScope returns the turn that a request belongs to, or fallback for an unknown request. A stop of the turn that
// asked must still end the request after the user gets it again.
func (st *agentActivity) controlScope(requestID string, fallback *activityScope) *activityScope {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, controls := range []map[string]ownedControlRequest{st.pendingControl, st.hiddenControl} {
		if control, ok := controls[requestID]; ok {
			return control.scope
		}
	}
	return fallback
}

// showControl shows a stored request to the user under its present claim. The caller holds the control mutation.
func (h *OutputHandler) showControl(st *agentActivity, scope *activityScope, record blockingControlRecord, publication *controlPublication) {
	st.putControl(record.RequestID, ownedControlRequest{claimToken: record.ClaimToken, scope: scope}, false)
	publication.activityChanged, publication.requested = true, true
	if record.NativeTurnID != "" || len(record.NativeInputIDs) > 0 {
		h.enqueueInputReplyChanged(record.AgentID)
	}
	sink := record.publisher.(*agentOutputSink)
	prepared, err := buildAgentControlRequest(h, sink.plugin, record.AgentID, sink.agentProvider, record.toStored().controlRequest(), record.ClaimToken)
	if err != nil {
		publication.recordFailure("could not read the control response state", "agent_id", record.AgentID, "request_id", record.RequestID, "error", err)
	}
	h.watcher.RecordAgentFact(record.AgentID, semanticevents.AgentFactInput{ControlRequest: prepared})
}

// startAutomaticAnswer answers in the background, because the provider can hold the answer until the
// publication of its request returned. A shutdown ends the program, so nobody waits for an answer then.
func (svc *Service) startAutomaticAnswer(answer automaticAnswer) {
	if !svc.beginCleanup() {
		return
	}
	go func() {
		defer svc.Cleanup.Done()
		svc.deliverAutomaticAnswer(answer)
	}()
}

func (svc *Service) deliverAutomaticAnswer(answer automaticAnswer) {
	response, err := svc.allowOnce(answer)
	switch response.GetState() {
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED:
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED:
		slog.Warn("could not record an automatic answer; the Worker tries again", "agent_id", answer.agentID, "request_id", answer.requestID, "error", response.GetError())
		svc.Output.controls.endAnswer(answer.agentID, answer.requestID, answer.claimToken)
		svc.recordAutomaticAnswerLater(db.GetControlResponseAnswerParams{AgentID: answer.agentID, RequestID: answer.requestID, ClaimToken: answer.claimToken})
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING:
		slog.Warn("no confirmed result of an automatic answer; the request stays hidden", "agent_id", answer.agentID, "request_id", answer.requestID, "state", response.GetState(), "error", response.GetError())
		svc.Output.controls.endAnswer(answer.agentID, answer.requestID, answer.claimToken)
	case leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNSPECIFIED:
		slog.Warn("could not answer the prompt of a memory command; the user answers it", "agent_id", answer.agentID, "request_id", answer.requestID, "reason", response.GetError(), "error", err)
		svc.Output.revealControl(answer)
	}
}

func (svc *Service) allowOnce(answer automaticAnswer) (*leapmuxv1.AnswerControlResponse, error) {
	row, err := svc.Queries.GetAgentByID(bgCtx(), answer.agentID)
	if err != nil {
		return nil, err
	}
	return svc.answerControlBy(row, &leapmuxv1.AnswerControlRequest{
		AgentId: answer.agentID, RequestId: answer.requestID, ClaimToken: answer.claimToken,
		Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{OptionId: answer.optionID}}},
	}, true)
}

const (
	automaticRecordRetryTag   = "automatic-answer-record"
	automaticRecordFirstRetry = time.Second
	automaticRecordLastRetry  = 10 * time.Minute
)

// recordAutomaticAnswerLater writes the row of an answer that the program took. It tries in the
// background until the write works or the Worker stops. The next Worker process continues
// (recordAutomaticAnswersAfterRestart).
func (svc *Service) recordAutomaticAnswerLater(key db.GetControlResponseAnswerParams) {
	if !svc.beginCleanup() {
		return
	}
	go func() {
		defer svc.Cleanup.Done()
		for delay := automaticRecordFirstRetry; ; delay = min(2*delay, automaticRecordLastRetry) {
			timer := svc.Clock.NewTimer(delay, automaticRecordRetryTag)
			select {
			case <-svc.setupContext.Done():
				timer.Stop(automaticRecordRetryTag)
				return
			case <-timer.C:
			}
			answer, err := svc.Queries.GetControlResponseAnswer(bgCtx(), key)
			if err == nil {
				err = svc.resumeControlResponseFinalization(bgCtx(), answer)
			}
			if err == nil || errors.Is(err, sql.ErrNoRows) {
				return
			}
			slog.Warn("could not record an automatic answer", "agent_id", key.AgentID, "request_id", key.RequestID, "error", err)
		}
	}()
}

// recordAutomaticAnswersAfterRestart records the automatic answers that the program took before the
// Worker ended.
func (svc *Service) recordAutomaticAnswersAfterRestart(ctx context.Context) {
	answers, err := svc.Queries.ListAutomaticAnswersAwaitingRecording(ctx, storedStateDelivered)
	if err != nil {
		slog.Warn("could not list the automatic answers without a row", "error", err)
		return
	}
	for _, answer := range answers {
		if err := svc.resumeControlResponseFinalization(ctx, answer); err != nil {
			slog.Warn("could not record an automatic answer", "agent_id", answer.AgentID, "request_id", answer.RequestID, "error", err)
			svc.recordAutomaticAnswerLater(db.GetControlResponseAnswerParams{AgentID: answer.AgentID, RequestID: answer.RequestID, ClaimToken: answer.ClaimToken})
		}
	}
}
