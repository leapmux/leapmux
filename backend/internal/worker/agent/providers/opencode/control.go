package opencode

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type openCodeControlOwner struct {
	nativeSessionID string
	sessionID       string
	sink            agent.ProviderServices
	// replyInputs checks which native inputs own a control's assistant message.
	replyInputs func(messageID string) []string
	// current reads captured session authority only. Callers do not hold the owner mutex when entering this registry.
	current func() bool
}

type openCodePendingControl struct {
	owner              openCodeControlOwner
	requestID          string
	nativeID           string
	instanceID         string
	kind               string
	sourceMessageID    string
	spanID             string
	payload            []byte
	order              uint64
	publishing         bool
	published          bool
	publicationFailed  bool
	answering          bool
	uncertain          bool
	attempt            uint64
	automaticAttempted bool
	// requiresPerson keeps Auto-approve from answering the permission.
	requiresPerson bool
	// A successful PUT leaves only the native acknowledgement pending.
	// This scope never contains the secret. The registry mutex protects it.
	savedScope string
}

type openCodeControls struct {
	mu              sync.Mutex
	ctx             context.Context
	rpc             openCodeRPC
	pending         map[string]*openCodePendingControl
	nextOrder       uint64
	autoApprove     bool
	closed          bool
	work            providerkit.CoalescingWork
	requestRecovery func()
}

func newOpenCodeControls(ctx context.Context, rpc openCodeRPC, requestRecovery func()) (*openCodeControls, error) {
	if ctx == nil || rpc.endpoint == nil || requestRecovery == nil {
		return nil, errors.New("OpenCode controls require context, transport, and recovery notification")
	}
	return &openCodeControls{ctx: ctx, rpc: rpc, pending: make(map[string]*openCodePendingControl), requestRecovery: requestRecovery}, nil
}

func openCodeControlKey(kind, sessionID, nativeID string) string {
	return "opencode:" + kind + ":" + sessionID + ":" + nativeID
}

// ControlRequestKey reads the key that register gives a stored native request
// (openCodeControlKey): its kind, the session that owns it, and its id. A
// permission states its session and its id itself, and a form states them in
// its `form`. register keys a request by the session of its owner, and
// publishPermission and publishForm refuse a request of another session, so
// the session that the request states is the owner's.
func (opencodeProvider) ControlRequestKey(payload []byte, _ string) (string, bool) {
	request, err := decodeOpenCodeControlEnvelope(payload)
	if err != nil {
		return "", false
	}
	var kind string
	var native struct {
		ID        string `json:"id"`
		SessionID string `json:"sessionID"`
	}
	switch request.Type {
	case contracts.OpenCodeNativeEventPermissionAsked:
		kind = "permission"
		if json.Unmarshal(request.Data, &native) != nil {
			return "", false
		}
	case contracts.OpenCodeNativeEventFormCreated:
		kind = "form"
		var data struct {
			Form json.RawMessage `json:"form"`
		}
		if json.Unmarshal(request.Data, &data) != nil || json.Unmarshal(data.Form, &native) != nil {
			return "", false
		}
	default:
		return "", false
	}
	if native.ID == "" || native.SessionID == "" {
		return "", false
	}
	return openCodeControlKey(kind, native.SessionID, native.ID), true
}

func (r *openCodeControls) publishPermission(owner openCodeControlOwner, raw json.RawMessage) error {
	permission, err := readOpenCodePermission(raw)
	if err != nil {
		return err
	}
	if permission.SessionID != owner.nativeSessionID {
		return errors.New("the OpenCode permission belongs to another owner")
	}
	reg := openCodeControlRegistration{
		owner:          owner,
		nativeID:       permission.ID,
		kind:           "permission",
		toolName:       permission.Action,
		eventType:      contracts.OpenCodeNativeEventPermissionAsked,
		data:           raw,
		requiresPerson: permission.requiresPerson(),
	}
	if permission.Source != nil {
		reg.sourceMessageID = permission.Source.MessageID
		reg.sourcePartID = permission.Source.ID
	}
	return r.register(reg)
}

func (r *openCodeControls) publishForm(owner openCodeControlOwner, raw json.RawMessage) error {
	form, err := readOpenCodeForm(raw)
	if err != nil {
		return err
	}
	if form.SessionID != owner.nativeSessionID {
		return errors.New("the OpenCode form belongs to another owner")
	}
	var metadata struct {
		Kind string `json:"kind"`
		Tool *struct {
			ID        string `json:"id"`
			MessageID string `json:"messageID"`
		} `json:"tool"`
	}
	if providerkit.RawPresent(form.Metadata) {
		if err := json.Unmarshal(form.Metadata, &metadata); err != nil {
			return err
		}
	}
	if form.SessionID == "global" && metadata.Kind != "mcp-elicitation" {
		return errors.New("the global OpenCode owner is only valid for an MCP elicitation")
	}
	toolName := metadata.Kind
	if toolName == "" {
		toolName = "form"
	}
	data, err := json.Marshal(map[string]json.RawMessage{"form": raw})
	if err != nil {
		return err
	}
	reg := openCodeControlRegistration{
		owner:     owner,
		nativeID:  form.ID,
		kind:      "form",
		toolName:  toolName,
		eventType: contracts.OpenCodeNativeEventFormCreated,
		data:      data,
	}
	if metadata.Tool != nil {
		reg.sourceMessageID = metadata.Tool.MessageID
		reg.sourcePartID = metadata.Tool.ID
	}
	return r.register(reg)
}

type openCodeControlRegistration struct {
	owner           openCodeControlOwner
	nativeID        string
	kind            string
	toolName        string
	sourceMessageID string
	sourcePartID    string
	eventType       string
	data            json.RawMessage
	requiresPerson  bool
}

func (r *openCodeControls) register(reg openCodeControlRegistration) error {
	owner := reg.owner
	if owner.sink == nil || owner.current == nil || owner.sessionID == "" {
		return errors.New("the OpenCode control has no publication owner")
	}
	header := map[string]any{"tool_name": reg.toolName}
	var spanID string
	if reg.sourceMessageID != "" {
		spanID = openCodeToolSpanID(reg.sourceMessageID, reg.sourcePartID)
		header["tool_use_id"] = spanID
	}
	payload, err := json.Marshal(map[string]any{"type": reg.eventType, "data": reg.data, "request": header})
	if err != nil {
		return err
	}
	key := openCodeControlKey(reg.kind, owner.nativeSessionID, reg.nativeID)
	var replaced *openCodePendingControl
	r.mu.Lock()
	if r.closed || !owner.current() {
		r.mu.Unlock()
		return agent.ErrControlRequestNotPending
	}
	if previous := r.pending[key]; previous != nil {
		if previous.owner.sessionID == owner.sessionID {
			retry := previous.publicationFailed && !previous.published && !previous.publishing && !previous.answering
			published := previous.published
			r.mu.Unlock()
			if published {
				return bindOpenCodeControlInputs(previous, resolveOpenCodeControlInputs(owner, reg.sourceMessageID))
			}
			if retry {
				return r.publish(previous)
			}
			return nil
		}
		if previous.answering {
			r.mu.Unlock()
			return errors.New("the previous OpenCode control owner still has a reply in flight")
		}
		replaced = previous
	}
	r.nextOrder++
	record := &openCodePendingControl{
		owner:           owner,
		requestID:       key,
		nativeID:        reg.nativeID,
		instanceID:      id.Generate(),
		kind:            reg.kind,
		sourceMessageID: reg.sourceMessageID,
		spanID:          spanID,
		payload:         payload,
		order:           r.nextOrder,
		requiresPerson:  reg.requiresPerson,
	}
	r.pending[key] = record
	automatic := r.autoApprove && record.autoApprovable()
	replacedPublished := replaced != nil && replaced.published
	r.mu.Unlock()
	if replacedPublished {
		replaced.owner.sink.CancelControlRequestInstance(replaced.requestID, replaced.instanceID)
	}
	if automatic {
		r.queueApprovals()
		return nil
	}
	return r.publish(record)
}

func (r *openCodeControls) publish(record *openCodePendingControl) error {
	r.mu.Lock()
	if r.closed || r.pending[record.requestID] != record || record.publishing || record.published || !record.owner.current() {
		r.mu.Unlock()
		return nil
	}
	record.publishing = true
	scope, automaticAttempted := record.savedScope, record.automaticAttempted
	r.mu.Unlock()
	inputIDs := resolveOpenCodeControlInputs(record.owner, record.sourceMessageID)
	payload := record.payload
	var err error
	if scope != "" {
		var envelope openCodeControlEnvelope
		if err = json.Unmarshal(payload, &envelope); err == nil {
			envelope.SavedScope = scope
			payload, err = json.Marshal(envelope)
		}
	}
	if err == nil {
		err = record.owner.sink.PublishControlRequest(agent.ControlRequest{
			AgentSessionID: record.owner.sessionID,
			NativeInputIDs: inputIDs,
			RequestID:      record.requestID,
			InstanceID:     record.instanceID,
			Payload:        payload,
			SpanID:         record.spanID,

			AutomaticAnswerFailed: automaticAttempted,
		})
	}
	r.mu.Lock()
	record.publishing = false
	current := r.pending[record.requestID] == record
	if err == nil {
		record.published = true
		record.publicationFailed = false
	} else {
		record.publicationFailed = true
	}
	withdraw := err == nil && !current
	reject := err != nil && current && !record.answering && !record.uncertain
	if reject {
		delete(r.pending, record.requestID)
	}
	automatic := err == nil && current && r.autoApprove && record.autoApprovable()
	r.mu.Unlock()
	if withdraw {
		record.owner.sink.CancelControlRequestInstance(record.requestID, record.instanceID)
	}
	if reject {
		return errors.Join(err, r.rejectNative(record))
	}
	if automatic {
		r.queueApprovals()
	}
	return err
}

func resolveOpenCodeControlInputs(owner openCodeControlOwner, messageID string) []string {
	if messageID == "" || owner.replyInputs == nil {
		return nil
	}
	return owner.replyInputs(messageID)
}

func bindOpenCodeControlInputs(record *openCodePendingControl, inputIDs []string) error {
	if len(inputIDs) == 0 {
		return nil
	}
	err := record.owner.sink.SetNativeControlInputs(agent.NativeControlInputs{
		SessionID: record.owner.sessionID, RequestID: record.requestID, InstanceID: record.instanceID, InputIDs: inputIDs,
	})
	if agent.OutputRetained(err) {
		return nil
	}
	return err
}

func (r *openCodeControls) autoApproveEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.autoApprove
}
func (r *openCodeControls) setAutoApprove(enabled bool) {
	r.mu.Lock()
	previous := r.autoApprove
	r.autoApprove = enabled
	var publish []*openCodePendingControl
	for _, record := range r.pending {
		if record.kind != "permission" {
			continue
		}
		if enabled && !previous {
			record.automaticAttempted = false
		}
		if !enabled && !record.published && !record.publishing && !record.answering {
			publish = append(publish, record)
		}
	}
	r.mu.Unlock()
	slices.SortFunc(publish, func(left, right *openCodePendingControl) int {
		return cmp.Compare(left.order, right.order)
	})
	for _, record := range publish {
		if err := r.publish(record); err != nil {
			slog.Error("OpenCode could not publish a permission after Auto-approve was disabled", "request_id", record.requestID, "error", err)
		}
	}
	if enabled {
		r.queueApprovals()
	}
}
func (r *openCodeControls) queueApprovals() { r.work.Run("permissions", r.approvePending) }

// autoApprovable reports whether Auto-approve may answer the request: a
// permission that no managed policy or plugin leaves to a person.
func (record *openCodePendingControl) autoApprovable() bool {
	return record.kind == "permission" && !record.requiresPerson
}

// autoApprovalReady requires the registry mutex.
func (record *openCodePendingControl) autoApprovalReady() bool {
	return record.autoApprovable() && !record.publishing && !record.answering && !record.uncertain && !record.automaticAttempted
}

func (r *openCodeControls) approvePending() {
	r.mu.Lock()
	if r.closed || !r.autoApprove {
		r.mu.Unlock()
		return
	}
	var candidates []*openCodePendingControl
	for _, record := range r.pending {
		if record.autoApprovalReady() {
			candidates = append(candidates, record)
		}
	}
	r.mu.Unlock()
	slices.SortFunc(candidates, func(left, right *openCodePendingControl) int {
		return cmp.Compare(left.order, right.order)
	})
	for _, selected := range candidates {
		r.mu.Lock()
		if r.closed || !r.autoApprove {
			r.mu.Unlock()
			return
		}
		if r.pending[selected.requestID] != selected || !selected.autoApprovalReady() || !selected.owner.current() {
			r.mu.Unlock()
			continue
		}
		selected.answering = true
		selected.automaticAttempted = true
		selected.attempt++
		r.mu.Unlock()
		err := r.send(selected, openCodeControlAnswer{RequestID: selected.requestID, Decision: contracts.OpenCodeNativePermissionDecisionOnce})
		if err != nil {
			r.mu.Lock()
			current := r.pending[selected.requestID] == selected
			r.mu.Unlock()
			slog.Warn("OpenCode could not confirm automatic approval", "request_id", selected.requestID, "error", err)
			if current {
				if publishErr := r.publish(selected); publishErr != nil {
					slog.Error("OpenCode could not publish the pending permission", "request_id", selected.requestID, "error", publishErr)
				}
			}
		}
	}
}

func (r *openCodeControls) answer(input agent.RawInput) error {
	raw := input.Data
	var header struct {
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return err
	}
	r.mu.Lock()
	record := r.pending[header.RequestID]
	if record == nil {
		r.mu.Unlock()
		return agent.ErrControlRequestNotPending
	}
	scope := record.savedScope
	r.mu.Unlock()
	if err := agent.ControlInstanceRefusal(record.instanceID, input.ControlInstanceID); err != nil {
		return err
	}
	answer, secret, err := record.readAnswer(raw, scope)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed || !record.owner.current() {
		r.mu.Unlock()
		return agent.ErrControlRequestNotPending
	}
	if current := r.pending[record.requestID]; current != record {
		r.mu.Unlock()
		if current != nil && current.instanceID != input.ControlInstanceID {
			return agent.ErrControlInstanceReplaced
		}
		return agent.ErrControlRequestNotPending
	}
	if record.uncertain {
		r.mu.Unlock()
		return agent.ErrDeliveryUncertain
	}
	if record.answering {
		r.mu.Unlock()
		return errors.New("the OpenCode control reply is already in flight")
	}
	record.answering = true
	record.attempt++
	r.mu.Unlock()
	if secret != nil {
		return r.sendEnvSecret(record, *secret)
	}
	if scope != "" && !answer.Cancel {
		return r.acknowledgeEnvSecret(record, scope)
	}
	return r.send(record, answer)
}

// reconcilePending repairs existing records from a complete native snapshot.
// A reply attempt or settlement after the read starts takes precedence. The
// snapshot never recreates a record that a newer observation removed.
func (r *openCodeControls) reconcilePending(kind, sessionID string) error {
	type observation struct {
		record  *openCodePendingControl
		attempt uint64
	}
	r.mu.Lock()
	observations := make([]observation, 0, len(r.pending))
	for _, record := range r.pending {
		if record.kind == kind && record.owner.nativeSessionID == sessionID && !record.answering {
			observations = append(observations, observation{record: record, attempt: record.attempt})
		}
	}
	r.mu.Unlock()
	slices.SortFunc(observations, func(left, right observation) int {
		return cmp.Compare(left.record.order, right.record.order)
	})
	var snapshot []json.RawMessage
	var err error
	switch kind {
	case "permission":
		snapshot, err = r.rpc.pendingPermissions(r.ctx, sessionID)
	case "form":
		snapshot, err = r.rpc.pendingForms(r.ctx, sessionID)
	default:
		return fmt.Errorf("unknown OpenCode control kind %q", kind)
	}
	if err != nil {
		return err
	}
	pending := make(map[string]bool, len(snapshot))
	for _, raw := range snapshot {
		if kind == "permission" {
			value, err := readOpenCodePermission(raw)
			if err != nil {
				return err
			}
			pending[value.ID] = true
		} else {
			value, err := readOpenCodeForm(raw)
			if err != nil {
				return err
			}
			pending[value.ID] = true
		}
	}
	r.mu.Lock()
	var retired, replacements []*openCodePendingControl
	for _, observation := range observations {
		record := observation.record
		if r.closed || r.pending[record.requestID] != record || record.attempt != observation.attempt || record.answering || !record.owner.current() {
			continue
		}
		if pending[record.nativeID] {
			if record.uncertain {
				replacement := &openCodePendingControl{
					owner: record.owner, requestID: record.requestID, nativeID: record.nativeID,
					instanceID: id.Generate(), kind: record.kind, sourceMessageID: record.sourceMessageID, spanID: record.spanID, payload: record.payload,
					order: record.order, automaticAttempted: record.automaticAttempted, requiresPerson: record.requiresPerson,
					savedScope: record.savedScope,
				}
				r.pending[record.requestID] = replacement
				replacements = append(replacements, replacement)
				if record.published {
					retired = append(retired, record)
				}
			}
			continue
		}
		delete(r.pending, record.requestID)
		if record.published {
			retired = append(retired, record)
		}
	}
	r.mu.Unlock()
	cancelOpenCodeControlInstances(retired)
	var publicationErr error
	for _, record := range replacements {
		publicationErr = errors.Join(publicationErr, r.publish(record))
	}
	return publicationErr
}

func (r *openCodeControls) send(record *openCodePendingControl, answer openCodeControlAnswer) error {
	var err error
	if record.kind == "permission" {
		err = r.rpc.replyPermission(r.ctx, record.owner.nativeSessionID, record.nativeID, answer.Decision, answer.Message)
	} else if answer.Cancel {
		err = r.rpc.cancelForm(r.ctx, record.owner.nativeSessionID, record.nativeID, "")
	} else {
		values := make(map[string]any, len(answer.Answer))
		for key, value := range answer.Answer {
			values[key] = value
		}
		err = r.rpc.replyForm(r.ctx, record.owner.nativeSessionID, record.nativeID, values)
	}
	return r.settle(record, err)
}

// settle records the outcome err of the reply to record, which the caller
// marked as answering:
//
//   - A delivered reply, and a request that OpenCode already settled, remove
//     the record and withdraw its card.
//   - A reply that OpenCode did not confirm marks the record as uncertain, and
//     asks for a recovery, which reads OpenCode's pending requests again.
//   - A refused reply keeps the record, so the user can answer again. A
//     request whose publication failed has no card to answer it, so the
//     refusal removes its record and rejects the native request.
//
// It returns err, and the error of the rejection.
func (r *openCodeControls) settle(record *openCodePendingControl, err error) error {
	settledElsewhere := providerkit.IsHTTPStatus(err, http.StatusNotFound) || providerkit.IsHTTPStatus(err, http.StatusConflict)
	uncertain := openCodeDeliveryUncertain(err)
	r.mu.Lock()
	current := r.pending[record.requestID] == record
	record.answering = false
	// Even a definite refusal of the form reply needs a fresh claim after
	// the secret was stored. The value must never be requested a second time.
	recoverPending := uncertain || err != nil && !settledElsewhere && record.savedScope != ""
	record.uncertain = recoverPending
	remove := current && (err == nil || settledElsewhere || record.publicationFailed && !uncertain)
	if remove {
		delete(r.pending, record.requestID)
	}
	withdraw := remove && record.published
	reject := remove && err != nil && !settledElsewhere && record.publicationFailed
	r.mu.Unlock()
	if withdraw {
		record.owner.sink.CancelControlRequestInstance(record.requestID, record.instanceID)
	}
	if reject {
		err = errors.Join(err, r.rejectNative(record))
	}
	if current && recoverPending {
		r.requestRecovery()
	}
	if uncertain {
		return fmt.Errorf("%w: OpenCode did not confirm the control reply: %w", agent.ErrDeliveryUncertain, err)
	}
	return err
}

func (r *openCodeControls) rejectNative(record *openCodePendingControl) error {
	if record.kind == "permission" {
		return r.rpc.replyPermission(r.ctx, record.owner.nativeSessionID, record.nativeID, contracts.OpenCodeNativePermissionDecisionReject, providerkit.ControlPublicationFailure)
	}
	return r.rpc.cancelForm(r.ctx, record.owner.nativeSessionID, record.nativeID, providerkit.ControlPublicationFailure)
}

func (r *openCodeControls) retire(kind, sessionID, nativeID string) {
	key := openCodeControlKey(kind, sessionID, nativeID)
	r.mu.Lock()
	record := r.pending[key]
	delete(r.pending, key)
	published := record != nil && record.published
	r.mu.Unlock()
	if published {
		record.owner.sink.CancelControlRequestInstance(record.requestID, record.instanceID)
	}
}

// retireOwner withdraws cards from one publication session. Native forms that
// remain pending can later be published under a replacement broker session.
func (r *openCodeControls) retireOwner(sessionID string) {
	r.mu.Lock()
	retired := r.removePendingLocked(func(record *openCodePendingControl) bool { return record.owner.sessionID == sessionID })
	r.mu.Unlock()
	cancelOpenCodeControlInstances(retired)
}

// removePendingLocked captures publication state while the registry mutex is held.
func (r *openCodeControls) removePendingLocked(matches func(*openCodePendingControl) bool) []*openCodePendingControl {
	var retired []*openCodePendingControl
	for key, record := range r.pending {
		if !matches(record) {
			continue
		}
		if record.published {
			retired = append(retired, record)
		}
		delete(r.pending, key)
	}
	slices.SortFunc(retired, func(left, right *openCodePendingControl) int {
		return cmp.Compare(left.order, right.order)
	})
	return retired
}

func cancelOpenCodeControlInstances(records []*openCodePendingControl) {
	for _, record := range records {
		record.owner.sink.CancelControlRequestInstance(record.requestID, record.instanceID)
	}
}

func (r *openCodeControls) close() {
	r.mu.Lock()
	r.closed = true
	retired := r.removePendingLocked(func(*openCodePendingControl) bool { return true })
	r.pending = make(map[string]*openCodePendingControl)
	r.mu.Unlock()
	r.work.CloseAndWait()
	cancelOpenCodeControlInstances(retired)
}
