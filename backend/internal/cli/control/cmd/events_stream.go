package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	// tabWorkspace is the workspace of tabID when resolved before bootstrap.
	tabWorkspace string
	// heartbeat is the interval of stream.heartbeat, or 0 for none.
	heartbeat time.Duration
	// timeout stops the stream cleanly after this long, or 0 for no limit.
	timeout time.Duration
	// snapshot exits cleanly right after stream.ready prints.
	snapshot bool
	// noReconnect stops instead of reconnecting when the Hub or a Worker
	// disconnects.
	noReconnect bool
	// readTitles reads the title of every workspace, from the Worker workerID when it is not
	// empty. A consumer that prints no event leaves it nil.
	readTitles func(ctx context.Context, workerID string) (streamTitles, error)
	// ownWorkerID is the Worker of the tab that runs the command. A process in a tab reads the
	// titles only from it. It is "" outside a tab.
	ownWorkerID string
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
// longer needs one. The titles of the workspaces come from one Worker, which can be a
// Worker without a tab. A selected kind of the Automations needs every online Worker.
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
	// workspaces holds each active workspace of the scope that the stream knows,
	// so deltas can emit workspace.created and workspace.deleted, and a new title
	// workspace.renamed.
	workspaces map[string]streamWorkspace
	// titles holds the titles that a Worker gave last.
	titles streamTitles
	// titleRetry reads the titles again after a failure.
	titleRetry *quartz.Timer
	// titleDelay is the pause before the next one of these reads.
	titleDelay time.Duration
	// titlelessWorkers holds each Worker whose last level says that it cannot give the titles now.
	titlelessWorkers map[string]bool
	// onlineWorkers lists the Workers that the Hub reported online last, and
	// knownWorkers all of them.
	onlineWorkers, knownWorkers []string
	// titleWorkerID is the Worker whose stream says that a title changed, or "".
	titleWorkerID string
	// refusedWorkers holds each Worker that refused its stream.
	refusedWorkers map[string]bool
	// archived holds each workspace of the scope that the sidebar items place in
	// the archived section. An archived workspace leaves the snapshot of the Hub,
	// and only its item tells it from a deleted one.
	archived map[string]bool
	// parkedTab is the tab that the stream follows, while its workspace is archived.
	parkedTab   scopedTab
	hub         sourceHealth
	feeds       map[string]*feedState
	agents      map[string]*agentTrack
	terminals   map[string]*terminalTrack
	tabStatuses map[string]tabStatusState
	tabTitles   map[string]string
	// ready reports that stream.ready printed.
	ready bool
}

// streamWorkspace is the last seen state of an active workspace.
type streamWorkspace struct {
	// title is "" while no Worker gave it.
	title string
	// announceTitle reports that the stream printed the workspace without a title, so its first
	// title prints as workspace.renamed. Any other title that arrives late is no rename.
	announceTitle bool
}

// streamTitles holds the titles that one Worker gave.
type streamTitles struct {
	byID map[string]string
	// position is AccountStoreLevel.workspace_position of these titles.
	position uint64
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
	// accountStore is the last level of the account store of this Worker.
	accountStore *leapmuxv1.AccountStoreLevel
	// automations holds the last level of each Automation of this Worker.
	automations map[string]*leapmuxv1.Automation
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
		workspaces:        map[string]streamWorkspace{},
		refusedWorkers:    map[string]bool{},
		archived:          map[string]bool{},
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
		case <-s.titleRetryDue():
			err = s.readTitlesAgain()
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

// scopedWorkspaces extracts the in-scope workspaces from a WorkspacesDelta,
// falling back to the layout snapshot's workspace keys when the delta is
// omitted.
func (s *eventStream) scopedWorkspaces(ws *leapmuxv1.WorkspacesDelta, layout *layoutSnapshot) map[string]streamWorkspace {
	out := map[string]streamWorkspace{}
	if ws != nil {
		for _, w := range ws.GetWorkspaces() {
			if id := w.GetId(); id != "" && s.inScope(id) {
				out[id] = s.workspaces[id]
			}
		}
		return out
	}
	if layout != nil {
		for id := range layout.Workspaces {
			if s.inScope(id) {
				out[id] = s.workspaces[id]
			}
		}
	}
	return out
}

// refreshTitles reads the titles again, from the Worker workerID when it is not empty. After a
// failure, the stream keeps the titles that it has. Another Worker can answer in place of the
// asked one, and its titles can be older than the ones that the stream holds.
func (s *eventStream) refreshTitles(workerID string) {
	if s.readTitles == nil || s.tabID != "" || s.printer == nil || !filterSelectsFamily(s.printer.filter, "workspace") {
		return // No event of this stream shows a title.
	}
	titles, err := s.readTitles(s.ctx, workerID)
	switch {
	case err != nil:
		slog.Debug("cannot read the workspace titles", "error", err)
	case titles.position >= s.titles.position:
		s.titles = titles
	}
}

const (
	firstTitleDelay    = time.Second
	longestTitleDelay  = 30 * time.Second
	titleRetryTimerTag = "event-title-retry"
)

// awaitTitles plans another read while the stream lacks the titles of a position. Otherwise a
// failed read would lose a rename until the next one.
func (s *eventStream) awaitTitles(position uint64) {
	if s.titleRetry != nil {
		s.titleRetry.Stop(titleRetryTimerTag)
		s.titleRetry = nil
	}
	if s.titles.position >= position {
		s.titleDelay = 0
		return
	}
	s.titleDelay = min(max(2*s.titleDelay, firstTitleDelay), longestTitleDelay)
	s.titleRetry = s.clock.NewTimer(s.titleDelay, titleRetryTimerTag)
}

// titleRetryDue returns the channel of the planned read, or nil without one.
func (s *eventStream) titleRetryDue() <-chan time.Time {
	if s.titleRetry == nil {
		return nil
	}
	return s.titleRetry.C
}

func (s *eventStream) readTitlesAgain() error {
	s.titleRetry = nil
	fs := s.feeds[s.titleWorkerID]
	if fs == nil || fs.accountStore == nil {
		return nil // The next level of a Worker reads the titles.
	}
	return s.onAccountStoreLevel(fs, true)
}

// applyTitles prints each title that differs from the one that the stream held.
func (s *eventStream) applyTitles(reconciled bool) error {
	for _, id := range slices.Sorted(maps.Keys(s.workspaces)) {
		held, title := s.workspaces[id], s.titles.byID[id]
		if title == "" || title == held.title {
			continue
		}
		s.workspaces[id] = streamWorkspace{title: title}
		if held.title == "" && !held.announceTitle {
			continue
		}
		if err := s.emit(streamEvent{Kind: kindWorkspaceRenamed, WorkspaceID: id, Title: title, Summary: fmt.Sprintf("to %q", title), Reconciled: reconciled}); err != nil {
			return err
		}
	}
	return nil
}

// titleSummary shows a workspace in the text of an event: its title, or its id without one.
func titleSummary(id, title string) string {
	if title == "" {
		return id
	}
	return fmt.Sprintf("%q", title)
}

// applySections takes the sidebar items of a frame. A deleted workspace has no item, so
// one that was archived and has none now is gone. The deletion prints here, because an
// archived workspace is in no snapshot.
func (s *eventStream) applySections(sections *leapmuxv1.SectionsDelta, present map[string]streamWorkspace, reconciled bool) error {
	if sections == nil {
		return nil
	}
	index := indexSections(&leapmuxv1.ListSectionsResponse{Sections: sections.GetSections(), Items: sections.GetItems()})
	for _, id := range slices.Sorted(maps.Keys(s.archived)) {
		if _, live := present[id]; live || index.sectionOf(id) != nil {
			continue
		}
		delete(s.archived, id)
		if err := s.emit(streamEvent{Kind: kindWorkspaceDeleted, WorkspaceID: id, Summary: "deleted", Reconciled: reconciled}); err != nil {
			return err
		}
		if s.tabID != "" && s.parkedTab.WorkspaceID == id {
			return s.followedTabDeleted(s.parkedTab, reconciled)
		}
		if id == s.workspace {
			return errStreamDone
		}
	}
	for _, item := range sections.GetItems() {
		id := item.GetWorkspaceId()
		if _, known := s.workspaces[id]; !known && s.inScope(id) && index.isArchived(id) {
			s.archived[id] = true
		}
	}
	return nil
}

// workspacesArrived prints each workspace of next that the stream did not hold.
func (s *eventStream) workspacesArrived(next map[string]streamWorkspace, reconciled bool) error {
	for _, id := range slices.Sorted(maps.Keys(next)) {
		if _, existed := s.workspaces[id]; existed {
			continue
		}
		title := s.titles.byID[id]
		s.workspaces[id] = streamWorkspace{title: title, announceTitle: title == ""}
		event := streamEvent{Kind: kindWorkspaceCreated, WorkspaceID: id, Title: title, Summary: titleSummary(id, title), Reconciled: reconciled}
		if s.archived[id] {
			event.Kind = kindWorkspaceUnarchived
		}
		if err := s.emit(event); err != nil {
			return err
		}
	}
	return nil
}

// arrivingNeedsTitles reports whether next has a workspace that the stream did not hold and
// whose title it does not know.
func (s *eventStream) arrivingNeedsTitles(next map[string]streamWorkspace) bool {
	for id := range next {
		if _, held := s.workspaces[id]; !held && s.titles.byID[id] == "" {
			return true
		}
	}
	return false
}

// workspacesLeft splits the workspaces that the stream holds and next does not. The items
// of sections tell an archived one from a deleted one.
func (s *eventStream) workspacesLeft(next map[string]streamWorkspace, sections *leapmuxv1.SectionsDelta) (archived, deleted []string) {
	index := indexSections(&leapmuxv1.ListSectionsResponse{Sections: sections.GetSections(), Items: sections.GetItems()})
	for _, id := range slices.Sorted(maps.Keys(s.workspaces)) {
		if _, kept := next[id]; kept {
			continue
		}
		if index.isArchived(id) {
			archived = append(archived, id)
		} else {
			deleted = append(deleted, id)
		}
	}
	return archived, deleted
}

// workspaceArchived reports an archive. The tabs of the workspace still exist, so they
// print no tab.closed, but their feeds stop.
func (s *eventStream) workspaceArchived(id string, reconciled bool) error {
	title := s.workspaces[id].title
	delete(s.workspaces, id)
	s.archived[id] = true
	return s.emit(streamEvent{Kind: kindWorkspaceArchived, WorkspaceID: id, Title: title, Summary: titleSummary(id, title), Reconciled: reconciled})
}

// onBootstrap takes the state of the scope. The first bootstrap is the start
// of the stream and prints nothing. A later one follows a reconnect, so the
// stream prints what changed during the gap.
func (s *eventStream) onBootstrap(b *leapmuxv1.UserSyncBootstrap) error {
	first := s.layout == nil
	s.layout = indexLayoutSnapshot(b.GetLayout())
	s.takeWorkers(b.GetWorkers())
	snapshotWorkspaces := s.scopedWorkspaces(b.GetWorkspaces(), s.layout)
	if first {
		s.hub = sourceHealth{live: true, everLive: true}
		if len(snapshotWorkspaces) > 0 {
			s.refreshTitles("")
		}
		s.workspaces = make(map[string]streamWorkspace, len(snapshotWorkspaces))
		for id := range snapshotWorkspaces {
			s.workspaces[id] = streamWorkspace{title: s.titles.byID[id]}
		}
		if err := s.applySections(b.GetSections(), snapshotWorkspaces, false); err != nil {
			return err
		}
		if _, active := snapshotWorkspaces[s.workspace]; s.workspace != "" && !active && !s.archived[s.workspace] {
			return cli.Newf(cli.CodeNotFound, "no such workspace: %s", s.workspace)
		}
		s.tabs = s.project()
		if s.tabID != "" && len(s.tabs) == 0 {
			if wsID := cmp.Or(s.workspace, s.tabWorkspace); wsID != "" && s.archived[wsID] {
				s.parkedTab = scopedTab{ID: s.tabID, WorkspaceID: wsID}
			} else {
				return cli.Newf(cli.CodeNotFound, "no such tab in the event scope: %s", s.tabID)
			}
		}
		if s.observeTabs != nil {
			if err := s.observeTabs(s.ctx, s.tabs); err != nil {
				return err
			}
		}
		if err := s.syncFeeds(); err != nil {
			return err
		}
		return s.maybeReady()
	}
	if err := s.hubLiveAgain(); err != nil {
		return err
	}
	if b.GetWorkers() != nil {
		s.wakeDisconnectedFeeds()
		if err := s.syncFeeds(); err != nil {
			return err
		}
	}
	return s.applyWorkspaces(snapshotWorkspaces, b.GetSections(), true, true)
}

// applyWorkspaces takes the workspaces of a frame and, when the frame carries one, its
// layout. It prints what changed since the last frame.
func (s *eventStream) applyWorkspaces(next map[string]streamWorkspace, sections *leapmuxv1.SectionsDelta, layoutChanged, reconciled bool) error {
	archived, deleted := s.workspacesLeft(next, sections)
	if s.arrivingNeedsTitles(next) || (len(archived) > 0 && s.titleWorkerID == "") {
		s.refreshTitles("")
		// Each title of an event below is then the present one.
		if err := s.applyTitles(reconciled); err != nil {
			return err
		}
	}
	if err := s.workspacesArrived(next, reconciled); err != nil {
		return err
	}
	for _, id := range archived {
		if err := s.workspaceArchived(id, reconciled); err != nil {
			return err
		}
	}
	// If the stream tracks a single tab whose workspace is gone, report
	// workspace.deleted and tab.closed ("its workspace was deleted") before the
	// projection would exit early with a generic close.
	if tab, ok := s.tabs[s.tabID]; ok && slices.Contains(deleted, tab.WorkspaceID) {
		return s.workspaceDeleted(tab.WorkspaceID, reconciled)
	}
	if layoutChanged {
		if err := s.applyProjection(reconciled); err != nil {
			return err
		}
	}
	for _, id := range deleted {
		if err := s.workspaceDeleted(id, reconciled); err != nil {
			return err
		}
	}
	if err := s.applySections(sections, next, reconciled); err != nil {
		return err
	}
	// The projection above still needed to know which workspaces were archived.
	for id := range next {
		delete(s.archived, id)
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
		s.takeWorkers(d.GetWorkers())
		s.wakeDisconnectedFeeds()
		if err := s.syncFeeds(); err != nil {
			return err
		}
	}
	var next map[string]streamWorkspace
	if d.GetWorkspaces() != nil {
		next = s.scopedWorkspaces(d.GetWorkspaces(), nil)
	} else {
		// A delta with only the layout can show an archive before the delta with the
		// workspaces does. Its items already say so.
		index := indexSections(&leapmuxv1.ListSectionsResponse{Sections: d.GetSections().GetSections(), Items: d.GetSections().GetItems()})
		next = maps.Clone(s.workspaces)
		maps.DeleteFunc(next, func(id string, _ streamWorkspace) bool { return index.isArchived(id) })
	}
	if d.GetLayout() != nil {
		s.layout = indexLayoutSnapshot(d.GetLayout())
	}
	return s.applyWorkspaces(next, d.GetSections(), d.GetLayout() != nil, false)
}

// applyProjection takes the projection of the state, prints how its tabs
// differ from the ones that the stream held, and revises the feeds of each
// Worker. A feed that it stops may be the last one that stream.ready waits
// for.
func (s *eventStream) applyProjection(reconciled bool) error {
	next := s.project()
	leftScope := false
	if held, followed := s.tabs[s.tabID]; followed && len(next) == 0 {
		if s.archived[held.WorkspaceID] {
			s.parkedTab = held
		} else {
			leftScope = true
		}
	}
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
		if err := s.syncFeeds(); err != nil {
			return err
		}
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
			if s.archived[newTab.WorkspaceID] {
				continue // The tab returns with its workspace, and it never closed.
			}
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
			if s.archived[oldTab.WorkspaceID] {
				continue // An archive keeps the tab.
			}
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
		return s.followedTabDeleted(tab, reconciled)
	}
	if id == s.workspace {
		return errStreamDone
	}
	return nil
}

// followedTabDeleted reports the close of the tab that the stream follows, whose workspace
// was deleted, and ends the stream.
func (s *eventStream) followedTabDeleted(tab scopedTab, reconciled bool) error {
	ev := tabStreamEvent(kindTabClosed, tab)
	ev.Summary = "its workspace was deleted"
	ev.Reconciled = reconciled
	if err := s.emit(ev); err != nil {
		return err
	}
	return errStreamDone
}
