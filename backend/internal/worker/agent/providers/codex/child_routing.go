package codex

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// This file routes Codex child events and replays events that arrived before a route.

type codexCollabAgentState struct {
	Status string `json:"status"`
}

type codexCollabAgentToolCall struct {
	Tool   string `json:"tool"`
	Status string `json:"status"`
	// Prompt is the instruction the spawned agent was given. Codex declares it
	// `prompt: string | null` on the collabAgentToolCall thread item, so it is
	// absent for the non-spawn collab tools (send/wait).
	Prompt string `json:"prompt"`
	// Both tags are contract constants the browser plugin reads off the same frame
	// (contracts/codex-protocol.json `collabItem`), pinned by
	// TestSupplementTagsMatchTheContract.
	ReceiverThreadIds []string                         `json:"receiverThreadIds"`
	AgentsStates      map[string]codexCollabAgentState `json:"agentsStates"`
}

func parseCollabToolCall(item json.RawMessage) *codexCollabAgentToolCall {
	var collab codexCollabAgentToolCall
	err := json.Unmarshal(item, &collab)
	if err == nil {
		return &collab
	}
	// A WRONGLY TYPED field is not a broken item. encoding/json fills every field it
	// could read and reports the one it could not, so the id and the receiver list are
	// already correct here. Discarding the value dropped the whole spawn -- no
	// background-task row and no child transcript route -- because one agent state
	// carried a number where a word belongs. The browser reads the same frame field by
	// field and still draws the run card, so the two sides disagreed about whether a
	// subagent exists. Keep what decoded; a SYNTAX error is different, because then no
	// field was read at all.
	// `Field` identifies the field that failed, and it is EMPTY when the whole value
	// is the wrong type -- an array where the object belongs. Nothing decoded in that
	// case, so the empty name separates "one field is missing" from "there is no item".
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		slog.Warn("codex collab tool call field skipped", "field", typeErr.Field, "error", err)
		return &collab
	}
	slog.Warn("codex collab tool call unmarshal failed", "error", err)
	return nil
}

const (
	codexCollabToolSendInput   = "sendInput"
	codexCollabToolResumeAgent = "resumeAgent"
)

// registerCollabReceiver records one legacy spawn route. Multi-Agent V2 later
// replaces these identity fields from its authoritative started activity.
func (a *Agent) registerCollabReceiver(threadID, spawnCorrelationID, parentThreadID string, fromCompleted bool) bool {
	if threadID == "" {
		return false
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	state := a.codexChildStateLocked(threadID)
	shouldActivate := !fromCompleted || (state.phase != codexChildInactive && state.phase != codexChildPaused)
	changed := shouldActivate && state.phase != codexChildRunning
	if state.spawnCorrelationID == "" && spawnCorrelationID != "" {
		state.spawnCorrelationID = spawnCorrelationID
		changed = true
	}
	if state.parentThreadID == "" {
		if parentThreadID == "" {
			parentThreadID = a.threadID
		}
		state.parentThreadID = parentThreadID
		changed = true
	}
	if changed {
		a.invalidateCodexChildRoutesLocked()
	}
	if shouldActivate && state.phase != codexChildClosing {
		a.activateCodexChildStateLocked(state)
	}
	return changed
}

func codexCollabCallFailed(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "errored", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func (a *Agent) registerCollabReceivers(
	collab *codexCollabAgentToolCall,
	spawnCorrelationID, parentThreadID string,
	fromCompleted bool,
) {
	if collab == nil {
		return
	}
	failed := fromCompleted && codexCollabCallFailed(collab.Status)
	for _, receiverID := range collab.ReceiverThreadIds {
		switch collab.Tool {
		case codexCollabToolSpawnAgent:
			if failed {
				continue
			}
			a.recordCollabChildPromptTitle(receiverID, collab.Prompt)
			a.rememberCollabChildPrompt(receiverID, collab.Prompt)
			a.registerCollabReceiver(receiverID, spawnCorrelationID, parentThreadID, fromCompleted)
		case codexCollabToolSendInput, codexCollabToolResumeAgent:
			// Only sendInput and resumeAgent start new work on an existing child.
			// wait and closeAgent carry snapshots only and must never revive a finished child.
			if failed {
				a.consumeStartedCollabWake(receiverID, spawnCorrelationID)
				continue
			}
			a.activateCollabChildForWake(receiverID, spawnCorrelationID, fromCompleted)
		}
	}
}

func (a *Agent) consumeStartedCollabWake(threadID, itemID string) {
	if threadID == "" {
		return
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	state := a.collabChildren[threadID]
	if state == nil {
		return
	}
	if itemID != "" {
		delete(state.startedWakeItems, itemID)
	} else if state.startedAnonWakes > 0 {
		state.startedAnonWakes--
	}
}

// activateCollabChildForWake activates a child on sendInput/resumeAgent while
// ignoring stale item/completed frames whose item/started already triggered a
// child turn that has since finished or paused.
func (a *Agent) activateCollabChildForWake(threadID, itemID string, fromCompleted bool) {
	if threadID == "" {
		return
	}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	state := a.codexChildStateLocked(threadID)
	if !fromCompleted {
		if itemID != "" {
			if state.startedWakeItems == nil {
				state.startedWakeItems = make(map[string]struct{})
			}
			state.startedWakeItems[itemID] = struct{}{}
		} else {
			state.startedAnonWakes++
		}
		a.activateCodexChildStateLocked(state)
		return
	}
	var seenStart bool
	if itemID != "" {
		_, seenStart = state.startedWakeItems[itemID]
		delete(state.startedWakeItems, itemID)
	} else if state.startedAnonWakes > 0 {
		state.startedAnonWakes--
		seenStart = true
	}
	if seenStart && (state.phase == codexChildInactive || state.phase == codexChildPaused) {
		return
	}
	a.activateCodexChildStateLocked(state)
}

// lookupCodexChildRoute reads an existing route without creating transcript
// state, falling back to durable registry lookup for resumed sessions. Call
// ensureCodexChildRoute when the current lifecycle event permits child creation.
func (a *Agent) lookupCodexChildRoute(threadID string) (codexChildRoute, bool) {
	if threadID == "" || a.isMainThreadID(threadID) {
		return codexChildRoute{}, false
	}
	a.Mu.Lock()
	rootThreadID := a.threadID
	state := a.collabChildren[threadID]
	if state != nil && state.resolvedRoute != nil {
		route := *state.resolvedRoute
		a.Mu.Unlock()
		return route, true
	}
	var childAgentID, parentThreadID string
	if state != nil && state.childAgentID != "" {
		childAgentID = state.childAgentID
		parentThreadID = state.parentThreadID
	}
	a.Mu.Unlock()

	if childAgentID == "" {
		if a.sink == nil {
			return codexChildRoute{}, false
		}
		lookedUpID, _, found, err := a.sink.LookupBackgroundTask(threadID)
		if err != nil || !found || lookedUpID == "" {
			return codexChildRoute{}, false
		}
		a.Mu.Lock()
		if a.threadID != rootThreadID {
			a.Mu.Unlock()
			return codexChildRoute{}, false
		}
		state = a.codexChildStateLocked(threadID)
		if state.resolvedRoute != nil {
			route := *state.resolvedRoute
			a.Mu.Unlock()
			return route, true
		}
		if state.childAgentID == "" {
			state.childAgentID = lookedUpID
		}
		childAgentID = state.childAgentID
		parentThreadID = state.parentThreadID
		a.Mu.Unlock()
	}

	var parentSink agent.ProviderServices
	var parentAgentID string
	if parentThreadID == "" {
		if a.sink == nil {
			return codexChildRoute{}, false
		}
		// Leave parentAgentID empty when the pre-restart parent thread is unknown
		// so a resumed grandchild is not misattributed to the root agent.
		parentSink = a.sink
	} else {
		var ok bool
		parentSink, parentAgentID, ok = a.codexServicesForThread(parentThreadID)
		if !ok {
			return codexChildRoute{}, false
		}
	}
	route := codexChildRoute{
		agentID:       childAgentID,
		parentAgentID: parentAgentID,
		parentSink:    parentSink,
		childSink:     parentSink.ChildSink(childAgentID),
	}
	a.Mu.Lock()
	if a.threadID != rootThreadID || a.collabChildren[threadID] != state || state.childAgentID != childAgentID {
		a.Mu.Unlock()
		return codexChildRoute{}, false
	}
	if state.resolvedRoute != nil {
		route = *state.resolvedRoute
	} else {
		state.resolvedRoute = &route
	}
	a.Mu.Unlock()
	return route, true
}

func (a *Agent) ensureCodexChildRoute(threadID string) (codexChildRoute, bool) {
	if route, ok := a.lookupCodexChildRoute(threadID); ok {
		return route, true
	}
	if threadID == "" || a.isMainThreadID(threadID) {
		return codexChildRoute{}, false
	}
	a.Mu.Lock()
	state := a.collabChildren[threadID]
	if state == nil || state.spawnCorrelationID == "" {
		a.Mu.Unlock()
		return codexChildRoute{}, false
	}
	spawnCorrelationID := state.spawnCorrelationID
	parentThreadID := state.parentThreadID
	title := state.displayTitle()
	rootThreadID := a.threadID
	a.Mu.Unlock()
	parentSink, parentAgentID, ok := a.codexServicesForThread(parentThreadID)
	if !ok {
		return codexChildRoute{}, false
	}
	childID, err := parentSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  spawnCorrelationID, ProviderChildKey: threadID, Title: title})
	if err != nil {
		slog.Warn("codex route child ensure failed", "thread", threadID, "error", err)
		return codexChildRoute{}, false
	}
	a.Mu.Lock()
	if a.threadID != rootThreadID || a.collabChildren[threadID] != state {
		a.Mu.Unlock()
		return codexChildRoute{}, false
	}
	if state.resolvedRoute != nil {
		route := *state.resolvedRoute
		a.Mu.Unlock()
		return route, true
	}
	if state.childAgentID == "" {
		state.childAgentID = childID
	} else {
		childID = state.childAgentID
	}
	a.Mu.Unlock()
	route := codexChildRoute{
		agentID:       childID,
		parentAgentID: parentAgentID,
		parentSink:    parentSink,
		childSink:     parentSink.ChildSink(childID),
	}
	a.Mu.Lock()
	if a.threadID != rootThreadID || a.collabChildren[threadID] != state || state.childAgentID != childID {
		a.Mu.Unlock()
		return codexChildRoute{}, false
	}
	if state.resolvedRoute != nil {
		route = *state.resolvedRoute
		a.Mu.Unlock()
		return route, true
	}
	state.resolvedRoute = &route
	a.Mu.Unlock()
	return route, true
}

// codexServicesForThread resolves a thread's transcript sink. It walks the
// recorded parent chain before it touches sink caches, so malformed cycles or
// incomplete nested routes fail without creating a sink under the wrong parent.
func (a *Agent) codexServicesForThread(threadID string) (agent.ProviderServices, string, bool) {
	a.Mu.Lock()
	mainThreadID := a.threadID
	if threadID == "" {
		threadID = mainThreadID
	}
	if threadID == mainThreadID {
		a.Mu.Unlock()
		return a.sink, a.AgentID(), true
	}
	var agentIDs []string
	seen := make(map[string]struct{})
	for threadID != "" && threadID != mainThreadID {
		if _, duplicate := seen[threadID]; duplicate {
			a.Mu.Unlock()
			return nil, "", false
		}
		seen[threadID] = struct{}{}
		state, ok := a.collabChildren[threadID]
		if !ok || state == nil || state.childAgentID == "" {
			a.Mu.Unlock()
			return nil, "", false
		}
		agentIDs = append(agentIDs, state.childAgentID)
		threadID = state.parentThreadID
		if threadID == "" {
			threadID = mainThreadID
		}
	}
	a.Mu.Unlock()

	sink := a.sink
	for _, agentID := range slices.Backward(agentIDs) {
		sink = sink.ChildSink(agentID)
	}
	return sink, agentIDs[0], true
}

func (a *Agent) rememberCodexChildItemThread(itemID, threadID string) {
	if itemID == "" || threadID == "" {
		return
	}
	a.Mu.Lock()
	if a.collabChildItems == nil {
		a.collabChildItems = make(map[string]string)
	}
	a.collabChildItems[itemID] = threadID
	a.Mu.Unlock()
}

func (a *Agent) enqueuePendingCodexChildEvent(threadID string, event codexPendingChildEvent) {
	if threadID == "" {
		return
	}
	size := len(event.raw) + len(event.params) + len(event.noticeKey)
	a.Mu.Lock()
	state := a.codexChildStateLocked(threadID)
	if len(state.pendingEvents) >= codexPendingChildEventLimit ||
		state.pendingEventBytes+size > codexPendingChildEventBytesLimit {
		firstDrop := !state.pendingOutputDropped
		state.pendingOutputDropped = true
		a.Mu.Unlock()
		if firstDrop {
			slog.Warn("codex pending child event limit reached", "thread", threadID)
		}
		return
	}
	state.pendingEvents = append(state.pendingEvents, event)
	state.pendingEventBytes += size
	a.Mu.Unlock()
}

func (a *Agent) replayPendingCodexChildEvents(threadID string, route codexChildRoute) {
	a.Mu.Lock()
	state := a.collabChildren[threadID]
	if state == nil || len(state.pendingEvents) == 0 && !state.pendingOutputDropped && state.pendingGenerationBytes == 0 {
		a.Mu.Unlock()
		return
	}
	pendingGeneration := state.pendingGenerationBytes != 0
	state.pendingGenerationBytes = 0
	events := state.pendingEvents
	dropped := state.pendingOutputDropped
	state.pendingEvents = nil
	state.pendingEventBytes = 0
	state.pendingOutputDropped = false
	a.Mu.Unlock()

	if dropped {
		route.childSink.PersistLeapMuxNotification(map[string]any{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: "Some Codex subagent events exceeded the pending-route limit.",
		})
	}
	for _, event := range events {
		switch event.kind {
		case codexPendingItemStarted, codexPendingItemCompleted:
			itemEvent, ok := newCodexItemEvent(event.raw, event.params)
			if !ok {
				continue
			}
			if event.kind == codexPendingItemStarted {
				a.handleCodexItemStartedForSink(route.childSink, route.agentID, false, itemEvent)
			} else {
				a.handleCodexItemCompletedForSink(route.childSink, route.agentID, false, itemEvent)
				a.persistCodexChildReport(route, itemEvent)
			}
		case codexPendingTurnStarted:
			var value struct {
				Turn struct {
					ID string `json:"id"`
				} `json:"turn"`
			}
			if json.Unmarshal(event.params, &value) == nil && value.Turn.ID != "" {
				a.handleChildTurnStarted(threadID, value.Turn.ID, route)
			}
		case codexPendingTurnCompleted:
			a.handleChildTurnCompleted(threadID, event.params, route)
		case codexPendingHookCompleted, codexPendingMcpOauthCompleted, codexPendingMcpStartupUpdated, codexPendingAutoReview, codexPendingNotification, codexPendingRawMessage:
			a.persistCodexNotificationForSink(route.childSink, route.agentID, event)
		case codexPendingRawExecution:
			a.handleCodexRawExecution(event.raw, event.params)
		case codexPendingDroppedGeneration:
			a.persistDroppedCodexGeneration(a.codexChildGenerationBuffer(threadID), route.childSink, event.scopeIDs)
		}
	}
	// Completed and discarded items have already left the buffer.
	if pendingGeneration {
		for _, scope := range state.generationBuffer.ScopeIDs() {
			_, text, ok := state.generationBuffer.ScopeSnapshot(scope)
			if ok {
				route.childSink.ReportProgress(agent.ModelTextProgress(scope, text))
			}
		}
	}
}

// codexReadyThreadSink replays pending child events before a live publication.
// Specialized callers retain their own queue and generation-buffer policies.
func (a *Agent) codexReadyThreadSink(threadID string) (agent.ProviderServices, bool) {
	if a.isMainThreadID(threadID) {
		return a.sink, true
	}
	route, routed := a.ensureCodexChildRoute(threadID)
	if !routed {
		return nil, false
	}
	a.replayPendingCodexChildEvents(threadID, route)
	return route.childSink, true
}
