package hermes

import (
	"encoding/json"
	"log/slog"
	"maps"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Background commands.
//
// A `terminal` call with `background` returns at once, and its result gives the id
// of a process of the gateway. No event reports the end of such a process, unless
// the model asked for a notice. So the agent lists the processes of the session at
// an interval while one runs.

// processPollInterval is the time between two reads of the process list.
const processPollInterval = 2 * time.Second

// processKeyPrefix begins the registry key of a background command. The keys of
// the children share the registry.
const processKeyPrefix = "hermes-process:"

const processWork = "processes"

// nativeProcess is one background command of the session.
type nativeProcess struct {
	ID       string `json:"session_id"`
	Command  string `json:"command"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code"`
	// Reason states why the process ended, such as a kill.
	Reason string `json:"completion_reason"`
}

// status returns the registry status of the process.
func (p nativeProcess) status() bgtask.Status {
	switch p.Reason {
	case "killed", "stopped", "interrupted":
		return bgtask.StatusStopped
	}
	return providerkit.BackgroundProcessStatus(p.Status, p.ExitCode)
}

// trackTerminal opens a registry row for a command that went on in the background.
func (a *Agent) trackTerminal(args, result json.RawMessage) {
	var started struct {
		ID string `json:"session_id"`
	}
	if decodeResult(result, &started) != nil || started.ID == "" {
		return
	}
	var call struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(args, &call)
	a.mu.Lock()
	a.ownedProcesses[processKeyPrefix+started.ID] = a.turn != nil && !a.turn.foreign
	a.mu.Unlock()
	a.applyProcesses([]nativeProcess{{ID: started.ID, Command: call.Command, Status: "running"}}, nil)
	a.readProcesses()
}

// applyProcessOutput reacts to the output of a background command. LeapMux shows
// the state of the command, and not its output.
func (a *Agent) applyProcessOutput(json.RawMessage) { a.readProcesses() }

// readProcesses reads the process list, off the event handler.
func (a *Agent) readProcesses() { a.work.Run(processWork, a.refreshProcesses) }

// refreshProcesses brings the registry up to date, and reads again later while a
// command runs.
func (a *Agent) refreshProcesses() {
	a.mu.Lock()
	stopped, sessionID := a.stopped, a.sessionID
	before := maps.Clone(a.processes)
	a.mu.Unlock()
	if stopped || a.discard.Load() {
		return
	}
	var list struct {
		Processes []nativeProcess `json:"processes"`
	}
	if err := a.gateway.call(a.ctx, methodProcessList, map[string]any{"session_id": sessionID}, &list); err != nil {
		slog.Debug("hermes could not list the background commands", "agent_id", a.agentID, "error", err)
	} else {
		a.dispatchMu.Lock()
		a.applyProcesses(list.Processes, before)
		a.dispatchMu.Unlock()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.processes) == 0 || a.stopped || a.processPolling {
		return
	}
	a.processPolling = true
	a.processPoll = a.clock.AfterFunc(processPollInterval, func() {
		a.mu.Lock()
		a.processPolling = false
		a.mu.Unlock()
		a.readProcesses()
	}, "hermes", "process-poll")
}

// A list can close only rows that existed before the request. A live
// command that started during the read belongs to the next poll.
func (a *Agent) applyProcesses(processes []nativeProcess, before map[string]struct{}) {
	snapshots := make([]providerkit.BackgroundProcessSnapshot, 0, len(processes))
	for _, process := range processes {
		if process.ID == "" {
			continue
		}
		title, isCommand := providerkit.BackgroundProcessTitle("", "", process.Command)
		snapshots = append(snapshots, providerkit.BackgroundProcessSnapshot{
			RowKey: processKeyPrefix + process.ID, Title: title, TitleIsCommand: isCommand, Status: process.status(),
		})
	}
	listed := make(map[string]bool, len(snapshots))
	for _, snapshot := range snapshots {
		listed[snapshot.RowKey] = true
	}
	a.mu.Lock()
	for key := range a.processes {
		if _, known := before[key]; !known && !listed[key] {
			snapshots = append(snapshots, providerkit.BackgroundProcessSnapshot{RowKey: key, Status: bgtask.StatusRunning})
		}
	}
	tracked := a.processes
	ops := providerkit.ReconcileBackgroundProcesses(&tracked, a.agentID, snapshots)
	a.processes = tracked
	for key := range a.ownedProcesses {
		if _, ok := tracked[key]; !ok {
			delete(a.ownedProcesses, key)
		}
	}
	a.mu.Unlock()
	for _, op := range ops {
		if op.Upsert == nil {
			providerkit.LogRegistryRefusal("hermes", "close a background command", a.sink.CloseBackgroundTask(op.RowKey, op.CloseStatus))
		} else if before != nil || op.Upsert.TitleIsCommand {
			providerkit.LogRegistryRefusal("hermes", "open a background command", a.sink.UpsertBackgroundTask(*op.Upsert))
		}
	}
}

// endProcesses closes the rows of the commands that the agent stopped.
func (a *Agent) endProcesses(status bgtask.Status) {
	a.mu.Lock()
	if a.processPoll != nil {
		a.processPoll.Stop()
	}
	snapshots := make([]providerkit.BackgroundProcessSnapshot, 0, len(a.processes))
	for key := range a.processes {
		snapshots = append(snapshots, providerkit.BackgroundProcessSnapshot{RowKey: key, Status: status})
	}
	tracked := a.processes
	ops := providerkit.ReconcileBackgroundProcesses(&tracked, a.agentID, snapshots)
	a.processes = tracked
	a.mu.Unlock()
	for _, op := range ops {
		if op.Upsert == nil {
			providerkit.LogRegistryRefusal("hermes", "close a background command", a.sink.CloseBackgroundTask(op.RowKey, op.CloseStatus))
		}
	}
}
