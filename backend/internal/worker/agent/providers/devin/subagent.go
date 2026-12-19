package devin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Devin runs a subagent through the tool `run_subagent`, and the subagent streams in
// the session of the main agent. Each of its updates states the agent id that owns it
// in `subagent_context`. Three more updates state its life: `subagent_started`,
// `subagent_completed` and `subagent_paused`. Their tool-call id is the agent id, so no
// `tool_call` opens them, and nothing links them to the call that ran the subagent.
//
// The start repeats the title and the task of the call, so the oldest call with both is
// the one. The registry row keeps the id of that call as its key, because the browser
// knows the call and not the agent id.
//
// A script runs several subagents at once, and Devin then can announce a start before its
// call. Such a subagent gets a row under its agent id, and the call takes that row over.

// pendingSpawn is one `run_subagent` call that waits for the start of its subagent.
type pendingSpawn struct {
	toolCallID string
	title      string
	task       string
}

// subagentRun is one subagent that started.
type subagentRun struct {
	rowKey string
	// interrupted records that the reader stopped the subagent. Devin reports the
	// stop as a failure.
	interrupted bool
}

// earlyStart is one subagent whose start arrived before its call.
type earlyStart struct {
	agentID string
	title   string
	task    string
	// status is how the subagent ended, or StatusRunning.
	status bgtask.Status
}

// childState links the subagents to their registry rows. Guarded by Agent.stateMu.
type childState struct {
	// pending holds the calls that wait for their subagent, oldest first.
	pending []pendingSpawn
	// spawned holds each running `run_subagent` call whose subagent started, by
	// tool-call id. The end of such a call says nothing about the subagent.
	spawned map[string]string
	// running holds each subagent that did not end, by agent id.
	running map[string]*subagentRun
	// early holds the subagents of this turn that no call ran yet, oldest first.
	early []earlyStart
}

// devinSpawnInput is the part of the arguments of `run_subagent` that LeapMux reads.
type devinSpawnInput struct {
	Title string `json:"title"`
	Task  string `json:"task"`
}

// devinScriptedRunID returns the script whose run made a call, or "".
func devinScriptedRunID(metadata map[string]json.RawMessage) string {
	return providerkit.StringField(metadata[devinMetaScriptedRun], "scriptedRunId")
}

// devinScriptGroupLabel labels the group of the subagents that one script runs.
const devinScriptGroupLabel = "Scripted run"

// subagentFromToolCall opens the registry row and the transcript of a subagent at its
// call (Hooks.SubagentFromToolCall), so the tab opens on the task before the subagent
// says anything.
func (a *Agent) subagentFromToolCall(call acp.ToolCallEnvelope) *acp.SubagentObservation {
	metadata := providerkit.RawFields(call.Meta)
	if providerkit.ObjectString(metadata, contracts.DevinMetaInferenceToolName) != contracts.DevinToolRunSubagent {
		return nil
	}
	var input devinSpawnInput
	_ = json.Unmarshal(call.RawInput, &input)
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "Devin subagent"
	}
	observation := &acp.SubagentObservation{
		RowKey: call.ToolCallID, ChildAgentKey: call.ToolCallID, Title: title, Prompt: input.Task,
		Status: bgtask.StatusRunning, Spawns: true,
	}
	if runID := devinScriptedRunID(metadata); runID != "" {
		observation.GroupKey, observation.GroupLabel = runID, devinScriptGroupLabel
	}
	if acp.StatusIsFinal(call.Status) {
		observation.Status, observation.CloseRow = acp.FinalStatus(call.Status), true
		return observation
	}
	a.stateMu.Lock()
	start, started := a.children.takeEarlyStartLocked(input.Title, input.Task)
	if started {
		a.children.linkLocked(call.ToolCallID, start.agentID)
	} else {
		a.children.pending = append(a.children.pending, pendingSpawn{toolCallID: call.ToolCallID, title: input.Title, task: input.Task})
	}
	a.stateMu.Unlock()
	if !started {
		return observation
	}
	// The rename keeps the transcript of the row, so the row needs no child and no prompt of this call.
	a.ApplySubagentObservation(&acp.SubagentObservation{RowKey: call.ToolCallID, RenameFrom: start.agentID, Status: bgtask.StatusRunning})
	observation.ChildAgentKey, observation.Prompt = "", ""
	observation.Status, observation.CloseRow = start.status, start.status.IsFinished()
	return observation
}

// takeEarlyStartLocked returns the subagent that started before this call. The caller holds stateMu.
func (c *childState) takeEarlyStartLocked(title, task string) (earlyStart, bool) {
	index := slices.IndexFunc(c.early, func(start earlyStart) bool { return start.title == title && start.task == task })
	if index < 0 {
		return earlyStart{}, false
	}
	start := c.early[index]
	c.early = slices.Delete(c.early, index, index+1)
	return start, true
}

// linkLocked gives the row of a call to its subagent. The caller holds stateMu.
func (c *childState) linkLocked(toolCallID, agentID string) {
	if c.spawned == nil {
		c.spawned = make(map[string]string)
	}
	c.spawned[toolCallID] = agentID
	if run := c.running[agentID]; run != nil {
		run.rowKey = toolCallID
	}
}

// subagentFromToolCallUpdate reads the end of a `run_subagent` call
// (Hooks.SubagentFromToolCallUpdate). The end of a call whose subagent started leaves
// the row open: a background call ends at once, and a stop of the turn ends the call and
// pauses the subagent. The completion of the subagent itself closes the row. A call
// that ends with no start, such as one that the reader refused, ran no subagent.
func (a *Agent) subagentFromToolCallUpdate(update acp.ToolCallUpdateEnvelope) *acp.SubagentObservation {
	if !acp.StatusIsFinal(update.Status) {
		return nil
	}
	a.stateMu.Lock()
	_, started := a.children.spawned[update.ToolCallID]
	delete(a.children.spawned, update.ToolCallID)
	index := slices.IndexFunc(a.children.pending, func(spawn pendingSpawn) bool { return spawn.toolCallID == update.ToolCallID })
	if index >= 0 {
		a.children.pending = slices.Delete(a.children.pending, index, index+1)
	}
	a.stateMu.Unlock()
	if started || index < 0 {
		return nil
	}
	return &acp.SubagentObservation{
		RowKey: update.ToolCallID, Status: acp.FinalStatus(update.Status), CloseRow: true, Mode: acp.ModeCloseOnly,
		ReportID: update.ToolCallID, Report: agent.SubagentReport{Text: acp.ToolCallText(update.Content)},
	}
}

// subagentsRunning reports whether a subagent runs or waits.
func (a *Agent) subagentsRunning() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return len(a.children.running) > 0
}

// childUpdateRoute returns the registry row of the subagent that owns an update
// (Hooks.ChildUpdateRoute), or "" for an update of the main agent.
func (a *Agent) childUpdateRoute(_ string, metadata map[string]json.RawMessage) string {
	agentID := devinSubagentID(metadata)
	if agentID == "" || agentID == devinRootAgentID {
		return ""
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if run := a.children.running[agentID]; run != nil {
		return run.rowKey
	}
	return ""
}

// handleSubagentLifecycle reads the three updates that state the life of a subagent. It
// answers true for an update that it consumed.
func (a *Agent) handleSubagentLifecycle(metadata map[string]json.RawMessage) bool {
	if raw := metadata[devinMetaSubagentStarted]; providerkit.RawPresent(raw) {
		a.handleSubagentStarted(raw)
		return true
	}
	if raw := metadata[devinMetaSubagentCompleted]; providerkit.RawPresent(raw) {
		a.handleSubagentCompleted(raw)
		return true
	}
	if raw := metadata[devinMetaSubagentPaused]; providerkit.RawPresent(raw) {
		a.handleSubagentPaused(raw)
		return true
	}
	return false
}

// takePendingSpawnLocked returns the call that ran the subagent. The caller holds
// stateMu.
func (c *childState) takePendingSpawnLocked(title, task string) (string, bool) {
	index := slices.IndexFunc(c.pending, func(spawn pendingSpawn) bool { return spawn.title == title && spawn.task == task })
	if index < 0 {
		return "", false
	}
	toolCallID := c.pending[index].toolCallID
	c.pending = slices.Delete(c.pending, index, index+1)
	return toolCallID, true
}

func (a *Agent) handleSubagentStarted(raw json.RawMessage) {
	var started struct {
		AgentID string `json:"agentId"`
		Title   string `json:"title"`
		Task    string `json:"task"`
	}
	if err := json.Unmarshal(raw, &started); err != nil || started.AgentID == "" {
		slog.Warn("devin subagent_started unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.stateMu.Lock()
	if a.children.running == nil {
		a.children.running = make(map[string]*subagentRun)
	}
	rowKey, linked := a.children.takePendingSpawnLocked(started.Title, started.Task)
	if linked {
		a.children.running[started.AgentID] = &subagentRun{}
		a.children.linkLocked(rowKey, started.AgentID)
	} else {
		// A subagent that no call ran gets a row of its own, which a later call can take over.
		rowKey = started.AgentID
		a.children.running[started.AgentID] = &subagentRun{rowKey: rowKey}
		a.children.early = append(a.children.early, earlyStart{agentID: started.AgentID, title: started.Title, task: started.Task, status: bgtask.StatusRunning})
	}
	a.stateMu.Unlock()

	if !linked {
		title := strings.TrimSpace(started.Title)
		if title == "" {
			title = "Devin subagent"
		}
		a.ApplySubagentObservation(&acp.SubagentObservation{
			RowKey: rowKey, ChildAgentKey: rowKey, Title: title, Prompt: started.Task, Status: bgtask.StatusRunning,
		})
	}
	// The subagent has no session of its own. Its agent id stands for one, so a
	// permission request of the subagent reaches its tab (see controlOwner).
	target := acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: started.AgentID, RowKey: rowKey}
	if !a.AttachChildSession(target) {
		return
	}
	if err := a.BindAttachedChildSession(target); err != nil {
		slog.Warn("bind the Devin subagent transcript", "agent_id", a.AgentID(), "row_key", rowKey, "error", err)
	}
}

func (a *Agent) handleSubagentCompleted(raw json.RawMessage) {
	var completed struct {
		AgentID string `json:"agentId"`
		Success bool   `json:"success"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(raw, &completed); err != nil || completed.AgentID == "" {
		slog.Warn("devin subagent_completed unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.stateMu.Lock()
	run := a.children.running[completed.AgentID]
	if run == nil {
		a.stateMu.Unlock()
		return
	}
	delete(a.children.running, completed.AgentID)
	status := bgtask.StatusSucceeded
	switch {
	case completed.Success:
	case run.interrupted:
		status = bgtask.StatusInterrupted
	default:
		status = bgtask.StatusFailed
	}
	if index := slices.IndexFunc(a.children.early, func(start earlyStart) bool { return start.agentID == completed.AgentID }); index >= 0 {
		a.children.early[index].status = status
	}
	a.stateMu.Unlock()
	a.ApplySubagentObservation(&acp.SubagentObservation{
		RowKey: run.rowKey, Status: status, CloseRow: true, Mode: acp.ModeCloseOnly,
		ReportID: run.rowKey, Report: agent.SubagentReport{Text: completed.Summary},
	})
}

// handleSubagentPaused reads a subagent that a stop of the turn paused, and one that
// goes on after the next prompt.
func (a *Agent) handleSubagentPaused(raw json.RawMessage) {
	var paused struct {
		AgentID string `json:"agentId"`
		Paused  bool   `json:"paused"`
	}
	if err := json.Unmarshal(raw, &paused); err != nil {
		slog.Warn("devin subagent_paused unreadable", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.stateMu.Lock()
	run := a.children.running[paused.AgentID]
	a.stateMu.Unlock()
	if run == nil {
		return
	}
	status := bgtask.StatusRunning
	if paused.Paused {
		a.FinishChildTurn(run.rowKey)
		status = bgtask.StatusPaused
	}
	a.ApplySubagentObservation(&acp.SubagentObservation{RowKey: run.rowKey, Status: status})
}

// InterruptChild stops one subagent. childKey is the key of its registry row.
func (a *Agent) InterruptChild(childKey string, _ agent.StopContext) error {
	return a.WithSessionID(func(sessionID string) error {
		a.stateMu.Lock()
		agentID := ""
		for candidate, run := range a.children.running {
			if run.rowKey == childKey {
				agentID = candidate
				// Before the request, because the completion can arrive ahead of the reply.
				run.interrupted = true
			}
		}
		a.stateMu.Unlock()
		if agentID == "" || a.IsStopped() {
			return agent.ErrChildRouteNotReady
		}
		params, err := json.Marshal(map[string]string{"sessionId": sessionID, "agentId": agentID})
		if err != nil {
			return fmt.Errorf("marshal the Devin subagent stop: %w", err)
		}
		if _, err := a.SendRequest(devinCancelSubagentMethod, params, a.APITimeout()); err != nil {
			a.stateMu.Lock()
			if run := a.children.running[agentID]; run != nil {
				run.interrupted = false
			}
			a.stateMu.Unlock()
			return fmt.Errorf("stop the Devin subagent: %w", err)
		}
		return nil
	})
}
