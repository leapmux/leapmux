package devin

import (
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// callState follows the tool calls. Guarded by Agent.stateMu.
type callState struct {
	// previews holds the size of the arguments that Devin showed of each call that
	// the model still writes, by tool-call id.
	previews map[string]int
	// judged holds each call that the service judges in the Smart mode.
	judged map[string]bool
	// plans holds the plan of each call that asks to leave the Plan mode.
	plans map[string]devinPlan
}

// shellState follows the shell commands that run in the background. Guarded by
// Agent.stateMu.
type shellState struct {
	// byCall maps the tool call of a background command to the id of its shell.
	byCall map[string]string
}

// devinShellRowPrefix keys the registry row of one background shell command.
const devinShellRowPrefix = "devin-shell:"

// devinPreviewScope identifies the progress of the arguments of one call.
const devinPreviewScope = "devin:arguments:"

// devinToolUpdate is the part of a `tool_call` or a `tool_call_update` that LeapMux
// reads before the base does.
type devinToolUpdate struct {
	SessionUpdate string                     `json:"sessionUpdate"`
	ToolCallID    string                     `json:"toolCallId"`
	Status        string                     `json:"status"`
	RawInput      json.RawMessage            `json:"rawInput"`
	Meta          map[string]json.RawMessage `json:"_meta"`
}

// handleSessionUpdate reads a change of the mode, and what a tool update states beside its row
// (Hooks.SessionUpdateHandler). It answers true for an update that it consumed.
func (a *Agent) handleSessionUpdate(sessionID string, root agent.ProviderServices, raw json.RawMessage) bool {
	var update devinToolUpdate
	if json.Unmarshal(raw, &update) != nil || !a.IsCurrentSession(sessionID) {
		return false
	}
	if update.SessionUpdate == contracts.ACPUpdateCurrentMode {
		a.observeMode(raw)
		return false
	}
	if update.ToolCallID == "" {
		return false
	}
	switch update.SessionUpdate {
	case contracts.ACPUpdateToolCall:
		// A call can reuse the id of an earlier one, whose exit says nothing about it.
		a.exits.forget(update.ToolCallID)
		a.endPreview(a.callOwner(root, update.Meta), update.ToolCallID)
		a.rememberPlan(update)
		return false
	case contracts.ACPUpdateToolCallUpdate:
	default:
		return false
	}
	if a.handleSubagentLifecycle(update.Meta) {
		return true
	}
	if exit := update.Meta[devinMetaTerminalExit]; providerkit.RawPresent(exit) {
		a.exits.record(update.ToolCallID, exit)
	}
	owner := a.callOwner(root, update.Meta)
	a.observeJudgment(owner, update)
	a.observeBackgroundShell(update)
	if update.Status != "" || a.callIsOpen(update) {
		return false
	}
	// An update of a call that no `tool_call` opened shows the arguments that the model
	// still writes. Devin sends it only for a client that groups messages. The call has
	// no row yet, so the preview is progress of the model.
	a.reportPreview(owner, update)
	return true
}

// callOwner returns the transcript services of the agent that runs a call.
func (a *Agent) callOwner(root agent.ProviderServices, metadata map[string]json.RawMessage) agent.ProviderServices {
	if agentID := devinSubagentID(metadata); agentID != "" && agentID != devinRootAgentID {
		if owner, found := a.SessionOwner(agentID); found {
			return owner
		}
	}
	return root
}

// callIsOpen reports whether the transcript of the call holds it open. An update can
// omit the owner, as each preview of a background command does.
func (a *Agent) callIsOpen(update devinToolUpdate) bool {
	if a.HasOpenRootTool(update.ToolCallID) {
		return true
	}
	agentID := devinSubagentID(update.Meta)
	if agentID == "" || agentID == devinRootAgentID {
		return false
	}
	_, open := a.OpenToolSink(agentID, update.ToolCallID)
	return open
}

// reportPreview counts the arguments that the model wrote since the last preview. Each
// preview holds all of them.
func (a *Agent) reportPreview(owner agent.ProviderServices, update devinToolUpdate) {
	arguments := string(update.RawInput)
	a.stateMu.Lock()
	seen := a.calls.previews[update.ToolCallID]
	if len(arguments) > seen {
		if a.calls.previews == nil {
			a.calls.previews = make(map[string]int)
		}
		a.calls.previews[update.ToolCallID] = len(arguments)
	}
	a.stateMu.Unlock()
	if owner == nil || len(arguments) <= seen {
		return
	}
	owner.ReportProgress(agent.ModelTextProgress(devinPreviewScope+update.ToolCallID, arguments[seen:]))
}

// endPreview closes the progress of the arguments when Devin announces the call.
func (a *Agent) endPreview(owner agent.ProviderServices, toolCallID string) {
	a.stateMu.Lock()
	_, shown := a.calls.previews[toolCallID]
	delete(a.calls.previews, toolCallID)
	a.stateMu.Unlock()
	if shown && owner != nil {
		owner.ReportProgress(agent.CompleteModelProgress(devinPreviewScope + toolCallID))
	}
}

// observeJudgment shows the check of one call in the Smart mode, where the service
// judges the call before it runs. The badge ends with the judgment.
func (a *Agent) observeJudgment(owner agent.ProviderServices, update devinToolUpdate) {
	judging, stated := update.Meta[devinMetaJudging]
	if !stated || owner == nil {
		return
	}
	checking := providerkit.RawBool(judging)
	a.stateMu.Lock()
	changed := a.calls.judged[update.ToolCallID] != checking
	if checking {
		if a.calls.judged == nil {
			a.calls.judged = make(map[string]bool)
		}
		a.calls.judged[update.ToolCallID] = true
	} else {
		delete(a.calls.judged, update.ToolCallID)
	}
	a.stateMu.Unlock()
	if changed {
		providerkit.PublishPermissionCheck(owner, update.ToolCallID, checking)
	}
}

// observeBackgroundShell keeps one registry row for a command that moved to the
// background. The updates of its tool call go on after the turn, until the command
// ends.
func (a *Agent) observeBackgroundShell(update devinToolUpdate) {
	if shellID := providerkit.ObjectString(update.Meta, devinMetaBackgroundShellID); shellID != "" {
		a.openBackgroundShell(update, shellID)
		return
	}
	if !acp.StatusIsFinal(update.Status) {
		return
	}
	a.stateMu.Lock()
	shellID, background := a.shells.byCall[update.ToolCallID]
	delete(a.shells.byCall, update.ToolCallID)
	a.stateMu.Unlock()
	if !background {
		return
	}
	a.ApplySubagentObservation(&acp.SubagentObservation{
		RowKey: devinShellRowPrefix + shellID, Status: a.backgroundShellStatus(update), CloseRow: true, Mode: acp.ModeCloseOnly,
	})
}

func (a *Agent) openBackgroundShell(update devinToolUpdate, shellID string) {
	a.stateMu.Lock()
	_, known := a.shells.byCall[update.ToolCallID]
	if !known {
		if a.shells.byCall == nil {
			a.shells.byCall = make(map[string]string)
		}
		a.shells.byCall[update.ToolCallID] = shellID
	}
	a.stateMu.Unlock()
	if known {
		return
	}
	title, isCommand := providerkit.ObjectString(update.Meta, devinMetaBackgroundCommand), true
	if title == "" {
		title, isCommand = "Shell "+shellID, false
	}
	a.ApplySubagentObservation(&acp.SubagentObservation{
		RowKey: devinShellRowPrefix + shellID, Kind: bgtask.KindShell, Title: title, TitleIsCommand: isCommand, Status: bgtask.StatusRunning,
	})
}

// backgroundShellStatus reads how a background command ended. A command that LeapMux or
// the model killed ends with the exit code -1 or with no exit at all.
func (a *Agent) backgroundShellStatus(update devinToolUpdate) bgtask.Status {
	if update.Status != "completed" {
		return acp.FinalStatus(update.Status)
	}
	exit, found := a.exits.read(update.ToolCallID)
	switch {
	case !found || exit.ExitCode == nil || *exit.ExitCode < 0:
		return bgtask.StatusStopped
	case *exit.ExitCode != 0:
		return bgtask.StatusFailed
	default:
		return bgtask.StatusSucceeded
	}
}
