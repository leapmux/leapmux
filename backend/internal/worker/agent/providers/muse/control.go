package muse

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type controlParams struct {
	SessionID   string          `json:"sessionId"`
	TurnID      string          `json:"turnId"`
	ItemID      string          `json:"itemId"`
	ApprovalID  string          `json:"approvalId"`
	UserInputID string          `json:"userInputId"`
	Requirement json.RawMessage `json:"currentRequirementId"`
	Choices     json.RawMessage `json:"availableChoices"`
	Questions   json.RawMessage `json:"questions"`
}

type controlState struct {
	key             string
	fingerprint     [32]byte
	spanID          string
	published       bool
	responding      bool
	automaticFailed bool
	automaticReply  map[string]any
	raw             []byte
}

type controlRecordKind uint8

const (
	controlPublish controlRecordKind = iota
	controlCancel
	controlSettlement
	controlWarning
)

type controlRecord struct {
	kind             controlRecordKind
	settlement       *childControlSettlement
	writeReceipt     *agent.TranscriptWriteReceipt
	state            *sessionState
	sessionID        string
	turnID           string
	spanID           string
	nativeID         string
	key              string
	fingerprint      [32]byte
	raw              []byte
	publishDone      bool
	cancelKey        string
	cancelDone       bool
	err              error
	automaticReply   map[string]any
	forceManual      bool
	automaticFailed  bool
	publicationReady chan struct{}
	publicationOnce  sync.Once
}

func approvalControlID(params controlParams) (string, error) {
	var requirement struct {
		ApprovalID  string `json:"approvalId"`
		SourceIndex *int64 `json:"sourceIndex"`
	}
	if params.SessionID == "" || params.ApprovalID == "" || json.Unmarshal(params.Requirement, &requirement) != nil || requirement.ApprovalID != params.ApprovalID || requirement.SourceIndex == nil || *requirement.SourceIndex < 0 {
		return "", fmt.Errorf("the Muse approval supplies no valid requirement identity")
	}
	raw, err := json.Marshal([]any{params.SessionID, params.ApprovalID, *requirement.SourceIndex})
	if err != nil {
		return "", err
	}
	return "muse:approval:" + string(raw), nil
}

func controlID(params controlParams) (string, error) {
	if params.ApprovalID != "" {
		return approvalControlID(params)
	}
	if params.SessionID == "" || params.UserInputID == "" {
		return "", fmt.Errorf("the Muse question supplies no valid identity")
	}
	raw, err := json.Marshal([]string{params.SessionID, params.UserInputID})
	if err != nil {
		return "", err
	}
	return "muse:userInput:" + string(raw), nil
}

func canonicalControl(raw []byte) ([32]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		return [32]byte{}, err
	}
	encoded, err := json.Marshal(value)
	return sha256.Sum256(encoded), err
}

func (a *Agent) publishControl(line *providerkit.ParsedLine) {
	var params controlParams
	if json.Unmarshal(line.Params, &params) != nil {
		return
	}
	key, err := controlID(params)
	if err != nil {
		a.enqueueControl(&controlRecord{kind: controlWarning, err: err})
		return
	}
	fingerprint, err := canonicalControl(line.Params)
	if err != nil {
		return
	}
	nativeID := params.ApprovalID
	var approval approvalFrame
	if nativeID != "" {
		approval = readApprovalFrame(line.Params)
	} else {
		nativeID = params.UserInputID
	}
	a.stateMu.Lock()
	sessionID := params.SessionID
	state := a.sessions[sessionID]
	if !a.currentSessionState(sessionID, state) || state.settledChildControls[nativeID] != nil {
		a.stateMu.Unlock()
		return
	}
	if params.ApprovalID != "" {
		sessionID, state = a.approvalOwnerLocked(sessionID, state, approval)
	}
	progress, escalation := state.applyJudgeControlLocked(line.Method, approval)
	if progress {
		a.stateMu.Unlock()
		return
	}
	previous := state.controls[nativeID]
	published := previous.key == key && previous.fingerprint == fingerprint
	spanID := params.ItemID
	if spanID == "" {
		spanID = previous.spanID
	}
	a.stateMu.Unlock()
	if escalation != nil {
		// The row states the escalation before the banner asks the person.
		a.persistJudgeVerdict(line.Raw, params.ApprovalID, sessionID, state, judgeVerdictEscalated, escalation.subject)
	}
	if published {
		return
	}
	if spanID == "" {
		spanID = a.queuedControlSpanID(state, nativeID)
	}
	var automaticReply map[string]any
	if validControlRequestMethod(line.Method, params) {
		automaticReply = onceApprovalReply(params)
	}
	a.enqueueControl(&controlRecord{kind: controlPublish, state: state, sessionID: sessionID, turnID: params.TurnID, spanID: spanID, nativeID: nativeID, key: key,
		fingerprint: fingerprint, raw: slices.Clone(line.Raw), automaticReply: automaticReply, publicationReady: make(chan struct{})})
}

// settleControl settles the control of a resolved approval or of a settled question.
// sessionID and state identify the session that shows the control.
func (a *Agent) settleControl(line *providerkit.ParsedLine, sessionID string, state *sessionState) {
	_, nativeID, ok := validSettlement(line)
	if !ok {
		return
	}
	a.stateMu.Lock()
	pending := state.controls[nativeID]
	settlement := state.settledChildControls[nativeID]
	retained := settlement != nil && settlement.retained
	a.stateMu.Unlock()
	if retained {
		return
	}
	if queued := a.queuedControlKey(state, nativeID); queued != "" {
		pending.key = queued
	}
	if pending.key != "" || settlement != nil {
		a.enqueueControl(&controlRecord{kind: controlSettlement, state: state, sessionID: sessionID, nativeID: nativeID, key: pending.key, raw: slices.Clone(line.Raw), settlement: settlement, cancelDone: settlement != nil, writeReceipt: agent.NewTranscriptWriteReceipt()})
	}
}

func (a *Agent) queuedControlKey(state *sessionState, nativeID string) string {
	a.controlMu.Lock()
	defer a.controlMu.Unlock()
	for _, record := range slices.Backward(a.controlQueue) {
		if record.kind == controlPublish && record.state == state && record.nativeID == nativeID {
			return record.key
		}
	}
	return ""
}

func (a *Agent) queuedControlSpanID(state *sessionState, nativeID string) string {
	a.controlMu.Lock()
	defer a.controlMu.Unlock()
	for _, record := range slices.Backward(a.controlQueue) {
		if record.kind == controlPublish && record.state == state && record.nativeID == nativeID && record.spanID != "" {
			return record.spanID
		}
	}
	return ""
}

func (a *Agent) enqueueControl(record *controlRecord) {
	a.controlMu.Lock()
	if record.kind == controlPublish {
		for _, queued := range a.controlQueue {
			if queued.kind == controlPublish && queued.state == record.state && queued.key == record.key && queued.fingerprint == record.fingerprint && queued.forceManual == record.forceManual {
				a.controlMu.Unlock()
				return
			}
		}
	}
	a.controlQueue = append(a.controlQueue, record)
	a.controlMu.Unlock()
}

func (a *Agent) drainControls() {
	a.controlMu.Lock()
	if a.controlDraining {
		a.controlMu.Unlock()
		return
	}
	a.controlDraining = true
	a.controlMu.Unlock()
	normalReturn := false
	defer func() {
		if normalReturn {
			return
		}
		value := recover()
		a.controlMu.Lock()
		a.controlDraining = false
		a.controlMu.Unlock()
		panic(value)
	}()
	for {
		a.controlMu.Lock()
		if len(a.controlQueue) == 0 {
			a.controlDraining = false
			a.controlMu.Unlock()
			normalReturn = true
			return
		}
		record := a.controlQueue[0]
		a.controlMu.Unlock()
		if !a.applyControlRecord(record) {
			a.controlMu.Lock()
			a.controlDraining = false
			a.controlMu.Unlock()
			normalReturn = true
			return
		}
		a.controlMu.Lock()
		if len(a.controlQueue) > 0 && a.controlQueue[0] == record {
			a.controlQueue[0] = nil
			a.controlQueue = a.controlQueue[1:]
		}
		a.controlMu.Unlock()
	}
}

func (a *Agent) applyControlRecord(record *controlRecord) bool {
	switch record.kind {
	case controlWarning:
		slog.Warn("read a Muse control identity", "error", record.err)
		return true
	case controlCancel:
		record.cancel(record.key)
		return true
	case controlSettlement:
		if !record.cancelDone {
			a.stateMu.Lock()
			control := record.state.controls[record.nativeID]
			current := a.currentSessionState(record.sessionID, record.state) && control.key == record.key
			if current {
				delete(record.state.controls, record.nativeID)
			}
			a.stateMu.Unlock()
			if !current {
				return true
			}
			if control.published {
				record.cancel(record.key)
			} else {
				record.cancelDone = true
			}
		}
		if _, err := record.state.sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: record.raw, AgentSessionID: record.sessionID, WriteReceipt: record.writeReceipt, IdempotencyKey: record.settlementKey()}); err != nil {
			if agent.OutputFailed(err) {
				slog.Warn("persist a Muse control settlement", "error", err)
			}
			if !agent.OutputRetained(err) {
				return false
			}
		}
		if record.settlement != nil {
			a.stateMu.Lock()
			record.settlement.retained = true
			a.stateMu.Unlock()
		}
		return true
	case controlPublish:
		if record.publishDone {
			record.cancel(record.cancelKey)
			return true
		}
		if a.installControlPublication(record, false) {
			return true
		}
		request := agent.ControlRequest{AgentSessionID: record.sessionID, NativeTurnID: record.turnID, RequestID: record.key, SpanID: record.spanID, Payload: slices.Clone(record.raw), AutomaticAnswerFailed: record.automaticFailed}
		if err := record.state.sink.PublishControlRequest(request); err != nil {
			if a.opts.SideQuestion && errors.Is(err, agent.ErrCatalogProbeControlRefused) {
				record.completePublication()
				go a.denySideQuestionControl(record)
				return true
			}
			if a.installControlPublication(record, false) {
				return true
			}
			slog.Warn("publish a Muse control request", "error", err)
			return false
		}
		a.installControlPublication(record, true)
		return true
	default:
		return true
	}
}

func (a *Agent) denySideQuestionControl(record *controlRecord) {
	var request struct {
		Method string        `json:"method"`
		Params controlParams `json:"params"`
	}
	if json.Unmarshal(record.raw, &request) != nil || !validControlRequestMethod(request.Method, request.Params) {
		return
	}
	rawReply := []byte(`{"result":{"cancelled":true,"reason":"side questions are read-only"}}`)
	if request.Params.ApprovalID != "" {
		rawReply = []byte(`{"response":{"response":{"behavior":"deny"}}}`)
	}
	method, params, err := nativeControlReply(request.Params, rawReply)
	if err != nil {
		slog.Warn("Muse side question could not build control denial", "request_id", record.key, "error", err)
		return
	}
	if _, err := a.request(method, params, a.APITimeout(), nil); err != nil {
		slog.Warn("Muse side question could not deny control request", "request_id", record.key, "error", err)
	}
}

func (a *Agent) installControlPublication(record *controlRecord, published bool) bool {
	a.stateMu.Lock()
	if !a.currentSessionState(record.sessionID, record.state) || record.state.settledChildControls[record.nativeID] != nil {
		a.stateMu.Unlock()
		record.publishDone = true
		record.completePublication()
		if published {
			record.cancelKey = record.key
			record.cancel(record.key)
		}
		return true
	}
	bypass := a.canBypassSessionLocked(record.sessionID, record.state)
	if !published && (record.forceManual || record.automaticReply == nil || !bypass) {
		a.stateMu.Unlock()
		return false
	}
	previous := record.state.controls[record.nativeID]
	if record.state.controls == nil {
		record.state.controls = make(map[string]controlState)
	}
	next := controlState{key: record.key, fingerprint: record.fingerprint, spanID: record.spanID, published: published, automaticReply: record.automaticReply}
	if next.spanID == "" {
		next.spanID = previous.spanID
	}
	if !published {
		next.raw = slices.Clone(record.raw)
	}
	if previous.key == record.key && previous.fingerprint == record.fingerprint {
		next.responding, next.automaticFailed = previous.responding, previous.automaticFailed
	}
	record.state.controls[record.nativeID] = next
	approve := bypass && next.automaticReply != nil && !next.responding && !next.automaticFailed
	a.stateMu.Unlock()
	record.publishDone = true
	record.completePublication()
	if approve {
		a.queuePermissionApprovals()
	}
	if previous.published && (previous.key != record.key || !published) {
		record.cancelKey = previous.key
		record.cancel(previous.key)
	}
	return true
}

func (record *controlRecord) settlementKey() string {
	if record.settlement == nil {
		return ""
	}
	return "muse:control-settlement:" + record.sessionID + ":" + record.nativeID
}

func (record *controlRecord) completePublication() {
	if record.publicationReady != nil {
		record.publicationOnce.Do(func() { close(record.publicationReady) })
	}
}

func (record *controlRecord) cancel(key string) {
	if record.cancelDone || key == "" {
		return
	}
	// Record cancellation admission before the observer can reenter or panic.
	record.cancelDone = true
	record.state.sink.CancelControlRequest(key)
}

func validSettlement(line *providerkit.ParsedLine) (controlParams, string, bool) {
	fields, ok := providerkit.RawObject(line.Params)
	if !ok {
		return controlParams{}, "", false
	}
	sessionID, sessionOK := providerkit.RawString(fields["sessionId"])
	if !sessionOK || sessionID == "" {
		return controlParams{}, "", false
	}
	if line.Method == contracts.MuseMethodUserInputSettled {
		inputID, inputOK := providerkit.RawString(fields["userInputId"])
		outcome, outcomeOK := providerkit.RawString(fields["outcome"])
		if !inputOK || inputID == "" || !outcomeOK || strings.TrimSpace(outcome) == "" {
			return controlParams{}, "", false
		}
		return controlParams{SessionID: sessionID, UserInputID: inputID}, inputID, true
	}
	if line.Method != contracts.MuseMethodApprovalResolved {
		return controlParams{}, "", false
	}
	approvalID, approvalOK := providerkit.RawString(fields["approvalId"])
	decision, decisionOK := providerkit.RawString(fields["decision"])
	stages, stagesOK := providerkit.RawArray(fields["stageEvidence"])
	if !approvalOK || approvalID == "" || !decisionOK || strings.TrimSpace(decision) == "" || !stagesOK {
		return controlParams{}, "", false
	}
	seen := make(map[int64]bool, len(stages))
	for _, raw := range stages {
		stage, stageOK := providerkit.RawObject(raw)
		if !stageOK || !validApprovalStage(stage, approvalID, seen) {
			return controlParams{}, "", false
		}
	}
	return controlParams{SessionID: sessionID, ApprovalID: approvalID}, approvalID, true
}

func validApprovalStage(stage map[string]json.RawMessage, approvalID string, seen map[int64]bool) bool {
	requirement, ok := providerkit.RawObject(stage["requirementId"])
	if !ok {
		return false
	}
	referenceApproval, approvalOK := providerkit.RawString(requirement["approvalId"])
	sourceIndex, indexOK := providerkit.RawInt64(requirement["sourceIndex"])
	if !approvalOK || strings.TrimSpace(referenceApproval) == "" || referenceApproval != approvalID || !indexOK || sourceIndex < 0 || seen[sourceIndex] {
		return false
	}
	seen[sourceIndex] = true
	_, positionOK := providerkit.RawInt64(stage["position"])
	_, totalOK := providerkit.RawInt64(stage["totalStages"])
	if !positionOK || !totalOK {
		return false
	}
	argv, argvOK := providerkit.RawArray(stage["argv"])
	if !argvOK {
		return false
	}
	for _, raw := range argv {
		if _, ok := providerkit.RawString(raw); !ok {
			return false
		}
	}
	resolution, resolutionOK := providerkit.RawObject(stage["resolution"])
	_, kindOK := providerkit.RawString(resolution["kind"])
	return resolutionOK && kindOK
}

// ControlRequestKey reads the key that the agent publishes a Muse request
// under: the identity of its approval or of its user input (controlID), which
// publishControl derives from the same `params`.
func (museProvider) ControlRequestKey(payload []byte, _ string) (string, bool) {
	var request struct {
		Params controlParams `json:"params"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return "", false
	}
	key, err := controlID(request.Params)
	if err != nil {
		return "", false
	}
	return key, true
}

// ResolveControlResponse turns the answer into Muse's own reply, addressed by
// the request's key. The Worker resolves only a stored request that gives
// that key (ControlRequestKey), so the key needs no check here.
func (museProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	result := agent.ControlResponseResolution{Content: ctx.ResponseContent}
	if len(ctx.RequestPayload) == 0 {
		return result
	}
	var request struct {
		Method string        `json:"method"`
		Params controlParams `json:"params"`
	}
	if json.Unmarshal(ctx.RequestPayload, &request) != nil || !validControlRequestMethod(request.Method, request.Params) {
		result.Refuse(agent.RefusalUnreadableRequest)
		return result
	}
	method, params, err := nativeControlReply(request.Params, ctx.ResponseContent)
	if err != nil {
		result.Refuse(err.Error())
		return result
	}
	encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": ctx.RequestID, "method": method, "params": params})
	if err != nil {
		result.Refuse(agent.RefusalUnencodableReply)
		return result
	}
	result.Content = encoded
	return result
}

func validControlRequestMethod(method string, params controlParams) bool {
	if params.ApprovalID != "" && params.UserInputID != "" {
		return false
	}
	if params.ApprovalID != "" {
		return isMuseApprovalMethod(method)
	}
	return params.UserInputID != "" && isMuseUserInputMethod(method)
}

func nativeControlReply(request controlParams, raw []byte) (string, map[string]any, error) {
	params := map[string]any{"sessionId": request.SessionID}
	if request.ApprovalID != "" {
		choice, feedback, err := approvalReplyChoice(request.Choices, raw)
		if err != nil {
			return "", nil, err
		}
		params["approvalId"] = request.ApprovalID
		params["choiceId"] = choice
		params["requirementId"] = request.Requirement
		if feedback != "" {
			params["feedback"] = feedback
		}
		return methodApprovalDecide, params, nil
	}
	envelope, ok := providerkit.RawObject(raw)
	if !ok {
		return "", nil, errors.New(agent.RefusalUnreadableAnswer)
	}
	fields, err := nativeReplyFields(envelope)
	if err != nil {
		return "", nil, err
	}
	params["userInputId"] = request.UserInputID
	if value, present := fields["cancelled"]; present {
		var cancelled *bool
		if json.Unmarshal(value, &cancelled) != nil || cancelled == nil {
			return "", nil, errors.New(agent.RefusalUnreadableAnswer)
		}
		if *cancelled {
			reason := ""
			if value, present := fields["reason"]; present {
				var reasonOK bool
				reason, reasonOK = providerkit.RawString(value)
				if !reasonOK {
					return "", nil, errors.New(agent.RefusalUnreadableAnswer)
				}
			}
			params["reason"] = reason
			return methodUserInputCancel, params, nil
		}
	}
	questions, ok := readNativeQuestions(request.Questions)
	answers, readable := providerkit.RawArray(fields["answers"])
	if !ok || !readable || !validQuestionAnswers(questions, answers) {
		return "", nil, errors.New(agent.RefusalAnswersDoNotFit)
	}
	params["answers"] = answers
	return methodUserInputAnswer, params, nil
}

type nativeApprovalChoice struct {
	ID string
	// Label is the words that Muse states for the choice.
	Label    string
	Decision string
	Scope    string
	Feedback bool
}

func readApprovalChoices(raw json.RawMessage) ([]nativeApprovalChoice, bool) {
	values, ok := providerkit.RawArray(raw)
	if !ok || len(values) == 0 {
		return nil, false
	}
	choices := make([]nativeApprovalChoice, 0, len(values))
	ids := make(map[string]bool, len(values))
	for _, value := range values {
		fields, ok := providerkit.RawObject(value)
		if !ok {
			return nil, false
		}
		id, idOK := providerkit.RawString(fields["choiceId"])
		label, labelOK := providerkit.RawString(fields["label"])
		decision, decisionOK := providerkit.RawString(fields["decision"])
		scope, scopeOK := providerkit.RawString(fields["scope"])
		if !idOK || strings.TrimSpace(id) == "" || ids[id] || !labelOK || strings.TrimSpace(label) == "" || !decisionOK || !scopeOK {
			return nil, false
		}
		if strings.TrimSpace(decision) == "" || strings.TrimSpace(scope) == "" {
			return nil, false
		}
		feedback := false
		if raw, present := fields["acceptsFeedback"]; present {
			var value *bool
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return nil, false
			}
			feedback = *value
		}
		ids[id] = true
		choices = append(choices, nativeApprovalChoice{ID: id, Label: label, Decision: decision, Scope: scope, Feedback: feedback})
	}
	return choices, true
}

func approvalReplyChoice(available json.RawMessage, raw []byte) (string, string, error) {
	choices, ok := readApprovalChoices(available)
	if !ok {
		return "", "", errors.New("the native Muse approval choices are invalid")
	}
	envelope, ok := providerkit.RawObject(raw)
	if !ok {
		return "", "", errors.New(agent.RefusalUnreadableAnswer)
	}
	choice, feedback := "", ""
	if neutral, present := envelope["response"]; present {
		if _, present := envelope["id"]; present {
			return "", "", errors.New(agent.RefusalUnreadableAnswer)
		}
		if _, present := envelope["result"]; present {
			return "", "", errors.New(agent.RefusalUnreadableAnswer)
		}
		outer, ok := providerkit.RawObject(neutral)
		answer, answerOK := providerkit.RawObject(outer["response"])
		behavior, behaviorOK := providerkit.RawString(answer["behavior"])
		if !ok || !answerOK || !behaviorOK {
			return "", "", errors.New(agent.RefusalUnreadableAnswer)
		}
		behavior = strings.TrimSpace(behavior)
		if behavior != contracts.ControlAnswerBehaviorAllow && behavior != contracts.ControlAnswerBehaviorDeny {
			return "", "", errors.New(agent.RefusalNoDecision)
		}
		if value, present := answer["message"]; present {
			var ok bool
			feedback, ok = providerkit.RawString(value)
			if !ok {
				return "", "", errors.New(agent.RefusalUnreadableAnswer)
			}
		}
		if value, present := answer["choice"]; present {
			var ok bool
			choice, ok = providerkit.RawString(value)
			if !ok || strings.TrimSpace(choice) == "" {
				return "", "", errors.New(agent.RefusalNoDecision)
			}
		}
		if choice == "" {
			decision := contracts.MuseApprovalDecisionApproved
			if behavior == contracts.ControlAnswerBehaviorDeny {
				decision = ""
			}
			for _, offered := range choices {
				matches := offered.Decision == decision
				if behavior == contracts.ControlAnswerBehaviorDeny {
					matches = offered.Decision == contracts.MuseApprovalDecisionDenied || offered.Decision == contracts.MuseApprovalDecisionAbort
				}
				if matches && offered.Scope == contracts.MuseChoiceScopeOnce && (feedback == "" || offered.Feedback) {
					choice = offered.ID
					break
				}
			}
		}
	} else {
		answer, err := nativeReplyFields(envelope)
		if err != nil {
			return "", "", err
		}
		var ok bool
		choice, ok = providerkit.RawString(answer["choiceId"])
		if !ok || strings.TrimSpace(choice) == "" {
			return "", "", errors.New(agent.RefusalNoDecision)
		}
		if value, present := answer["feedback"]; present {
			feedback, ok = providerkit.RawString(value)
			if !ok {
				return "", "", errors.New(agent.RefusalUnreadableAnswer)
			}
		}
	}
	for _, offered := range choices {
		if offered.ID != choice {
			continue
		}
		if feedback != "" && !offered.Feedback {
			return "", "", errors.New("the Muse choice does not accept feedback")
		}
		return choice, feedback, nil
	}
	return "", "", errors.New(agent.RefusalNoDecision)
}

func nativeReplyFields(envelope map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	if _, present := envelope["response"]; present {
		return nil, errors.New(agent.RefusalUnreadableAnswer)
	}
	result, ok := providerkit.RawObject(envelope["result"])
	if !ok {
		return nil, errors.New(agent.RefusalUnreadableAnswer)
	}
	return result, nil
}

const maxMuseQuestionTextRunes = 500

type nativeQuestionOption struct {
	Label       string
	Description string
	Preview     string
}

type nativeQuestion struct {
	ID        string
	Header    string
	Question  string
	Options   []nativeQuestionOption
	Selection struct {
		Mode string
		Min  *int
		Max  *int
	}
}

func readNativeQuestions(raw json.RawMessage) ([]nativeQuestion, bool) {
	values, ok := providerkit.RawArray(raw)
	if !ok || len(values) == 0 {
		return nil, false
	}
	questions := make([]nativeQuestion, 0, len(values))
	ids := make(map[string]bool, len(values))
	for _, value := range values {
		fields, ok := providerkit.RawObject(value)
		if !ok {
			return nil, false
		}
		id, idOK := providerkit.RawString(fields["id"])
		text, textOK := providerkit.RawString(fields["question"])
		header, headerOK := providerkit.RawString(fields["header"])
		selection, selectionOK := providerkit.RawObject(fields["selection"])
		mode, modeOK := providerkit.RawString(selection["mode"])
		options, optionsOK := providerkit.RawArray(fields["options"])
		if !idOK || strings.TrimSpace(id) == "" || ids[id] || !textOK || strings.TrimSpace(text) == "" || !headerOK || !selectionOK || !modeOK || !optionsOK {
			return nil, false
		}
		if mode != contracts.MuseQuestionSelectionModeSingle && mode != contracts.MuseQuestionSelectionModeMultiple {
			return nil, false
		}
		question := nativeQuestion{ID: id, Header: header, Question: text}
		question.Selection.Mode = mode
		labels := make(map[string]bool, len(options))
		for _, raw := range options {
			option, ok := providerkit.RawObject(raw)
			label, labelOK := providerkit.RawString(option["label"])
			if !ok || !labelOK || strings.TrimSpace(label) == "" || labels[label] {
				return nil, false
			}
			labels[label] = true
			preview, _ := providerkit.RawObject(option["preview"])
			question.Options = append(question.Options, nativeQuestionOption{
				Label:       label,
				Description: providerkit.ObjectString(option, "description"),
				Preview:     providerkit.ObjectString(preview, "content"),
			})
		}
		var minOK, maxOK bool
		question.Selection.Min, minOK = readSelectionCount(selection, "minSelections")
		question.Selection.Max, maxOK = readSelectionCount(selection, "maxSelections")
		if _, _, valid := questionSelectionLimits(question); !minOK || !maxOK || !valid {
			return nil, false
		}
		ids[id] = true
		questions = append(questions, question)
	}
	return questions, true
}

// readSelectionCount reads one selection count: absent, or a whole number,
// as JavaScript's Number.isSafeInteger reads it, so `2.0` counts as 2.
func readSelectionCount(fields map[string]json.RawMessage, key string) (*int, bool) {
	raw, present := fields[key]
	if !present {
		return nil, true
	}
	value, whole := providerkit.RawWholeNumber(raw)
	if !whole {
		return nil, false
	}
	count := int(value)
	return &count, true
}

func questionSelectionLimits(question nativeQuestion) (int, int, bool) {
	minimum, maximum := 0, len(question.Options)
	if question.Selection.Min != nil {
		minimum = *question.Selection.Min
	}
	if question.Selection.Max != nil {
		maximum = *question.Selection.Max
	}
	return minimum, maximum, minimum >= 0 && maximum >= minimum && maximum <= len(question.Options)
}

// validQuestionAnswers requires each exact question and one native answer form.
func validQuestionAnswers(nativeQuestions []nativeQuestion, answers []json.RawMessage) bool {
	if len(nativeQuestions) == 0 || len(nativeQuestions) != len(answers) {
		return false
	}
	questions := make(map[string]nativeQuestion, len(nativeQuestions))
	for _, question := range nativeQuestions {
		if question.ID == "" || question.Selection.Mode != contracts.MuseQuestionSelectionModeSingle && question.Selection.Mode != contracts.MuseQuestionSelectionModeMultiple {
			return false
		}
		if _, exists := questions[question.ID]; exists {
			return false
		}
		questions[question.ID] = question
	}
	for _, raw := range answers {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return false
		}
		var id string
		if json.Unmarshal(fields["questionId"], &id) != nil {
			return false
		}
		question, exists := questions[id]
		if !exists {
			return false
		}
		delete(questions, id)
		forms := 0
		for _, key := range []string{"selectedLabel", "selectedLabels", "freeText"} {
			if _, exists := fields[key]; exists {
				forms++
			}
		}
		if forms != 1 {
			return false
		}
		if note, exists := fields["note"]; exists {
			text, ok := providerkit.RawString(note)
			if !ok || utf8.RuneCountInString(text) > maxMuseQuestionTextRunes {
				return false
			}
		}
		if text, exists := fields["freeText"]; exists {
			if !validQuestionText(text) {
				return false
			}
			continue
		}
		labels := make(map[string]bool, len(question.Options))
		for _, option := range question.Options {
			if option.Label == "" || labels[option.Label] {
				return false
			}
			labels[option.Label] = true
		}
		if question.Selection.Mode == contracts.MuseQuestionSelectionModeSingle {
			var label string
			if json.Unmarshal(fields["selectedLabel"], &label) != nil || !labels[label] {
				return false
			}
			continue
		}
		var selected []string
		if json.Unmarshal(fields["selectedLabels"], &selected) != nil || selected == nil {
			return false
		}
		minimum, maximum, valid := questionSelectionLimits(question)
		if !valid || len(selected) < minimum || len(selected) > maximum {
			return false
		}
		for _, label := range selected {
			if !labels[label] {
				return false
			}
			delete(labels, label)
		}
	}
	return len(questions) == 0
}

func validQuestionText(raw json.RawMessage) bool {
	text, ok := providerkit.RawString(raw)
	return ok && agent.TrimJavaScriptSpace(text) != "" && utf8.RuneCountInString(text) <= maxMuseQuestionTextRunes
}
