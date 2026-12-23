package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/version"
)

// openSession creates, resumes or forks the session of a new agent, and
// subscribes the connection to it.
func (a *Agent) openSession(ctx context.Context, opts agent.Options, env map[string]string) (sessionSnapshot, error) {
	switch {
	case opts.Session.IsFork():
		forked, err := a.forkSession(ctx, opts.Session.SessionID)
		if err != nil {
			return sessionSnapshot{}, err
		}
		return a.resumeSession(ctx, forked)
	case opts.Session.IsResume():
		return a.resumeSession(ctx, opts.Session.SessionID)
	default:
		return a.createSession(ctx, opts, env)
	}
}

// createSession creates a session with the settings that somebody chose. Hermes
// takes each other setting from the profile.
func (a *Agent) createSession(ctx context.Context, opts agent.Options, env map[string]string) (sessionSnapshot, error) {
	params := map[string]any{
		// The same id on a repeated request returns the same session.
		"request_id": id.Generate(), "source": sessionSource, "cwd": a.workingDir,
		"client": map[string]any{"name": clientName, "version": version.Value},
	}
	if len(env) > 0 {
		params["client_env"] = env
	}
	if model := opts.Model(); model != "" && model != agent.DefaultModelSentinel {
		ref, err := parseModelRef(model)
		if err != nil {
			return sessionSnapshot{}, err
		}
		params["model"], params["provider"] = ref.model, ref.provider
	}
	var snapshot sessionSnapshot
	if err := a.gateway.call(ctx, methodSessionCreate, params, &snapshot); err != nil {
		return sessionSnapshot{}, fmt.Errorf("create a Hermes session: %w", err)
	}
	if snapshot.SessionID == "" {
		return sessionSnapshot{}, errors.New("the new Hermes session has no identity")
	}
	return snapshot, nil
}

// resumeSession subscribes to a session that exists. A session that another
// client has open stays open there.
func (a *Agent) resumeSession(ctx context.Context, sessionID string) (sessionSnapshot, error) {
	var snapshot sessionSnapshot
	if err := a.gateway.call(ctx, methodSessionResume, map[string]any{"session_id": sessionID}, &snapshot); err != nil {
		return sessionSnapshot{}, fmt.Errorf("resume the Hermes session: %w", err)
	}
	if snapshot.SessionID == "" {
		return sessionSnapshot{}, errors.New("the resumed Hermes session has no identity")
	}
	if snapshot.SessionID != sessionID {
		return sessionSnapshot{}, errors.New("the Hermes gateway resumed a different session")
	}
	return snapshot, nil
}

// forkSession copies the conversation of a session into a new session and
// returns the id of the copy. The source does not change.
func (a *Agent) forkSession(ctx context.Context, sourceID string) (string, error) {
	source, err := a.resumeSession(ctx, sourceID)
	if err != nil {
		return "", err
	}
	defer a.detachSession(ctx, source.SessionID, source.SubscriptionID)
	var branch struct {
		SessionID string `json:"branched_session_id"`
	}
	if err := a.mutateSession(ctx, source.SessionID, operationBranch, map[string]any{}, &branch); err != nil {
		return "", fmt.Errorf("fork the Hermes session: %w", err)
	}
	if branch.SessionID == "" {
		return "", errors.New("the forked Hermes session has no identity")
	}
	return branch.SessionID, nil
}

// detachSession ends the subscription. Hermes closes a session when its last
// viewer leaves with a reason, and the session stays in Hermes's history.
func (a *Agent) detachSession(ctx context.Context, sessionID, subscriptionID string) {
	if sessionID == "" || subscriptionID == "" {
		return
	}
	if err := a.gateway.call(ctx, methodSessionDetach, map[string]any{
		"session_id": sessionID, "subscription_id": subscriptionID, "end_reason": endReasonUserClosed,
	}, nil); err != nil {
		slog.Debug("hermes could not detach from a session", "agent_id", a.agentID, "error", err)
	}
}

// adoptSnapshot takes the state of the session that the agent just opened. The
// caller holds dispatchMu, so no event of the session runs before it. It reports
// a difference that readSwitches must settle.
func (a *Agent) adoptSnapshot(snapshot sessionSnapshot) (switchesDiffer bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessionID != "" && a.sessionID != snapshot.SessionID {
		a.resetUsageStateLocked()
	}
	a.sessionID, a.subscriptionID = snapshot.SessionID, snapshot.SubscriptionID
	a.cursor = eventCursor{epoch: snapshot.ReplayEpoch, sequence: snapshot.LastSequence}
	a.settings.noteCounters(&snapshot.Revision, &snapshot.Generation)
	switchesDiffer = a.settings.noteInfo(snapshot.Info)
	for _, prompt := range snapshot.Pending {
		a.prompts.Set(prompt.AdmissionID, prompt)
	}
	return switchesDiffer
}

// adoptActivity continues what the session already does: a turn that runs, the
// requests that wait for the user, and the to-do list. The caller holds dispatchMu.
func (a *Agent) adoptActivity(snapshot sessionSnapshot) {
	for _, prompt := range snapshot.Pending {
		switch {
		case prompt.Status == admissionUnknown:
			a.settleLostTurn(prompt)
		case prompt.Status == admissionStarted && a.out.admissionID != prompt.AdmissionID:
			a.joinTurn(prompt, snapshot)
		}
	}
	keep := map[string]bool{}
	for _, raw := range snapshot.Prompts {
		var prompt nativePrompt
		if json.Unmarshal(raw, &prompt) == nil && prompt.PromptID != "" {
			keep[controlPromptPrefix+prompt.PromptID] = true
		}
	}
	for _, request := range snapshot.OpenRequests {
		var rpcID string
		if json.Unmarshal(request.ID, &rpcID) == nil && rpcID != "" {
			keep[controlRequestPrefix+rpcID] = true
		}
	}
	a.withdrawAllControls(keep)
	for _, raw := range snapshot.Prompts {
		a.publishPrompt(raw)
	}
	for _, request := range snapshot.OpenRequests {
		a.applyRequest(gatewayRequest(request))
	}
	if len(snapshot.TodoState) > 0 {
		a.applyTodos(snapshot.TodoState)
	}
	if snapshot.Info.Usage != nil {
		a.seedFallbackUsage(*snapshot.Info.Usage)
		a.publishContext(*snapshot.Info.Usage)
	}
	a.PublishTurnActive()
}

// resetUsageTracking resets the usage of the session, and reads the rows of
// state.db again, after a session reset or clear.
func (a *Agent) resetUsageTracking() {
	a.mu.Lock()
	a.resetUsageStateLocked()
	sessionID := a.sessionID
	a.mu.Unlock()
	if sessionID != "" {
		a.work.Run(usageReseedWork, func() {
			a.seedCommittedUsage(a.ctx, sessionID)
		})
	}
}

// resetUsageStateLocked clears per-session usage tracking fields while leaving
// completedUsageTurns intact so pending turns from the outgoing session still
// flush via syncCommittedUsage. Caller holds mu.
func (a *Agent) resetUsageStateLocked() {
	a.usageRows = nil
	a.lastCostUSD = 0
	a.hasCostUSD = false
	a.gatewayStatesCost = false
	a.usageCumulative = hermesCumulativeCounters{}
	a.latestUsage = nil
}

// joinTurn follows a turn that began before the agent attached. Its text so far
// is in the stored history or in the next event, which states the whole segment.
func (a *Agent) joinTurn(prompt pendingAdmission, snapshot sessionSnapshot) {
	generation := prompt.Generation
	if generation == 0 {
		generation = snapshot.Generation
	}
	a.mu.Lock()
	owned := a.ownTurnLocked(prompt.AdmissionID, prompt)
	a.turn = &runningTurn{admissionID: prompt.AdmissionID, generation: generation, foreign: !owned && !prompt.Automation}
	a.mu.Unlock()
	a.out.admissionID, a.out.startedAt, a.out.toolUses = prompt.AdmissionID, a.clock.Now(), 0
	a.out.texts, a.out.finishedTools = nil, nil
	a.out.replies.MarkStarted(prompt.AdmissionID)
	a.out.replies.MarkUnproved(prompt.AdmissionID)
}

// settleLostTurn ends a turn that a gateway lost when it ended. Hermes keeps the
// queue closed until a client confirms that. It never runs the prompt again,
// because the turn can have changed files already.
func (a *Agent) settleLostTurn(prompt pendingAdmission) {
	a.mu.Lock()
	owned := a.ownTurnLocked(prompt.AdmissionID, prompt)
	sessionID := a.sessionID
	a.mu.Unlock()
	if a.out.admissionID == "" && owned {
		a.out.admissionID, a.out.startedAt = prompt.AdmissionID, a.clock.Now()
	}
	if a.out.admissionID == prompt.AdmissionID {
		a.reportError("The Hermes gateway stopped during this turn. Some commands can have run. Check their effects before you send the message again.")
		a.abandonTurn(agent.MessageCompletionError)
	}
	a.work.Run("resolve:"+prompt.AdmissionID, func() {
		if err := a.gateway.call(a.ctx, methodResolveUnknown, map[string]any{
			"session_id": sessionID, "admission_id": prompt.AdmissionID, "execution_generation": prompt.Generation,
		}, nil); err != nil {
			slog.Warn("hermes could not release a lost turn", "agent_id", a.agentID, "error", err)
		}
	})
}

// replayResult is the result of session.events.since.
type replayResult struct {
	Events       []json.RawMessage `json:"events"`
	OpenRequests []openRequest     `json:"open_requests"`
	// SnapshotRequired states that the gateway no longer has the missed events.
	SnapshotRequired bool `json:"snapshot_required"`
}

// resumeConnection restores the session on a new connection: first the events
// that the old one missed, and then the subscription. The gateway sends the
// events between the two by itself. Each step enters the event handler in order.
func (a *Agent) resumeConnection(ctx context.Context, conn *websocket.Conn) error {
	a.mu.Lock()
	sessionID, cursor := a.sessionID, a.cursor
	a.mu.Unlock()
	if sessionID == "" {
		return nil
	}
	missed := cursor.epoch == "" && cursor.sequence == 0
	if !missed {
		err := a.gateway.callNowObserved(ctx, conn, methodSessionEvents, map[string]any{
			"session_id": sessionID, "last_sequence": cursor.sequence, "replay_epoch": cursor.epoch,
		}, nil, func(raw json.RawMessage) { missed = a.queueReplay(raw) })
		if err != nil {
			if _, refused := refusalReason(err); !refused {
				return err
			}
			// The gateway does not know the session yet. The snapshot restores it.
			missed = true
		}
	}
	var invalid error
	err := a.gateway.callNowObserved(ctx, conn, methodSessionResume, map[string]any{"session_id": sessionID, "omit_messages": !missed}, nil, func(raw json.RawMessage) {
		var snapshot sessionSnapshot
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			invalid = fmt.Errorf("decode the resumed Hermes session: %w", err)
		} else if snapshot.SessionID != sessionID {
			invalid = errors.New("the Hermes gateway did not restore the requested session")
		} else if !a.gateway.enqueue(func() { a.applyResumedSnapshot(snapshot, missed) }) {
			invalid = errGatewayClosed
		}
	})
	if err != nil {
		return err
	}
	return invalid
}

// queueReplay hands the missed events to the event handler, and reports whether
// some of them are gone.
func (a *Agent) queueReplay(raw json.RawMessage) bool {
	var replay replayResult
	if err := json.Unmarshal(raw, &replay); err != nil || replay.SnapshotRequired {
		return true
	}
	for _, missed := range replay.Events {
		if event, ok := decodeEvent(missed); ok {
			a.gateway.enqueue(func() { a.handleEvent(event) })
		}
	}
	return false
}

// applyResumedSnapshot brings the agent up to date after a reconnect.
func (a *Agent) applyResumedSnapshot(snapshot sessionSnapshot, missed bool) {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	if missed {
		a.importMissedHistory(snapshot)
		a.work.Run("goal", a.readGoal)
		// The result of a deferred change can be among the events that are gone.
		a.mu.Lock()
		a.settings.modelDeferred, a.settings.effortDeferred = false, false
		a.mu.Unlock()
		a.work.Run(compactionReadWork, a.findCompaction)
	}
	if a.adoptSnapshot(snapshot) {
		a.work.Run("switches", a.confirmSwitches)
	}
	a.adoptActivity(snapshot)
	a.readProcesses()
	a.work.Run("children", a.recoverChildren)
}

// importMissedHistory stores what Hermes did while the agent missed its events.
// It compares the stored messages with the transcript: a message that Hermes
// stored after the last one that the transcript covers, and that the running
// turn did not show already.
func (a *Agent) importMissedHistory(snapshot sessionSnapshot) {
	running := ""
	for _, prompt := range snapshot.Pending {
		if prompt.Status == admissionStarted || prompt.Status == admissionUnknown {
			running = prompt.AdmissionID
		}
	}
	for _, message := range snapshot.Messages {
		if message.RowID <= a.out.lastRowID || message.storedBy(a.out.coveredUntil) || message.compactionHandoff() {
			continue
		}
		switch message.Role {
		case historyRoleAssistant:
			if message.DisplayKind != displayKindFailedTurn && !a.storedText(message.text()) {
				a.importHistoryText(a.sink, snapshot.SessionID, message)
			}
			for index, call := range message.ToolCalls {
				a.importMissedCall(snapshot.SessionID, message, index, call)
			}
		case historyRoleTool:
			a.importMissedResult(snapshot.SessionID, message)
		}
	}
	for _, message := range snapshot.Messages {
		a.out.lastRowID = max(a.out.lastRowID, message.RowID)
	}
	if a.out.admissionID != "" && a.out.admissionID != running {
		// The turn ended while the agent was away. Hermes marks a failed turn.
		completion := agent.MessageCompletionFinished
		if len(snapshot.Messages) > 0 && snapshot.Messages[len(snapshot.Messages)-1].DisplayKind == displayKindFailedTurn {
			completion = agent.MessageCompletionError
		}
		a.abandonTurn(completion)
	}
	slog.Info("hermes restored the session from its stored messages after a reconnect", "agent_id", a.agentID)
}

func (a *Agent) importMissedCall(sessionID string, message historyMessage, index int, call historyToolCall) {
	if _, open := a.out.tools.Get(call.ID); open || call.ID == "" || a.out.finishedTools[call.ID] > 0 || a.out.tools.WasClosed(call.ID) {
		return
	}
	supplemental, err := json.Marshal(map[string]int{contracts.HermesSupplementToolCallIndex: index})
	if err != nil {
		return
	}
	content := agent.MessageContent{
		Original: message.Raw, Supplemental: supplemental, AgentSessionID: sessionID, NativeTurnID: a.out.admissionID,
		IdempotencyKey: fmt.Sprintf("row:%d:call:%d", message.RowID, index),
	}
	a.openMissedTool(content, call.ID, call.name(), json.RawMessage(call.Function.Arguments))
}

func (a *Agent) importMissedResult(sessionID string, message historyMessage) {
	open, wasOpen, closed := a.out.tools.CompleteNative(message.ToolCallID)
	if closed {
		return
	}
	if !wasOpen && a.out.finishedTools[message.ToolCallID] > 0 {
		a.out.finishedTools[message.ToolCallID]--
		return
	}
	name := message.ToolName
	if wasOpen {
		name = open.SpanType
	}
	content := agent.MessageContent{
		Original: message.Raw, AgentSessionID: sessionID, NativeTurnID: a.out.admissionID,
		IdempotencyKey: fmt.Sprintf("row:%d", message.RowID), Completion: agent.MessageCompletionComplete,
	}
	if toolResultFailed(message.text()) {
		content.Completion = agent.MessageCompletionError
	}
	a.persist(content, agent.SpanInfo{SpanID: message.ToolCallID, SpanType: name, Closing: wasOpen, NoSpan: !wasOpen})
	a.sink.ReportProgress(agent.CompleteOutputProgress(message.ToolCallID))
}

// resyncAfterGap attaches again after the gateway ended the subscription of a
// connection that fell behind.
func (a *Agent) resyncAfterGap() {
	if a.IsStopped() {
		return
	}
	a.gateway.mu.Lock()
	conn := a.gateway.conn
	a.gateway.mu.Unlock()
	if err := a.resumeConnection(a.ctx, conn); err != nil {
		slog.Warn("hermes could not attach to the session again", "agent_id", a.agentID, "error", err)
	}
}

// readGoal reads the goal when the agent attaches. A later change is an event.
func (a *Agent) readGoal() {
	applied := make(chan struct{})
	err := a.gateway.callObserved(a.ctx, methodControlRead, map[string]any{"session_id": a.session()}, nil, func(raw json.RawMessage) {
		if !a.gateway.enqueue(func() {
			defer close(applied)
			a.dispatchMu.Lock()
			defer a.dispatchMu.Unlock()
			a.applyControlSnapshot(raw, true)
		}) {
			close(applied)
		}
	})
	if err != nil {
		slog.Debug("hermes could not read the goal", "agent_id", a.agentID, "error", err)
		return
	}
	select {
	case <-applied:
	case <-a.ctx.Done():
	}
}
