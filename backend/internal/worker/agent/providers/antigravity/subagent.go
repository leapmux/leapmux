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
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/util/validate"
	"golang.org/x/sync/errgroup"
)

func (a *Agent) ensureChildren(parent *cascadeState) {
	a.Mu.Lock()
	type pendingChild struct {
		id     string
		record *childKey
	}
	records := make([]pendingChild, 0, len(parent.childKeys))
	for id, record := range parent.childKeys {
		if record.awaitsOpenLocked() {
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

// opensChildrenLocked reports whether the parent can still open the children
// that it registered. A retired parent can: its stream closed because its work
// ended, as when its workflow ended or its coordinator killed it, but a child
// that its last frame added outlives it and needs a stream of its own. A
// parent that the session no longer holds, or whose stream failed, cannot.
// The caller holds a.Mu.
func (a *Agent) opensChildrenLocked(parent *cascadeState) bool {
	return a.cascadeCurrentLocked(parent) && parent.connectErr == nil
}

// awaitsOpenLocked reports whether the child still waits for ensureOneChild to
// open it: it has no cascade yet, the registry accepted its identity, and no
// kill ended it. The caller holds a.Mu.
func (record *childKey) awaitsOpenLocked() bool {
	return record.state == nil && !record.refused && !record.killed
}

// rowLabelLocked is the group label that the child's row takes when
// ensureOneChild writes it. A swarm worker takes the label of its swarm as it
// stands then (swarmGroupLabelLocked), so a title step needs to change no
// record. Any other child takes the label that its step gave it. The caller
// holds a.Mu.
func (record *childKey) rowLabelLocked(parent *cascadeState) string {
	if record.kind == childSwarmWorker {
		return swarmGroupLabelLocked(swarmCoordinatorLocked(parent))
	}
	return record.groupLabel
}

func (a *Agent) ensureOneChild(parent *cascadeState, childID string, expectedRecord *childKey) {
	a.childSetupMu.Lock()
	defer a.childSetupMu.Unlock()
	a.Mu.Lock()
	if !a.opensChildrenLocked(parent) {
		a.Mu.Unlock()
		return
	}
	record := parent.childKeys[childID]
	if record == nil || record != expectedRecord || !record.awaitsOpenLocked() {
		a.Mu.Unlock()
		return
	}
	role, spawnSpan, stored, idle := record.role, record.spawnSpanID, record.stored, record.idle
	groupKey, groupLabel, revivedAt := record.groupKey, record.rowLabelLocked(parent), record.revivedAt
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
	parentCurrent := a.opensChildrenLocked(parent) && parent.childKeys[childID] == record
	a.Mu.Unlock()
	if !parentCurrent {
		a.queueChildRowClose(childID, bgtask.StatusStopped)
		return
	}
	state := newCascadeState(childID, parent.sink.ChildSink(childAgentID), parent.generation, stored)
	state.parent = parent
	state.childAgentID = childAgentID
	state.rowOpen = true
	state.revivedAt = revivedAt
	a.Mu.Lock()
	if !a.opensChildrenLocked(parent) || parent.childKeys[childID] != record {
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
		a.closeChildRowNow(state, bgtask.StatusEndedWithUnknownOutcome)
	}
	if stored {
		a.startCascadeWorker(state, a.startStoredChild)
		return
	}
	a.startCascadeStream(state)
}

// startStoredChild streams a child that an earlier process ran, from its
// replay boundary: the end of its trajectory, or, for a child that a message
// revived, the first step that the message started (revivalBoundary).
func (a *Agent) startStoredChild(ctx context.Context, state *cascadeState) {
	a.Mu.Lock()
	revivedAt := state.revivedAt
	a.Mu.Unlock()
	var count int
	err := a.retryLanguageServerRead(ctx, func(ctx context.Context) error {
		var err error
		count, err = a.rpc.readStepCount(ctx, state.id)
		if err == nil && !revivedAt.IsZero() {
			count, err = a.revivalBoundary(ctx, state.id, count, revivedAt)
		}
		return err
	})
	if err != nil {
		if ctx.Err() == nil {
			a.fatalCascade(state, err)
		}
		return
	}
	a.Mu.Lock()
	if state.closed || !a.cascadeCurrentLocked(state) {
		a.Mu.Unlock()
		return
	}
	state.seededCount = count
	a.Mu.Unlock()
	a.runCascadeStream(ctx, state)
}

// installRegisteredChild opens a child that the agent's registry links to a
// transcript but that no stream of this process reported. A workflow agent of
// a resumed session is such a child: its card is in a step before the replay
// boundary, and subtrajectoryUpdates never lists it. The child opens as a
// stored, idle child of the root (adoptRegisteredChild), so ensureOneChild
// reads its replay boundary and nothing replays.
func (a *Agent) installRegisteredChild(childKey string) {
	a.Mu.Lock()
	root := a.root
	a.Mu.Unlock()
	if root == nil {
		return
	}
	if record := a.adoptRegisteredChild(root, childKey, time.Time{}); record != nil {
		a.ensureOneChild(root, childKey, record)
	}
}

// joinSwarmLocked makes the stored child a worker of the swarm groupKey. Its
// row takes the label of the swarm when it opens (rowLabelLocked): the stored
// title that the resume restored, or no label while the title is unread, which
// keeps the label that the row stores. The caller holds a.Mu.
func (record *childKey) joinSwarmLocked(groupKey string) {
	record.kind, record.groupKey = childSwarmWorker, groupKey
}

// adoptRegisteredChild registers childKey as a stored, idle child of parent
// when the agent's registry links the key to a transcript and no cascade of
// this process has the key. It returns the record for ensureOneChild, or nil
// when nothing is to open. A key that the registry does not link to a
// transcript adopts nothing, so a guessed native ID cannot start a
// conversation. revivedAt is the creation time of the send_message step that
// revived the child, or zero (cascadeState.revivedAt).
//
// An existing record is never marked stored: it is a live child whose setup
// failed, and a stored record would skip its history.
func (a *Agent) adoptRegisteredChild(parent *cascadeState, childKey string, revivedAt time.Time) *childKey {
	a.Mu.Lock()
	known := a.cascades[childKey] != nil
	a.Mu.Unlock()
	if known {
		return nil
	}
	childAgentID, _, found, err := a.sink.LookupBackgroundTask(childKey)
	if err != nil || !found || childAgentID == "" {
		return nil
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.opensChildrenLocked(parent) || a.cascades[childKey] != nil {
		return nil
	}
	record := parent.childKeys[childKey]
	if record == nil {
		if record = parent.childKeyLocked(childKey, ""); record != nil {
			record.stored, record.idle, record.revivedAt = true, true, revivedAt
		}
	}
	if record == nil || !record.awaitsOpenLocked() {
		return nil
	}
	return record
}

// linkMessageRecipient opens the child that a send_message step of the
// cascade wakes, when no stream of this process shows that child. A restart
// stops every child, and the resumed root's stream lists none of them, so the
// parent's own message is the one sign that a stored child runs again. A
// child that nobody streams shows no revived turn, its row stays finished,
// and its first permission waits for an answer forever, so the child never
// reports to the parent.
//
// A child whose stream the Worker closed reopens it (wakeClosedChild). A
// recipient that this process never opened opens as a stored child of the
// cascade from the first step that the message started (revivalBoundary).
// The registry refuses a recipient that is no child of the cascade
// (EnsureChildAgent), and a recipient that the registry does not link to a
// transcript opens nothing (adoptRegisteredChild). applyUpdate's
// ensureChildren opens the adopted child.
func (a *Agent) linkMessageRecipient(sender *cascadeState, step antigravityStep) {
	recipient, createdAt := step.messageRecipient()
	if recipient == "" || recipient == sender.id {
		return
	}
	a.Mu.Lock()
	state := a.cascades[recipient]
	a.Mu.Unlock()
	if state != nil {
		a.wakeClosedChild(state)
		return
	}
	if a.adoptRegisteredChild(sender, recipient, createdAt) != nil && createdAt.IsZero() {
		// Without the time of the call, no step tells the revived turn from
		// the history, so the child opens at the end of its trajectory and
		// shows only the steps that the message has not started yet.
		slog.Warn("antigravity message states no time; the revived child opens at its end", "agent_id", a.AgentID(), "cascade_id", recipient)
	}
}

// wakeClosedChild reopens the stream of a closed child that a message
// revived, as input to the child's tab does (sendChild). The wait for the
// child's old stream worker runs on a goroutine of the agent's stream group,
// so the sender's stream never waits for the child's. A child whose stream is
// open shows the revived turn itself, and the root is no child to wake.
func (a *Agent) wakeClosedChild(state *cascadeState) {
	a.Mu.Lock()
	if state.parent == nil || !state.closed || !a.cascadeCurrentLocked(state) || a.sessionSwitching || a.streamCtx.Err() != nil {
		a.Mu.Unlock()
		return
	}
	done, ctx, group := state.streamDone, a.streamCtx, a.streamWG
	group.Add(1)
	a.Mu.Unlock()
	go func() {
		defer group.Done()
		if err := a.reopenClosedChild(ctx, state, done); err != nil {
			slog.Debug("antigravity reopen a revived child", "agent_id", a.AgentID(), "cascade_id", state.id, "error", err)
		}
	}()
}

// revivalBoundary returns the index of the first step of the cascade that the
// language server created at or after since, the creation time of the
// send_message step that revived the cascade. Every earlier step predates the
// revival, so the stream of the process that ran it showed it already, and a
// replay would show it again or end the revived turn with an old error step.
// count is the step count that the caller read. A step that the message
// started after that read comes back too, so the boundary can reach past
// count.
//
// The read walks back from count and doubles its reach each time, so a long
// history costs a read of its last steps only. A step that states no time
// counts as one that the message started: the stream then replays an old step
// at worst, while the other choice can hide the step that waits for an
// answer.
func (a *Agent) revivalBoundary(ctx context.Context, cascadeID string, count int, since time.Time) (int, error) {
	for reach := 1; count > 0; reach *= 2 {
		offset := max(0, count-reach)
		steps, err := a.rpc.steps(ctx, cascadeID, offset)
		if err != nil {
			return 0, err
		}
		for position := len(steps) - 1; position >= 0; position-- {
			if created, ok := stepCreationTime(steps[position]); ok && created.Before(since) {
				return offset + position + 1, nil
			}
		}
		if offset == 0 {
			return 0, nil
		}
	}
	return 0, nil
}

// linkChildren registers the child cascades that a step started, so
// ensureChildren opens a child agent, a registry row, and a stream for each.
// A child cascade must be streamed: the language server asks for each
// permission of the child in the child's own stream, and a step that waits
// for an answer nobody gives waits forever. It also follows the title and the
// kill steps of a native swarm (followSwarmStep).
func (a *Agent) linkChildren(parent *cascadeState, index int, step antigravityStep) {
	a.linkSubagentResults(parent, index, step)
	a.linkMessageRecipient(parent, step)
	a.linkWorkflowAgents(parent, index, step)
	a.followSwarmStep(parent, step)
}

// workflowGroupKey identifies the registry group of the run_workflow step at
// stepIndex of a cascade. The workflow's own row reads the step index from
// its background task, and each agent row reads it from the step, so both
// derive the same key without waiting for each other.
func workflowGroupKey(cascadeID string, stepIndex int) string {
	return "antigravity-workflow:" + cascadeID + ":" + strconv.Itoa(stepIndex)
}

const (
	// workflowFallbackLabel heads the group of a workflow with no description,
	// as the browser titles a workflow call with no description.
	workflowFallbackLabel = "Workflow"
	// swarmFallbackLabel heads the group of a native swarm with no title.
	swarmFallbackLabel = "Swarm"
)

// groupLabel is the heading of a registry group: the first candidate that
// states text once cleaned as the registry cleans a label
// (bgtask.Upsert.Clean), or else fallback. A candidate of invisible characters
// alone states no text, because the registry would store it empty.
func groupLabel(fallback string, candidates ...string) string {
	for _, candidate := range candidates {
		if label := validate.CleanNameTo(candidate, bgtask.LabelByteLimit); label != "" {
			return label
		}
	}
	return fallback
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
		// A child is a subagent until the step that states it says otherwise
		// (linkCardsLocked, joinSwarmLocked).
		record = &childKey{kind: childSubagent, position: parent.nextChildPosition}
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
	label := groupLabel(workflowFallbackLabel, taskTitle, run.Description)
	parent.linkCardsLocked(run.Agents, childWorkflowAgent, step.Metadata.ToolCall.ID, groupKey, label)
}

// linkCardsLocked registers each card as a child of kind of the cascade,
// linked to the call spanID, with its row in the registry group groupKey
// under label. The caller holds a.Mu.
func (parent *cascadeState) linkCardsLocked(cards []agentCard, kind childKind, spanID, groupKey, label string) {
	for _, card := range cards {
		record := parent.childKeyLocked(card.ConversationID, card.Title)
		if record == nil {
			continue
		}
		record.kind, record.spawnSpanID, record.groupKey, record.groupLabel = kind, spanID, groupKey, label
	}
}

// retireWorkflowAgents closes the stream of each agent of the run_workflow
// step at index once the step has finished with stepStatus. agy ends every
// agent of a workflow when the workflow ends, so nothing wakes such an agent
// again, and a stream that stayed open held a connection and its workers for
// the life of the whole agent. An agent that still works retires at its idle
// frame. An agent that stated no frame yet has no idle frame to come, so its
// row closes here: as stopped when the workflow was canceled, and with an
// unknown outcome otherwise.
func (a *Agent) retireWorkflowAgents(parent *cascadeState, index int, stepStatus string) {
	groupKey := workflowGroupKey(parent.id, index)
	var retired retirement
	a.Mu.Lock()
	for _, record := range parent.childKeys {
		if record.groupKey == groupKey && record.state != nil {
			retired.retireLocked(record.state)
		}
	}
	a.Mu.Unlock()
	status := bgtask.StatusEndedWithUnknownOutcome
	if stepStatus == contracts.AntigravityStepStatusCanceled {
		status = bgtask.StatusStopped
	}
	a.finishRetirement(retired, status)
}

// retirement holds what retiring cascades leaves to do once a.Mu is free: the
// cancel of each stream worker, and each cascade that the retire closed while
// its row was still open. Such a cascade stated no frame yet, so no idle frame
// of its own will close its row.
type retirement struct {
	cancels  []context.CancelFunc
	openRows []*cascadeState
}

// retireLocked retires state (cascadeState.retireLocked) and keeps what the
// retire leaves to do. The caller holds a.Mu.
func (r *retirement) retireLocked(state *cascadeState) {
	wasClosed := state.closed
	if cancel := state.retireLocked(); cancel != nil {
		r.cancels = append(r.cancels, cancel)
	}
	if !wasClosed && state.closed && state.rowOpen {
		r.openRows = append(r.openRows, state)
	}
}

// finishRetirement closes each open row of retired with status, then ends
// each stream worker. The caller holds no lock.
func (a *Agent) finishRetirement(retired retirement, status bgtask.Status) {
	for _, state := range retired.openRows {
		a.closeChildRowNow(state, status)
	}
	for _, cancel := range retired.cancels {
		cancel()
	}
}

// swarmGroupKey identifies the registry group of the native swarm that the
// coordinator cascadeID runs. Every worker of the swarm joins it, also a
// helper that a worker adds, so the coordinator's list shows one group for
// each swarm.
func swarmGroupKey(cascadeID string) string {
	return "antigravity-swarm:" + cascadeID
}

// swarmGroupLabelLocked is the label that the row of a worker of the
// coordinator's swarm takes when it opens: the swarm's title, or
// swarmFallbackLabel for a swarm with no title. While a resume could not read
// the stored title, a new row takes no label, so the stored title stays on the
// swarm's other rows and the next resume reads it (restoreSwarmTitle). The
// caller holds a.Mu.
func swarmGroupLabelLocked(coordinator *cascadeState) string {
	if coordinator.swarmTitleUnread {
		return ""
	}
	return groupLabel(swarmFallbackLabel, coordinator.swarmTitle)
}

// swarmCoordinatorLocked returns the coordinator of the swarm that the cascade
// belongs to: the top of its parent chain, the agent's root. agy lets only a
// top-level conversation coordinate a swarm: it refuses a swarm add from a
// child conversation that is not on the swarm's roster, and a join from any
// child conversation. So a helper that a worker adds joins the root's swarm
// however this process adopted the worker, also as a plain child that a
// message revived. The caller holds a.Mu.
func swarmCoordinatorLocked(state *cascadeState) *cascadeState {
	for state.parent != nil {
		state = state.parent
	}
	return state
}

// followSwarmStep follows the workers of a native swarm, which the swarm tool
// of a coordinator or of a worker starts and ends. Each worker runs in a
// cascade of its own, which the step states only in an agent card, and it asks
// each permission in its own stream, so a worker that nobody streams never
// runs its first command.
//
//   - add registers each card as a child of the cascade that ran the step.
//   - title, once finished, heads the swarm's group with the title.
//   - kill, once finished, retires each worker that its cards state. A kill
//     card is never linked: the killer need not be the worker's parent.
func (a *Agent) followSwarmStep(parent *cascadeState, step antigravityStep) {
	call := step.readSwarmCall()
	switch call.Action {
	case contracts.AntigravitySwarmActionAdd:
		a.linkAddedSwarmWorkers(parent, step)
	case contracts.AntigravitySwarmActionTitle:
		if step.Status == contracts.AntigravityStepStatusDone {
			a.titleSwarm(parent, call.Title)
		}
	case contracts.AntigravitySwarmActionKill:
		if step.Status == contracts.AntigravityStepStatusDone {
			var ids []string
			for _, card := range step.agentCards() {
				ids = append(ids, card.ConversationID)
			}
			a.killSwarmWorkers(ids)
		}
	}
}

// linkAddedSwarmWorkers registers the workers that a swarm add step started
// as children of the cascade that ran it, in the group of its swarm. A card's
// title is the worker's name.
func (a *Agent) linkAddedSwarmWorkers(parent *cascadeState, step antigravityStep) {
	cards := step.agentCards()
	if len(cards) == 0 {
		return
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	// The label comes from the swarm when each worker's row opens
	// (rowLabelLocked).
	parent.linkCardsLocked(cards, childSwarmWorker, step.Metadata.ToolCall.ID, swarmGroupKey(swarmCoordinatorLocked(parent).id), "")
}

// titleSwarm heads the group of the swarm of the cascade with title. One
// registry write relabels every stored row of the group, also a row whose
// worker this process never opened. The coordinator then keeps the title, and
// the row of each worker that opens later takes it (rowLabelLocked). A title
// that the registry would store empty changes nothing.
//
// The registry write comes first, and memory follows it: a refused write
// changes neither, so the group never holds two labels, and the next title
// step tries again.
//
// ensureOneChild reads a worker's label under a.Mu and upserts it later, all
// under childSetupMu, so the title takes childSetupMu first, in the same order:
// neither one can fall between the other's read and its write.
func (a *Agent) titleSwarm(parent *cascadeState, title string) {
	title = validate.CleanNameTo(title, bgtask.LabelByteLimit)
	if title == "" {
		return
	}
	a.childSetupMu.Lock()
	defer a.childSetupMu.Unlock()
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(parent) {
		a.Mu.Unlock()
		return
	}
	coordinator := swarmCoordinatorLocked(parent)
	groupKey := swarmGroupKey(coordinator.id)
	a.Mu.Unlock()
	if err := a.sink.RelabelBackgroundTaskGroup(groupKey, title); err != nil {
		providerkit.LogRegistryRefusal("antigravity", "relabel a swarm group", err)
		return
	}
	a.Mu.Lock()
	coordinator.swarmTitle, coordinator.swarmTitleUnread = title, false
	a.Mu.Unlock()
}

// killSwarmWorkers ends the workers ids that a swarm kill ended, under
// childSetupMu, the order of ensureOneChild. Each record is marked killed, so
// a worker that has not opened never opens, and the stream of an opened worker
// retires (retireLocked). A running worker's turn ends canceled, which closes
// its row as stopped, and the worker retires at its idle frame. An idle worker
// whose row is still open, as one that has stated no frame yet, has its row
// closed as stopped here. A finished row keeps its status.
//
// The record can be in the childKeys of any cascade: a worker that a worker
// added is that worker's child.
func (a *Agent) killSwarmWorkers(ids []string) {
	if len(ids) == 0 {
		return
	}
	a.childSetupMu.Lock()
	defer a.childSetupMu.Unlock()
	var retired retirement
	a.Mu.Lock()
	for _, id := range ids {
		for _, cascade := range a.cascades {
			record := cascade.childKeys[id]
			if record == nil {
				continue
			}
			record.killed = true
			if record.state != nil {
				retired.retireLocked(record.state)
			}
		}
	}
	a.Mu.Unlock()
	a.finishRetirement(retired, bgtask.StatusStopped)
}

// storedCascadeLoads is the number of stored cascades that a resume loads at
// once. Each load makes the language server read one conversation from its
// store, and the resume waits for all of them before the agent turns active.
const storedCascadeLoads = 4

// adoptStoredSwarmWorkers opens the workers of the swarm that the resumed root
// coordinates, so a worker that a board post revives streams again: a restart
// stops every worker, the resumed root's stream lists none of them, and a post
// states no cascade ID.
//
// A fresh language server lists only the cascades that it loaded, so the
// registry states the workers: the rows of the swarm's group. A load of each
// worker (loadStoredCascades) lets the cascade summaries state each worker's
// parent and whether a kill ended it while it ran, and the walk adopts the
// workers from the root down (adoptSwarmTree). A resume never fails for any of
// this.
func (a *Agent) adoptStoredSwarmWorkers(ctx context.Context, root *cascadeState) {
	groupKey := swarmGroupKey(root.id)
	a.restoreSwarmTitle(root, groupKey)
	keys, err := a.sink.ListBackgroundTaskGroupRowKeys(groupKey)
	if err != nil {
		slog.Warn("antigravity list the stored swarm workers", "agent_id", a.AgentID(), "cascade_id", root.id, "error", err)
		return
	}
	if len(keys) == 0 {
		// The swarm stores no row, so it stores no title that a new row could
		// hide.
		a.Mu.Lock()
		root.swarmTitleUnread = false
		a.Mu.Unlock()
		return
	}
	summaries, err := a.loadStoredCascades(ctx, keys)
	if err != nil {
		slog.Warn("antigravity read the cascade summaries", "agent_id", a.AgentID(), "cascade_id", root.id, "error", err)
		return
	}
	a.adoptSwarmTree(root, groupKey, summaries)
}

// restoreSwarmTitle gives the resumed root the title that its swarm's rows
// store, unless the root's stream set a live title meanwhile. When the
// registry cannot state the title, the title stays unread
// (swarmGroupLabelLocked).
func (a *Agent) restoreSwarmTitle(root *cascadeState, groupKey string) {
	label, found, err := a.sink.LookupBackgroundTaskGroupLabel(groupKey)
	if err != nil {
		slog.Warn("antigravity read the swarm title", "agent_id", a.AgentID(), "cascade_id", root.id, "error", err)
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if root.swarmTitle != "" {
		return
	}
	switch {
	case err != nil:
		root.swarmTitleUnread = true
	case found && label != swarmFallbackLabel:
		root.swarmTitle = label
	}
}

// loadStoredCascades loads the stored cascades keys into the fresh language
// server, then reads the summary of every cascade that it loaded. A read of a
// cascade's steps past the end loads it and transfers no step. A load that
// fails is skipped: the summaries then state nothing of that cascade.
//
// Each key is a stored row key, sent to agy as a cascade ID, as every child
// route of this provider sends one (childState, InterruptChild). That holds
// because agy's cascade IDs are UUIDs, which the registry stores as they stand
// (bgtask.NewRowKey).
func (a *Agent) loadStoredCascades(ctx context.Context, keys []string) (map[string]cascadeSummary, error) {
	var loads errgroup.Group
	loads.SetLimit(storedCascadeLoads)
	for _, key := range keys {
		loads.Go(func() error {
			if _, err := a.rpc.steps(ctx, key, pastEveryStep); err != nil {
				slog.Debug("antigravity load a stored swarm worker", "agent_id", a.AgentID(), "cascade_id", key, "error", err)
			}
			return nil
		})
	}
	_ = loads.Wait()
	var summaries map[string]cascadeSummary
	err := a.retryLanguageServerRead(ctx, func(ctx context.Context) error {
		var err error
		summaries, err = a.rpc.cascadeSummaries(ctx)
		return err
	})
	return summaries, err
}

// swarmWorkerTree maps each cascade to the swarm workers that it added, as the
// summaries state them, each list in ID order.
func swarmWorkerTree(summaries map[string]cascadeSummary) map[string][]string {
	tree := map[string][]string{}
	for id, summary := range summaries {
		if summary.TypeName == antigravitySwarmWorkerType && summary.ParentID != "" {
			tree[summary.ParentID] = append(tree[summary.ParentID], id)
		}
	}
	for _, workers := range tree {
		slices.Sort(workers)
	}
	return tree
}

// adoptSwarmTree adopts the workers of the swarm groupKey breadth-first from
// the root, so a parent is installed before its children. It adopts each
// worker that the registry links, killed or not, so a live helper of a killed
// worker has an installed parent, and then retires the killed workers, as a
// kill retires them.
func (a *Agent) adoptSwarmTree(root *cascadeState, groupKey string, summaries map[string]cascadeSummary) {
	tree := swarmWorkerTree(summaries)
	var killed []string
	parents := []string{root.id}
	for len(parents) > 0 {
		parentID := parents[0]
		parents = parents[1:]
		a.Mu.Lock()
		parent := a.cascades[parentID]
		a.Mu.Unlock()
		if parent == nil {
			continue
		}
		for _, id := range tree[parentID] {
			if !a.adoptStoredSwarmWorker(parent, id, groupKey) {
				continue
			}
			parents = append(parents, id)
			if summaries[id].Killed {
				killed = append(killed, id)
			}
		}
	}
	a.killSwarmWorkers(killed)
}

// adoptStoredSwarmWorker adopts the stored worker id under parent as a worker
// of the swarm groupKey, and reports whether the worker has a record now. A
// worker that another path installed first, such as input to its tab, joins
// the swarm as it stands, and the walk still reaches its stored helpers.
func (a *Agent) adoptStoredSwarmWorker(parent *cascadeState, id, groupKey string) bool {
	a.Mu.Lock()
	if installed := a.cascades[id]; installed != nil {
		if installed.parent != nil {
			if record := installed.parent.childKeys[id]; record != nil && record.kind != childSwarmWorker {
				record.joinSwarmLocked(groupKey)
			}
		}
		a.Mu.Unlock()
		return true
	}
	a.Mu.Unlock()
	record := a.adoptRegisteredChild(parent, id, time.Time{})
	if record == nil {
		return false
	}
	a.Mu.Lock()
	record.joinSwarmLocked(groupKey)
	a.Mu.Unlock()
	a.ensureOneChild(parent, id, record)
	return true
}

// retireLocked closes the stream of an idle workflow agent or killed swarm
// worker and returns the cancel of its stream worker, or nil when no worker
// runs. The caller calls the cancel without a.Mu. The cascade stays
// installed: input to the agent's tab reopens it from its replay boundary
// (sendChild, reopenChildLocked). An agent that still works, or waits for an
// answer or a background task, retires at its idle frame instead. The caller
// holds a.Mu.
func (state *cascadeState) retireLocked() context.CancelFunc {
	if state.closed {
		state.retireAtIdle = false
		return nil
	}
	if state.turnPhase != cascadeTurnIdle || state.sendInFlight || len(state.controls) > 0 || len(state.background) > 0 || len(state.deferredBackgroundCloses) > 0 {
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
	if !a.opensChildrenLocked(parent) {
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
	removed := a.applyBackgroundTasksPatch(state, patch, firstOnAttempt)
	return a.finishRemovedBackgroundTasks(state, removed)
}

func (a *Agent) applyBackgroundTasksPatch(state *cascadeState, patch *backgroundTasksPatch, firstOnAttempt bool) []backgroundTask {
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
		delete(state.deferredBackgroundCloses, task.rowKey)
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
			a.queueBackgroundTaskClosesNow(state, []backgroundTask{task}, bgtask.StatusStopped)
			return nil
		}
	}
	return removed
}

// upsert returns the running registry row of a background task of the cascade
// cascadeID. A run_workflow task is a workflow row that heads the group of its
// agents (linkWorkflowAgents). Any other task runs a shell command, which is
// its title.
func (task backgroundTask) upsert(cascadeID string) bgtask.Upsert {
	if task.workflow {
		label := groupLabel(workflowFallbackLabel, task.title)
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
	if len(tasks) == 0 {
		return nil
	}
	a.Mu.Lock()
	if !a.cascadeCurrentLocked(state) || state.closed {
		a.Mu.Unlock()
		return nil
	}
	ctx := a.streamCtx
	remaining := make([]backgroundTask, 0, len(tasks))
	minimum := -1
	for _, task := range tasks {
		if current, pending := state.closingBackground[task.rowKey]; !pending || current != task {
			// Step completion in the same frame already closed or deferred this task.
			continue
		}
		remaining = append(remaining, task)
		record := state.steps[task.stepIndex]
		if record != nil && isOpenStepStatus(record.status) && (minimum < 0 || task.stepIndex < minimum) {
			minimum = task.stepIndex
		}
	}
	a.Mu.Unlock()
	if len(remaining) == 0 {
		return nil
	}
	var steps []json.RawMessage
	var readErr error
	if minimum >= 0 {
		steps, readErr = a.rpc.steps(ctx, state.id, minimum)
	}
	var persistErr error
	for _, task := range remaining {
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
	seen := make(map[string]struct{})
	var tasks []backgroundTask
	for _, task := range state.background {
		if task.stepIndex == index {
			seen[task.rowKey] = struct{}{}
			tasks = append(tasks, task)
		}
	}
	for _, task := range state.closingBackground {
		if task.stepIndex == index {
			if _, ok := seen[task.rowKey]; !ok {
				seen[task.rowKey] = struct{}{}
				tasks = append(tasks, task)
			}
		}
	}
	for _, deferred := range state.deferredBackgroundCloses {
		if deferred.stepIndex == index {
			if _, ok := seen[deferred.rowKey]; !ok {
				seen[deferred.rowKey] = struct{}{}
				tasks = append(tasks, backgroundTask{rowKey: deferred.rowKey, stepIndex: deferred.stepIndex})
			}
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
	flushed := a.flushDeferredBackgroundCloses(state)
	a.Mu.Lock()
	owned := make(map[string]backgroundTask, len(state.background)+len(state.closingBackground))
	for _, task := range state.background {
		if _, done := flushed[task.rowKey]; !done {
			owned[task.rowKey] = task
		}
	}
	for key, task := range state.closingBackground {
		if _, done := flushed[key]; !done {
			owned[key] = task
		}
	}
	clear(state.background)
	clear(state.closingBackground)
	tasks := make([]backgroundTask, 0, len(owned))
	for _, task := range owned {
		tasks = append(tasks, task)
	}
	a.Mu.Unlock()
	a.queueBackgroundTaskClosesNow(state, tasks, status)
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
	a.Mu.Lock()
	if a.cascadeCurrentLocked(state) && !state.closed && state.awaitsWakeupLocked() {
		for _, task := range tasks {
			state.deferBackgroundCloseLocked(state.sink, task.rowKey, task.stepIndex, status)
			if current, ok := state.closingBackground[task.rowKey]; ok && current == task {
				delete(state.closingBackground, task.rowKey)
			}
		}
		a.Mu.Unlock()
		return
	}
	a.Mu.Unlock()
	a.queueBackgroundTaskClosesNow(state, tasks, status)
}

func (a *Agent) queueBackgroundTaskClosesNow(state *cascadeState, tasks []backgroundTask, status bgtask.Status) {
	if len(tasks) == 0 {
		return
	}
	queue := state.sink.OutputQueue()
	writes := make([]agent.OutputWrite, 0, len(tasks))
	a.Mu.Lock()
	for _, task := range tasks {
		closeStatus := status
		if existing, ok := state.deferredBackgroundCloses[task.rowKey]; ok &&
			closeStatus == bgtask.StatusEndedWithUnknownOutcome &&
			existing.status != bgtask.StatusEndedWithUnknownOutcome {
			closeStatus = existing.status
		}
		delete(state.deferredBackgroundCloses, task.rowKey)
		if current, ok := state.closingBackground[task.rowKey]; ok && current == task {
			delete(state.closingBackground, task.rowKey)
		}
		writes = append(writes, backgroundTaskCloseWrite(state.sink, task.rowKey, closeStatus))
	}
	queue.Append(writes...)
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
