package hermes

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Delegated children.
//
// `delegate_task` starts one child or a batch of them. A child runs in the
// background of the gateway, so its events also arrive after the turn of the
// parent ended. The gateway sends no live events of the child's own session. The
// agent reads the stored messages of that session again after each event of the
// child, and at an interval while the child runs (child_history.go).
//
// A running child takes a message and an interrupt. Nobody can write to a child
// that ended: only the model can continue it.

// childPollInterval is the time between two reads of a running child. A result
// of a child's tool causes no event by itself.
const childPollInterval = 1500 * time.Millisecond

// childRun is one delegated child. Agent.mu guards every field but transcript.
type childRun struct {
	// sessionID is the child's own session, which is also its registry key.
	sessionID  string
	subagentID string
	agentID    string
	sink       agent.ProviderServices
	goal       string
	spawnID    string
	groupKey   string
	groupLabel string
	owned      bool
	running    bool
	turnActive bool
	steers     []sentSteer
	// end is the event that ended the child, until the transcript is complete.
	end  *childEnd
	poll *quartz.Timer
	// transcript belongs to the work that reads the child. That work runs once at
	// a time.
	transcript childTranscript
}

// childEnd is how a child ended.
type childEnd struct {
	event    gatewayEvent
	status   bgtask.Status
	duration time.Duration
}

// subagentEvent is the payload of the subagent events.
type subagentEvent struct {
	Goal           string   `json:"goal"`
	TaskCount      int      `json:"task_count"`
	SubagentID     string   `json:"subagent_id"`
	ChildSessionID string   `json:"child_session_id"`
	DelegationID   string   `json:"delegation_id"`
	Status         string   `json:"status"`
	Duration       *float64 `json:"duration_seconds"`
}

// applySubagent handles one event of a child.
func (a *Agent) applySubagent(event gatewayEvent) {
	var report subagentEvent
	if json.Unmarshal(event.Payload, &report) != nil || report.ChildSessionID == "" {
		slog.Debug("hermes sent a child event without an identity", "agent_id", a.agentID, "type", event.Type)
		return
	}
	child := a.ensureChild(report)
	if child == nil {
		return
	}
	if event.Type == eventSubagentStart {
		a.mu.Lock()
		child.owned = a.turn != nil && !a.turn.foreign && event.AdmissionID == a.turn.admissionID
		a.mu.Unlock()
	}
	if event.Type == contracts.HermesEventSubagentComplete {
		end := &childEnd{event: event, status: childStatus(report.Status)}
		if report.Duration != nil && *report.Duration > 0 {
			end.duration = time.Duration(*report.Duration * float64(time.Second))
		}
		a.mu.Lock()
		if child.running {
			child.end = end
		}
		a.mu.Unlock()
	}
	a.readChild(child)
}

func childStatus(word string) bgtask.Status {
	switch word {
	case "completed":
		return bgtask.StatusSucceeded
	case "interrupted":
		return bgtask.StatusInterrupted
	case "failed", "error", "timeout":
		return bgtask.StatusFailed
	default:
		return bgtask.StatusEndedWithUnknownOutcome
	}
}

// ensureChild returns the child of an event, and opens its tab and its registry
// row when the event is the first one.
func (a *Agent) ensureChild(report subagentEvent) *childRun {
	a.mu.Lock()
	child := a.children[report.ChildSessionID]
	a.mu.Unlock()
	if child != nil {
		return child
	}
	child = &childRun{
		sessionID: report.ChildSessionID, subagentID: report.SubagentID, goal: strings.TrimSpace(report.Goal),
		spawnID: a.spawnCall(report.Goal), running: true, turnActive: true,
	}
	if report.DelegationID != "" && report.TaskCount > 1 {
		// One call that starts several children is the native batch.
		child.groupKey = "hermes-delegation:" + report.DelegationID
		child.groupLabel = fmt.Sprintf("Batch of %d subagents", report.TaskCount)
	}
	agentID, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, SpawnSpanID: child.spawnID, ProviderChildKey: child.sessionID,
		AgentSessionID: child.sessionID, Title: child.goal,
	})
	if err != nil {
		slog.Error("hermes could not open the tab of a subagent", "agent_id", a.agentID, "child", child.sessionID, "error", err)
		return nil
	}
	child.agentID, child.sink = agentID, a.sink.ChildSink(agentID)
	child.sink.UpdateSessionID(child.sessionID)
	providerkit.LogRegistryRefusal("hermes", "open a subagent", a.sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: child.sessionID, Kind: bgtask.KindSubagent, ChildAgentID: agentID, Title: child.goal,
		GroupKey: child.groupKey, GroupLabel: child.groupLabel, Status: bgtask.StatusRunning,
	}))
	a.mu.Lock()
	a.children[child.sessionID] = child
	a.mu.Unlock()
	a.publishChildTurn(child)
	return child
}

// spawnCall returns the open delegate_task call that started the child, or "".
// Two calls can be open at once, so the goal of the child decides.
func (a *Agent) spawnCall(goal string) string {
	goal = strings.TrimSpace(goal)
	var matches []string
	for _, call := range a.out.delegations {
		if entry, open := a.out.tools.Get(call); open && slices.Contains(delegatedGoals(entry.Data.args), goal) {
			matches = append(matches, call)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	return ""
}

func delegatedGoals(args json.RawMessage) []string {
	var call struct {
		Tasks []struct {
			Goal string `json:"goal"`
		} `json:"tasks"`
	}
	_ = json.Unmarshal(args, &call)
	goals := make([]string, 0, len(call.Tasks))
	for _, task := range call.Tasks {
		goals = append(goals, strings.TrimSpace(task.Goal))
	}
	return goals
}

// bindSpawn links the children of a finished delegate_task call to that call.
// The result states the exact children.
func (a *Agent) bindSpawn(callID string, result json.RawMessage) {
	a.out.delegations = slices.DeleteFunc(a.out.delegations, func(id string) bool { return id == callID })
	var answer struct {
		SubagentIDs []string `json:"subagent_ids"`
	}
	if decodeResult(result, &answer) != nil {
		return
	}
	a.mu.Lock()
	byID := make(map[string]*childRun, len(a.children))
	for _, child := range a.children {
		if child.spawnID == "" && child.subagentID != "" {
			byID[child.subagentID] = child
		}
	}
	var linked []*childRun
	for _, id := range answer.SubagentIDs {
		if child := byID[id]; child != nil {
			child.spawnID = callID
			linked = append(linked, child)
			delete(byID, id)
		}
	}
	a.mu.Unlock()
	for _, child := range linked {
		if _, err := a.sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask, SpawnSpanID: callID, ProviderChildKey: child.sessionID, Title: child.goal,
		}); err != nil {
			slog.Warn("hermes could not link a subagent to its call", "agent_id", a.agentID, "child", child.sessionID, "error", err)
		}
	}
}

// decodeResult decodes the result of a tool. Hermes sends the JSON as a string.
func decodeResult(result json.RawMessage, out any) error {
	var text string
	if json.Unmarshal(result, &text) == nil {
		return json.Unmarshal([]byte(text), out)
	}
	return json.Unmarshal(result, out)
}

// publishChildTurn publishes whether the child takes a message.
func (a *Agent) publishChildTurn(child *childRun) {
	a.mu.Lock()
	state, seq := agent.TurnState{Active: child.turnActive, Steerable: child.turnActive}, a.NextTurnSeq()
	a.mu.Unlock()
	providerkit.PublishTurnStateTo(child.sink, state, seq)
}

// noteSessionsChanged reads the children that the gateway lists as changed.
func (a *Agent) noteSessionsChanged(payload json.RawMessage) {
	var report struct {
		Changes []struct {
			SessionIDs []string `json:"session_ids"`
		} `json:"changes"`
	}
	if json.Unmarshal(payload, &report) != nil {
		return
	}
	for _, change := range report.Changes {
		for _, sessionID := range change.SessionIDs {
			a.mu.Lock()
			child := a.children[sessionID]
			current := child != nil && child.running
			a.mu.Unlock()
			if current {
				a.readChild(child)
			}
		}
	}
}

// readChild reads the child's new messages, off the event handler.
func (a *Agent) readChild(child *childRun) {
	a.work.Run("child:"+child.sessionID, func() { a.refreshChild(child) })
}

// refreshChild copies the new messages of the child into its tab. After the end
// of the child it also ends the tab's turn and the registry row.
func (a *Agent) refreshChild(child *childRun) {
	a.mu.Lock()
	end, running, stopped := child.end, child.running, a.stopped
	if child.poll != nil {
		child.poll.Stop()
		child.poll = nil
	}
	a.mu.Unlock()
	if !running || stopped || a.discard.Load() {
		return
	}
	err := a.importChildMessages(child)
	if err != nil {
		slog.Warn("hermes could not read the messages of a subagent", "agent_id", a.agentID, "child", child.sessionID, "error", err)
	}
	if end != nil && err == nil {
		a.finishChild(child, *end)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if child.running && !a.stopped && child.poll == nil {
		child.poll = a.clock.AfterFunc(childPollInterval, func() { a.readChild(child) }, "hermes", "child-poll")
	}
}

// finishChild ends the tab and the registry row of a child.
func (a *Agent) finishChild(child *childRun, end childEnd) {
	a.mu.Lock()
	if !child.running {
		a.mu.Unlock()
		return
	}
	child.running, child.turnActive = false, false
	steers := child.steers
	child.steers = nil
	a.mu.Unlock()
	for _, steer := range steers {
		a.resolveChildSteer(child, steer, agent.SteerOutcomeDropped)
	}
	completion := providerkit.ChildCompletion(end.status)
	child.transcript.closeTools(child, completion)
	metadata, err := json.Marshal(map[string]int64{contracts.MessageMetadataFieldDurationMs: end.duration.Milliseconds()})
	content := agent.TurnEndWithoutFrame(completion)
	if len(end.event.Raw) > 0 {
		content = agent.MessageContent{Original: end.event.Raw, Completion: completion}
	}
	content.AgentSessionID, content.IdempotencyKey = child.sessionID, "end"
	if err == nil {
		content.Metadata = metadata
	}
	content = agent.WithToolUseCount(content, child.transcript.toolUses)
	a.retained("the end of a subagent", child.sink.PersistTurnEnd(content, agent.SpanInfo{}))
	providerkit.LogRegistryRefusal("hermes", "close a subagent", a.sink.CloseBackgroundTask(child.sessionID, end.status))
	a.publishChildTurn(child)
	a.sink.CleanupChildAgent(child.agentID)
}

// endChildren ends every child that still runs, when the agent stops.
func (a *Agent) endChildren(status bgtask.Status) {
	a.mu.Lock()
	children := make([]*childRun, 0, len(a.children))
	for _, child := range a.children {
		if child.poll != nil {
			child.poll.Stop()
			child.poll = nil
		}
		if child.running {
			children = append(children, child)
		}
	}
	a.mu.Unlock()
	slices.SortFunc(children, func(left, right *childRun) int { return strings.Compare(left.sessionID, right.sessionID) })
	for _, child := range children {
		a.mu.Lock()
		child.running, child.turnActive = false, false
		steers := child.steers
		child.steers = nil
		a.mu.Unlock()
		for _, steer := range steers {
			a.resolveChildSteer(child, steer, agent.SteerOutcomeUncertain)
		}
		if !a.discard.Load() {
			child.transcript.closeTools(child, providerkit.ChildCompletion(status))
		}
		providerkit.LogRegistryRefusal("hermes", "close a subagent", a.sink.CloseBackgroundTask(child.sessionID, status))
		a.publishChildTurn(child)
	}
}

// recoverChildren finds the children that run while the agent attaches.
func (a *Agent) recoverChildren() {
	a.mu.Lock()
	tracked := make(map[string]*childRun)
	for id, child := range a.children {
		if child.running && child.end == nil {
			tracked[id] = child
		}
	}
	a.mu.Unlock()
	var list struct {
		Subagents []struct {
			SubagentID     string `json:"subagent_id"`
			ChildSessionID string `json:"child_session_id"`
			DelegationID   string `json:"delegation_id"`
			Goal           string `json:"goal"`
		} `json:"subagents"`
	}
	if err := a.gateway.call(a.ctx, methodSubagentList, map[string]any{"session_id": a.session()}, &list); err != nil {
		slog.Debug("hermes could not list the subagents", "agent_id", a.agentID, "error", err)
		return
	}
	batch := map[string]int{}
	for _, entry := range list.Subagents {
		batch[entry.DelegationID]++
		delete(tracked, entry.ChildSessionID)
	}
	for _, entry := range list.Subagents {
		if entry.ChildSessionID == "" {
			continue
		}
		a.dispatchMu.Lock()
		child := a.ensureChild(subagentEvent{
			Goal: entry.Goal, SubagentID: entry.SubagentID, ChildSessionID: entry.ChildSessionID,
			DelegationID: entry.DelegationID, TaskCount: batch[entry.DelegationID],
		})
		a.dispatchMu.Unlock()
		if child != nil {
			a.readChild(child)
		}
	}
	// Only a complete list can establish that a previously running child
	// disappeared during the gap. Its outcome still needs a native event.
	if list.Subagents != nil {
		for _, child := range tracked {
			a.mu.Lock()
			if child.running && child.end == nil {
				child.end = &childEnd{status: bgtask.StatusEndedWithUnknownOutcome}
			}
			a.mu.Unlock()
			a.readChild(child)
		}
	}
}

var errChildEnded = errors.New("the Hermes subagent ended; ask the main agent to continue it")

// runningChild returns a child that takes messages.
func (a *Agent) runningChild(childKey string) (*childRun, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	child := a.children[childKey]
	switch {
	case a.stopped:
		return nil, errAgentStopped
	case child == nil:
		return nil, agent.ErrChildRouteNotReady
	case !child.running || child.end != nil:
		return nil, errChildEnded
	default:
		return child, nil
	}
}

// SendChildInput keeps a message in the queue while the child runs. A child
// takes messages only during its run, so the queue offers Steer.
func (a *Agent) SendChildInput(childKey string, input agent.ChildInput) (agent.ChildInputResult, error) {
	if _, err := a.runningChild(childKey); err != nil {
		return agent.ChildInputResult{StartsTurn: true}, err
	}
	if err := checkSteerAttachments(agent.ClassifyAttachments(input.Attachments)); err != nil {
		return agent.ChildInputResult{StartsTurn: true}, err
	}
	return agent.ChildInputResult{StartsTurn: true}, agent.ErrAgentBusy
}

// ChildSteerPolicy states that the row appears when the child reads the message:
// Hermes stores the message in the child's session at that moment.
func (*Agent) ChildSteerPolicy() agent.SteerPolicy {
	return agent.SteerPolicy{RowAtEcho: true, SurvivesTurnEnd: true}
}

// SteerChildInput sends one message to a running child.
func (a *Agent) SteerChildInput(childKey string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
	child, err := a.runningChild(childKey)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	steer, err := a.prepareSteer(request)
	if err != nil {
		return agent.NativeInputReceipt{}, err
	}
	a.mu.Lock()
	child.steers = append(child.steers, steer)
	subagentID, sessionID := child.subagentID, a.sessionID
	a.mu.Unlock()
	var answer struct {
		Status string `json:"status"`
	}
	err = a.gateway.call(a.ctx, methodSubagentSteer, map[string]any{
		"session_id": sessionID, "subagent_id": subagentID, "text": steer.text,
	}, &answer)
	if err == nil && answer.Status == steerStatusQueued {
		a.readChild(child)
		return agent.NativeInputReceipt{}, nil
	}
	a.mu.Lock()
	child.steers = withoutSteer(child.steers, request.InputID)
	a.mu.Unlock()
	if err == nil {
		return agent.NativeInputReceipt{}, errChildEnded
	}
	if _, refused := refusalReason(err); refused {
		return agent.NativeInputReceipt{}, err
	}
	return agent.NativeInputReceipt{}, fmt.Errorf("%w: %w", agent.ErrDeliveryUncertain, err)
}

// takeChildSteers removes and returns the waiting messages that text holds.
// Hermes stores the messages that a child read together as one.
func (a *Agent) takeChildSteers(child *childRun, text string) []sentSteer {
	a.mu.Lock()
	defer a.mu.Unlock()
	taken, kept := matchSteers(child.steers, text)
	child.steers = kept
	return taken
}

// matchSteers consumes each instruction at most once. Hermes can combine
// consecutive instructions into one row. A partial match can also be text
// from another client, so require the whole row to match.
func matchSteers(pending []sentSteer, text string) (taken, kept []sentSteer) {
	text = strings.TrimSpace(text)
	for i, first := range pending {
		if strings.TrimSpace(first.text) == text && text != "" {
			return pending[i : i+1], slices.Delete(slices.Clone(pending), i, i+1)
		}
	}
	for i := range pending {
		rest := text
		for j := i; j < len(pending); j++ {
			candidate := strings.TrimSpace(pending[j].text)
			if candidate == "" {
				break
			}
			if rest == candidate {
				return pending[i : j+1], slices.Delete(slices.Clone(pending), i, j+1)
			}
			suffix, ok := strings.CutPrefix(rest, candidate+"\n")
			if !ok {
				break
			}
			rest = strings.TrimSpace(suffix)
		}
	}
	return nil, pending
}

func (a *Agent) resolveChildSteer(child *childRun, steer sentSteer, outcome agent.SteerOutcome) {
	if steer.AttemptID == "" {
		return
	}
	a.retained("the delivery of a message to a subagent", agent.RetainSteerResolution(child.sink, agent.SteerResolution{
		InputID: steer.InputID, AttemptID: steer.AttemptID, Outcome: outcome,
	}))
}

// ActiveChildTurnState reports whether the child runs.
func (a *Agent) ActiveChildTurnState(childKey string) agent.TurnState {
	a.mu.Lock()
	defer a.mu.Unlock()
	child := a.children[childKey]
	active := child != nil && child.turnActive
	return agent.TurnState{Active: active, Steerable: active}
}

// InterruptChild stops one child. The parent continues.
func (a *Agent) InterruptChild(childKey string, _ agent.StopContext) error {
	child, err := a.runningChild(childKey)
	if errors.Is(err, errChildEnded) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := a.gateway.call(a.ctx, methodSubagentStop, map[string]any{
		"session_id": a.session(), "subagent_id": child.subagentID,
	}, nil); err != nil {
		return err
	}
	a.readChild(child)
	return nil
}
