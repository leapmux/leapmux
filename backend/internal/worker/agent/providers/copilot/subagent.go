package copilot

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// copilotNativeChild is one native subagent and the transcript that holds it.
//
// The native stream states the owner of every event, so a child needs no file
// read to find its parent: `subagent.started` carries the spawning tool call,
// and this agent already knows which transcript that call opened.
type copilotNativeChild struct {
	sink            agent.ProviderServices
	owner           agent.ProviderServices
	ownerAgentID    string
	workerAgentID   string
	nativeAgentID   string
	role            string
	spawnToolCallID string
	// background is true for a subagent that runs in the background. Copilot
	// keeps such a subagent after each turn, idle, for a later message; a
	// foreground subagent ends with its one turn.
	background bool
	// idle is true for a background subagent between its turns. Its row is
	// paused, and a message starts its next turn. outputMu guards it.
	idle bool
	// Reply ownership state for inputs sent to this background child. outputMu guards all fields below.
	liveInteraction    string
	liveIteration      string
	liveIterationEnded bool
	nextAdmissionSeq   uint64
	admissions         []*copilotChildAdmission
	uncertainPrompts   map[[32]byte]int
	replyTurn          *copilotChildReplyTurn
}

// copilotSubagentEvent is the part of every `subagent.*` event that LeapMux reads.
type copilotSubagentEvent struct {
	ToolCallID       string `json:"toolCallId"`
	AgentName        string `json:"agentName"`
	AgentDisplayName string `json:"agentDisplayName"`
	AgentDescription string `json:"agentDescription"`
	Cancelled        bool   `json:"cancelled"`
	// ExecutionMode is `background` for a subagent that runs in the
	// background, and `sync` for one whose parent waits for it.
	ExecutionMode string `json:"executionMode"`
}

// The execution mode of a background subagent, in `subagent.started`.
const copilotExecutionBackground = "background"

// copilotOptionExecutionMode is the child option that states the execution
// mode of a subagent, which decides whether its tab takes a message
// (ChildCapabilities).
const copilotOptionExecutionMode = "execution-mode"

// copilotReadBackgroundTasks is the offReader key for reconciling background
// task promotions after `session.background_tasks_changed`.
const copilotReadBackgroundTasks = "background-tasks"

// copilotTaskInput is the `task` tool's argument object.
type copilotTaskInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	Mode        string `json:"mode"`
}

// sinkFor resolves the transcript that owns an event. A nil child is the root.
func (a *Agent) sinkFor(child *copilotNativeChild) agent.ProviderServices {
	if child == nil {
		return a.sink
	}
	return child.sink
}

// childForEvent resolves the subagent that emitted an event.
//
// An unknown agent ID answers nil, so the event reaches the root transcript
// rather than disappearing. That happens when a resumed session replays a
// subagent whose `subagent.started` this process never saw, and a visible row in
// the wrong transcript is recoverable where a dropped one is not.
func (a *Agent) childForEvent(event copilotEvent) *copilotNativeChild {
	if event.AgentID == "" {
		return nil
	}
	child := a.children[event.AgentID]
	if child == nil {
		slog.Debug("Copilot event identifies an unknown subagent", "agent_id", a.AgentID(), "native_agent_id", event.AgentID, "event", event.Type)
	}
	return child
}

// startNativeSubagent opens the child transcript for one spawned subagent.
//
// The spawning tool call states the owner, so a nested subagent reaches the
// transcript of the subagent that spawned it rather than the root.
func (a *Agent) startNativeSubagent(raw []byte, event copilotEvent) {
	var started copilotSubagentEvent
	if err := json.Unmarshal(event.Data, &started); err != nil || started.ToolCallID == "" || event.AgentID == "" {
		slog.Warn("Read Copilot subagent start", "agent_id", a.AgentID(), "error", err)
		a.persistNativeFrame(raw, agent.SpanInfo{})
		return
	}
	if existing := a.children[event.AgentID]; existing != nil {
		// A repeated start for a subagent that already runs. Opening a second
		// transcript would strand the first one's registry row as Running forever.
		a.persistNativeFrameTo(existing.owner, raw, agent.SpanInfo{})
		return
	}
	tool := a.openTools[started.ToolCallID]
	owner := a.sink
	ownerAgentID := a.AgentID()
	if tool != nil && tool.child != nil {
		owner, ownerAgentID = tool.child.sink, tool.child.workerAgentID
	}
	var input copilotTaskInput
	if tool != nil {
		if err := json.Unmarshal(tool.arguments, &input); err != nil {
			slog.Debug("Decode Copilot subagent arguments", "agent_id", a.AgentID(), "tool_call_id", started.ToolCallID, "error", err)
		}
	}
	title := sessionstore.FirstNonBlank(input.Name, started.AgentDisplayName, started.AgentName, input.Description, started.AgentDescription)
	background := started.ExecutionMode == copilotExecutionBackground
	workerAgentID, err := owner.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  started.ToolCallID, ProviderChildKey: event.AgentID, AgentSessionID: a.currentNativeSessionID(), Title: title,
		Options: optionmap.Map{copilotOptionExecutionMode: started.ExecutionMode},
	})
	if err != nil {
		slog.Error("Open Copilot subagent transcript", "agent_id", a.AgentID(), "tool_call_id", started.ToolCallID, "error", err)
		a.persistNativeFrameTo(owner, raw, agent.SpanInfo{})
		return
	}
	if _, status, found, lookupErr := owner.LookupBackgroundTask(event.AgentID); lookupErr != nil {
		slog.Warn("Lookup Copilot subagent before start", "agent_id", a.AgentID(), "native_agent_id", event.AgentID, "error", lookupErr)
	} else if found && status.IsFinished() {
		providerkit.LogRegistryRefusal("copilot", "revive subagent", owner.ReviveBackgroundTask(event.AgentID))
	}
	child := &copilotNativeChild{
		sink: owner.ChildSink(workerAgentID), owner: owner, ownerAgentID: ownerAgentID,
		workerAgentID: workerAgentID, nativeAgentID: event.AgentID,
		role:            sessionstore.FirstNonBlank(started.AgentName, started.AgentDisplayName, input.Name),
		spawnToolCallID: started.ToolCallID,
		background:      background,
	}
	if a.children == nil {
		a.children = make(map[string]*copilotNativeChild)
	}
	a.children[event.AgentID] = child
	if err := owner.PersistChildPrompt(workerAgentID, input.Prompt); agent.OutputFailed(err) {
		slog.Warn("Persist Copilot subagent prompt", "agent_id", a.AgentID(), "child_agent_id", workerAgentID, "error", err)
	}
	providerkit.LogRegistryRefusal("copilot", "upsert subagent", owner.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: event.AgentID, Kind: bgtask.KindSubagent, ChildAgentID: workerAgentID,
		ParentAgentID: ownerAgentID, Title: title, Status: bgtask.StatusRunning,
	}))
	a.publishChildTurn(child, true)
	a.persistNativeFrameTo(owner, raw, agent.SpanInfo{})
}

// finishNativeSubagent closes one subagent's registry row and its transcript state.
func (a *Agent) finishNativeSubagent(raw []byte, event copilotEvent) {
	if event.AgentID != "" {
		a.resetNativeRetry(event.AgentID)
	}
	var finished copilotSubagentEvent
	decodeError := json.Unmarshal(event.Data, &finished)
	child := a.children[event.AgentID]
	if child == nil {
		child = a.childForSpawnToolCall(finished.ToolCallID)
	}
	if decodeError != nil {
		slog.Warn("Read Copilot subagent completion", "agent_id", a.AgentID(), "error", decodeError)
		a.persistNativeFrameTo(a.sinkFor(child), raw, agent.SpanInfo{})
		return
	}
	status := bgtask.StatusSucceeded
	switch {
	case finished.Cancelled:
		status = bgtask.StatusStopped
	case event.Type == contracts.CopilotEventSubagentFailed:
		status = bgtask.StatusFailed
	}
	if child == nil {
		if event.AgentID != "" {
			providerkit.LogRegistryRefusal("copilot", "close subagent", a.sink.CloseBackgroundTask(event.AgentID, status))
		}
		a.persistNativeFrame(raw, agent.SpanInfo{})
		return
	}
	a.resetNativeRetry(child.nativeAgentID)
	if child.background && status == bgtask.StatusSucceeded {
		a.pauseNativeChild(raw, child)
		return
	}
	delete(a.children, child.nativeAgentID)
	completion := providerkit.ChildCompletion(status)
	a.closeStreamedNativeText(child, completion)
	a.closeOpenNativeTools(child, completion)
	a.clearNativeChildControls(child.nativeAgentID)
	switch status {
	case bgtask.StatusStopped:
		a.retireChildReply(child, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED)
	case bgtask.StatusFailed:
		a.retireChildReply(child, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED)
	default:
		a.completeChildReply(child)
		a.retireChildAdmissions(child, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED)
	}
	a.persistNativeFrameTo(child.sink, raw, agent.SpanInfo{})
	providerkit.ResetSpansAndProgress(child.sink)
	a.publishChildTurn(child, false)
	providerkit.LogRegistryRefusal("copilot", "close subagent", child.owner.CloseBackgroundTask(child.nativeAgentID, status))
	child.owner.CleanupChildAgent(child.workerAgentID)
}

// pauseNativeChild keeps a background subagent whose turn completed. Copilot
// holds it idle for a later message, from the parent's `write_agent` or from
// its own tab, and a message starts its next turn in the same transcript. The
// row stays open and paused, so the subagent's later turns keep their route.
func (a *Agent) pauseNativeChild(raw []byte, child *copilotNativeChild) {
	a.persistNativeFrameTo(child.sink, raw, agent.SpanInfo{})
	a.markNativeChildIdle(child)
}

// markNativeChildIdle pauses the row of a running background subagent that
// finished a turn. It does nothing for a foreground subagent, an idle one, or
// an unknown one. Still-open child tool calls remain open across the pause.
func (a *Agent) markNativeChildIdle(child *copilotNativeChild) {
	if child == nil || !child.background {
		return
	}
	a.completeChildReply(child)
	if child.idle {
		return
	}
	child.idle = true
	a.closeStreamedNativeText(child, agent.MessageCompletionComplete)
	providerkit.LogRegistryRefusal("copilot", "pause subagent", child.owner.UpdateBackgroundTaskStatus(child.nativeAgentID, bgtask.StatusPaused, ""))
	a.publishChildTurn(child, false)
	child.sink.ReportProgress(agent.ResetOutputProgress(copilotResponseSizeScope))
	child.sink.ReportProgress(agent.ResetModelProgress())
}

// handleBackgroundTasksChanged queries Copilot's task list off the reader
// goroutine and promotes any running sync subagent that moved to the background.
// offReader holds sessionMu for reading, so the lock order remains sessionMu -> outputMu.
func (a *Agent) handleBackgroundTasksChanged() {
	raw, err := a.requestNativeSession("tasks.list", nil)
	if err != nil {
		slog.Warn("List Copilot background tasks", "agent_id", a.AgentID(), "error", err)
		return
	}
	var list copilotTaskList
	if err := json.Unmarshal(raw, &list); err != nil {
		slog.Warn("Read Copilot background task list", "agent_id", a.AgentID(), "error", err)
		return
	}
	type promotedChild struct {
		sink   agent.ProviderServices
		active bool
		seq    uint64
	}
	var promoted []promotedChild
	a.outputMu.Lock()
	if !a.closing {
		for _, task := range list.Tasks {
			if task.Type != copilotTaskTypeAgent || task.ExecutionMode != copilotExecutionBackground {
				continue
			}
			child := a.childForSpawnToolCall(task.ToolCallID)
			if child == nil && task.ID != "" {
				child = a.children[task.ID]
			}
			if child == nil || child.background {
				continue
			}
			child.background = true
			// Allocate the turn sequence while holding outputMu so a concurrent
			// finish/idle transition that acquires outputMu afterward always
			// receives a strictly higher sequence and cannot be overwritten.
			a.stateMu.Lock()
			seq := a.turnOrder.NextTurnSeq()
			a.stateMu.Unlock()
			promoted = append(promoted, promotedChild{sink: child.sink, active: !child.idle, seq: seq})
		}
	}
	a.outputMu.Unlock()
	for _, item := range promoted {
		item.sink.PersistSettingsRefresh(optionmap.Map{copilotOptionExecutionMode: copilotExecutionBackground})
		providerkit.PublishTurnStateTo(item.sink, agent.TurnState{Active: item.active, Steerable: item.active}, item.seq)
	}
}

// resumeNativeChild reopens the row of an idle background subagent whose next
// turn starts.
func (a *Agent) resumeNativeChild(child *copilotNativeChild) {
	if child == nil || !child.idle {
		return
	}
	child.idle = false
	providerkit.LogRegistryRefusal("copilot", "resume subagent", child.owner.UpdateBackgroundTaskStatus(child.nativeAgentID, bgtask.StatusRunning, ""))
	a.publishChildTurn(child, true)
}

// publishChildTurn reports the turn of a subagent on its own tab, so the
// tab's input queue holds a message while a turn runs and delivers it once the
// subagent waits. A running background subagent takes a steer: Copilot queues
// the message for the turn that follows the running one.
func (a *Agent) publishChildTurn(child *copilotNativeChild, active bool) {
	a.publishChildTurnState(child.sink, active, active && child.background)
}

func (a *Agent) publishChildTurnState(sink agent.ProviderServices, active, steerable bool) {
	a.stateMu.Lock()
	sequence := a.turnOrder.NextTurnSeq()
	a.stateMu.Unlock()
	providerkit.PublishTurnStateTo(sink, agent.TurnState{Active: active, Steerable: steerable}, sequence)
}

func (a *Agent) childForSpawnToolCall(toolCallID string) *copilotNativeChild {
	if toolCallID == "" {
		return nil
	}
	for _, child := range a.children {
		if child.spawnToolCallID == toolCallID {
			return child
		}
	}
	return nil
}

// clearNativeChildren ends every open subagent transcript and closes open root
// and child tools with completion.
//
// A session replacement and a process stop both reach it, so each child leaves
// its registry row closed rather than running forever.
func (a *Agent) clearNativeChildren(completion agent.MessageCompletion, status bgtask.Status) {
	for nativeAgentID := range a.retries {
		a.resetNativeRetry(nativeAgentID)
	}
	// A session that goes away takes every unfinished segment with it, so the text
	// each transcript had already streamed is stored before its sink is dropped.
	a.closeStreamedNativeText(nil, completion)
	a.closeOpenNativeTools(nil, completion)
	children := a.children
	a.children = nil
	for _, child := range orderedNativeChildren(children) {
		a.closeStreamedNativeText(child, completion)
		a.closeOpenNativeTools(child, completion)
		a.clearNativeChildControls(child.nativeAgentID)
		a.retireChildReply(child, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED)
		a.publishChildTurn(child, false)
		providerkit.LogRegistryRefusal("copilot", "close subagent", child.owner.CloseBackgroundTask(child.nativeAgentID, status))
		providerkit.ResetSpansAndProgress(child.sink)
		child.owner.CleanupChildAgent(child.workerAgentID)
	}
}

// orderedNativeChildren sorts children deterministically with deeper nested
// subagents before their parents, breaking ties by native agent ID.
func orderedNativeChildren(children map[string]*copilotNativeChild) []*copilotNativeChild {
	byWorkerID := make(map[string]*copilotNativeChild, len(children))
	for _, child := range children {
		if child.workerAgentID != "" {
			byWorkerID[child.workerAgentID] = child
		}
	}
	depths := make(map[string]int, len(children))
	for id, child := range children {
		depth := 0
		seen := map[*copilotNativeChild]struct{}{child: {}}
		for current := child; current.ownerAgentID != ""; {
			parent := byWorkerID[current.ownerAgentID]
			if parent == nil {
				break
			}
			if _, cycle := seen[parent]; cycle {
				break
			}
			seen[parent] = struct{}{}
			depth++
			current = parent
		}
		depths[id] = depth
	}
	keys := make([]string, 0, len(children))
	for id := range children {
		keys = append(keys, id)
	}
	slices.SortFunc(keys, func(left, right string) int {
		if order := cmp.Compare(depths[right], depths[left]); order != 0 {
			return order
		}
		return cmp.Compare(left, right)
	})
	ordered := make([]*copilotNativeChild, 0, len(keys))
	for _, id := range keys {
		ordered = append(ordered, children[id])
	}
	return ordered
}

var _ agent.ChildInterrupter = (*Agent)(nil)
var _ agent.ChildSteerer = (*Agent)(nil)

// errCopilotSubagentEnded refuses a message to a subagent that ended. A turn
// that the message started would reach no one.
var errCopilotSubagentEnded = errors.New("the subagent ended, so it takes no message")

// errCopilotForegroundSubagent refuses a message to a foreground subagent.
// Copilot accepts the message, but a foreground subagent never reads it: it
// ends with its one turn, and only a background subagent reads its messages.
var errCopilotForegroundSubagent = errors.New("copilot passes a message only to a subagent that runs in the background")

// copilotTaskList is the part of a `session.tasks.list` answer that LeapMux reads.
type copilotTaskList struct {
	Tasks []struct {
		Type       string `json:"type"`
		ID         string `json:"id"`
		ToolCallID string `json:"toolCallId"`
		// ExecutionMode is `background`, or `sync` for a subagent whose parent waits for it. The
		// list holds both.
		ExecutionMode string `json:"executionMode"`
	} `json:"tasks"`
}

// copilotTaskTypeAgent is the type of a subagent's task.
const copilotTaskTypeAgent = "agent"

// copilotChildState is the state of one subagent that a child operation reads.
type copilotChildState struct {
	spawnToolCallID string
	background      bool
	idle            bool
}

// childState returns the state of the subagent whose native agent ID is
// childKey, and false for a subagent that ended.
func (a *Agent) childState(childKey string) (copilotChildState, bool) {
	a.outputMu.Lock()
	defer a.outputMu.Unlock()
	child := a.children[childKey]
	if child == nil {
		return copilotChildState{}, false
	}
	return copilotChildState{spawnToolCallID: child.spawnToolCallID, background: child.background, idle: child.idle}, true
}

// childTaskID finds the task of the subagent that the tool call spawnToolCallID
// started. Copilot tracks each subagent as a task of the session, and the task
// states its spawning tool call. A task's own ID is the subagent's agent ID or
// that tool call, depending on how Copilot learned of the task, so the lookup
// reads the list rather than guessing. The caller holds sessionMu.
func (a *Agent) childTaskID(spawnToolCallID string) (string, error) {
	raw, err := a.requestNativeSession("tasks.list", nil)
	if err != nil {
		return "", fmt.Errorf("list the Copilot tasks: %w", err)
	}
	var list copilotTaskList
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", fmt.Errorf("read the Copilot task list: %w", err)
	}
	for _, task := range list.Tasks {
		if task.Type == copilotTaskTypeAgent && task.ToolCallID == spawnToolCallID && task.ID != "" {
			return task.ID, nil
		}
	}
	return "", agent.ErrChildRouteNotReady
}

// InterruptChild stops the running turn of one subagent with Copilot's task
// cancel, and leaves the parent's turn running. Copilot then ends the subagent
// with a cancelled completion, which closes its row as stopped. When the
// subagent is idle, it closes any cross-turn open tools as interrupted and
// resets the child's spans and progress without sending a cancel RPC.
func (a *Agent) InterruptChild(childKey string, _ agent.StopContext) error {
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	a.outputMu.Lock()
	child := a.children[childKey]
	if child == nil {
		a.outputMu.Unlock()
		return nil
	}
	if child.idle {
		a.closeOpenNativeTools(child, agent.MessageCompletionInterrupted)
		providerkit.ResetSpansAndProgress(child.sink)
		a.outputMu.Unlock()
		return nil
	}
	spawnToolCallID := child.spawnToolCallID
	a.outputMu.Unlock()
	taskID, err := a.childTaskID(spawnToolCallID)
	if err != nil {
		return err
	}
	raw, err := a.requestNativeSession("tasks.cancel", map[string]any{"id": taskID})
	if err != nil {
		return fmt.Errorf("cancel the Copilot subagent: %w", err)
	}
	var result struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("read the Copilot task cancel: %w", err)
	}
	if !result.Cancelled {
		if now, still := a.childState(childKey); still && !now.idle {
			return fmt.Errorf("copilot did not cancel the subagent task %s", taskID)
		}
	}
	return nil
}

// SendChildInput sends a message to an idle background subagent, which reads
// it in its next turn. A running background subagent answers busy, and the
// queue steers the message (SteerChildInput). A foreground subagent and an
// ended one take no message.
func (a *Agent) SendChildInput(childKey string, input agent.ChildInput) (agent.ChildInputResult, error) {
	state, known := a.childState(childKey)
	switch {
	case !known:
		return agent.ChildInputResult{StartsTurn: true}, errCopilotSubagentEnded
	case !state.background:
		return agent.ChildInputResult{StartsTurn: true}, errCopilotForegroundSubagent
	case !state.idle:
		return agent.ChildInputResult{StartsTurn: true}, agent.ErrAgentBusy
	}
	receipt, err := a.sendChildMessage(childKey, state, input.Content, input.Attachments, false, nil)
	return agent.ChildInputResult{StartsTurn: true, NativeReceipt: receipt}, err
}

// SteerChildInput sends a keyed steer to a running background subagent
// and resolves the queue row once Copilot echoes that client message.
func (a *Agent) SteerChildInput(childKey string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	state, known := a.childState(childKey)
	switch {
	case !known || state.idle:
		return agent.NativeInputReceipt{}, agent.ErrNoActiveTurn
	case !state.background:
		return agent.NativeInputReceipt{}, errCopilotForegroundSubagent
	}
	var steer *copilotQueuedSteer
	if request.InputID != "" && request.AttemptID != "" {
		steer = &copilotQueuedSteer{
			prompt: request.Content,
			resolution: agent.SteerResolution{
				InputID: request.InputID, AttemptID: request.AttemptID,
			},
		}
	}
	_, err := a.sendChildMessage(childKey, state, request.Content, request.Attachments, true, steer)
	return agent.NativeInputReceipt{}, err
}

// ChildSteerPolicy holds the steer row until echo and keeps a steered
// background-child message pending when the child finishes its running turn
// while delivery is in flight: Copilot wakes the idle child to read it.
func (*Agent) ChildSteerPolicy() agent.SteerPolicy {
	return agent.SteerPolicy{RowAtEcho: true, SurvivesTurnEnd: true}
}

// ActiveChildTurnState reports the running turn of a subagent. Only a
// background subagent takes a message during it.
func (a *Agent) ActiveChildTurnState(childKey string) agent.TurnState {
	state, known := a.childState(childKey)
	running := known && !state.idle
	return agent.TurnState{Active: running, Steerable: running && state.background}
}

// sendChildMessage sends a message to the subagent of state with Copilot's
// task message. Copilot's task message carries text alone, so an attachment is
// refused. Passing an empty fromAgentId matches Copilot's own interactive client:
// the model sees the unmodified prompt and the child's user.message echo omits
// source, keeping client inputs disjoint from parent write_agent calls.
func (a *Agent) sendChildMessage(childKey string, state copilotChildState, content string, attachments []*leapmuxv1.Attachment, isSteer bool, steer *copilotQueuedSteer) (agent.NativeInputReceipt, error) {
	if len(attachments) > 0 {
		return agent.NativeInputReceipt{}, fmt.Errorf("copilot sends a subagent text alone, not an attachment")
	}
	a.sessionMu.RLock()
	defer a.sessionMu.RUnlock()
	if a.IsStopped() {
		return agent.NativeInputReceipt{}, fmt.Errorf("agent is stopped")
	}
	taskID, err := a.childTaskID(state.spawnToolCallID)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	child, admission, err := a.beginChildAdmission(childKey, content, isSteer, steer)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	raw, err := a.requestNativeSession("tasks.sendMessage", map[string]any{
		"id": taskID, "message": content, "fromAgentId": "",
	})
	if err != nil {
		classified := providerkit.ClassifyJSONRPCDeliveryError("send the message to the Copilot subagent", err)
		a.discardChildAdmission(child, admission, errors.Is(classified, agent.ErrDeliveryUncertain))
		return agent.NativeInputReceipt{}, classified
	}
	var result struct {
		Sent  *bool  `json:"sent"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		a.discardChildAdmission(child, admission, true)
		return agent.NativeInputReceipt{}, fmt.Errorf("%w: read the Copilot task message: %w", agent.ErrDeliveryUncertain, err)
	}
	if result.Sent == nil {
		a.discardChildAdmission(child, admission, true)
		return agent.NativeInputReceipt{}, fmt.Errorf("%w: read the Copilot task message: Copilot omitted the delivery receipt", agent.ErrDeliveryUncertain)
	}
	if !*result.Sent {
		a.discardChildAdmission(child, admission, false)
		reason := result.Error
		if reason == "" {
			reason = "Copilot did not deliver it"
		}
		return agent.NativeInputReceipt{}, fmt.Errorf("the message did not reach the Copilot subagent: %s", reason)
	}
	a.acceptChildAdmission(child, admission)
	return admission.receipt, nil
}
