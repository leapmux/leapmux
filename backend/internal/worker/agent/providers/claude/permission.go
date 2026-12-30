package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type claudePendingControl struct {
	instanceID   string
	sessionID    string
	nativeTurnID string
	agentID      string
	toolUseID    string
	// elicitationServer and elicitationID identify one server's elicitation.
	// A completion must match both values. Each MCP server assigns its own IDs.
	elicitationServer string
	elicitationID     string
	payload           []byte
	plan              string // agent.ControlRequest.Plan
	automaticReply    []byte
	ready             bool
	published         bool
	answering         bool
	answered          bool
	automatic         bool
	automaticFailed   bool
	publicationDone   chan struct{}
	publicationOnce   sync.Once
}

func (a *Agent) claudeCodeHandleControlRequest(content []byte) {
	var envelope struct {
		RequestID string          `json:"request_id"`
		Request   json.RawMessage `json:"request"`
	}
	if json.Unmarshal(content, &envelope) != nil || envelope.RequestID == "" {
		return
	}
	// The optional fields that touch the live state decode one at a time, so a
	// mistyped field costs only itself. A `can_use_tool` is the permission
	// decision that reaches the reader, so the call that it escalates waits on
	// no automatic check any more. An `elicitation` keeps its elicitation id on
	// the record with its server, because a completion identifies that pair.
	fields := parseClaudeControlRequestFields(content)
	if fields.Subtype == claudeControlRequestCanUseTool {
		if sink, ok := a.claudeTaskSink(fields.AgentID); ok {
			providerkit.PublishPermissionCheck(sink, fields.ToolUseID, false)
		}
	}
	elicitationID := ""
	if fields.Subtype == contracts.MCPElicitationSubtypeClaude {
		elicitationID = fields.ElicitationID
	}
	var request struct {
		Subtype             string          `json:"subtype"`
		ToolName            string          `json:"tool_name"`
		ToolUseID           string          `json:"tool_use_id"`
		AgentID             string          `json:"agent_id"`
		Input               json.RawMessage `json:"input"`
		RequiresInteraction bool            `json:"requires_user_interaction"`
	}
	valid := json.Unmarshal(envelope.Request, &request) == nil
	record := &claudePendingControl{instanceID: id.Generate(), agentID: request.AgentID, toolUseID: request.ToolUseID,
		elicitationServer: fields.MCPServerName, elicitationID: elicitationID,
		payload: bytes.Clone(content), publicationDone: make(chan struct{})}
	if valid && request.AgentID == "" && request.ToolName == ToolNameExitPlanMode {
		// Claude Code puts the plan file into the request.
		record.plan = providerkit.StringField(request.Input, "plan")
	}
	var input map[string]json.RawMessage
	if valid && request.Subtype == "can_use_tool" && request.ToolName != "" && !request.RequiresInteraction &&
		request.ToolName != ToolNameAskUserQuestion && (claudeProvider{}).PlanModeControl(request.ToolName) == agent.PlanModeControlNone &&
		json.Unmarshal(request.Input, &input) == nil && input != nil {
		record.automaticReply, _ = json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": envelope.RequestID,
			"response": map[string]any{"behavior": "allow", "updatedInput": request.Input}}})
	}
	a.Mu.Lock()
	record.sessionID = a.sessionID
	if valid && record.agentID == "" {
		record.nativeTurnID = a.claudeReplyTurnLocked(record.sessionID).InputID
	}
	if a.incomingControls == nil {
		a.incomingControls = make(map[string]*claudePendingControl)
	}
	var replacedInstanceID string
	if existing := a.incomingControls[envelope.RequestID]; existing != nil {
		if existing.answering {
			a.Mu.Unlock()
			return
		}
		if bytes.Equal(existing.payload, content) {
			record = existing
		} else {
			if existing.published {
				replacedInstanceID = existing.instanceID
			}
			existing.publicationOnce.Do(func() { close(existing.publicationDone) })
		}
	}
	a.incomingControls[envelope.RequestID] = record
	bypass := a.canBypassControlLocked(record)
	if bypass {
		record.ready = true
		record.publicationOnce.Do(func() { close(record.publicationDone) })
	}
	a.Mu.Unlock()
	if bypass {
		if replacedInstanceID != "" {
			a.sink.CancelControlRequestInstance(envelope.RequestID, replacedInstanceID)
		}
		a.queuePermissionApprovals()
		return
	}
	// The plan can differ from the last Write of its file that LeapMux saw (processAssistantBlocks),
	// as after an edit by a shell command.
	providerkit.SavePlan(a.sink, record.plan)
	a.publishRegisteredControl(envelope.RequestID, record, replacedInstanceID)
}

func (a *Agent) canBypassControlLocked(record *claudePendingControl) bool {
	_, unresolved := a.unresolvedSettings[agent.OptionIDPermissionMode]
	return !a.StoppedLocked() && !unresolved && a.permissionModeLocked() == contracts.ClaudeModeBypassPermissions &&
		record.sessionID == a.sessionID && len(record.automaticReply) > 0 && !record.automaticFailed
}

func (a *Agent) publishRegisteredControl(requestID string, record *claudePendingControl, replacedInstanceID string) {
	a.Mu.Lock()
	automaticFailed := record.automaticFailed
	a.Mu.Unlock()
	err := a.sink.PublishControlRequest(agent.ControlRequest{
		AutomaticAnswerFailed: automaticFailed,
		RequestID:             requestID, InstanceID: record.instanceID, AgentSessionID: record.sessionID, NativeTurnID: record.nativeTurnID, Payload: record.payload, SpanID: record.toolUseID, Plan: record.plan,
	})
	a.Mu.Lock()
	current := a.incomingControls[requestID] == record
	if err == nil && !record.answered {
		record.published = true
	}
	record.ready = true
	record.publicationOnce.Do(func() { close(record.publicationDone) })
	bypass := current && a.canBypassControlLocked(record)
	refuse := current && err != nil && !record.answering && !bypass
	cancel := err == nil && (!current || record.answered) || refuse && record.published
	if refuse {
		delete(a.incomingControls, requestID)
	}
	a.Mu.Unlock()
	if cancel {
		a.sink.CancelControlRequestInstance(requestID, record.instanceID)
	}
	if err != nil && replacedInstanceID != "" {
		a.sink.CancelControlRequestInstance(requestID, replacedInstanceID)
	}
	if bypass {
		a.queuePermissionApprovals()
	}
	if refuse {
		response, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": requestID, "error": providerkit.ControlPublicationFailure}})
		if writeErr := a.Process.SendRawInput(response, agent.StopContext{}); writeErr != nil {
			slog.Warn("Claude Code could not refuse an unpublished control", "request_id", requestID, "error", writeErr)
			if errors.Is(err, agent.ErrCatalogProbeControlRefused) {
				a.Abort()
			}
		}
	}
}

func (a *Agent) queuePermissionApprovals() {
	a.Mu.Lock()
	needed := false
	for _, record := range a.incomingControls {
		if record.ready && !record.answering && (a.canBypassControlLocked(record) || !record.published) {
			needed = true
			break
		}
	}
	a.Mu.Unlock()
	if needed {
		a.approvalWork.Run("permissions", a.approvePendingPermissions)
	}
}

func (a *Agent) approvePendingPermissions() {
	a.Mu.Lock()
	claimed := make(map[string]*claudePendingControl)
	publish := make(map[string]*claudePendingControl)
	for requestID, record := range a.incomingControls {
		if !record.ready || record.answering {
			continue
		}
		if a.canBypassControlLocked(record) {
			record.answering = true
			record.automatic = true
			claimed[requestID] = record
		} else if !record.published {
			record.ready = false
			publish[requestID] = record
		}
	}
	a.Mu.Unlock()
	for requestID, record := range publish {
		a.publishRegisteredControl(requestID, record, "")
	}
	for requestID, record := range claimed {
		a.Mu.Lock()
		current := a.incomingControls[requestID] == record && record.sessionID == a.sessionID && !a.StoppedLocked()
		a.Mu.Unlock()
		if !current {
			continue
		}
		err := a.Process.SendRawInput(record.automaticReply, agent.StopContext{})
		a.finishControlAnswer(requestID, record, err)
		if err != nil {
			slog.Warn("Claude Code could not approve a pending tool", "request_id", requestID, "error", err)
		}
	}
}

// SendRawInput claims control answers and preserves every other native frame.
func (a *Agent) SendRawInput(input agent.RawInput) error {
	data, stop := input.Data, input.Stop
	var frame struct {
		Type     string `json:"type"`
		Response struct {
			RequestID string `json:"request_id"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &frame) != nil || frame.Type != claudeMsgTypeControlResponse {
		return a.Process.SendRawInput(data, stop)
	}
	// Claude Code can ask again under a waiting request ID with another request,
	// which replaces the answered instance (claudeCodeHandleControlRequest). It
	// applies an answer to the request that the ID identifies now, so the answer goes
	// only to the instance that it states (agent.RawInput.ControlInstanceID).
	a.Mu.Lock()
	record := a.incomingControls[frame.Response.RequestID]
	a.Mu.Unlock()
	if record == nil {
		return fmt.Errorf("the Claude Code control request is no longer pending")
	}
	if err := agent.ControlInstanceRefusal(record.instanceID, input.ControlInstanceID); err != nil {
		return err
	}
	ctx := a.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-record.publicationDone:
	case <-ctx.Done():
		return ctx.Err()
	case <-a.ProcessDone():
		return a.ProcessExitError()
	}
	a.Mu.Lock()
	if current := a.incomingControls[frame.Response.RequestID]; current != record {
		a.Mu.Unlock()
		if current != nil && current.instanceID != input.ControlInstanceID {
			return agent.ErrControlInstanceReplaced
		}
		return fmt.Errorf("the Claude Code control request is no longer pending")
	}
	if !record.published || record.answering || a.StoppedLocked() {
		a.Mu.Unlock()
		return fmt.Errorf("the Claude Code control request is no longer pending")
	}
	if record.sessionID != a.sessionID {
		a.Mu.Unlock()
		return agent.ErrInputSessionChanged
	}
	record.answering = true
	record.automatic = false
	a.Mu.Unlock()
	err := a.Process.SendRawInput(data, stop)
	a.finishControlAnswer(frame.Response.RequestID, record, err)
	return err
}

func (a *Agent) finishControlAnswer(requestID string, record *claudePendingControl, err error) {
	a.Mu.Lock()
	current := a.incomingControls[requestID] == record
	published, automatic := record.published, record.automatic
	uncertain := errors.Is(err, agent.ErrDeliveryUncertain)
	publish := false
	if current {
		if err == nil || uncertain {
			record.answered = true
			record.published = false
		} else {
			record.answering = false
			record.automaticFailed = record.automaticFailed || automatic
			publish = !record.published && record.ready
			if publish {
				record.ready = false
			}
		}
	}
	a.Mu.Unlock()
	if current && published && (automatic && err == nil || uncertain) {
		a.sink.CancelControlRequestInstance(requestID, record.instanceID)
	}
	if current && publish {
		a.publishRegisteredControl(requestID, record, "")
	}
}

// claimElicitation claims an unanswered request from the specified MCP server.
// Both identities must match, and the request must belong to the current session.
func (a *Agent) claimElicitation(server, elicitationID string) (string, *claudePendingControl) {
	if server == "" || elicitationID == "" {
		return "", nil
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.StoppedLocked() {
		return "", nil
	}
	for requestID, record := range a.incomingControls {
		if record.elicitationServer != server || record.elicitationID != elicitationID || !record.ready || record.answering || record.answered ||
			record.sessionID != a.sessionID {
			continue
		}
		record.answering = true
		record.automatic = true
		return requestID, record
	}
	return "", nil
}

func (a *Agent) retireControl(requestID string) {
	if requestID == "" {
		return
	}
	a.Mu.Lock()
	record := a.incomingControls[requestID]
	delete(a.incomingControls, requestID)
	published := record != nil && record.published
	if record != nil {
		record.publicationOnce.Do(func() { close(record.publicationDone) })
	}
	a.Mu.Unlock()
	if record == nil {
		a.sink.CancelControlRequest(requestID)
	} else if published {
		a.sink.CancelControlRequestInstance(requestID, record.instanceID)
	}
}

func (a *Agent) takeControlsLocked(match func(*claudePendingControl) bool) map[string]string {
	canceled := make(map[string]string)
	for requestID, record := range a.incomingControls {
		if !match(record) {
			continue
		}
		if record.published {
			canceled[requestID] = record.instanceID
		}
		record.publicationOnce.Do(func() { close(record.publicationDone) })
		delete(a.incomingControls, requestID)
	}
	return canceled
}

func (a *Agent) cancelControls(canceled map[string]string) {
	for requestID, instanceID := range canceled {
		a.sink.CancelControlRequestInstance(requestID, instanceID)
	}
}

func (a *Agent) withdrawControls() {
	a.Mu.Lock()
	canceled := a.takeControlsLocked(func(*claudePendingControl) bool { return true })
	a.Mu.Unlock()
	a.cancelControls(canceled)
}

func (a *Agent) settleToolControls(blocks []contentBlock) {
	completed := make(map[string]bool)
	for _, block := range blocks {
		if block.Type == "tool_result" && block.ToolUseID != "" {
			completed[block.ToolUseID] = true
		}
	}
	if len(completed) == 0 {
		return
	}
	a.Mu.Lock()
	for _, record := range a.incomingControls {
		if completed[record.toolUseID] && record.answering && !record.automatic {
			record.published = false
		}
	}
	canceled := a.takeControlsLocked(func(record *claudePendingControl) bool { return completed[record.toolUseID] })
	a.Mu.Unlock()
	a.cancelControls(canceled)
}
