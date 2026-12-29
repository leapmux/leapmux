// Package service handles worker requests and distributes events to subscribed channels.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/drain"
)

// registration is one channel's live FULL subscription to one entity.
// The manager stores registrations by value. Each entity keeps its own generation even when several entities share a sender.
type registration struct {
	entityID         string
	channelID        string
	sender           channel.ResponseWriter
	geometry         bool
	resyncID         uint64
	includeReplyText bool
	rootID           string
	replay           agentReplayTuple

	// gen identifies this registration. Each registration receives a new generation, including registrations for a previously removed channel.
	// broadcast copies the sender and generation before it sends outside the lock.
	// A failed send retires only that generation, so it cannot remove a newer registration.
	gen uint64
	// Unlike gen, this counter survives updates that retain the terminal.
	delivery *drain.Counter
}

// agentReplayTuple fixes the replay request for one registered FULL lifetime.
type agentReplayTuple struct {
	replayID        uint64
	replayMode      leapmuxv1.WatchReplayMode
	cursorSeq       int64
	windowTailSeq   int64
	windowTailSet   bool
	replayPageLimit uint32
}

// watchEntry states one entity's FULL subscription parameters and fixed replay request.
type watchEntry struct {
	id               string
	geometry         bool
	resyncID         uint64
	includeReplyText bool
	// rootID is the root agent of a subagent, and empty for any other entity. The sidebar of a
	// subagent tab shows the background tasks and the to-dos of that root, so the watch carries
	// their changes (classRootState).
	rootID string
	replay agentReplayTuple
}

// watcherRegistry stores entity ID -> channel ID -> registration for one entity kind.
// The inner map permits only one registration per channel and entity. Replacing it needs no separate deduplication scan.
type watcherRegistry struct {
	mu       sync.RWMutex
	byEntity map[string]map[string]registration
	nextGen  uint64
}

func newWatcherRegistry() *watcherRegistry {
	return &watcherRegistry{byEntity: make(map[string]map[string]registration)}
}

// setWatches replaces this channel's subscriptions with entries.
// Each listed entity receives the sender and a new generation. Omitted entities lose their subscriptions.
// Replacement removes subscriptions for closed tabs because each request supplies the complete current interest.
// Empty entries clear the subscriptions but leave the stream open. Cancellation or channel closure ends the stream.
func (r *watcherRegistry) setWatches(channelID string, entries []watchEntry, sender channel.ResponseWriter) []<-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.replaceWatchesLocked(channelID, entries, sender)
}

func (r *watcherRegistry) replaceWatchesLocked(channelID string, entries []watchEntry, sender channel.ResponseWriter) []<-chan struct{} {
	var detached []<-chan struct{}
	keep := make(map[string]watchEntry, len(entries))
	for _, e := range entries {
		keep[e.id] = e
	}
	// Go permits deletion from a map during iteration.
	for entityID, byChannel := range r.byEntity {
		if _, wanted := keep[entityID]; wanted {
			continue
		}
		// The write lock excludes new admissions until the counter is unreachable.
		if delivery := byChannel[channelID].delivery; delivery != nil {
			detached = append(detached, delivery.DoneChan())
		}
		delete(byChannel, channelID)
		if len(byChannel) == 0 {
			delete(r.byEntity, entityID)
		}
	}
	for entityID, entry := range keep {
		byChannel := r.byEntity[entityID]
		if byChannel == nil {
			byChannel = make(map[string]registration, 1)
			r.byEntity[entityID] = byChannel
		}
		delivery := byChannel[channelID].delivery
		if delivery == nil {
			delivery = new(drain.Counter)
		}
		r.nextGen++
		byChannel[channelID] = registration{
			entityID:         entityID,
			channelID:        channelID,
			sender:           sender,
			geometry:         entry.geometry,
			resyncID:         entry.resyncID,
			includeReplyText: entry.includeReplyText,
			rootID:           entry.rootID,
			replay:           entry.replay,
			gen:              r.nextGen,
			delivery:         delivery,
		}
	}
	return detached
}

func (r *watcherRegistry) entriesForChannelLocked(channelID string) map[string]watchEntry {
	entries := make(map[string]watchEntry)
	for entityID, byChannel := range r.byEntity {
		if reg, exists := byChannel[channelID]; exists {
			entries[entityID] = watchEntry{
				id:               entityID,
				replay:           reg.replay,
				geometry:         reg.geometry,
				resyncID:         reg.resyncID,
				includeReplyText: reg.includeReplyText,
				rootID:           reg.rootID,
			}
		}
	}
	return entries
}

func (r *watcherRegistry) applyAgentWatches(channelID string, entries []watchEntry, apply bool, sender channel.ResponseWriter) (map[string]watchEntry, map[string]watchEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.entriesForChannelLocked(channelID)
	if apply {
		for _, entry := range entries {
			if entry.replay.replayID == 0 {
				return previous, previous, fmt.Errorf("agent %q requires a positive FULL replay identity", entry.id)
			}
			prior, exists := previous[entry.id]
			if exists && prior.replay.replayID == entry.replay.replayID && prior.replay != entry.replay {
				return previous, previous, fmt.Errorf("agent %q changed its registered replay tuple", entry.id)
			}
		}
		r.replaceWatchesLocked(channelID, entries, sender)
	}
	return previous, r.entriesForChannelLocked(channelID), nil
}

// unwatchAll drops every subscription held by channelID.
func (r *watcherRegistry) unwatchAll(channelID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for entityID, byChannel := range r.byEntity {
		delete(byChannel, channelID)
		if len(byChannel) == 0 {
			delete(r.byEntity, entityID)
		}
	}
}

// snapshot copies out entityID's registrations under the read lock.
func (r *watcherRegistry) snapshot(entityID string) []registration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	byChannel := r.byEntity[entityID]
	if len(byChannel) == 0 {
		return nil
	}
	out := make([]registration, 0, len(byChannel))
	for _, reg := range byChannel {
		out = append(out, reg)
	}
	return out
}

// recipients copies out the registrations that one event of entityID reaches. State of a root
// agent also reaches each channel that watches only subagents of it, once per channel.
func (r *watcherRegistry) recipients(entityID string, class eventClass) []registration {
	watchers := r.snapshot(entityID)
	if class != classRootState {
		return watchers
	}
	reached := make(map[string]struct{}, len(watchers))
	for _, reg := range watchers {
		reached[reg.channelID] = struct{}{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, byChannel := range r.byEntity {
		for channelID, reg := range byChannel {
			if _, done := reached[channelID]; done || reg.rootID != entityID {
				continue
			}
			reached[channelID] = struct{}{}
			watchers = append(watchers, reg)
		}
	}
	return watchers
}

// retire drops the registrations whose sends failed.
func (r *watcherRegistry) retire(failed []registration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range failed {
		byChannel := r.byEntity[f.entityID]
		if cur, ok := byChannel[f.channelID]; !ok || cur.gen != f.gen {
			continue
		}
		delete(byChannel, f.channelID)
		if len(byChannel) == 0 {
			delete(r.byEntity, f.entityID)
		}
	}
}

// errEventNotMarshalable marks an envelope the worker could not encode.
var errEventNotMarshalable = errors.New("watch event could not be marshalled")

// sendFailureLevel reports disconnects at Debug and other send failures at Warn.
// The channel package supplies the same classification to the relay and hub client.
// transportDead cannot select the log level because it also covers failures on a live connection, which require a warning.
func sendFailureLevel(err error) slog.Level {
	if channel.IsTransportTeardown(err) {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

// transportDead reports whether a send failure requires removal of the subscription.
// A rejected message or serialization failure affects one event. Later events can still reach the client.
// Other failures indicate a lost transport. ErrTransportGone is explicit because it is the usual disconnect error.
func transportDead(err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, channel.ErrMessageRejected):
		return false
	case errors.Is(err, errEventNotMarshalable):
		return false
	case errors.Is(err, channel.ErrTransportGone):
		return true
	default:
		return true
	}
}

// eventClass selects the watchers of one entity event.
type eventClass uint8

const (
	// classContent reaches every FULL watcher of the entity.
	classContent eventClass = iota
	// classGeometry reaches only the watchers that asked for PTY geometry events.
	classGeometry
	// classRootState reaches the watchers of an agent and those of its subagents.
	classRootState
)

func agentEventClass(e *leapmuxv1.AgentEvent) eventClass {
	switch e.GetEvent().(type) {
	case *leapmuxv1.AgentEvent_BackgroundTasksChanged, *leapmuxv1.AgentEvent_TodosChanged:
		return classRootState
	default:
		return classContent
	}
}

func terminalEventClass(e *leapmuxv1.TerminalEvent) eventClass {
	if _, ok := e.GetEvent().(*leapmuxv1.TerminalEvent_ScreenGeometry); ok {
		return classGeometry
	}
	return classContent
}

func shouldBroadcastTerminalStatusOnFull(event *leapmuxv1.TerminalEvent) bool {
	if event == nil {
		return false
	}
	switch v := event.GetEvent().(type) {
	case *leapmuxv1.TerminalEvent_Closed:
		return v.Closed != nil
	case *leapmuxv1.TerminalEvent_StatusChange:
		st := v.StatusChange.GetStatus()
		return st == leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED ||
			st == leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED
	default:
		return false
	}
}

func terminalFactFromEvent(event *leapmuxv1.TerminalEvent) (semanticevents.TerminalFactInput, bool) {
	if event == nil {
		return semanticevents.TerminalFactInput{}, false
	}
	switch v := event.GetEvent().(type) {
	case *leapmuxv1.TerminalEvent_StatusChange:
		if v.StatusChange == nil || v.StatusChange.GetStatus() == leapmuxv1.TerminalStatus_TERMINAL_STATUS_UNSPECIFIED {
			return semanticevents.TerminalFactInput{}, false
		}
		return semanticevents.TerminalFactInput{
			Status: &semanticevents.TerminalStatusFact{
				Status:       v.StatusChange.GetStatus(),
				StartupError: v.StatusChange.GetStartupError(),
			},
		}, true
	case *leapmuxv1.TerminalEvent_Closed:
		if v.Closed == nil {
			return semanticevents.TerminalFactInput{}, false
		}
		return semanticevents.TerminalFactInput{Exit: v.Closed}, true
	default:
		return semanticevents.TerminalFactInput{}, false
	}
}

func agentFactFromContentEvent(event *leapmuxv1.AgentEvent) (semanticevents.AgentFactInput, bool) {
	if event == nil || event.GetReplay() != nil {
		return semanticevents.AgentFactInput{}, false
	}
	switch v := event.GetEvent().(type) {
	case *leapmuxv1.AgentEvent_TodosChanged:
		if v.TodosChanged == nil {
			return semanticevents.AgentFactInput{}, false
		}
		return semanticevents.AgentFactInput{Todos: v.TodosChanged}, true
	case *leapmuxv1.AgentEvent_BackgroundTasksChanged:
		if v.BackgroundTasksChanged == nil {
			return semanticevents.AgentFactInput{}, false
		}
		return semanticevents.AgentFactInput{BackgroundTasks: v.BackgroundTasksChanged}, true
	default:
		return semanticevents.AgentFactInput{}, false
	}
}

// Reserve only the next send. A slow recipient must never delay removal of another one.
func (r *watcherRegistry) send(w registration, wire []byte, screen bool) error {
	if screen {
		r.mu.RLock()
		current := r.byEntity[w.entityID][w.channelID]
		if current.delivery != w.delivery {
			r.mu.RUnlock()
			return nil
		}
		w.delivery.Add()
		r.mu.RUnlock()
		defer w.delivery.Done()
	}
	return w.sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: wire})
}

// broadcast sends resp to each FULL subscription whose options permit this event class.
// Content events skip the snapshot and serialization when no FULL subscription exists.
// Serialization runs lazily at most once per variant (without reply_text and, when
// opted-in watchers exist, with reply_text on a cloned message so resp is never mutated).
func (r *watcherRegistry) broadcast(
	entityID string,
	resp *leapmuxv1.WatchEventsResponse,
	class eventClass,
	resolveReplyText func(*leapmuxv1.AgentChatMessage) *string,
) {
	watchers := r.recipients(entityID, class)
	if len(watchers) == 0 {
		return
	}

	var (
		payload          []byte
		replyTextPayload []byte
		replyTextChecked bool
		err              error
		dead             []registration
	)
	for _, w := range watchers {
		if class == classGeometry && !w.geometry {
			continue
		}
		var wire []byte
		if w.includeReplyText && resolveReplyText != nil {
			if msg := resp.GetAgentEvent().GetAgentMessage(); msg != nil && msg.ReplyText == nil {
				if !replyTextChecked {
					replyTextChecked = true
					if text := resolveReplyText(msg); text != nil {
						cloned := proto.CloneOf(resp)
						cloned.GetAgentEvent().GetAgentMessage().ReplyText = text
						replyTextPayload, err = marshalWatchEvent(cloned, entityID)
						if err != nil {
							return
						}
					}
				}
				wire = replyTextPayload
			}
		}
		if wire == nil {
			if payload == nil {
				payload, err = marshalWatchEvent(resp, entityID)
				if err != nil {
					return
				}
			}
			wire = payload
		}
		term := resp.GetTerminalEvent()
		sendErr := r.send(w, wire, term.GetData() != nil || term.GetScreenGeometry() != nil)
		if sendErr == nil {
			continue
		}
		if !transportDead(sendErr) {
			slog.Warn("broadcast: dropping one event; keeping watcher",
				"entity_id", entityID, "channel_id", w.channelID, "error", sendErr)
			continue
		}
		slog.Log(context.Background(), sendFailureLevel(sendErr), "broadcast: SendStream failed",
			"entity_id", entityID, "channel_id", w.channelID, "error", sendErr)
		dead = append(dead, w)
	}

	if len(dead) > 0 {
		r.retire(dead)
	}
}

// WatcherManager manages FULL subscriptions for agent and terminal content streams
// and serializes per-entity semantic event journal recording.
type WatcherManager struct {
	agents    *watcherRegistry
	terminals *watcherRegistry

	// ownerMu serializes ownership changes with both subscription tables.
	// Always acquire it before a registry lock. A replaced session cannot change its successor's subscriptions.
	ownerMu       sync.Mutex
	channelOwners map[string]uint64 // channelID -> sessionID
	nextSession   uint64
	// agentEvents queues immutable FULL events and serializes semantic facts in per-agent order.
	agentEvents      publicationQueues[*leapmuxv1.AgentEvent]
	recordAgentFact  func(string, semanticevents.AgentFactInput)
	resolveReplyText func(*leapmuxv1.AgentChatMessage) *string
	// terminalStatuses orders every status change and closed event of a terminal,
	// live or replayed. Screen data and geometry go through BroadcastTerminalEvent.
	terminalStatuses   publicationQueues[terminalStatusItem]
	recordTerminalFact func(string, semanticevents.TerminalFactInput)
}

// terminalStatusItem is one entry of a terminal's status queue. A live status has
// no sink and reaches every FULL watcher when EXITED/STARTUP_FAILED/Closed.
// A replayed status reaches only its sink.
type terminalStatusItem struct {
	event        *leapmuxv1.TerminalEvent
	sink         *replaySink
	suppressFull bool
}

// NewWatcherManager creates a new WatcherManager.
func NewWatcherManager() *WatcherManager {
	return &WatcherManager{
		agents:        newWatcherRegistry(),
		terminals:     newWatcherRegistry(),
		channelOwners: make(map[string]uint64),
	}
}

// BeginSession claims the channel and clears its previous subscriptions atomically.
// Clearing the previous subscriptions makes the new session replay its subscribed entities.
func (m *WatcherManager) BeginSession(channelID string) uint64 {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	m.nextSession++
	id := m.nextSession
	m.channelOwners[channelID] = id
	m.agents.unwatchAll(channelID)
	m.terminals.unwatchAll(channelID)
	return id
}

func (m *WatcherManager) isOwner(channelID string, sessionID uint64) bool {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	return m.ownsSessionLocked(channelID, sessionID)
}

// The caller holds ownerMu. Zero identifies an uninitialized session.
func (m *WatcherManager) ownsSessionLocked(channelID string, sessionID uint64) bool {
	return sessionID != 0 && m.channelOwners[channelID] == sessionID
}

// SetAgentWatchesForSession replaces agent subscriptions only while this session owns the channel.
func (m *WatcherManager) SetAgentWatchesForSession(channelID string, sessionID uint64, entries []watchEntry, sender channel.ResponseWriter) error {
	_, _, _, err := m.ApplyAgentWatchesForSession(channelID, sessionID, entries, true, sender)
	return err
}

// ApplyAgentWatchesForSession reads and replaces replay tuples under the same registry lock.
func (m *WatcherManager) ApplyAgentWatchesForSession(channelID string, sessionID uint64, entries []watchEntry, apply bool, sender channel.ResponseWriter) (previous map[string]watchEntry, current map[string]watchEntry, owned bool, err error) {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	if !m.ownsSessionLocked(channelID, sessionID) {
		return nil, nil, false, nil
	}
	previous, current, err = m.agents.applyAgentWatches(channelID, entries, apply, sender)
	return previous, current, true, err
}

type terminalWatchTransition struct {
	previous map[string]watchEntry
	current  map[string]watchEntry
	detached []<-chan struct{}
}

// ApplyTerminalWatchesForSession takes both snapshots under the registry lock.
// A failed delivery can retire a registration independently of session ownership.
func (m *WatcherManager) ApplyTerminalWatchesForSession(channelID string, sessionID uint64, entries []watchEntry, apply bool, sender channel.ResponseWriter) (terminalWatchTransition, bool) {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	if !m.ownsSessionLocked(channelID, sessionID) {
		return terminalWatchTransition{}, false
	}
	r := m.terminals
	r.mu.Lock()
	defer r.mu.Unlock()
	before := r.entriesForChannelLocked(channelID)
	change := terminalWatchTransition{previous: before, current: before}
	if apply {
		change.detached = r.replaceWatchesLocked(channelID, entries, sender)
		change.current = r.entriesForChannelLocked(channelID)
	}
	return change, true
}

// AgentWatchesForChannel returns the current FULL agent interests for channelID.
func (m *WatcherManager) AgentWatchesForChannel(channelID string) map[string]watchEntry {
	m.agents.mu.RLock()
	defer m.agents.mu.RUnlock()
	return m.agents.entriesForChannelLocked(channelID)
}

// TerminalWatchesForChannel returns the current FULL terminal interests.
func (m *WatcherManager) TerminalWatchesForChannel(channelID string) map[string]watchEntry {
	m.terminals.mu.RLock()
	defer m.terminals.mu.RUnlock()
	return m.terminals.entriesForChannelLocked(channelID)
}

// UnwatchAll clears channel ownership and every subscription when the channel closes or releases its local stream.
func (m *WatcherManager) UnwatchAll(channelID string) {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	delete(m.channelOwners, channelID)
	m.agents.unwatchAll(channelID)
	m.terminals.unwatchAll(channelID)
}

// UnwatchSession clears ownership and subscriptions only while this session owns the channel.
// A delayed cancellation or exit cannot remove its successor's subscriptions.
func (m *WatcherManager) UnwatchSession(channelID string, sessionID uint64) {
	m.ownerMu.Lock()
	defer m.ownerMu.Unlock()
	if !m.ownsSessionLocked(channelID, sessionID) {
		return
	}
	delete(m.channelOwners, channelID)
	m.agents.unwatchAll(channelID)
	m.terminals.unwatchAll(channelID)
}

// BroadcastAgentEvent sends a FULL content AgentEvent to all watchers of agentID.
func (m *WatcherManager) BroadcastAgentEvent(agentID string, event *leapmuxv1.AgentEvent) {
	m.EnqueueAgentEvent(agentID, event)
	m.DrainAgentEvents(agentID)
}

// RecordAgentFact records one semantic agent fact under agentID's publication
// queue lock so journal ordering matches every other agent publication, without
// appending a queue item, claiming queue draining, or sending a frame on WatchEvents.
func (m *WatcherManager) RecordAgentFact(agentID string, fact semanticevents.AgentFactInput) {
	if m.recordAgentFact == nil {
		return
	}
	m.agentEvents.run(func() {
		m.recordAgentFact(agentID, fact)
	})
}

// EnqueueAgentEventAndFact atomically records a semantic fact and queues a FULL
// WatchEvents content event in the same per-agent publication step.
func (m *WatcherManager) EnqueueAgentEventAndFact(agentID string, event *leapmuxv1.AgentEvent, fact semanticevents.AgentFactInput) {
	if event == nil {
		m.RecordAgentFact(agentID, fact)
		return
	}
	snapshot := proto.Clone(event).(*leapmuxv1.AgentEvent)
	m.agentEvents.enqueue(agentID, func() *leapmuxv1.AgentEvent {
		if m.recordAgentFact != nil {
			m.recordAgentFact(agentID, fact)
		}
		return snapshot
	})
}

// EnqueueAgentEvent copies one content event without calling a watcher.
// TodosChanged and BackgroundTasksChanged also record their semantic facts.
func (m *WatcherManager) EnqueueAgentEvent(agentID string, event *leapmuxv1.AgentEvent) {
	m.enqueueAgentEvent(agentID, event, true)
}

// EnqueueAgentEventLiveOnly copies one event for live watchers without
// recording a semantic event fact.
func (m *WatcherManager) EnqueueAgentEventLiveOnly(agentID string, event *leapmuxv1.AgentEvent) {
	m.enqueueAgentEvent(agentID, event, false)
}

func (m *WatcherManager) enqueueAgentEvent(agentID string, event *leapmuxv1.AgentEvent, recordFact bool) {
	if event == nil {
		return
	}
	snapshot := proto.Clone(event).(*leapmuxv1.AgentEvent)
	m.agentEvents.enqueue(agentID, func() *leapmuxv1.AgentEvent {
		if recordFact && m.recordAgentFact != nil {
			if fact, ok := agentFactFromContentEvent(snapshot); ok {
				m.recordAgentFact(agentID, fact)
			}
		}
		return snapshot
	})
}

// DrainAgentEvents sends queued FULL content events outside every publication lock.
// A concurrent or reentrant caller returns while the current drainer continues.
func (m *WatcherManager) DrainAgentEvents(agentID string) {
	m.agentEvents.drain(agentID, func(event *leapmuxv1.AgentEvent) {
		m.agents.broadcast(agentID, &leapmuxv1.WatchEventsResponse{
			Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: event},
		}, agentEventClass(event), m.resolveReplyText)
	})
}

// RecordTerminalFact records one semantic terminal fact directly in the event
// journal (used for Bell, Notification, Title, Progress, and shutdown-notified Exit).
func (m *WatcherManager) RecordTerminalFact(terminalID string, input semanticevents.TerminalFactInput) {
	if m.recordTerminalFact != nil {
		m.recordTerminalFact(terminalID, input)
	}
}

// PublishTerminalStatus records a terminal status or closed event in the semantic
// journal and sends in-band Closed / EXITED / STARTUP_FAILED events to FULL watchers.
func (m *WatcherManager) PublishTerminalStatus(terminalID string, event *leapmuxv1.TerminalEvent) {
	m.PublishDerivedTerminalStatus(terminalID, func() *leapmuxv1.TerminalEvent { return event })
}

// PublishDerivedTerminalStatus evaluates derive under the per-terminal queue lock,
// records its semantic fact unconditionally, and delivers EXITED / STARTUP_FAILED /
// Closed events in-band on FULL WatchEvents streams.
func (m *WatcherManager) PublishDerivedTerminalStatus(terminalID string, derive func() *leapmuxv1.TerminalEvent) {
	m.publishTerminalStatus(terminalID, func() terminalStatusItem { return terminalStatusItem{event: derive()} })
}

func (m *WatcherManager) publishTerminalStatus(terminalID string, derive func() terminalStatusItem) {
	m.terminalStatuses.enqueue(terminalID, func() terminalStatusItem {
		item := derive()
		event := item.event
		if m.recordTerminalFact != nil {
			if fact, ok := terminalFactFromEvent(event); ok {
				m.recordTerminalFact(terminalID, fact)
			}
		}
		return item
	})
	m.drainTerminalStatuses(terminalID)
}

// PublishTerminalStatusSnapshot sends a state reminder to existing FULL watchers
// without recording a new semantic journal fact.
func (m *WatcherManager) PublishTerminalStatusSnapshot(terminalID string, event *leapmuxv1.TerminalEvent) {
	m.terminalStatuses.enqueue(terminalID, func() terminalStatusItem {
		return terminalStatusItem{event: event}
	})
	m.drainTerminalStatuses(terminalID)
}

// ReplayTerminalStatus queues the status that derive states for one subscriber,
// and returns before the send.
func (m *WatcherManager) ReplayTerminalStatus(terminalID string, sink *replaySink, derive func() *leapmuxv1.TerminalEvent) {
	m.replayTerminalStatus(terminalID, sink, func() terminalStatusItem { return terminalStatusItem{event: derive()} })
}

func (m *WatcherManager) replayTerminalStatus(terminalID string, sink *replaySink, derive func() terminalStatusItem) {
	m.terminalStatuses.enqueue(terminalID, func() terminalStatusItem {
		item := derive()
		item.sink = sink
		return item
	})
	go m.drainTerminalStatuses(terminalID)
}

func (m *WatcherManager) drainTerminalStatuses(terminalID string) {
	m.terminalStatuses.drain(terminalID, func(item terminalStatusItem) {
		if item.suppressFull || !shouldBroadcastTerminalStatusOnFull(item.event) {
			return
		}
		resp := &leapmuxv1.WatchEventsResponse{
			Event: &leapmuxv1.WatchEventsResponse_TerminalEvent{TerminalEvent: item.event},
		}
		if item.sink != nil {
			item.sink.send(resp)
			return
		}
		m.terminals.broadcast(terminalID, resp, classContent, nil)
	})
}

// BroadcastTerminalEvent sends a FULL content TerminalEvent (TerminalData or
// TerminalScreenGeometry) to watchers of terminalID.
func (m *WatcherManager) BroadcastTerminalEvent(terminalID string, event *leapmuxv1.TerminalEvent) {
	if event == nil {
		return
	}
	class := terminalEventClass(event)
	m.terminals.broadcast(terminalID, &leapmuxv1.WatchEventsResponse{
		Event: &leapmuxv1.WatchEventsResponse_TerminalEvent{
			TerminalEvent: event,
		},
	}, class, nil)
}
