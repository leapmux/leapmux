package antigravity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func (a *Agent) ensureChildren(parent *cascadeState) {
	a.Mu.Lock()
	type pendingChild struct {
		id     string
		record *childKey
	}
	records := make([]pendingChild, 0, len(parent.childKeys))
	for id, record := range parent.childKeys {
		if record.state == nil && !record.refused {
			records = append(records, pendingChild{id: id, record: record})
		}
	}
	// The registry lists the rows in the order that they open, so open the
	// children in the order that the cascade registered them.
	slices.SortFunc(records, func(left, right pendingChild) int {
		return cmp.Compare(left.record.position, right.record.position)
	})
	a.Mu.Unlock()
	for _, child := range records {
		a.ensureOneChild(parent, child.id, child.record)
	}
	a.linkPendingChildSpans(parent)
}

func (a *Agent) ensureOneChild(parent *cascadeState, childID string, expectedRecord *childKey) {
	a.childSetupMu.Lock()
	defer a.childSetupMu.Unlock()
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(parent) || parent.closed {
		a.Mu.Unlock()
		return
	}
	record := parent.childKeys[childID]
	if record == nil || record != expectedRecord || record.state != nil || record.refused {
		a.Mu.Unlock()
		return
	}
	role, spawnSpan, stored, idle := record.role, record.spawnSpanID, record.stored, record.idle
	groupKey, groupLabel := record.groupKey, record.groupLabel
	a.Mu.Unlock()
	childAgentID, err := parent.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,

		ProviderChildKey: childID, AgentSessionID: childID, Title: role, SpawnSpanID: spawnSpan,
	})
	if err != nil {
		if errors.Is(err, agent.ErrChildIdentityRefused) {
			a.Mu.Lock()
			if !record.refused {
				slog.Warn("antigravity child identity refused", "agent_id", a.AgentID(), "cascade_id", childID)
			}
			record.refused = true
			a.Mu.Unlock()
			return
		}
		slog.Warn("antigravity ensure child", "agent_id", a.AgentID(), "cascade_id", childID, "error", err)
		return
	}
	a.Mu.Lock()
	parentCurrent := a.cascadeCurrentLocked(parent) && !parent.closed && parent.childKeys[childID] == record
	a.Mu.Unlock()
	if !parentCurrent {
		a.queueChildRowClose(childID, bgtask.StatusStopped)
		return
	}
	state := newCascadeState(childID, parent.sink.ChildSink(childAgentID), parent.generation, stored)
	state.parent = parent
	state.childAgentID = childAgentID
	state.rowOpen = true
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(parent) || parent.closed || parent.childKeys[childID] != record {
		a.Mu.Unlock()
		a.queueChildRowClose(childID, bgtask.StatusStopped)
		return
	}
	record.state = state
	a.cascades[childID] = state
	a.Mu.Unlock()
	a.Mu.Lock()
	current := a.cascadeCurrentLocked(state)
	a.Mu.Unlock()
	if !current {
		return
	}
	providerkit.LogRegistryRefusal("antigravity", "upsert", a.sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: childID, ChildAgentID: childAgentID, Kind: bgtask.KindSubagent,
		GroupKey: groupKey, GroupLabel: groupLabel,
		Title: role, Description: role, Status: bgtask.StatusRunning,
	}))
	a.Mu.Lock()
	current = a.cascadeCurrentLocked(state)
	a.Mu.Unlock()
	if !current {
		a.queueChildRowClose(childID, bgtask.StatusStopped)
		return
	}
	if stored && idle {
		a.closeChildRow(state, bgtask.StatusEndedWithUnknownOutcome)
	}
	if stored {
		a.startCascadeWorker(state, a.startStoredChild)
		return
	}
	a.startCascadeStream(state)
}

func (a *Agent) startStoredChild(ctx context.Context, state *cascadeState) {
	var err error
	for attempt := range 3 {
		var count int
		attemptCtx, cancel := context.WithTimeout(ctx, a.rpc.timeout)
		count, err = a.rpc.readStepCount(attemptCtx, state.id)
		cancel()
		if err == nil {
			a.Mu.Lock()
			if state.closed || !a.cascadeCurrentLocked(state) {
				a.Mu.Unlock()
				return
			}
			state.seededCount = count
			a.Mu.Unlock()
			a.runCascadeStream(ctx, state)
			return
		}
		if isStreamNotFound(err) {
			break
		}
		if attempt < 2 {
			timer := a.clock.NewTimer(time.Duration(attempt+1)*100*time.Millisecond, antigravityStreamReconnectTimerTag)
			select {
			case <-ctx.Done():
				timer.Stop(antigravityStreamReconnectTimerTag)
				return
			case <-timer.C:
			}
		}
	}
	if ctx.Err() == nil {
		a.fatalCascade(state, err)
	}
}

// installRegisteredChild opens a child that the agent's registry links to a
// transcript but that no stream of this process reported. A workflow agent of
// a resumed session is such a child: its card is in a step before the replay
// boundary, and subtrajectoryUpdates never lists it. A new record opens as a
// stored, idle child of the root, so ensureOneChild reads its replay boundary
// and nothing replays. A key that the registry does not link to a transcript
// opens nothing, so a guessed native ID cannot start a conversation.
//
// An existing record is never marked stored: it is a live child whose setup
// failed, and a stored record would skip its history.
func (a *Agent) installRegisteredChild(childKey string) {
	a.Mu.Lock()
	root, known := a.root, a.cascades[childKey] != nil
	a.Mu.Unlock()
	if known || root == nil {
		return
	}
	childAgentID, _, found, err := a.sink.LookupBackgroundTask(childKey)
	if err != nil || !found || childAgentID == "" {
		return
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(root) || root.closed || a.cascades[childKey] != nil {
		a.Mu.Unlock()
		return
	}
	record := root.childKeys[childKey]
	if record == nil {
		if record = root.childKeyLocked(childKey, ""); record != nil {
			record.stored, record.idle = true, true
		}
	}
	if record == nil || record.state != nil || record.refused {
		a.Mu.Unlock()
		return
	}
	a.Mu.Unlock()
	a.ensureOneChild(root, childKey, record)
}

// linkChildren registers the child cascades that a step started, so
// ensureChildren opens a child agent, a registry row, and a stream for each.
// A child cascade must be streamed: the language server asks for each
// permission of the child in the child's own stream, and a step that waits
// for an answer nobody gives waits forever.
func (a *Agent) linkChildren(parent *cascadeState, index int, step antigravityStep) {
	a.linkSubagentResults(parent, index, step)
	a.linkWorkflowAgents(parent, index, step)
}

// workflowGroupKey identifies the registry group of the run_workflow step at
// stepIndex of a cascade. The workflow's own row reads the step index from
// its background task, and each agent row reads it from the step, so both
// derive the same key without waiting for each other.
func workflowGroupKey(cascadeID string, stepIndex int) string {
	return "antigravity-workflow:" + cascadeID + ":" + strconv.Itoa(stepIndex)
}

// workflowGroupLabel is the heading of a workflow's registry group: the first
// description that states text, trimmed, or else the word "Workflow", as the
// browser titles a workflow call with no description.
func workflowGroupLabel(descriptions ...string) string {
	for _, description := range descriptions {
		if label := strings.TrimSpace(description); label != "" {
			return label
		}
	}
	return "Workflow"
}

// childKeyLocked returns the record of the child cascade childID, and
// registers it on first sight with the next position. A non-empty role
// replaces the record's role. It returns nil for an empty key and for the
// cascade's own key: a child under the cascade's own key would replace the
// cascade's state in a.cascades. The caller holds a.Mu.
func (parent *cascadeState) childKeyLocked(childID, role string) *childKey {
	if childID == "" || childID == parent.id {
		return nil
	}
	record := parent.childKeys[childID]
	if record == nil {
		record = &childKey{position: parent.nextChildPosition}
		parent.nextChildPosition++
		parent.childKeys[childID] = record
	}
	if role != "" {
		record.role = role
	}
	return record
}

// linkWorkflowAgents registers the agents of a run_workflow step as children
// of the cascade that ran the workflow. The step states each agent only in
// its agent card, and adds a card when the workflow starts the agent, so each
// frame of the step can add children.
//
// An agent row takes the heading of the workflow row when the workflow's
// background task already states one, so the rows of one group carry one
// label.
func (a *Agent) linkWorkflowAgents(parent *cascadeState, index int, step antigravityStep) {
	run := step.workflowRun()
	if len(run.Agents) == 0 {
		return
	}
	groupKey := workflowGroupKey(parent.id, index)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	taskTitle := ""
	for _, task := range parent.background {
		if task.workflow && task.stepIndex == index {
			taskTitle = task.title
			break
		}
	}
	label := workflowGroupLabel(taskTitle, run.Description)
	for _, card := range run.Agents {
		record := parent.childKeyLocked(card.ConversationID, card.Title)
		if record == nil {
			continue
		}
		record.spawnSpanID = step.Metadata.ToolCall.ID
		record.groupKey = groupKey
		record.groupLabel = label
	}
}

// retireWorkflowAgents closes the stream of each agent of the run_workflow
// step at index once the step has finished. agy ends every agent of a
// workflow when the workflow ends, so nothing wakes such an agent again, and
// a stream that stayed open held a connection and its workers for the life of
// the whole agent. An agent that still works retires at its idle frame.
func (a *Agent) retireWorkflowAgents(parent *cascadeState, index int) {
	groupKey := workflowGroupKey(parent.id, index)
	var cancels []context.CancelFunc
	a.Mu.Lock()
	for _, record := range parent.childKeys {
		if record.groupKey == groupKey && record.state != nil {
			if cancel := record.state.retireLocked(); cancel != nil {
				cancels = append(cancels, cancel)
			}
		}
	}
	a.Mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// retireLocked closes the stream of an idle workflow agent and returns the
// cancel of its stream worker, or nil when no worker runs. The caller calls it
// without a.Mu. The cascade stays installed: input to the agent's tab reopens
// it from its replay boundary (sendChild, reopenChildLocked). An agent that
// still works, or waits for an answer or a background task, retires at its
// idle frame instead. The caller holds a.Mu.
func (state *cascadeState) retireLocked() context.CancelFunc {
	if state.closed {
		state.retireAtIdle = false
		return nil
	}
	if state.turnPhase != cascadeTurnIdle || state.sendInFlight || len(state.controls) > 0 || len(state.background) > 0 {
		state.retireAtIdle = true
		return nil
	}
	state.retireAtIdle = false
	state.closed = true
	return state.streamCancel
}

func (a *Agent) linkSubagentResults(parent *cascadeState, index int, step antigravityStep) {
	if step.Type != contracts.AntigravityStepTypeInvokeSubagent {
		return
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	for position, result := range step.InvokeSubagent.Results {
		role := ""
		if position < len(step.InvokeSubagent.Subagents) {
			role = step.InvokeSubagent.Subagents[position].Role
		}
		record := parent.childKeyLocked(result.ConversationID, role)
		if record == nil {
			continue
		}
		record.spawnSpanID = step.Metadata.ToolCall.ID
	}
}

func (a *Agent) linkPendingChildSpans(parent *cascadeState) {
	a.childSetupMu.Lock()
	defer a.childSetupMu.Unlock()
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(parent) || parent.closed {
		a.Mu.Unlock()
		return
	}
	type link struct {
		id, role, span string
		state          *cascadeState
	}
	var links []link
	for id, record := range parent.childKeys {
		if record.state != nil && record.spawnSpanID != "" && !record.linked {
			record.linked = true
			links = append(links, link{id: id, role: record.role, span: record.spawnSpanID, state: record.state})
		}
	}
	a.Mu.Unlock()
	for _, item := range links {
		a.Mu.Lock()
		current := a.cascadeCurrentLocked(parent) && a.cascadeCurrentLocked(item.state)
		a.Mu.Unlock()
		if !current {
			return
		}
		if _, err := parent.sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,

			ProviderChildKey: item.id, AgentSessionID: item.id, Title: item.role, SpawnSpanID: item.span,
		}); err != nil {
			a.Mu.Lock()
			if record := parent.childKeys[item.id]; record != nil {
				record.linked = false
			}
			a.Mu.Unlock()
			slog.Warn("antigravity link child spawn span", "agent_id", a.AgentID(), "error", err)
		}
		a.Mu.Lock()
		current = a.cascadeCurrentLocked(parent) && a.cascadeCurrentLocked(item.state)
		a.Mu.Unlock()
		if !current {
			a.queueChildRowClose(item.id, bgtask.StatusStopped)
		}
	}
}

func (a *Agent) applyBackgroundTasks(state *cascadeState, patch *backgroundTasksPatch, firstOnAttempt bool) error {
	if patch == nil && !firstOnAttempt {
		return nil
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return nil
	}
	previous := state.background
	slots := map[int]backgroundTask{}
	if !firstOnAttempt {
		for _, task := range previous {
			slots[task.slot] = task
		}
	}
	if patch != nil {
		for position, snapshot := range patch.BackgroundTasks {
			if position >= len(patch.Indices) {
				break
			}
			slot := patch.Indices[position]
			if slot < 0 || slot >= patch.TotalLength {
				continue
			}
			if snapshot.TaskSnapshot.TaskID == "" {
				continue
			}
			logPath := snapshot.TaskSnapshot.LogURI
			if parsed, err := url.Parse(logPath); err == nil && parsed.Scheme == "file" {
				logPath = parsed.Path
				if parsed.Host != "" && parsed.Host != "localhost" {
					logPath = "//" + parsed.Host + logPath
				}
			}
			slots[slot] = backgroundTask{
				rowKey: snapshot.TaskSnapshot.TaskID, title: snapshot.TaskSnapshot.Description, description: logPath,
				stepIndex: snapshot.TaskSnapshot.StepIndex, slot: slot,
				workflow: snapshot.TaskSnapshot.ToolName == contracts.AntigravityToolRunWorkflow,
			}
		}
		for slot := range slots {
			if slot >= patch.TotalLength {
				delete(slots, slot)
			}
		}
	}
	current := make(map[string]backgroundTask, len(slots))
	publish := make([]backgroundTask, 0, len(slots))
	for _, task := range slots {
		current[task.rowKey] = task
		publish = append(publish, task)
	}
	state.background = current
	var removed []backgroundTask
	for _, task := range previous {
		if _, keeps := current[task.rowKey]; !keeps {
			state.closingBackground[task.rowKey] = task
			removed = append(removed, task)
		}
	}
	a.Mu.Unlock()
	for _, task := range publish {
		if !a.acceptsCascadeUpdate(state) {
			return nil
		}
		providerkit.LogRegistryRefusal("antigravity", "upsert background task", state.sink.UpsertBackgroundTask(task.upsert(state.id)))
		if !a.acceptsCascadeUpdate(state) {
			a.queueBackgroundTaskCloses(state, []backgroundTask{task}, bgtask.StatusStopped)
			return nil
		}
	}
	return a.finishRemovedBackgroundTasks(state, removed)
}

// upsert returns the running registry row of a background task of the cascade
// cascadeID. A run_workflow task is a workflow row that heads the group of its
// agents (linkWorkflowAgents). Any other task runs a shell command, which is
// its title.
func (task backgroundTask) upsert(cascadeID string) bgtask.Upsert {
	if task.workflow {
		label := workflowGroupLabel(task.title)
		return bgtask.Upsert{
			RowKey: task.rowKey, Kind: bgtask.KindWorkflow,
			GroupKey: workflowGroupKey(cascadeID, task.stepIndex), GroupLabel: label,
			Title: label, Description: task.description, Status: bgtask.StatusRunning,
		}
	}
	return bgtask.Upsert{
		RowKey: task.rowKey, Kind: bgtask.KindShell, Title: task.title, TitleIsCommand: true,
		Description: task.description, Status: bgtask.StatusRunning,
	}
}

func (a *Agent) finishRemovedBackgroundTasks(state *cascadeState, tasks []backgroundTask) error {
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return nil
	}
	ctx := a.streamCtx
	minimum := -1
	for _, task := range tasks {
		record := state.steps[task.stepIndex]
		if record != nil && isOpenStepStatus(record.status) && (minimum < 0 || task.stepIndex < minimum) {
			minimum = task.stepIndex
		}
	}
	a.Mu.Unlock()
	var steps []json.RawMessage
	var readErr error
	if minimum >= 0 {
		steps, readErr = a.rpc.steps(ctx, state.id, minimum)
	}
	var persistErr error
	for _, task := range tasks {
		if !a.acceptsCascadeUpdate(state) {
			return nil
		}
		offset := task.stepIndex - minimum
		if readErr != nil || minimum < 0 || offset < 0 || offset >= len(steps) {
			a.queueBackgroundTaskCloses(state, []backgroundTask{task}, bgtask.StatusEndedWithUnknownOutcome)
			continue
		}
		raw := steps[offset]
		step, err := decodeStep(raw)
		if err != nil {
			slog.Warn("antigravity decode background step failed; persisting raw step", "agent_id", a.AgentID(), "cascade_id", state.id, "step_index", task.stepIndex, "error", err)
			persistErr = errors.Join(persistErr, a.persistUnknownStep(state, task.stepIndex, raw))
		} else {
			persistErr = errors.Join(persistErr, a.applyStep(state, task.stepIndex, step, raw))
		}
		if err != nil || isOpenStepStatus(step.Status) {
			a.queueBackgroundTaskCloses(state, []backgroundTask{task}, bgtask.StatusEndedWithUnknownOutcome)
		} else {
			a.finishBackgroundStep(state, task, step)
		}
	}
	return persistErr
}

func hasBackgroundForStepLocked(state *cascadeState, index int) bool {
	for _, task := range state.background {
		if task.stepIndex == index {
			return true
		}
	}
	return false
}

// backgroundTaskCoversStepLocked reports whether a background task of the
// step at index reports the step's end, so a reconnect need not follow the
// step. A run_workflow task does not cover its step: only the step's later
// frames state the agents that the workflow starts.
func backgroundTaskCoversStepLocked(state *cascadeState, index int) bool {
	for _, task := range state.background {
		if task.stepIndex == index && !task.workflow {
			return true
		}
	}
	return false
}

func (a *Agent) backgroundForStep(state *cascadeState, index int) []backgroundTask {
	a.Mu.Lock()
	var tasks []backgroundTask
	for _, task := range state.background {
		if task.stepIndex == index {
			tasks = append(tasks, task)
		}
	}
	a.Mu.Unlock()
	sort.Slice(tasks, func(left, right int) bool {
		return tasks[left].rowKey < tasks[right].rowKey
	})
	return tasks
}

func (a *Agent) finishBackgroundStep(state *cascadeState, task backgroundTask, step antigravityStep) {
	status := bgtask.StatusSucceeded
	switch {
	case step.Status == contracts.AntigravityStepStatusCanceled:
		status = bgtask.StatusStopped
	case step.Status == contracts.AntigravityStepStatusError || step.RunCommand.ExitCode != 0:
		status = bgtask.StatusFailed
	}
	a.queueBackgroundTaskCloses(state, []backgroundTask{task}, status)
}

func (a *Agent) closeBackgroundTasks(state *cascadeState, status bgtask.Status) {
	a.Mu.Lock()
	owned := make(map[string]backgroundTask, len(state.background)+len(state.closingBackground))
	for _, task := range state.background {
		owned[task.rowKey] = task
	}
	for key, task := range state.closingBackground {
		owned[key] = task
	}
	clear(state.background)
	clear(state.closingBackground)
	tasks := make([]backgroundTask, 0, len(owned))
	for _, task := range owned {
		tasks = append(tasks, task)
	}
	a.Mu.Unlock()
	a.queueBackgroundTaskCloses(state, tasks, status)
}

func backgroundTaskCloseWrite(sink agent.ProviderServices, rowKey string, status bgtask.Status) agent.OutputWrite {
	return agent.OutputWrite{
		ScopeID: rowKey, RetainedBytes: len(rowKey), Label: "close an Antigravity background task",
		Run: func() error { return sink.CloseBackgroundTask(rowKey, status) },
	}
}

func (a *Agent) queueBackgroundTaskCloses(state *cascadeState, tasks []backgroundTask, status bgtask.Status) {
	if len(tasks) == 0 {
		return
	}
	queue := state.sink.OutputQueue()
	writes := make([]agent.OutputWrite, 0, len(tasks))
	for _, task := range tasks {
		writes = append(writes, backgroundTaskCloseWrite(state.sink, task.rowKey, status))
	}
	a.Mu.Lock()
	queue.Append(writes...)
	for _, task := range tasks {
		if current, ok := state.closingBackground[task.rowKey]; ok && current == task {
			delete(state.closingBackground, task.rowKey)
		}
	}
	a.Mu.Unlock()
	a.flushBackgroundTaskWrites(queue)
}

func (a *Agent) queueChildRowClose(childID string, status bgtask.Status) {
	queue := a.sink.OutputQueue()
	a.Mu.Lock()
	queue.Append(backgroundTaskCloseWrite(a.sink, childID, status))
	a.Mu.Unlock()
	a.flushBackgroundTaskWrites(queue)
}

func (a *Agent) flushBackgroundTaskWrites(queue *agent.OutputQueue) {
	if err := queue.Flush(); err != nil && !errors.Is(err, agent.ErrOutputInFlight) {
		slog.Warn("antigravity background task update remains queued", "agent_id", a.AgentID(), "error", err)
	}
}

func (a *Agent) InterruptChild(childKey string, stop agent.StopContext) error {
	a.Mu.Lock()
	state := a.cascades[childKey]
	a.Mu.Unlock()
	return a.interruptCascade(state, stop, "Antigravity subagent")
}
