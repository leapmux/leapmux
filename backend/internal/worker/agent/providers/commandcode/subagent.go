package commandcode

import (
	"encoding/json"
	"log/slog"
	"regexp"
	"sort"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

type childState struct {
	rowKey, childID, label, subagentType string
	background                           bool
	identified                           bool
	finishedStatus                       bgtask.Status
}

var nativeAgentID = regexp.MustCompile(`(?m)^agent_id: ([A-Za-z0-9_-]+)$`)

func childRowKey(sessionID, id string) string {
	return bgtask.NormalizeRowKey(sessionID + ":child:" + id)
}

func (a *Agent) observeChild(raw []byte, event nativeEvent) {
	if event.ToolCallID == "" {
		return
	}
	a.Mu.Lock()
	state := a.children[event.ToolCallID]
	entry, known := a.tools.Get(event.ToolCallID)
	opening := entry.Data
	sessionID := a.sessionID
	a.Mu.Unlock()
	if event.Type == contracts.CommandCodeEventSubagentStart {
		if state != nil || !known || opening.name != contracts.CommandCodeToolAgent {
			return
		}
		var input struct {
			Prompt      string `json:"prompt"`
			Description string `json:"description"`
		}
		if json.Unmarshal(opening.input, &input) != nil {
			return
		}
		rowKey := childRowKey(sessionID, event.ToolCallID)
		id, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  event.ToolCallID, ProviderChildKey: rowKey, Title: input.Description})
		if err != nil {
			slog.Warn("open a Command Code child transcript", "error", err)
			return
		}
		if err := a.sink.PersistChildPrompt(id, input.Prompt); agent.OutputFailed(err) {
			slog.Warn("persist the Command Code child prompt", "error", err)
		}
		state = &childState{rowKey: rowKey, childID: id, label: input.Description, subagentType: event.SubagentType, background: event.Background}
		a.Mu.Lock()
		if a.children == nil {
			a.children = make(map[string]*childState)
		}
		a.children[event.ToolCallID] = state
		a.Mu.Unlock()
		providerkit.LogRegistryRefusal("commandcode", "open child", a.sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: rowKey, Kind: bgtask.KindSubagent, ChildAgentID: id, Title: input.Description, Status: bgtask.StatusRunning}))
		return
	}
	if state == nil {
		if event.Type == contracts.CommandCodeEventSubagentStop {
			a.recordSubagentStopUsage(event, nil)
		}
		return
	}
	if event.Type == eventSubagentBackgrounded {
		a.Mu.Lock()
		state.background = true
		a.Mu.Unlock()
		return
	}
	if event.Type == contracts.CommandCodeEventSubagentProgress {
		if err := a.sink.PersistChildMessage(state.childID, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, raw, agent.SpanInfo{}); agent.OutputFailed(err) {
			slog.Warn("persist Command Code child activity", "error", err)
		}
		return
	}
	if event.Type == contracts.CommandCodeEventSubagentStop {
		a.recordSubagentStopUsage(event, state)
		status := childStatus(event.Status)
		if !status.IsFinished() {
			status = bgtask.StatusSucceeded
		}
		a.Mu.Lock()
		if !state.background {
			a.Mu.Unlock()
			return
		}
		state.finishedStatus = status
		identified := state.identified
		a.Mu.Unlock()
		if identified {
			a.finishChild(event.ToolCallID, state, status)
		}
	}
}

func childStatus(status string) bgtask.Status {
	switch status {
	case "interrupted", "stopped", "cancelled", "killed", "aborted":
		return bgtask.StatusStopped
	case "failed", "run_error":
		return bgtask.StatusFailed
	case "running":
		return bgtask.StatusRunning
	default:
		return bgtask.StatusSucceeded
	}
}

func (a *Agent) finishChildTool(event nativeEvent, opening openTool) {
	if opening.name == contracts.CommandCodeToolAgentOutput {
		var input struct {
			AgentID string `json:"agent_id"`
			Action  string `json:"action"`
		}
		if json.Unmarshal(opening.input, &input) != nil || input.AgentID == "" {
			return
		}
		text := nativeText(event.Result)
		if strings.Contains(text, "\nstatus: running\n") {
			return
		}
		a.Mu.Lock()
		key := childRowKey(a.sessionID, input.AgentID)
		a.Mu.Unlock()
		_, status, known, err := a.sink.LookupBackgroundTask(key)
		if err != nil {
			slog.Warn("read a Command Code child task", "error", err)
			return
		}
		if !known || text == "" {
			return
		}
		write := agent.ChildSubagentReportWrite{RowKey: key, Write: agent.SubagentReportWrite{ReportID: "result:" + input.AgentID, Report: agent.SubagentReport{Text: text, Status: bgtask.StatusWire(status)}}}
		if _, err := a.sink.PersistChildSubagentReport(write); agent.OutputFailed(err) {
			slog.Warn("persist a Command Code background child report", "error", err)
		}
		return
	}
	if opening.name != contracts.CommandCodeToolAgent {
		return
	}
	a.Mu.Lock()
	state := a.children[event.ToolCallID]
	sessionID := a.sessionID
	var background bool
	var rowKey string
	if state != nil {
		background = state.background
		rowKey = state.rowKey
	}
	a.Mu.Unlock()
	if state == nil {
		return
	}
	text := nativeText(event.Result)
	if background {
		if event.Type != contracts.CommandCodeEventToolCompleted {
			a.Mu.Lock()
			status := state.finishedStatus
			a.Mu.Unlock()
			if !status.IsFinished() {
				status = bgtask.StatusFailed
			}
			a.finishChild(event.ToolCallID, state, status)
			return
		}
		if match := nativeAgentID.FindStringSubmatch(text); len(match) == 2 {
			key := childRowKey(sessionID, match[1])
			if err := a.sink.RenameBackgroundTask(rowKey, key); err != nil {
				providerkit.LogRegistryRefusal("commandcode", "rename child", err)
			} else {
				a.Mu.Lock()
				state.rowKey = key
				a.Mu.Unlock()
			}
		}
		a.Mu.Lock()
		state.identified = true
		status := state.finishedStatus
		a.Mu.Unlock()
		if status != 0 {
			a.finishChild(event.ToolCallID, state, status)
		}
		return
	}
	status := bgtask.StatusSucceeded
	if event.Type != contracts.CommandCodeEventToolCompleted || strings.HasPrefix(text, "[sub-agent stopped early:") {
		status = bgtask.StatusFailed
	}
	if strings.HasPrefix(text, "[sub-agent interrupted") {
		status = bgtask.StatusStopped
	}
	if text != "" {
		write := agent.ChildSubagentReportWrite{RowKey: rowKey, Write: agent.SubagentReportWrite{ReportID: "result:" + event.ToolCallID, Report: agent.SubagentReport{Label: state.label, Text: text, Status: bgtask.StatusWire(status)}}}
		if _, err := a.sink.PersistChildSubagentReport(write); agent.OutputFailed(err) {
			slog.Warn("persist a Command Code child report", "error", err)
		}
	}
	a.finishChild(event.ToolCallID, state, status)
}

func (a *Agent) finishChild(callID string, state *childState, status bgtask.Status) {
	a.Mu.Lock()
	rowKey := state.rowKey
	childID := state.childID
	delete(a.children, callID)
	a.Mu.Unlock()
	providerkit.LogRegistryRefusal("commandcode", "close child", a.sink.CloseBackgroundTask(rowKey, status))
	a.sink.CleanupChildAgent(childID)
}

type closingChild struct {
	rowKey  string
	childID string
}

// closeChildrenMatching closes every tracked child that satisfies match (or all
// children when match is nil) in deterministic row-key order.
func (a *Agent) closeChildrenMatching(status bgtask.Status, match func(*childState) bool) {
	if a.sink == nil {
		return
	}
	a.Mu.Lock()
	closing := make([]closingChild, 0, len(a.children))
	for callID, child := range a.children {
		if match != nil && !match(child) {
			continue
		}
		closing = append(closing, closingChild{rowKey: child.rowKey, childID: child.childID})
		delete(a.children, callID)
	}
	a.Mu.Unlock()
	sort.Slice(closing, func(left, right int) bool {
		return closing[left].rowKey < closing[right].rowKey
	})
	for _, child := range closing {
		providerkit.LogRegistryRefusal("commandcode", "close child", a.sink.CloseBackgroundTask(child.rowKey, status))
		a.sink.CleanupChildAgent(child.childID)
	}
}
