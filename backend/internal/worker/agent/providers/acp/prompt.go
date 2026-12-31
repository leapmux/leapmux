package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SendInput starts one prompt. The worker queue holds later input until this prompt ends.
func (b *Base) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(b.sendPreparedPromptForSession(nil, input, nil, id.Generate()))
}

// SendPreparedPrompt keeps preparation and the prompt write in one session.
func (b *Base) SendPreparedPrompt(content string, attachments []*leapmuxv1.Attachment, prepare func(string) error) error {
	_, err := b.sendPreparedPromptForSession(nil, agent.Input{Text: content, Attachments: attachments}, prepare, "")
	return err
}

// The response wait runs separately and does not hold sessionMu.
func (b *Base) sendPreparedPromptForSession(expected *string, input agent.Input, prepare func(string) error, inputID string) (agent.NativeInputReceipt, error) {
	if b.inputAdmissionClosed() {
		return agent.NativeInputReceipt{}, errors.New("agent is stopped")
	}
	releaseOperation, operationErr := b.rootCallbacks.acquire()
	if operationErr != nil {
		return agent.NativeInputReceipt{}, operationErr
	}
	transferred := false
	defer func() {
		if !transferred {
			releaseOperation()
		}
	}()
	b.sessionMu.Lock()
	sessionLocked := true
	unlockSession := func() {
		if sessionLocked {
			sessionLocked = false
			b.sessionMu.Unlock()
		}
	}
	defer unlockSession()
	// turnMu comes before b.Mu, as in BeginAgentTurn. The prompt becomes active
	// while turnMu holds the buffer, so a chunk that the reader adds goes either
	// to the output before the prompt or to the prompt, never to both.
	b.turnMu.Lock()
	b.Mu.Lock()
	sessionID, err := b.claimPromptLocked(expected)
	b.Mu.Unlock()
	if err != nil {
		b.turnMu.Unlock()
		return agent.NativeInputReceipt{}, err
	}
	var receipt agent.NativeInputReceipt
	if inputID != "" {
		receipt = agent.NativeInputReceipt{SessionID: sessionID, InputID: inputID, TurnID: inputID}
	}
	turn := b.takeUnownedOutputLocked()
	b.preparePriorTextLocked(&turn)
	target := b.openRootTranscriptLocked(sessionID, false, nil, receipt)
	b.rootTarget, b.promptTarget = target, target
	b.turnMu.Unlock()
	b.persistUnownedText(turn)
	b.notePromptActive()
	if err := target.prepare(); err != nil {
		b.finishUnsentPrompt(sessionID)
		return agent.NativeInputReceipt{}, err
	}
	if b.hooks.PromptPrepared != nil {
		b.hooks.PromptPrepared()
	}
	if prepare != nil {
		if err := prepare(sessionID); err != nil {
			b.finishUnsentPrompt(sessionID)
			return agent.NativeInputReceipt{}, err
		}
	}
	submitNative, err := b.sendOwnedPromptDetachedLocked(sessionID, target, input, releaseOperation)
	if err != nil {
		if b.ownsUnsentPrompt(sessionID, target) {
			b.finishUnsentPrompt(sessionID)
		}
		return agent.NativeInputReceipt{}, err
	}
	if submitNative != nil {
		// Release sessionMu before running a native HTTP transport that may wait
		// for daemon readiness or admission polling, so Interrupt, ClearContext,
		// and prompt completion callbacks never stall on sessionMu.
		unlockSession()
		if err := submitNative(); err != nil {
			b.sessionMu.RLock()
			if b.CurrentSessionID() == sessionID {
				b.finishUnsentPrompt(sessionID)
			}
			b.sessionMu.RUnlock()
			return agent.NativeInputReceipt{}, err
		}
	}
	transferred = true
	return receipt, nil
}

// claimPromptLocked checks that a prompt can start in the current session, and
// marks the prompt active. expected, when set, is the session that the input
// was written for. It returns the session of the prompt. The caller holds b.Mu.
func (b *Base) claimPromptLocked(expected *string) (string, error) {
	if err := providerkit.CheckInputSession(expected, b.sessionID); err != nil {
		return "", err
	}
	if b.sessionClosed {
		return "", fmt.Errorf("restart the agent to %w", ErrSessionNotResumed)
	}
	if b.sessionID == "" {
		return "", fmt.Errorf("agent has no active session")
	}
	if b.inputAdmissionClosedLocked() {
		return "", fmt.Errorf("agent is stopped")
	}
	if b.promptActive {
		return "", agent.ErrAgentBusy
	}
	b.promptActive = true
	return b.sessionID, nil
}

func (b *Base) finishPromptRequest(sessionID string, response json.RawMessage, err error) {
	b.turnMu.Lock()
	target, request := b.promptTarget, b.rootPromptRequest
	b.turnMu.Unlock()
	b.finishOwnedPromptRequest(sessionID, target, request, response, err)
}

func (b *Base) turnEndCompletion(frame json.RawMessage) agent.MessageCompletion {
	if b.hooks.TurnEndCompletion != nil {
		if completion := b.hooks.TurnEndCompletion(frame); completion != "" {
			return completion
		}
	}
	if acpStopReason(frame) == contracts.ACPStopReasonCancelled {
		return agent.MessageCompletionInterrupted
	}
	return agent.MessageCompletionComplete
}

func (b *Base) isCancelledTurnEnd(frame json.RawMessage) bool {
	return b.turnEndCompletion(frame) == agent.MessageCompletionInterrupted
}

func (b *Base) finishOwnedPromptRequest(sessionID string, target *acpTranscriptTarget, request *acpRootPromptRequest, response json.RawMessage, err error) {
	// Flush registry closes queued by PromptEnded or incomplete-tool cleanup
	// immediately after releasing sessionMu, because checkRegistryPublicationLocks
	// defers flushes while sessionMu is held.
	defer b.FlushRegistryObservations()
	b.sessionMu.RLock()
	defer b.sessionMu.RUnlock()
	// The reader must finish accepting each tool before the callback detaches its state.
	// Capture and archive recovery run after these locks release.
	b.sessionUpdates.mu.Lock()
	b.turnMu.Lock()
	if !b.ownsRootPromptEndLocked(sessionID, target, request) {
		b.turnMu.Unlock()
		b.sessionUpdates.mu.Unlock()
		return
	}
	b.Mu.Lock()
	cancelled := b.isCancelledTurnEnd(response)
	stopped := b.StoppedLocked() || b.interruptRequested || cancelled
	b.Mu.Unlock()
	turn := b.takeRootPromptLocked(!stopped)
	b.turnMu.Unlock()
	b.sessionUpdates.mu.Unlock()
	var requestID string
	if request != nil {
		requestID = request.requestID
	}
	if requestID == "" {
		requestID = id.Generate()
	}
	var ending PromptEnding
	if b.hooks.PromptEnded != nil {
		ending = b.hooks.PromptEnded(PromptOutcome{
			Err:        err,
			Stopped:    stopped,
			StopReason: acpStopReason(response),
			Response:   response,
			RequestID:  requestID,
		})
	}
	proof := proveACPInputReply(request, turn, response, err, stopped)
	switch {
	case err == nil && response != nil:
		textCompletion, incomplete := b.turnOutputCompletions(stopped)
		b.finishRootSnapshot(turn, textCompletion, incomplete, RootTranscriptPromptEnded, func(writer agent.TranscriptServices, count int) {
			b.persistPromptResponseTo(writer, proof.endRecord(response), count, sessionID, stopped)
		})
	case err == nil || stopped:
		resetDone := false
		var persistEnd func(agent.TranscriptServices, int)
		if stopped {
			persistEnd = func(writer agent.TranscriptServices, count int) {
				resetDone = true
				b.persistPromptResponseTo(writer, agent.TurnEndWithoutFrame(agent.MessageCompletionInterrupted), count, sessionID, true)
			}
		}
		b.finishRootSnapshot(turn, agent.MessageCompletionInterrupted, agent.MessageCompletionInterrupted, RootTranscriptPromptEnded, persistEnd)
		if stopped && !resetDone {
			b.resetCompletedRootSpans(sessionID, true)
		}
	default:
		b.finishFailedRootSnapshot(turn, err, ending)
	}
	if proof.retirement != leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNSPECIFIED {
		b.retireInputReply(proof.receipt, proof.retirement)
		b.retireSharedInputs(turn.endingAdmission, proof.retirement)
	}
	if stopped {
		b.releaseAwaitedTerminals()
	}
	b.endTurn(sessionID)
}

// PreparedPrompt carries the validated session and prompt blocks before
// JSON-RPC encoding. Native transports read SessionID and Blocks directly
// without marshaling large base64 attachments into JSON; callers falling back
// to ACP call MarshalParams.
type PreparedPrompt struct {
	SessionID string
	Blocks    []map[string]any
	fields    map[string]any
	params    json.RawMessage
}

// MarshalParams encodes the prepared prompt as ACP session/prompt JSON-RPC params.
func (p *PreparedPrompt) MarshalParams() (json.RawMessage, error) {
	if p.params != nil {
		return p.params, nil
	}
	fields := p.fields
	if fields == nil {
		fields = map[string]any{
			"sessionId": p.SessionID,
			"prompt":    p.Blocks,
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("marshal ACP prompt params: %w", err)
	}
	p.params = raw
	return raw, nil
}

func (b *Base) detachedPromptSender(handle func(json.RawMessage, error)) func(PreparedPrompt) error {
	return func(prepared PreparedPrompt) error {
		params, err := prepared.MarshalParams()
		if err != nil {
			return err
		}
		return b.SendDetachedRequest(MethodSessionPrompt, params, providerkit.DetachedRequestOptions{}, handle)
	}
}

// SendPromptDetached keeps validation and the write in the captured root session.
func (b *Base) SendPromptDetached(sessionID, content string, attachments []*leapmuxv1.Attachment, handle func(json.RawMessage, error)) error {
	return b.SendPromptDetachedUsing(sessionID, agent.Input{Text: content, Attachments: attachments}, b.detachedPromptSender(handle))
}

// SendPromptDetachedUsing prepares a root prompt for a caller-owned transport.
// The sender receives the prepared prompt under the session lease. It submits
// the prompt and returns before waiting for the turn to complete.
func (b *Base) SendPromptDetachedUsing(sessionID string, input agent.Input, send func(PreparedPrompt) error) error {
	if b.inputAdmissionClosed() {
		return errors.New("agent is stopped")
	}
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()
	b.Mu.Lock()
	err := providerkit.CheckInputSession(&sessionID, b.sessionID)
	stopped := b.inputAdmissionClosedLocked()
	b.Mu.Unlock()
	if err != nil {
		return err
	}
	if stopped {
		return fmt.Errorf("agent is stopped")
	}
	prepared, plan, err := b.prepareDetachedPromptLocked(sessionID, input, nil)
	if err != nil {
		return err
	}
	if plan.HasPDFs() {
		b.sessionMu.Unlock()
		writeErr := plan.Write()
		b.sessionMu.Lock()
		if writeErr != nil {
			return writeErr
		}
		b.Mu.Lock()
		stopped := b.inputAdmissionClosedLocked()
		err = providerkit.CheckInputSession(&sessionID, b.sessionID)
		b.Mu.Unlock()
		if stopped {
			return fmt.Errorf("agent is stopped")
		}
		if err != nil {
			return err
		}
		if err := b.writeDeferredOptionsBeforePrompt(sessionID); err != nil {
			return err
		}
	}
	return send(prepared)
}

func (b *Base) prepareDetachedPromptLocked(sessionID string, input agent.Input, target *acpTranscriptTarget) (PreparedPrompt, providerkit.PDFInput, error) {
	plan, blocks, err := b.preparePromptBlocks(sessionID, input)
	if err != nil {
		return PreparedPrompt{}, providerkit.PDFInput{}, err
	}
	fields := map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}
	if b.hooks.PromptParams != nil {
		b.hooks.PromptParams(fields)
	}
	prepared := PreparedPrompt{
		SessionID: sessionID,
		Blocks:    blocks,
		fields:    fields,
	}
	if target != nil {
		if b.hooks.PromptParams != nil || target.transcript != nil {
			params, err := prepared.MarshalParams()
			if err != nil {
				return PreparedPrompt{}, providerkit.PDFInput{}, err
			}
			var sent struct {
				SessionID string          `json:"sessionId"`
				Prompt    json.RawMessage `json:"prompt"`
			}
			if err := json.Unmarshal(params, &sent); err != nil {
				return PreparedPrompt{}, providerkit.PDFInput{}, err
			}
			if sent.SessionID != target.sessionID {
				return PreparedPrompt{}, providerkit.PDFInput{}, errors.New("the prepared ACP prompt belongs to another session")
			}
			trimmed := bytes.TrimSpace(sent.Prompt)
			if len(trimmed) == 0 || trimmed[0] != '[' {
				return PreparedPrompt{}, providerkit.PDFInput{}, errors.New("the prepared ACP prompt is not a block array")
			}
			if target.transcript != nil {
				var selected []json.RawMessage
				if err := json.Unmarshal(trimmed, &selected); err != nil {
					return PreparedPrompt{}, providerkit.PDFInput{}, err
				}
				// Unmarshal copies each raw value. The provider cannot mutate the packet.
				if err := target.transcript.PrepareInput(selected); err != nil {
					return PreparedPrompt{}, providerkit.PDFInput{}, err
				}
			}
		} else {
			if sessionID != target.sessionID {
				return PreparedPrompt{}, providerkit.PDFInput{}, errors.New("the prepared ACP prompt belongs to another session")
			}
			if blocks == nil {
				return PreparedPrompt{}, providerkit.PDFInput{}, errors.New("the prepared ACP prompt is not a block array")
			}
		}
	}
	if err := b.writeDeferredOptionsBeforePrompt(sessionID); err != nil {
		return PreparedPrompt{}, providerkit.PDFInput{}, err
	}
	return prepared, plan, nil
}

// writeDeferredOptionsBeforePrompt runs under the prompt's exclusive session
// lease. The live settings batch cannot write during it because native writes
// take the corresponding read lease.
func (b *Base) writeDeferredOptionsBeforePrompt(sessionID string) error {
	b.Mu.Lock()
	writes := maps.Clone(b.options.deferredWrites)
	b.Mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(writes)) {
		if err := b.setConfigOptionForSession(sessionID, id, writes[id], false); err != nil {
			return fmt.Errorf("apply ACP option %s before the prompt: %w", id, err)
		}
	}
	return nil
}

// PlanPDFPromptBlocks validates attachments, plans PDF path uploads, and builds
// ACP prompt blocks without writing files yet. When validate is nil, it falls
// back to the provider's PDFPathPolicy hook.
func (b *Base) PlanPDFPromptBlocks(content string, attachments []*leapmuxv1.Attachment, validate func(agent.ClassifiedAttachment) error) (providerkit.PDFInput, []map[string]any, error) {
	classified := agent.ClassifyAttachments(attachments)
	if validate == nil {
		validate = b.hooks.PDFPathPolicy
	}
	if validate != nil {
		for _, att := range classified {
			if err := validate(att); err != nil {
				return providerkit.PDFInput{}, nil, err
			}
		}
	}
	plan, err := providerkit.PlanClassifiedPDFInput(b.WorkingDir(), content, classified)
	if err != nil {
		return providerkit.PDFInput{}, nil, err
	}
	return plan, BuildPromptBlocks(plan.Content, plan.Attachments), nil
}

// preparePromptBlocks keeps the provider's validation on the original bytes.
// The hook can rewrite the standard ACP blocks without decoding their blobs.
// Callers write any planned PDF files after releasing sessionMu.
func (b *Base) preparePromptBlocks(sessionID string, input agent.Input) (providerkit.PDFInput, []map[string]any, error) {
	classified := agent.ClassifyAttachments(input.Attachments)
	content := input.Text
	if b.hooks.MemoryBlock == nil {
		if input.Memory != "" && b.isRecognizedSlashCommand(input.Text) {
			content = providerkit.AppendInertMemory(input, b.hooks.MemoryReferences)
		} else {
			content = providerkit.JoinInertMemory(input, b.hooks.MemoryReferences)
		}
	}
	native := classified
	var plan providerkit.PDFInput
	if validate := b.hooks.PDFPathPolicy; validate != nil {
		for _, att := range classified {
			if err := validate(att); err != nil {
				return providerkit.PDFInput{}, nil, err
			}
		}
		var err error
		plan, err = providerkit.PlanClassifiedPDFInput(b.WorkingDir(), content, classified)
		if err != nil {
			return providerkit.PDFInput{}, nil, err
		}
		content = plan.Content
		native = plan.Attachments
	}
	blocks := BuildPromptBlocks(content, native)
	if b.hooks.PreparePrompt != nil {
		if err := b.hooks.PreparePrompt(sessionID, classified, blocks); err != nil {
			return providerkit.PDFInput{}, nil, err
		}
	}
	if b.hooks.MemoryBlock != nil && input.Memory != "" {
		blocks = append([]map[string]any{b.hooks.MemoryBlock(input.Memory)}, blocks...)
	}
	return plan, blocks, nil
}

// SendChildPromptDetached sends a prompt to an owned child session and
// returns without waiting for the turn. handle receives
// the answer when the turn ends. The provider's PromptParams hook does not
// run: it states the settings of the main session.
func (b *Base) SendChildPromptDetached(target ChildSessionTarget, content string, attachments []*leapmuxv1.Attachment, handle func(json.RawMessage, error)) error {
	return b.SendChildPromptDetachedUsing(target, content, attachments, b.detachedPromptSender(handle))
}

// SendChildPromptDetachedUsing prepares the prompt under the captured child's
// dispatch lease. The sender submits it without waiting for the turn to end.
func (b *Base) SendChildPromptDetachedUsing(target ChildSessionTarget, content string, attachments []*leapmuxv1.Attachment, send func(PreparedPrompt) error) error {
	if !target.valid() || b.inputAdmissionClosed() {
		return agent.ErrChildRouteNotReady
	}
	release, admitted := b.childDispatch.acquire(b.Context())
	if !admitted {
		return agent.ErrChildRouteNotReady
	}
	defer release()
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()
	childCurrent := func() bool {
		b.Mu.Lock()
		current := b.sessionID == target.RootSessionID && !b.inputAdmissionClosedLocked()
		b.Mu.Unlock()
		return current && b.childSessionRow(target.SessionID) == target.RowKey
	}
	if !childCurrent() {
		return agent.ErrChildRouteNotReady
	}
	plan, blocks, err := b.preparePromptBlocks(target.SessionID, agent.Input{Text: content, Attachments: attachments})
	if err != nil {
		return err
	}
	if plan.HasPDFs() {
		b.sessionMu.Unlock()
		writeErr := plan.Write()
		b.sessionMu.Lock()
		if writeErr != nil {
			return writeErr
		}
		if !childCurrent() {
			return agent.ErrChildRouteNotReady
		}
	}
	return send(PreparedPrompt{SessionID: target.SessionID, Blocks: blocks})
}

func (a *Base) SendInputForSession(sessionID string, input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(a.sendPreparedPromptForSession(&sessionID, input, nil, id.Generate()))
}

// BuildPromptBlocks converts text + classified attachments into ACP prompt
// blocks compatible with ACP agents.
func BuildPromptBlocks(content string, classified []agent.ClassifiedAttachment) []map[string]any {
	var prompt []map[string]any
	if content != "" {
		prompt = append(prompt, map[string]any{"type": "text", "text": content})
	}
	for _, attachment := range classified {
		if attachment.Kind == contracts.AttachmentMediaKindImage {
			prompt = append(prompt, map[string]any{
				"type":     "image",
				"mimeType": attachment.MIMEType,
				"data":     base64.StdEncoding.EncodeToString(attachment.Data),
				"uri":      attachment.Filename,
			})
			continue
		}

		resource := map[string]any{
			"uri":      attachment.Filename,
			"mimeType": attachment.MIMEType,
		}
		if attachment.Kind == contracts.AttachmentMediaKindText {
			resource["text"] = string(attachment.Data)
		} else {
			resource["blob"] = base64.StdEncoding.EncodeToString(attachment.Data)
		}
		prompt = append(prompt, map[string]any{
			"type":     "resource",
			"resource": resource,
		})
	}
	return prompt
}
