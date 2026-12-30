package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// lineSink is an io.Writer that hands each line it receives to a channel, so
// a test reads what a running stream printed, line by line, as it prints.
type lineSink struct {
	mu      sync.Mutex
	partial bytes.Buffer
	lines   chan string
}

func newLineSink() *lineSink { return &lineSink{lines: make(chan string, 256)} }

func (w *lineSink) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial.Write(p)
	for {
		line, err := w.partial.ReadString('\n')
		if err != nil {
			// No newline yet: keep the rest for the next write.
			w.partial.Reset()
			w.partial.WriteString(line)
			return len(p), nil
		}
		w.lines <- line[:len(line)-1]
	}
}

// decodeEventLine decodes one {"data": …} line of the stream.
func decodeEventLine(t *testing.T, line string) streamEvent {
	t.Helper()
	var env struct {
		Data streamEvent `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(line), &env), "line: %s", line)
	return env.Data
}

// hubStep is one step of a fake hub session: an event, or the end of the
// session with err.
type hubStep struct {
	event *leapmuxv1.WatchUserEvent
	end   bool
	err   error
}

// fakeHubSession is one subscription that a fakeHub serves.
type fakeHubSession struct {
	steps chan hubStep
}

// send delivers evt on the session.
func (s *fakeHubSession) send(evt *leapmuxv1.WatchUserEvent) { s.steps <- hubStep{event: evt} }

// end ends the session with err, as a dropped connection does.
func (s *fakeHubSession) end(err error) { s.steps <- hubStep{end: true, err: err} }

// fakeHub is a hubSessionFunc that a test drives: each subscription
// announces itself on sessions and then serves the steps that the test
// sends.
type fakeHub struct {
	sessions chan *fakeHubSession
}

func newFakeHub() *fakeHub { return &fakeHub{sessions: make(chan *fakeHubSession, 8)} }

func (h *fakeHub) session(ctx context.Context, onEvent func(*leapmuxv1.WatchUserEvent) error) error {
	s := &fakeHubSession{steps: make(chan hubStep, 32)}
	h.sessions <- s
	for {
		select {
		case step := <-s.steps:
			if step.end {
				return step.err
			}
			if err := onEvent(step.event); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// fakeEventsPrivateTransport is a streamevents.PrivateTransport that records
// each opened WatchWorkerPrivateEvents stream and lets a test push frames or
// end the stream with an error.
type fakeEventsPrivateTransport struct {
	mu       sync.Mutex
	openErrs []error
	onEvent  func(*leapmuxv1.WorkerPrivateEvent)
	end      context.CancelFunc
	handle   *fakeEventsPrivateHandle
	// opened receives the opening request for each open that succeeded.
	opened chan *leapmuxv1.WatchWorkerPrivateEventsRequest
	// cancelled receives one value for each subscription that the caller
	// cancelled via PrivateStreamHandle.Cancel.
	cancelled chan struct{}
}

func newFakeEventsPrivateTransport() *fakeEventsPrivateTransport {
	return &fakeEventsPrivateTransport{
		opened:    make(chan *leapmuxv1.WatchWorkerPrivateEventsRequest, 16),
		cancelled: make(chan struct{}, 16),
	}
}

func (t *fakeEventsPrivateTransport) OpenWorkerPrivateEvents(
	ctx context.Context,
	req *leapmuxv1.WatchWorkerPrivateEventsRequest,
	onEvent func(*leapmuxv1.WorkerPrivateEvent),
) (streamevents.PrivateStreamHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.openErrs) > 0 {
		err := t.openErrs[0]
		t.openErrs = t.openErrs[1:]
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		<-streamCtx.Done()
		close(done)
	}()
	h := &fakeEventsPrivateHandle{transport: t, cancel: cancel, done: done}
	t.onEvent = onEvent
	t.end = cancel
	t.handle = h
	t.opened <- req
	return h, nil
}

type fakeEventsPrivateHandle struct {
	transport       *fakeEventsPrivateTransport
	mu              sync.Mutex
	endErr          error
	cancelledByFeed bool
	cancel          context.CancelFunc
	done            chan struct{}
}

func (h *fakeEventsPrivateHandle) Cancel() {
	h.mu.Lock()
	first := !h.cancelledByFeed
	h.cancelledByFeed = true
	h.mu.Unlock()
	h.cancel()
	if first && h.transport.cancelled != nil {
		select {
		case h.transport.cancelled <- struct{}{}:
		default:
		}
	}
}

func (h *fakeEventsPrivateHandle) Done() <-chan struct{} { return h.done }

func (h *fakeEventsPrivateHandle) EndErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.endErr
}

func (t *fakeEventsPrivateTransport) endStreamWithErr(err error) {
	t.mu.Lock()
	h := t.handle
	end := t.end
	t.mu.Unlock()
	h.mu.Lock()
	h.endErr = err
	h.mu.Unlock()
	end()
}

// push delivers evt on the newest WatchWorkerPrivateEvents subscription.
func (t *fakeEventsPrivateTransport) push(evt *leapmuxv1.WorkerPrivateEvent) {
	t.mu.Lock()
	onEvent := t.onEvent
	t.mu.Unlock()
	onEvent(evt)
}

// agentLevelRow is the row of an agent with its status and published activity.
func agentLevelRow(id string, status leapmuxv1.AgentStatus, activity leapmuxv1.AgentActivityState) *leapmuxv1.AgentInfo {
	return &leapmuxv1.AgentInfo{Id: id, Status: status, PublishedActivityState: activity}
}

// fakeWorkerSide is what the stream reads of one Worker in a test.
type fakeWorkerSide struct {
	priv *fakeEventsPrivateTransport
	// openErr, when set, fails every open of the transport.
	mu      sync.Mutex
	openErr error
}

// streamHarness runs an eventStream against a fake hub and fake Workers,
// with a mock clock, and captures what it prints.
type streamHarness struct {
	t      *testing.T
	ctx    context.Context
	cancel context.CancelFunc
	clock  *quartz.Mock
	hub    *fakeHub
	out    *lineSink
	errOut *lineSink
	done   chan error

	// titles are the workspace titles that every Worker gives.
	titles *fakeTitles

	mu      sync.Mutex
	workers map[string]*fakeWorkerSide
}

// streamHarnessOptions changes the stream that startStreamHarness runs.
type streamHarnessOptions struct {
	workspace   string
	tabID       string
	kinds       []string
	limit       int
	heartbeat   time.Duration
	noReconnect bool
	titles      map[string]string
	// beforeRun runs before the stream starts, to install traps on the
	// clock. A trap that it installs closes before the stream stops, so a
	// call that it holds cannot keep the stream from stopping.
	beforeRun func(clock *quartz.Mock)
}

// kindsWithoutTitles selects every kind but workspace.renamed, whose Worker keeps its stream for the
// titles also when it hosts no tab any more.
func kindsWithoutTitles() []string {
	return slices.DeleteFunc(eventKindNames(), func(kind string) bool { return kind == kindWorkspaceRenamed })
}

func startStreamHarness(t *testing.T, opts streamHarnessOptions) *streamHarness {
	t.Helper()
	filter, err := parseKindFilter(opts.kinds)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	h := &streamHarness{
		t:       t,
		ctx:     ctx,
		cancel:  cancel,
		clock:   testutil.NewQuartzMock(t),
		hub:     newFakeHub(),
		out:     newLineSink(),
		errOut:  newLineSink(),
		done:    make(chan error, 1),
		workers: map[string]*fakeWorkerSide{},
		titles:  newFakeTitles(opts.titles),
	}
	stopped := make(chan struct{})
	// Registered before beforeRun, so it runs after the cleanups of the
	// traps: t.Cleanup runs the last registered first.
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(30 * time.Second):
			t.Error("the stream did not stop with its context")
		}
	})
	if opts.beforeRun != nil {
		opts.beforeRun(h.clock)
	}
	cfg := eventStreamConfig{
		printer:      newEventPrinter(&cli.Printer{Out: h.out, Err: h.errOut, Format: cli.FormatJSON}, filter, opts.limit),
		clock:        h.clock,
		workspace:    opts.workspace,
		tabID:        opts.tabID,
		heartbeat:    opts.heartbeat,
		noReconnect:  opts.noReconnect,
		readTitles:   h.titles.readForStream,
		hubSession:   h.hub.session,
		workerSource: h.workerSource,
	}
	stream := newEventStream(cfg)
	go func() {
		h.done <- stream.run(ctx)
		close(stopped)
	}()
	return h
}

// trapNewTimer catches each timer that the code arms with tag. It leaves the
// stop of the timer alone: a woken watch stops its timer, and a trapped stop
// would hold it.
func trapNewTimer(t *testing.T, clock *quartz.Mock, tag string) *quartz.Trap {
	t.Helper()
	trap := clock.Trap().NewTimer(tag)
	t.Cleanup(trap.Close)
	return trap
}

// worker returns the fake of the Worker workerID, which the stream reads
// once it watches a tab there.
func (h *streamHarness) worker(workerID string) *fakeWorkerSide {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workers[workerID]
	if w == nil {
		w = &fakeWorkerSide{
			priv: newFakeEventsPrivateTransport(),
		}
		h.workers[workerID] = w
	}
	return w
}

func (h *streamHarness) workerSource(workerID string) workerFeedSource {
	w := h.worker(workerID)
	return workerFeedSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) {
			w.mu.Lock()
			err := w.openErr
			w.mu.Unlock()
			if err != nil {
				return nil, nil, err
			}
			return w.priv, func() {}, nil
		},
		clock: h.clock,
	}
}

// session waits for the next subscription to the hub.
func (h *streamHarness) session() *fakeHubSession {
	h.t.Helper()
	return receive(h.t, h.ctx, h.hub.sessions)
}

// next waits for the next event on stdout.
func (h *streamHarness) next() streamEvent {
	h.t.Helper()
	return decodeEventLine(h.t, receive(h.t, h.ctx, h.out.lines))
}

// nextNotice waits for the next line on stderr.
func (h *streamHarness) nextNotice() string {
	h.t.Helper()
	return receive(h.t, h.ctx, h.errOut.lines)
}

// requireQuiet fails when the stream printed a line that the test did not
// read. The stream prints from its own goroutine, so this checks once after
// the steps that would print it returned.
func (h *streamHarness) requireQuiet() {
	h.t.Helper()
	select {
	case line := <-h.out.lines:
		h.t.Fatalf("unexpected event: %s", line)
	case line := <-h.errOut.lines:
		h.t.Fatalf("unexpected notice: %s", line)
	default:
	}
}

// result waits for the stream to end, and returns its error.
func (h *streamHarness) result() error {
	h.t.Helper()
	return receive(h.t, h.ctx, h.done)
}

// --- Layout / UserSync builders ---

// rootOf is the id of the root tile of a test workspace.
func rootOf(workspaceID string) string { return "root-" + workspaceID }

// tabRecordOn is the record of a live tab on the root tile of workspaceID.
func tabRecordOn(tabType leapmuxv1.TabType, tabID, workspaceID, workerID string) *leapmuxv1.LayoutTabRecord {
	return &leapmuxv1.LayoutTabRecord{
		Tab:         &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID},
		WorkspaceId: workspaceID,
		TileId:      rootOf(workspaceID),
		WorkerId:    workerID,
	}
}

func agentTabRecord(tabID, workspaceID, workerID string) *leapmuxv1.LayoutTabRecord {
	return tabRecordOn(leapmuxv1.TabType_TAB_TYPE_AGENT, tabID, workspaceID, workerID)
}

func terminalTabRecord(tabID, workspaceID, workerID string) *leapmuxv1.LayoutTabRecord {
	return tabRecordOn(leapmuxv1.TabType_TAB_TYPE_TERMINAL, tabID, workspaceID, workerID)
}

func browserTabRecord(tabID, workspaceID, workerID string) *leapmuxv1.LayoutTabRecord {
	return tabRecordOn(leapmuxv1.TabType_TAB_TYPE_BROWSER, tabID, workspaceID, workerID)
}

func layoutSnapshotFor(workspaceIDs []string, tabs ...*leapmuxv1.LayoutTabRecord) *leapmuxv1.LayoutStateSnapshot {
	snap := &leapmuxv1.LayoutStateSnapshot{
		UserId: "u-1",
		Rev:    1,
	}
	for _, ws := range workspaceIDs {
		snap.Workspaces = append(snap.Workspaces, &leapmuxv1.WorkspaceLayoutSummary{
			WorkspaceId: ws,
			RootNodeId:  rootOf(ws),
		})
		snap.Nodes = append(snap.Nodes, &leapmuxv1.LayoutNodeRecord{
			NodeId:      rootOf(ws),
			WorkspaceId: ws,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
		})
	}
	snap.Tabs = append(snap.Tabs, tabs...)
	return snap
}

func workspacesDeltaFor(workspaces ...*leapmuxv1.Workspace) *leapmuxv1.WorkspacesDelta {
	return &leapmuxv1.WorkspacesDelta{Workspaces: workspaces}
}

// snapshotEvent is the initial UserSyncBootstrap frame of a hub session: the
// workspaces, each with a root leaf, and the tabs.
func snapshotEvent(workspaceIDs []string, tabs ...*leapmuxv1.LayoutTabRecord) *leapmuxv1.WatchUserEvent {
	wsRows := make([]*leapmuxv1.Workspace, 0, len(workspaceIDs))
	for _, ws := range workspaceIDs {
		wsRows = append(wsRows, &leapmuxv1.Workspace{Id: ws})
	}
	return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Bootstrap{
		Bootstrap: &leapmuxv1.UserSyncBootstrap{
			UserId:     "u-1",
			Rev:        1,
			Workspaces: workspacesDeltaFor(wsRows...),
			Layout:     layoutSnapshotFor(workspaceIDs, tabs...),
		},
	}}
}

// layoutDeltaEvent builds a UserSyncDelta carrying a new LayoutStateSnapshot.
func layoutDeltaEvent(workspaceIDs []string, tabs ...*leapmuxv1.LayoutTabRecord) *leapmuxv1.WatchUserEvent {
	return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
		Delta: &leapmuxv1.UserSyncDelta{
			Rev:    2,
			Layout: layoutSnapshotFor(workspaceIDs, tabs...),
		},
	}}
}

// workspacesDeltaEvent builds a UserSyncDelta carrying the authoritative
// workspace list (used to emit workspace.created, renamed, and deleted).
func workspacesDeltaEvent(workspaces ...*leapmuxv1.Workspace) *leapmuxv1.WatchUserEvent {
	return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
		Delta: &leapmuxv1.UserSyncDelta{
			Rev:        2,
			Workspaces: workspacesDeltaFor(workspaces...),
		},
	}}
}

// archiveSections places each workspace of active in the sidebar section of the active
// workspaces, and each one of archived in the archived section.
func archiveSections(active, archived []string) *leapmuxv1.SectionsDelta {
	delta := &leapmuxv1.SectionsDelta{Sections: []*leapmuxv1.Section{
		{Id: "sec-active", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS},
		{Id: "sec-archived", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED},
	}}
	for _, id := range active {
		delta.Items = append(delta.Items, &leapmuxv1.SectionItem{SectionId: "sec-active", WorkspaceId: id})
	}
	for _, id := range archived {
		delta.Items = append(delta.Items, &leapmuxv1.SectionItem{SectionId: "sec-archived", WorkspaceId: id})
	}
	return delta
}

// archiveSnapshotEvent is snapshotEvent with the sidebar sections. An archived workspace
// has an item, but no metadata and no layout.
func archiveSnapshotEvent(active, archived []string, tabs ...*leapmuxv1.LayoutTabRecord) *leapmuxv1.WatchUserEvent {
	event := snapshotEvent(active, tabs...)
	event.GetBootstrap().Sections = archiveSections(active, archived)
	return event
}

// archiveDeltaEvent is the one delta that the Hub sends after an archive, an unarchive, or
// a deletion.
func archiveDeltaEvent(active, archived []string, tabs ...*leapmuxv1.LayoutTabRecord) *leapmuxv1.WatchUserEvent {
	snapshot := archiveSnapshotEvent(active, archived, tabs...).GetBootstrap()
	return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: &leapmuxv1.UserSyncDelta{
		Rev: 2, Workspaces: snapshot.GetWorkspaces(), Layout: snapshot.GetLayout(), Sections: snapshot.GetSections(),
	}}}
}

func workersChangedEvent() *leapmuxv1.WatchUserEvent {
	return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
		Delta: &leapmuxv1.UserSyncDelta{
			Rev:     2,
			Workers: &leapmuxv1.WorkersDelta{},
		},
	}}
}

// --- Worker frames ---

func terminalFrame(terminalID string, event *leapmuxv1.TerminalEvent) *leapmuxv1.WatchEventsResponse {
	event.TerminalId = terminalID
	return &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_TerminalEvent{TerminalEvent: event}}
}

func privateStateEvent(u *leapmuxv1.WorkerStateUpdate) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: u},
	}
}

func privateCommandEvent(c *leapmuxv1.WorkerLiveCommand) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: c},
	}
}

func bootstrapCompleteEvent() *leapmuxv1.WorkerPrivateEvent {
	return privateStateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
			BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{},
		},
	})
}

func agentStateLevelUpdate(id string, status leapmuxv1.AgentStatus, activity leapmuxv1.AgentActivityState) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{
			AgentState: &leapmuxv1.AgentStateLevel{
				AgentId:                id,
				Status:                 status,
				PublishedActivityState: activity,
			},
		},
	}
}

func agentStateLevelEvent(level *leapmuxv1.AgentStateLevel) *leapmuxv1.WorkerPrivateEvent {
	return privateStateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: level},
	})
}

func agentTurnEndPrivateEvent(agentID string) *leapmuxv1.WorkerPrivateEvent {
	return privateCommandEvent(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{
			AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: agentID},
		},
	})
}

func terminalBellPrivateEvent(terminalID string) *leapmuxv1.WorkerPrivateEvent {
	return privateCommandEvent(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{
			TerminalSignal: &leapmuxv1.TerminalSignalEvent{
				TerminalId: terminalID,
				Signal:     &leapmuxv1.TerminalSignalEvent_Bell{Bell: &leapmuxv1.TerminalBell{}},
			},
		},
	})
}

func tabStatusPrivateEvent(tabID string, st *leapmuxv1.TabStatus) *leapmuxv1.WorkerPrivateEvent {
	return privateStateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabStatusChanged{
			TabStatusChanged: &leapmuxv1.TabStatusChanged{TabId: tabID, Status: st},
		},
	})
}

func tabPayloadTitleEvent(tabID, title string) *leapmuxv1.WorkerPrivateEvent {
	return privateStateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId: tabID,
				Payload: &leapmuxv1.TabPayload{
					Kind: &leapmuxv1.TabPayload_Browser{
						Browser: &leapmuxv1.BrowserTabPayload{Title: title},
					},
				},
			},
		},
	})
}

func userNotificationPrivateEvent(n *leapmuxv1.UserNotification) *leapmuxv1.WorkerPrivateEvent {
	return privateCommandEvent(&leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_UserNotification{UserNotification: n},
	})
}

func userNotificationClearedPrivateEvent(c *leapmuxv1.UserNotificationCleared) *leapmuxv1.WorkerPrivateEvent {
	return privateStateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_UserNotificationCleared{UserNotificationCleared: c},
	})
}

const (
	statusActive   = leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE
	statusStarting = leapmuxv1.AgentStatus_AGENT_STATUS_STARTING
)
