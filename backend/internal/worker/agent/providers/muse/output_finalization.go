package muse

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"sort"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type pendingMessage struct {
	content  agent.MessageContent
	source   leapmuxv1.MessageSource
	span     agent.SpanInfo
	item     *itemState
	revision int64
	params   itemParams
}

// turnFinalization keeps the original completion and the progress of each write.
// dispatcher.finalizationMu protects writes. stateMu protects publication and session ownership.
type turnFinalization struct {
	turnID         string
	messages       []pendingMessage
	retries        []agent.CapturedTranscript
	end            agent.MessageContent
	closeOpenTools bool
}

func nativeItemKey(id string, revision int64) string {
	return fmt.Sprintf("muse:item:%s:%d", id, revision)
}

func (a *Agent) captureFinalization(state *sessionState, id, turnID string, raw []byte, ended agent.MessageCompletion, closeOpenTools bool, outcome leapmuxv1.AgentInputTurnOutcome) *turnFinalization {
	a.stateMu.Lock()
	for _, pending := range state.finalizations {
		if pending.turnID == turnID {
			a.stateMu.Unlock()
			if bytes.Equal(pending.end.Original, raw) {
				return pending
			}
			return nil
		}
	}
	if state.completed[turnID] == turnCompletionCaptured {
		a.stateMu.Unlock()
		return nil
	}
	if state.completed == nil {
		state.completed = make(map[string]turnCompletionState)
	}
	state.completed[turnID] = turnCompletionCaptured
	if state.interruptedTurnID == turnID {
		state.interruptedTurnID = ""
	}
	var items []*itemState
	for _, item := range state.items {
		if len(item.raw) == 0 {
			continue
		}
		sameTurn := item.params.Item.TurnID != nil && *item.params.Item.TurnID == turnID
		openTool := closeOpenTools && item.opened && !item.forceClosed &&
			item.params.Item.Status == contracts.MuseItemStatusInProgress &&
			(item.params.Item.Kind == contracts.MuseItemKindToolCall || item.params.Item.Kind == contracts.MuseItemKindUserShell)
		if sameTurn || openTool {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].order < items[j].order })
	pending := &turnFinalization{turnID: turnID, retries: state.retryNotices, closeOpenTools: closeOpenTools}
	state.retryNotices = nil
	state.retryItems = nil
	for _, item := range items {
		params := item.params
		if museSilentItem(params.Item) {
			continue
		}
		tool := params.Item.Kind == contracts.MuseItemKindToolCall || params.Item.Kind == contracts.MuseItemKindUserShell
		finished := params.Item.Status != contracts.MuseItemStatusInProgress
		if finished {
			state.generation.Discard(params.Item.ID)
			for _, scope := range item.generationScopes {
				state.generation.Discard(scope)
			}
			if item.retainedRevision >= params.Item.Revision || params.Item.Kind == contracts.MuseItemKindCompaction {
				continue
			}
		} else if !tool {
			// Child text reaches this state only after its native source is proved.
			// A full in-progress revision can replace deltas before an interruption.
			// Keep that original revision when no finished native item supersedes it.
			if state.childID != "" && params.SourceRange.Stream == (nativeStream{Kind: contracts.MuseStreamKindSession, ID: id}) && params.SourceRange.Last.ID != "" && params.SourceRange.Last.Sequence > 0 {
				content := museItemMessageContent(slices.Clone(item.raw), params)
				content.Completion = ended
				content.IdempotencyKey = "muse:retained:" + turnID + ":" + params.Item.ID
				pending.messages = append(pending.messages, pendingMessage{source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content: content, item: item, revision: params.Item.Revision, params: cloneItemParams(params)})
				state.generation.Discard(params.Item.ID)
				for _, scope := range item.generationScopes {
					state.generation.Discard(scope)
				}
				continue
			}
			scopes := append([]string{params.Item.ID}, item.generationScopes...)
			for _, scope := range scopes {
				_, err := state.generation.PersistScope(scope, ended, func(content []byte) error {
					pending.messages = append(pending.messages, pendingMessage{source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
						content: agent.MessageContent{Original: content, AgentSessionID: id, NativeTurnID: turnID, Completion: ended, IdempotencyKey: "muse:partial:" + turnID + ":" + scope}})
					return nil
				})
				if agent.OutputFailed(err) {
					slog.Error("capture Muse partial text", "error", err)
				}
			}
			continue
		} else if !closeOpenTools || !item.opened || item.forceClosed {
			continue
		} else {
			item.forceClosed = true
		}
		message := pendingMessage{source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, item: item, revision: params.Item.Revision, params: cloneItemParams(params),
			content: museItemMessageContent(slices.Clone(item.raw), params)}
		if tool {
			message.span = agent.SpanInfo{SpanID: params.Item.ID, SpanType: params.Item.Tool, Closing: true}
		}
		if !finished {
			message.content.Completion = ended
			message.content.IdempotencyKey = "muse:retained:" + turnID + ":" + params.Item.ID
		} else if item.heldForTurnEnd && ended != agent.MessageCompletionComplete {
			// The native status of a held text states no cut (holdCutText). The turn end does.
			message.content.Completion = ended
		}
		pending.messages = append(pending.messages, message)
	}
	partials, err := state.generation.FinishAll(ended)
	if agent.OutputFailed(err) {
		slog.Error("capture Muse partial text", "error", err)
	}
	for index, content := range partials {
		pending.messages = append(pending.messages, pendingMessage{source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			content: agent.MessageContent{Original: content, AgentSessionID: id, NativeTurnID: turnID, Completion: ended, IdempotencyKey: fmt.Sprintf("muse:partial:%s:%d", turnID, index)}})
	}
	pending.end = agent.WithToolUseCount(agent.MessageContent{
		Original: slices.Clone(raw), AgentSessionID: id, NativeTurnID: turnID, InputTurnOutcome: outcome,
		Completion: ended, IdempotencyKey: "muse:turn:" + turnID,
	}, int(state.toolUses))
	for i := range pending.messages {
		pending.messages[i].content.WriteReceipt = agent.NewTranscriptWriteReceipt()
	}
	pending.end.WriteReceipt = agent.NewTranscriptWriteReceipt()
	state.finalizations = append(state.finalizations, pending)
	if state.turnID == turnID {
		state.turnID = ""
	}
	a.stateMu.Unlock()
	return pending
}

func museInputTurnOutcome(outcome string) leapmuxv1.AgentInputTurnOutcome {
	switch outcome {
	case contracts.MuseTurnOutcomeCompleted:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED
	case contracts.MuseTurnOutcomeCancelled:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	case contracts.MuseTurnOutcomeFailed:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	default:
		return leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED
	}
}

// retryFinalizations submits each complete turn before the caller can release its queue.
// A retained failure stays in the shared queue. An unretained failure stops submission.
func (a *Agent) retryFinalizations(state *sessionState) {
	a.dispatcher.finalizationMu.Lock()
	defer a.dispatcher.finalizationMu.Unlock()
	a.stateMu.Lock()
	pending := slices.Clone(state.finalizations)
	a.stateMu.Unlock()
	for _, turn := range pending {
		for len(turn.messages) > 0 {
			message := turn.messages[0]
			err := state.sink.PersistMessage(message.source, message.content, message.span)
			if err != nil {
				if agent.OutputFailed(err) {
					slog.Warn("persist captured Muse output", "turn", turn.turnID, "error", err)
				}
				if !agent.OutputRetained(err) {
					return
				}
			}
			if message.item != nil {
				a.stateMu.Lock()
				message.item.retainedRevision = max(message.item.retainedRevision, message.revision)
				var publication *nativeToolPublication
				if owner, session, known := message.content.WriteReceipt.CapturedPublication(); known {
					publication = &nativeToolPublication{publication: owner, sessionID: session}
				}
				if message.params.Item.Kind == contracts.MuseItemKindToolCall || message.params.Item.Kind == contracts.MuseItemKindUserShell {
					if message.item.params.Item.Revision == message.revision {
						message.item.retainedPublication = publication
					}
					observation := state.freezeToolObservation(message.params, message.content.Original, message.content.WriteReceipt, publication)
					a.stateMu.Unlock()
					if observation != nil {
						a.enrichTool(*observation)
					}
				} else {
					a.stateMu.Unlock()
				}
			}
			if message.span.Closing {
				state.sink.ReportProgress(agent.CompleteOutputProgress(message.span.SpanID))
			}
			turn.messages[0] = pendingMessage{}
			turn.messages = turn.messages[1:]
		}
		for len(turn.retries) > 0 {
			if _, err := turn.retries[0].PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT); err != nil {
				if agent.OutputFailed(err) {
					slog.Error("persist a captured Muse retry notice", "error", err)
				}
				if !agent.OutputRetained(err) {
					return
				}
			}
			turn.retries = turn.retries[1:]
		}
		if err := state.sink.PersistTurnEnd(turn.end, agent.SpanInfo{}); err != nil {
			if agent.OutputFailed(err) {
				slog.Warn("persist the captured Muse turn end", "turn", turn.turnID, "error", err)
			}
			if !agent.OutputRetained(err) {
				return
			}
		}
		if turn.closeOpenTools {
			providerkit.ResetSpansAndProgress(state.sink)
		}
		a.stateMu.Lock()
		state.finalizations[0] = nil
		state.finalizations = state.finalizations[1:]
		a.stateMu.Unlock()
	}
}

// closeIdleOpenTools closes all opened in-progress toolCall and userShell items
// across state.items without writing a synthetic turn.end row.
// The caller holds dispatcher.mu.
func (a *Agent) closeIdleOpenTools(state *sessionState, completion agent.MessageCompletion) {
	if state == nil {
		return
	}
	type idleTool struct {
		item   *itemState
		raw    []byte
		params itemParams
		order  uint64
	}
	a.stateMu.Lock()
	var open []idleTool
	for _, item := range state.items {
		if !item.opened || item.forceClosed || item.params.Item.Status != contracts.MuseItemStatusInProgress {
			continue
		}
		kind := item.params.Item.Kind
		if kind != contracts.MuseItemKindToolCall && kind != contracts.MuseItemKindUserShell {
			continue
		}
		item.forceClosed = true
		open = append(open, idleTool{
			item:   item,
			raw:    slices.Clone(item.raw),
			params: cloneItemParams(item.params),
			order:  item.order,
		})
	}
	a.stateMu.Unlock()
	sort.Slice(open, func(i, j int) bool { return open[i].order < open[j].order })

	a.dispatcher.finalizationMu.Lock()
	defer a.dispatcher.finalizationMu.Unlock()
	discarding := a.IsDiscardingOutput()
	for _, entry := range open {
		retained := false
		if !discarding && len(entry.raw) > 0 {
			content := museItemMessageContent(entry.raw, entry.params)
			content.Completion = completion
			content.IdempotencyKey = "muse:retained:idle:" + entry.params.Item.ID
			content.WriteReceipt = agent.NewTranscriptWriteReceipt()
			err := state.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{
				SpanID: entry.params.Item.ID, SpanType: entry.params.Item.Tool, Closing: true,
			})
			if agent.OutputFailed(err) {
				slog.Warn("persist Muse idle interrupted tool", "item", entry.params.Item.ID, "error", err)
			}
			retained = agent.OutputRetained(err)
		}
		state.sink.ReportProgress(agent.CompleteOutputProgress(entry.params.Item.ID))
		if !retained {
			state.sink.CloseSpan(entry.params.Item.ID)
		}
	}
	providerkit.ResetSpansAndProgress(state.sink)
}

// retireHost retains provider-owned output before it withdraws live session state.
func (a *Agent) retireHost(ended agent.MessageCompletion) {
	var retired []*sessionState
	func() {
		a.dispatcher.mu.Lock()
		defer a.dispatcher.mu.Unlock()
		a.stateMu.Lock()
		states := make(map[string]*sessionState, len(a.sessions))
		for id, state := range a.sessions {
			states[id] = state
			retired = append(retired, state)
			state.retired = true
			if state.projection != nil {
				state.projection.signal()
			}
		}
		a.stateMu.Unlock()
		a.retireSessionStates(states, ended)
	}()
	a.drainDeferredOutputActions()
	for _, state := range retired {
		_ = agent.FlushPendingOutput(state.sink)
	}
	a.drainControls()
}

// retireSessionStates preserves every captured output before closing any child
// registry row. The caller holds dispatcher.mu and has retired all supplied states.
func (a *Agent) retireSessionStates(states map[string]*sessionState, ended agent.MessageCompletion) {
	for id, state := range states {
		a.retireChildInputCommands(id, state)
		for _, report := range a.steerLedger.TakeUnechoed(id, "") {
			report.Outcome = agent.SteerOutcomeUncertain
			report.Receipt = agent.NativeInputReceipt{}
			retainMuseSteerResolution(state.sink, report)
		}
		a.stateMu.Lock()
		var bootstrap [][]byte
		if state.viewRecovery != nil {
			bootstrap = state.viewRecovery.buffer
			state.viewRecovery.buffer = nil
			state.viewRecovery.bufferedBytes = 0
			state.viewRecovery = nil
		}
		a.stateMu.Unlock()
		if len(bootstrap) > 0 {
			writer, sessionID, frames := a.sink, id, bootstrap
			a.deferOutputAction(func() { persistUnprojectedViewFrames(writer, sessionID, frames) })
		}
		a.stateMu.Lock()
		pending := state.projection != nil && (len(state.projection.frames) > 0 || len(state.projection.heads) > 0)
		a.stateMu.Unlock()
		if pending {
			a.failChildProjectionLocked(id, state, agent.ErrChildRouteNotReady, nil)
		}
		a.retireControlPublications(state)
		a.endSessionCompactions(state)
		a.stateMu.Lock()
		turnID := state.turnID
		controls := state.controls
		state.controls = nil
		a.stateMu.Unlock()
		if turnID != "" {
			a.captureFinalization(state, id, turnID, agent.TurnEndWithoutFrame(ended).Original, ended, true, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED)
		}
		a.retryFinalizations(state)
		a.closeIdleOpenTools(state, ended)
		for _, control := range controls {
			if control.published {
				a.enqueueControl(&controlRecord{kind: controlCancel, state: state, key: control.key})
			}
		}
		if turnID != "" {
			a.Mu.Lock()
			seq := a.NextTurnSeq()
			a.Mu.Unlock()
			state.sink.SetTurnState(agent.TurnState{}, seq)
		}
	}
	a.stateMu.Lock()
	keys := make(map[string]bool)
	for id, state := range states {
		for _, key := range sessionRegistryRowKeys(id, state) {
			keys[key] = true
		}
	}
	a.stateMu.Unlock()
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	slices.Sort(ordered)
	rows := make([]nativeRegistryRow, 0, len(ordered))
	for _, key := range ordered {
		rows = append(rows, nativeRegistryRow{closeKey: key})
	}
	if len(rows) > 0 {
		if err := a.queueRegistryBatchLocked(&nativeRegistryBatch{writer: a.sink, rows: rows}); err != nil {
			slog.Error("retain Muse registry retirement", "error", err)
		}
	}
}
