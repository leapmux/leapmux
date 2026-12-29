package hermes

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Hermes asks the user in two ways:
//
//   - An approval, and a single question of an older kind, arrive as an event. The
//     answer is a method call that states the prompt and the running turn.
//   - A set of questions, and a request for a password, a secret or a code
//     (value_request.go), arrive as a request of the gateway. The answer is the
//     response to that request.
//
// The stored payload is what the gateway sent: the payload of the event, or the
// frame of the request.

// pendingControl is one request that waits for the user. Agent.mu guards it.
type pendingControl struct {
	instanceID string
	// promptID and generation belong to an event, and rpcID to a gateway request.
	promptID   string
	generation int64
	rpcID      json.RawMessage
	approval   bool
	// jobIndices holds the 1-based job indices of a batched schedule card.
	jobIndices []int
	// value marks a gateway request whose answer is one string.
	value     bool
	answering bool
	// automaticFailed marks an approval that Hermes did not take from the YOLO mode.
	automaticFailed bool
	// payload is the stored request, while the user does not see it.
	payload []byte
}

// The prefixes of the Worker's keys. A prompt id and a request id come from
// different counters of Hermes.
const (
	controlPromptPrefix  = "hermes:prompt:"
	controlRequestPrefix = "hermes:request:"
)

// nativePrompt is the payload of approval.request and clarify.request, and an
// entry of a snapshot's prompts.
type nativePrompt struct {
	Kind        string   `json:"kind"`
	PromptID    string   `json:"prompt_id"`
	Generation  int64    `json:"execution_generation"`
	Choices     []string `json:"choices"`
	Command     string   `json:"command"`
	Description string   `json:"description"`
	Question    string   `json:"question"`
	MultiSelect bool     `json:"multi_select"`
	// RunsOn is the machine that the command of an approval runs on. An approval of another part of
	// Hermes than the command gate states none, such as the consent of an MCP server.
	RunsOn string `json:"runs_on"`
	// ApprovalKind is the kind of an approval that is no command, such as a schedule card.
	ApprovalKind string `json:"approval_kind"`
	// Edit is the change of a file that an approval asks about.
	Edit json.RawMessage `json:"edit"`
	// Jobs lists the 1-based jobs of a batched schedule card, which an allow must echo in `include`.
	Jobs []nativeScheduleJob `json:"jobs"`
}

type nativeScheduleJob struct {
	Index *int `json:"index"`
}

const (
	promptKindApproval = "approval"
	promptKindClarify  = "clarify"
)

// nativeQuestionRequest is the frame of a clarify request.
type nativeQuestionRequest struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Params struct {
		Questions []nativeQuestion `json:"questions"`
	} `json:"params"`
}

type nativeQuestion struct {
	ID          string   `json:"qid"`
	Question    string   `json:"question"`
	Choices     []string `json:"choices"`
	MultiSelect bool     `json:"multi_select"`
}

// ControlRequestKey reads the key that the agent publishes a request under.
func (hermesProvider) ControlRequestKey(payload []byte, agentSessionID string) (string, bool) {
	if key, ok := providerkit.WorkspaceTrustRequestKey(payload, agentSessionID); ok {
		return key, true
	}
	if promptID := providerkit.StringField(payload, "prompt_id"); promptID != "" {
		return controlPromptPrefix + promptID, true
	}
	if rpcID := providerkit.StringField(payload, "id"); rpcID != "" {
		return controlRequestPrefix + rpcID, true
	}
	return "", false
}

// publishPrompt shows one approval or question that arrived as an event.
func (a *Agent) publishPrompt(payload json.RawMessage) {
	var prompt nativePrompt
	if json.Unmarshal(payload, &prompt) != nil || prompt.PromptID == "" {
		slog.Warn("hermes sent a prompt without an identity", "agent_id", a.agentID)
		return
	}
	var jobIndices []int
	for _, job := range prompt.Jobs {
		if job.Index != nil && !slices.Contains(jobIndices, *job.Index) {
			jobIndices = append(jobIndices, *job.Index)
		}
	}
	control := &pendingControl{
		instanceID: id.Generate(), promptID: prompt.PromptID, generation: prompt.Generation,
		approval: prompt.Kind == promptKindApproval, jobIndices: jobIndices,
	}
	a.publishControl(controlPromptPrefix+prompt.PromptID, control, payload)
}

// handleRequest handles one request of the gateway.
func (a *Agent) handleRequest(request gatewayRequest) {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	a.applyRequest(request)
}

// applyRequest shows a set of questions or a request of one string, and refuses
// any other request. The caller holds dispatchMu.
func (a *Agent) applyRequest(request gatewayRequest) {
	var rpcID string
	_ = json.Unmarshal(request.ID, &rpcID)
	_, value := valueRequestTimeouts[request.Method]
	if rpcID == "" || request.Method != requestClarify && !value {
		a.refuseRequest(request)
		return
	}
	payload, err := json.Marshal(map[string]any{"id": rpcID, "method": request.Method, "params": request.Params})
	if err != nil {
		slog.Warn("hermes could not encode a request", "agent_id", a.agentID, "method", request.Method, "error", err)
		a.refuseRequest(request)
		return
	}
	a.publishControl(controlRequestPrefix+rpcID, &pendingControl{instanceID: id.Generate(), rpcID: request.ID, value: value}, payload)
}

func (a *Agent) refuseRequest(request gatewayRequest) {
	if err := a.gateway.refuse(request.ID); err != nil {
		slog.Debug("hermes could not refuse a request", "agent_id", a.agentID, "method", request.Method, "error", err)
	}
}

func (a *Agent) publishControl(key string, control *pendingControl, payload []byte) {
	a.mu.Lock()
	if a.stopped || a.controls[key] != nil {
		a.mu.Unlock()
		return
	}
	control.payload = payload
	a.controls[key] = control
	yolo := a.settings.yolo
	a.mu.Unlock()
	if control.approval && yolo {
		// The request left Hermes before the mode changed.
		a.approveInBackground(key)
		return
	}
	a.showControl(key, control)
}

// showControl publishes a request that the user does not see yet. The caller
// holds dispatchMu.
func (a *Agent) showControl(key string, control *pendingControl) {
	a.mu.Lock()
	payload, sessionID, automaticFailed := control.payload, a.sessionID, control.automaticFailed
	control.payload = nil
	waits := a.controls[key] == control
	a.mu.Unlock()
	if !waits || payload == nil {
		return
	}
	err := a.sink.PublishControlRequest(agent.ControlRequest{
		AgentSessionID: sessionID, NativeTurnID: a.out.admissionID, RequestID: key, InstanceID: control.instanceID, Payload: payload,
		AutomaticAnswerFailed: automaticFailed,
	})
	if err != nil {
		slog.Error("hermes could not publish a request", "agent_id", a.agentID, "request_id", key, "error", err)
		a.takeControl(key)
	}
}

// takeControl removes a request from the waiting ones.
func (a *Agent) takeControl(key string) *pendingControl {
	a.mu.Lock()
	defer a.mu.Unlock()
	control := a.controls[key]
	delete(a.controls, key)
	return control
}

func (a *Agent) withdrawControl(key string) {
	if control := a.takeControl(key); control != nil {
		a.sink.CancelControlRequestInstance(key, control.instanceID)
	}
}

// withdrawPrompt removes a prompt that Hermes settled: answered by any client,
// expired, or ended with its turn.
func (a *Agent) withdrawPrompt(payload json.RawMessage) {
	if promptID := providerkit.StringField(payload, "prompt_id"); promptID != "" {
		a.withdrawControl(controlPromptPrefix + promptID)
	}
}

func (a *Agent) withdrawRequest(payload json.RawMessage) {
	if rpcID := providerkit.StringField(payload, "id"); rpcID != "" {
		a.withdrawControl(controlRequestPrefix + rpcID)
	}
}

// withdrawAllControls removes every waiting request except the keys in keep.
func (a *Agent) withdrawAllControls(keep map[string]bool) {
	a.mu.Lock()
	keys := make([]string, 0, len(a.controls))
	for key := range a.controls {
		if !keep[key] {
			keys = append(keys, key)
		}
	}
	a.mu.Unlock()
	slices.Sort(keys)
	for _, key := range keys {
		a.withdrawControl(key)
	}
}

// controlAnswer is the inner object of the saved answer. Exactly one field
// belongs to each kind of request.
type controlAnswer struct {
	Choice  *string             `json:"choice,omitempty"`
	Answer  *string             `json:"answer,omitempty"`
	Answers *map[string]*string `json:"answers,omitempty"`
	Value   *string             `json:"value,omitempty"`
}

var errControlClosed = errors.New("the request is closed: Hermes no longer waits for this answer")

// answerControl sends one saved answer to Hermes.
func (a *Agent) answerControl(input agent.RawInput) error {
	if handled, err := a.trust.Answer(a.sink, trustHost{a}, input); handled {
		return err
	}
	key := hermesProvider{}.ControlResponseRequestID(input.Data)
	var answer controlAnswer
	if err := json.Unmarshal(agent.DecodeControlInnerResponse(input.Data), &answer); err != nil || key == "" {
		return errors.New("the answer to Hermes cannot be read")
	}
	a.mu.Lock()
	control := a.controls[key]
	if control == nil || control.answering || a.stopped {
		a.mu.Unlock()
		return errControlClosed
	}
	if err := agent.ControlInstanceRefusal(control.instanceID, input.ControlInstanceID); err != nil {
		a.mu.Unlock()
		return err
	}
	control.answering = true
	a.mu.Unlock()
	err := a.deliverAnswer(control, answer)
	a.mu.Lock()
	control.answering = false
	if err == nil && a.controls[key] == control {
		delete(a.controls, key)
	}
	a.mu.Unlock()
	return err
}

func (a *Agent) deliverAnswer(control *pendingControl, answer controlAnswer) error {
	if control.value {
		if answer.Value == nil {
			return errors.New("the answer to Hermes states no value")
		}
		return a.gateway.respond(control.rpcID, map[string]any{"value": *answer.Value})
	}
	if len(control.rpcID) > 0 {
		if answer.Answers == nil {
			return errors.New("the answer to Hermes states no answers")
		}
		return a.gateway.respond(control.rpcID, map[string]any{"answers": *answer.Answers})
	}
	params := map[string]any{
		"session_id": a.session(), "prompt_id": control.promptID, "execution_generation": control.generation,
	}
	method := methodApprovalRespond
	switch {
	case control.approval && answer.Choice != nil:
		params["choice"] = *answer.Choice
		if len(control.jobIndices) > 0 && *answer.Choice != contracts.HermesApprovalChoiceDeny {
			params["include"] = control.jobIndices
		}
	case !control.approval && answer.Answer != nil:
		method, params["answer"] = methodClarifyRespond, *answer.Answer
	default:
		return errors.New("the answer does not fit the request of Hermes")
	}
	err := a.gateway.call(a.ctx, method, params, nil)
	if err == nil {
		return nil
	}
	if _, refused := refusalReason(err); refused {
		return err
	}
	return fmt.Errorf("%w: %w", agent.ErrDeliveryUncertain, err)
}

// approveWaitingCommands allows each waiting approval once, after the user chose
// to run commands without questions.
func (a *Agent) approveWaitingCommands() {
	a.mu.Lock()
	var keys []string
	for key, control := range a.controls {
		if control.approval {
			keys = append(keys, key)
		}
	}
	a.mu.Unlock()
	slices.Sort(keys)
	for _, key := range keys {
		a.approveInBackground(key)
	}
}

func (a *Agent) approveInBackground(key string) {
	a.work.Run("approve:"+key, func() {
		// Serialize with local mode changes. Another client can also disable YOLO.
		a.opMu.Lock()
		mode, readErr := a.readConfig(a.ctx, configKeyYolo)
		a.mu.Lock()
		control := a.controls[key]
		if control == nil || !control.approval || control.answering || a.stopped {
			a.mu.Unlock()
			a.opMu.Unlock()
			return
		}
		approve := a.settings.yolo && readErr == nil && mode == "1"
		control.answering = approve
		a.mu.Unlock()
		if approve {
			once := contracts.HermesApprovalChoiceOnce
			err := a.deliverAnswer(control, controlAnswer{Choice: &once})
			if err == nil {
				a.opMu.Unlock()
				a.withdrawControl(key)
				return
			}
			slog.Warn("hermes did not take an automatic approval", "agent_id", a.agentID, "error", err)
			a.mu.Lock()
			control.answering, control.automaticFailed = false, true
			a.mu.Unlock()
		}
		a.opMu.Unlock()
		a.dispatchMu.Lock()
		a.showControl(key, control)
		a.dispatchMu.Unlock()
	})
}
