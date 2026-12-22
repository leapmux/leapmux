package cmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// errStreamDone ends the stream without a failure: --limit printed its last
// event, or the selected tab or workspace left the scope.
var errStreamDone = errors.New("the event stream is done")

// eventHeartbeatTimerTag identifies the heartbeat ticker to a test clock.
const (
	eventHeartbeatTimerTag = "events-heartbeat"
	eventTimeoutTimerTag   = "events-timeout"
)

// eventStreamConfig is what one run of `leapmux events` watches and
// prints.
type eventStreamConfig struct {
	printer *eventPrinter
	clock   quartz.Clock
	// observeTabs receives each new layout projection. A layout-only
	// consumer supplies this observer without a printer.
	observeTabs func(context.Context, map[string]scopedTab) error
	// workspace is the workspace that --workspace selects, or "" for every
	// workspace.
	workspace string
	// tabID selects a single tab within the workspace scope when set.
	tabID string
	// heartbeat is the interval of stream.heartbeat, or 0 for none.
	heartbeat time.Duration
	// timeout stops the stream cleanly after this long, or 0 for no limit.
	timeout time.Duration
	// snapshot exits cleanly right after stream.ready prints.
	snapshot bool
	// noReconnect stops instead of reconnecting when the Hub or a Worker
	// disconnects.
	noReconnect bool
	// hubSession runs one subscription to the hub's user events.
	hubSession hubSessionFunc
	// workerSource returns how to open the WatchWorkerPrivateEvents stream
	// of a Worker.
	workerSource func(workerID string) workerFeedSource
}

// eventStream merges the hub's user events with the single
// WatchWorkerPrivateEvents stream of each Worker that hosts a tab in scope,
// and prints each event.
//
// One goroutine owns every field: run reads the input of each source from a
// channel, so no lock guards the state. The hub's bootstrap and delta frames
// carry the normalized layout and workspace snapshots of the scope, and their
// diff gives the workspace and tab events. A Worker stream starts when the
// Worker hosts a tab that selected event kinds need, and stops when it no
// longer needs one.
type eventStream struct {
	eventStreamConfig

	// ctx is the context of the run. Every feed derives its own from it.
	ctx context.Context
	// wg counts the goroutines of the run: the hub source and every feed.
	wg *sync.WaitGroup
	// feedOut carries the output of every Worker feed.
	feedOut chan feedOutput

	// layout is the indexed layout snapshot of the scope, nil until the first
	// UserSyncBootstrap frame.
	layout *layoutSnapshot
	// tabs is the projection of layout: each live tab of the scope.
	tabs map[string]scopedTab
	// workspaces holds each workspace of the scope that the stream knows,
	// mapped to its last seen title so deltas can emit workspace.created,
	// workspace.renamed, and workspace.deleted.
	workspaces  map[string]string
	hub         sourceHealth
	feeds       map[string]*feedState
	agents      map[string]*agentTrack
	terminals   map[string]*terminalTrack
	tabStatuses map[string]tabStatusState
	tabTitles   map[string]string
	// ready reports that stream.ready printed.
	ready bool
}

// scopedTab is one tab of the scope, as the projection places it.
type scopedTab struct {
	ID          string
	Type        leapmuxv1.TabType
	WorkspaceID string
	WorkerID    string
}

// sourceHealth is whether a source delivers.
type sourceHealth struct {
	// live reports that the source delivers now.
	live bool
	// everLive reports that the source delivered once.
	everLive bool
	// down reports that stream.unavailable printed for the current outage,
	// and since is when the source stopped delivering.
	down  bool
	since time.Time
}

// feedState holds the active WatchWorkerPrivateEvents subscription of one
// Worker and its bootstrap/unscoped state caches.
type feedState struct {
	workerID string

	feed        *workerFeed
	watchCancel context.CancelFunc
	health      sourceHealth
	// started is when the watch started.
	started time.Time
	// settled reports that the watch completed bootstrap or printed
	// stream.unavailable, so stream.ready need not wait for it.
	settled bool
	// refused reports that the Worker refused the stream permanently, or
	// stopped without reconnecting.
	refused bool

	// session is the current WatchWorkerPrivateEvents session number (from 1).
	session int
	// bootstrapping is true between feedSessionStarted and feedBootstrapComplete.
	bootstrapping bool
	// everBootstrapped reports that at least one session finished bootstrap.
	everBootstrapped bool
	// bootstrapUpdates buffers WorkerStateUpdate frames until BootstrapComplete
	// arrives so stream.gap always precedes reconciled state transitions.
	bootstrapUpdates []*leapmuxv1.WorkerStateUpdate
	// unavailableTabs tracks Hub-listed tabs already reported unavailable on
	// this Worker so reconnects do not repeat identical per-tab notices.
	unavailableTabs map[string]bool

	// unscoped* caches the latest state level for entities on this Worker that
	// are not currently in s.tabs (for example, when a Worker state frame races
	// slightly ahead of Hub layout tab creation or a tab moves into scope later).
	unscopedAgents      map[string]*leapmuxv1.AgentStateLevel
	unscopedControls    map[string]*leapmuxv1.AgentControlsState
	unscopedTerminals   map[string]*leapmuxv1.TerminalStateLevel
	unscopedTabStatuses map[string]*leapmuxv1.TabStatusChanged
	unscopedPayloads    map[string]*leapmuxv1.TabPayloadRegistered
}

func (fs *feedState) isLive() bool {
	return fs.feed != nil && fs.health.live
}

// trackedControlRequest records the last seen state of one control request
// instance (keyed by claim token) for diffing AgentControlsState snapshots.
type trackedControlRequest struct {
	requestID     string
	responseState leapmuxv1.ControlResponseState
	announced     bool
}

type agentGoalState struct {
	objective string
	status    leapmuxv1.AgentGoalStatus
}

type todoCountsState struct {
	total      int32
	completed  int32
	inProgress int32
	current    string
}

type bgTaskCountsState struct {
	total  int32
	active int32
}

// agentTrack holds the last seen state level of one agent for diffing.
type agentTrack struct {
	// activity and status are unspecified while the stream knows neither.
	activity  leapmuxv1.AgentActivityState
	settleSeq uint64
	status    leapmuxv1.AgentStatus
	title     string
	titled    bool
	// requests holds every active control request handle seen in the latest
	// AgentControlsState for this agent.
	requests           map[string]trackedControlRequest
	goal               agentGoalState
	goalKnown          bool
	todos              todoCountsState
	todosKnown         bool
	tasks              bgTaskCountsState
	tasksKnown         bool
	queueRevision      uint64
	queueRevisionKnown bool
	// announceStatus and announceActivity mark an agent whose tab joined the
	// scope after stream.ready: the stream prints each field's first state,
	// which no reader of the state saw. They are tracked separately so a
	// partial update for one field does not suppress the other.
	announceStatus   bool
	announceActivity bool
}

type terminalProgressState struct {
	state   leapmuxv1.TerminalProgress_State
	percent int32
}

// terminalTrack holds the last seen state level of one terminal for diffing.
type terminalTrack struct {
	status          leapmuxv1.TerminalStatus
	statusKnown     bool
	shellInstanceID string
	tabTitle        string
	tabTitleKnown   bool
	ptyTitle        string
	ptyTitleKnown   bool
	progress        terminalProgressState
	progressKnown   bool
}

func newEventStream(cfg eventStreamConfig) *eventStream {
	return &eventStream{
		eventStreamConfig: cfg,
		tabs:              map[string]scopedTab{},
		workspaces:        map[string]string{},
		feeds:             map[string]*feedState{},
		agents:            map[string]*agentTrack{},
		terminals:         map[string]*terminalTrack{},
		tabStatuses:       map[string]tabStatusState{},
		tabTitles:         map[string]string{},
	}
}

// run prints events until ctx ends, --timeout expires, --snapshot prints
// stream.ready, --limit prints its last event, the selected workspace is
// deleted, or the selected tab closes or leaves the watched workspace. All of
// those return nil. It returns the failure that ended the Hub stream for good,
// and stops every goroutine that it started before it returns.
func (s *eventStream) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	s.ctx, s.wg = ctx, &wg
	s.feedOut = make(chan feedOutput, 64)
	hubIn := make(chan hubInput)
	wg.Go(func() { runHubSource(ctx, s.hubSession, s.clock, !s.noReconnect, hubIn) })

	var beat <-chan time.Time
	if s.heartbeat > 0 {
		ticker := s.clock.NewTicker(s.heartbeat, eventHeartbeatTimerTag)
		defer ticker.Stop(eventHeartbeatTimerTag)
		beat = ticker.C
	}
	var deadline <-chan time.Time
	if s.timeout > 0 {
		timer := s.clock.NewTimer(s.timeout, eventTimeoutTimerTag)
		defer timer.Stop(eventTimeoutTimerTag)
		deadline = timer.C
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case <-deadline:
			return nil
		case in := <-hubIn:
			err = s.onHub(in)
		case out := <-s.feedOut:
			err = s.onFeed(out)
		case <-beat:
			if s.ready {
				err = s.emit(streamEvent{Kind: kindStreamHeartbeat, Summary: s.heartbeatSummary(), Scope: s.scopeCounts()})
			}
		}
		if errors.Is(err, errStreamDone) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// now is the time of the stream's clock.
func (s *eventStream) now() time.Time { return s.clock.Now() }

// emit stamps ev with the time and prints it.
func (s *eventStream) emit(ev streamEvent) error {
	if s.printer == nil {
		return nil
	}
	if s.tabID != "" && ev.TabID != s.tabID && kindFamily(ev.Kind) != "stream" {
		return nil
	}
	ev.Time = s.now().UTC()
	limitReached, err := s.printer.print(ev)
	if err != nil {
		return err
	}
	if limitReached {
		return errStreamDone
	}
	return nil
}

// emitAll prints each event in order, and stops at the first failure.
func (s *eventStream) emitAll(events []streamEvent) error {
	for _, ev := range events {
		if err := s.emit(ev); err != nil {
			return err
		}
	}
	return nil
}

// --- The hub ---

func (s *eventStream) onHub(in hubInput) error {
	switch {
	case in.fatal != nil:
		return in.fatal
	case in.down:
		return s.hubDown(in.err)
	default:
		return s.onHubEvent(in.event)
	}
}

// hubDown reports that the hub's stream ended. The source reconnects by
// itself; one stream.unavailable states the outage.
func (s *eventStream) hubDown(err error) error {
	s.hub.live = false
	if s.hub.down {
		return nil
	}
	s.hub.down, s.hub.since = true, s.now()
	if err == nil {
		err = errHubStreamEnded
	}
	return s.emit(unavailableEvent(streamEvent{Source: "hub"}, err, true))
}

// errHubStreamEnded is the reason of a hub stream that ended without one.
var errHubStreamEnded = cli.Newf(cli.CodeUnavailable, "the Hub ended the stream")

func (s *eventStream) onHubEvent(evt *leapmuxv1.WatchUserEvent) error {
	switch e := evt.GetEvent().(type) {
	case *leapmuxv1.WatchUserEvent_Bootstrap:
		return s.onBootstrap(e.Bootstrap)
	case *leapmuxv1.WatchUserEvent_Delta:
		return s.onDelta(e.Delta)
	case *leapmuxv1.WatchUserEvent_Presence,
		*leapmuxv1.WatchUserEvent_AccountStateChanged,
		*leapmuxv1.WatchUserEvent_LayoutEvents:
		return nil
	default:
		return nil
	}
}

// wakeDisconnectedFeeds nudges every disconnected non-refused Worker feed
// after a Worker inventory delta arrives, because a Worker that the stream
// could not reach may be online now.
func (s *eventStream) wakeDisconnectedFeeds() {
	for _, fs := range s.feeds {
		if fs.feed != nil && fs.health.down && !fs.refused {
			fs.feed.wakeUp()
		}
	}
}

// hubLiveAgain marks the hub live, and prints stream.gap when it was down.
func (s *eventStream) hubLiveAgain() error {
	wasDown := s.hub.down
	since := s.hub.since
	s.hub = sourceHealth{live: true, everLive: true}
	if !wasDown {
		return nil
	}
	return s.emit(gapEvent(streamEvent{Source: "hub"}, s.now(), since, lostKinds(sourceHub, false), nil))
}

// scopedWorkspaces extracts the in-scope workspace ID -> title map from a
// WorkspacesDelta, falling back to the layout snapshot's workspace keys when
// the delta is omitted.
func (s *eventStream) scopedWorkspaces(ws *leapmuxv1.WorkspacesDelta, layout *layoutSnapshot) map[string]string {
	out := map[string]string{}
	if ws != nil {
		for _, w := range ws.GetWorkspaces() {
			if id := w.GetId(); id != "" && s.inScope(id) {
				out[id] = w.GetTitle()
			}
		}
		return out
	}
	if layout != nil {
		for id := range layout.Workspaces {
			if s.inScope(id) {
				out[id] = ""
			}
		}
	}
	return out
}

// onBootstrap takes the state of the scope. The first bootstrap is the start
// of the stream and prints nothing. A later one follows a reconnect, so the
// stream prints what changed during the gap.
func (s *eventStream) onBootstrap(b *leapmuxv1.UserSyncBootstrap) error {
	first := s.layout == nil
	s.layout = indexLayoutSnapshot(b.GetLayout())
	snapshotWorkspaces := s.scopedWorkspaces(b.GetWorkspaces(), s.layout)
	if first {
		if s.workspace != "" {
			if _, ok := snapshotWorkspaces[s.workspace]; !ok {
				return cli.Newf(cli.CodeNotFound, "no such workspace: %s", s.workspace)
			}
		}
		s.hub = sourceHealth{live: true, everLive: true}
		s.workspaces = snapshotWorkspaces
		s.tabs = s.project()
		if s.tabID != "" && len(s.tabs) == 0 {
			return cli.Newf(cli.CodeNotFound, "no such tab in the event scope: %s", s.tabID)
		}
		if s.observeTabs != nil {
			if err := s.observeTabs(s.ctx, s.tabs); err != nil {
				return err
			}
		}
		s.syncFeeds()
		return s.maybeReady()
	}
	if err := s.hubLiveAgain(); err != nil {
		return err
	}
	if b.GetWorkers() != nil {
		s.wakeDisconnectedFeeds()
	}
	for _, id := range slices.Sorted(maps.Keys(snapshotWorkspaces)) {
		title := snapshotWorkspaces[id]
		prevTitle, existed := s.workspaces[id]
		if !existed {
			s.workspaces[id] = title
			if err := s.emit(streamEvent{Kind: kindWorkspaceCreated, WorkspaceID: id, Title: title, Summary: "created", Reconciled: true}); err != nil {
				return err
			}
			continue
		}
		if b.GetWorkspaces() != nil && prevTitle != title {
			s.workspaces[id] = title
			if err := s.emit(streamEvent{Kind: kindWorkspaceRenamed, WorkspaceID: id, Title: title, Summary: fmt.Sprintf("to %q", title), Reconciled: true}); err != nil {
				return err
			}
		}
	}
	// If the stream tracks a single tab whose workspace disappeared during the
	// Hub gap, report workspace.deleted before applyProjection exits early with
	// a generic tab.closed.
	if s.tabID != "" {
		if tab, ok := s.tabs[s.tabID]; ok {
			if _, kept := snapshotWorkspaces[tab.WorkspaceID]; !kept {
				return s.workspaceDeleted(tab.WorkspaceID, true)
			}
		}
	}
	if err := s.applyProjection(true); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(s.workspaces)) {
		if _, kept := snapshotWorkspaces[id]; kept {
			continue
		}
		if err := s.workspaceDeleted(id, true); err != nil {
			return err
		}
	}
	return nil
}

// onDelta applies a live UserSyncDelta from the Hub, emitting workspace and
// tab transitions and waking disconnected Worker feeds when workers changed.
func (s *eventStream) onDelta(d *leapmuxv1.UserSyncDelta) error {
	if err := s.hubLiveAgain(); err != nil {
		return err
	}
	if d.GetWorkers() != nil {
		s.wakeDisconnectedFeeds()
	}
	var deletedWorkspaces []string
	if d.GetWorkspaces() != nil {
		nextWorkspaces := s.scopedWorkspaces(d.GetWorkspaces(), nil)
		for _, id := range slices.Sorted(maps.Keys(nextWorkspaces)) {
			title := nextWorkspaces[id]
			prevTitle, existed := s.workspaces[id]
			if !existed {
				s.workspaces[id] = title
				if err := s.emit(streamEvent{Kind: kindWorkspaceCreated, WorkspaceID: id, Title: title, Summary: fmt.Sprintf("%q", title)}); err != nil {
					return err
				}
				continue
			}
			if prevTitle != title {
				s.workspaces[id] = title
				if err := s.emit(streamEvent{Kind: kindWorkspaceRenamed, WorkspaceID: id, Title: title, Summary: fmt.Sprintf("to %q", title)}); err != nil {
					return err
				}
			}
		}
		for _, id := range slices.Sorted(maps.Keys(s.workspaces)) {
			if _, kept := nextWorkspaces[id]; !kept {
				deletedWorkspaces = append(deletedWorkspaces, id)
			}
		}
	}
	// If the stream tracks a single tab whose workspace is being deleted in
	// this delta, emit workspace.deleted + tab.closed ("its workspace was
	// deleted") before layout projection would exit early with a generic close.
	if s.tabID != "" && len(deletedWorkspaces) > 0 {
		if tab, ok := s.tabs[s.tabID]; ok && slices.Contains(deletedWorkspaces, tab.WorkspaceID) {
			return s.workspaceDeleted(tab.WorkspaceID, false)
		}
	}
	if d.GetLayout() != nil {
		s.layout = indexLayoutSnapshot(d.GetLayout())
		if err := s.applyProjection(false); err != nil {
			return err
		}
	}
	for _, id := range deletedWorkspaces {
		if err := s.workspaceDeleted(id, false); err != nil {
			return err
		}
	}
	return nil
}

// applyProjection takes the projection of the state, prints how its tabs
// differ from the ones that the stream held, and revises the feeds of each
// Worker. A feed that it stops may be the last one that stream.ready waits
// for.
func (s *eventStream) applyProjection(reconciled bool) error {
	next := s.project()
	leftScope := s.tabID != "" && len(s.tabs) != 0 && len(next) == 0
	events := s.tabEvents(s.tabs, next, reconciled)
	tabsChanged := len(events) > 0 || !maps.Equal(s.tabs, next)
	for id := range s.tabs {
		if _, kept := next[id]; !kept {
			s.forgetTab(id)
		}
	}
	var addedTabs []string
	for id, tab := range next {
		if _, held := s.tabs[id]; !held {
			addedTabs = append(addedTabs, id)
			if s.ready && tab.Type == leapmuxv1.TabType_TAB_TYPE_AGENT {
				track := s.agentTrack(id)
				track.announceStatus = true
				track.announceActivity = true
			}
		}
	}
	slices.Sort(addedTabs)
	s.tabs = next
	if s.observeTabs != nil && (tabsChanged || reconciled) {
		if err := s.observeTabs(s.ctx, next); err != nil {
			return err
		}
	}
	if tabsChanged {
		s.syncFeeds()
	}
	if err := s.emitAll(events); err != nil {
		return err
	}
	if err := s.announceCachedTabStates(addedTabs); err != nil {
		return err
	}
	if leftScope {
		return errStreamDone
	}
	return s.maybeReady()
}

// project lists the live tabs of the snapshot that are in scope.
func (s *eventStream) project() map[string]scopedTab {
	out := map[string]scopedTab{}
	if s.layout == nil {
		return out
	}
	for tabID, rec := range s.layout.Tabs {
		wsID := rec.GetWorkspaceId()
		if wsID == "" || !s.inScope(wsID) || (s.tabID != "" && tabID != s.tabID) {
			continue
		}
		out[tabID] = scopedTab{
			ID:          tabID,
			Type:        rec.GetTab().GetTabType(),
			WorkspaceID: wsID,
			WorkerID:    rec.GetWorkerId(),
		}
	}
	return out
}

// inScope reports whether the stream watches the workspace id.
func (s *eventStream) inScope(workspaceID string) bool {
	return s.workspace == "" || workspaceID == s.workspace
}

// tabEvents states how the tabs of next differ from the ones of prev, in the
// order of the tab ids.
func (s *eventStream) tabEvents(prev, next map[string]scopedTab, reconciled bool) []streamEvent {
	ids := make([]string, 0, len(prev)+len(next))
	seen := make(map[string]struct{}, len(prev)+len(next))
	for id := range prev {
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for id := range next {
		if _, ok := seen[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var out []streamEvent
	for _, id := range ids {
		oldTab, wasIn := prev[id]
		newTab, isIn := next[id]
		switch {
		case !wasIn && isIn:
			ev := tabStreamEvent(kindTabOpened, newTab)
			ev.Summary, ev.Reconciled = resolve.TabTypeWireName(newTab.Type)+" tab", reconciled
			out = append(out, ev)
		case wasIn && isIn:
			if oldTab.WorkspaceID != newTab.WorkspaceID {
				ev := tabStreamEvent(kindTabMoved, newTab)
				ev.FromWorkspaceID, ev.Reconciled = oldTab.WorkspaceID, reconciled
				ev.Summary = fmt.Sprintf("%s tab from workspace %s", resolve.TabTypeWireName(newTab.Type), cli.ShortID(oldTab.WorkspaceID))
				out = append(out, ev)
			}
		case wasIn && !isIn:
			if s.layout != nil {
				if live := s.layout.Tabs[id]; live != nil {
					if movedWS := live.GetWorkspaceId(); movedWS != "" && !s.inScope(movedWS) {
						ev := tabStreamEvent(kindTabMoved, oldTab)
						ev.WorkspaceID, ev.FromWorkspaceID, ev.Reconciled = "", oldTab.WorkspaceID, reconciled
						ev.Summary = resolve.TabTypeWireName(oldTab.Type) + " tab left the watched workspace"
						out = append(out, ev)
						continue
					}
				}
			}
			ev := tabStreamEvent(kindTabClosed, oldTab)
			ev.Summary, ev.Reconciled = resolve.TabTypeWireName(oldTab.Type)+" tab", reconciled
			out = append(out, ev)
		}
	}
	return out
}

// tabStreamEvent is an event of kind about tab.
func tabStreamEvent(kind string, tab scopedTab) streamEvent {
	return streamEvent{
		Kind:        kind,
		WorkspaceID: tab.WorkspaceID,
		TabID:       tab.ID,
		TabType:     resolve.TabTypeWireName(tab.Type),
		WorkerID:    tab.WorkerID,
	}
}

// forgetTab drops what the stream held for a tab that left the scope.
func (s *eventStream) forgetTab(id string) {
	delete(s.agents, id)
	delete(s.terminals, id)
	delete(s.tabStatuses, id)
	delete(s.tabTitles, id)
}

// workspaceDeleted reports the deletion and ends the stream if it removes
// the selected workspace or the tab that the stream follows.
func (s *eventStream) workspaceDeleted(id string, reconciled bool) error {
	if _, ok := s.workspaces[id]; !ok {
		return nil
	}
	delete(s.workspaces, id)
	if err := s.emit(streamEvent{Kind: kindWorkspaceDeleted, WorkspaceID: id, Summary: "deleted", Reconciled: reconciled}); err != nil {
		return err
	}
	if tab, selected := s.tabs[s.tabID]; selected && tab.WorkspaceID == id {
		ev := tabStreamEvent(kindTabClosed, tab)
		ev.Summary = "its workspace was deleted"
		ev.Reconciled = reconciled
		if err := s.emit(ev); err != nil {
			return err
		}
		return errStreamDone
	}
	if id == s.workspace {
		return errStreamDone
	}
	return nil
}
