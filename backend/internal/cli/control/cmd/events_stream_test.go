package cmd

import (
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// bringLive delivers initial bootstrap state updates and BootstrapComplete on
// the newest WatchWorkerPrivateEvents stream of w.
func (h *streamHarness) bringLive(w *fakeWorkerSide, updates ...*leapmuxv1.WorkerStateUpdate) {
	h.t.Helper()
	for _, u := range updates {
		w.priv.push(privateStateEvent(u))
	}
	w.priv.push(bootstrapCompleteEvent())
}

func terminalStateLevelUpdate(id string) *leapmuxv1.WorkerStateUpdate {
	return &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TerminalState{
			TerminalState: &leapmuxv1.TerminalStateLevel{
				TerminalId: id,
				Status:     leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY,
			},
		},
	}
}

// requireReady reads stream.ready and returns its scope.
func (h *streamHarness) requireReady() *scopeCounts {
	h.t.Helper()
	ev := h.next()
	require.Equal(h.t, kindStreamReady, ev.Kind, "summary: %s", ev.Summary)
	require.NotNil(h.t, ev.Scope)
	return ev.Scope
}

// The stream watches each Worker that hosts a tab of the scope over one
// WatchWorkerPrivateEvents stream and prints the events of every Worker in one
// stream after stream.ready.
func TestEventStream_MergesTheEventsOfEveryWorker(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"), terminalTabRecord("tm-1", "ws-1", "worker-B")))
	a, b := h.worker("worker-A"), h.worker("worker-B")

	reqA := receive(t, h.ctx, a.priv.opened)
	assert.Empty(t, reqA.GetDomains())
	reqB := receive(t, h.ctx, b.priv.opened)
	assert.Empty(t, reqB.GetDomains())

	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireQuiet()
	h.bringLive(b, terminalStateLevelUpdate("tm-1"))
	assert.Equal(t, &scopeCounts{Workspaces: 1, Tabs: 2, Workers: 2, WorkersLive: 2, HubLive: true}, h.requireReady(),
		"stream.ready waits for every Worker, and the levels of the start print nothing")

	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	turnEnd := h.next()
	assert.Equal(t, kindAgentTurnEnd, turnEnd.Kind)
	assert.Equal(t, "ag-1", turnEnd.TabID)
	assert.Equal(t, "ws-1", turnEnd.WorkspaceID)
	assert.Equal(t, "worker-A", turnEnd.WorkerID)
	assert.False(t, turnEnd.Time.IsZero())

	b.priv.push(terminalBellPrivateEvent("tm-1"))
	bell := h.next()
	assert.Equal(t, kindTerminalBell, bell.Kind)
	assert.Equal(t, "tm-1", bell.TabID)
	assert.Equal(t, "worker-B", bell.WorkerID)

	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{AgentId: "ag-1", PublishedActivityState: idle}))
	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{AgentId: "ag-1", PublishedActivityState: working}))
	ev := h.next()
	assert.Equal(t, "working", ev.State, "the level of the start makes a repeated idle no news")
}

// A tab that opens joins the stream: on the open stream of its Worker when the
// stream watches the Worker already, on a new stream otherwise. The stream
// prints the state of a new agent, which no reader of the state saw.
func TestEventStream_ATabThatOpensJoinsTheStream(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"),
		agentTabRecord("ag-2", "ws-1", "worker-A"),
	))
	opened := h.next()
	assert.Equal(t, kindTabOpened, opened.Kind)
	assert.Equal(t, "ag-2", opened.TabID)
	assert.Equal(t, "agent", opened.TabType)
	assert.Equal(t, "worker-A", opened.WorkerID)
	assert.False(t, opened.Reconciled)

	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{
		AgentId:                "ag-2",
		Status:                 statusStarting,
		PublishedActivityState: working,
	}))
	status, activity := h.next(), h.next()
	assert.Equal(t, kindAgentStatus, status.Kind)
	assert.Equal(t, "starting", status.Status)
	assert.Equal(t, kindAgentActivity, activity.Kind)
	assert.Equal(t, "working", activity.State)
	assert.False(t, activity.Reconciled, "the state of a new agent is no gap")

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"),
		agentTabRecord("ag-2", "ws-1", "worker-A"),
		terminalTabRecord("tm-9", "ws-1", "worker-C"),
	))
	assert.Equal(t, "tm-9", h.next().TabID)
	c := h.worker("worker-C")
	receive(t, h.ctx, c.priv.opened)
	h.bringLive(c, terminalStateLevelUpdate("tm-9"))
	c.priv.push(terminalBellPrivateEvent("tm-9"))
	assert.Equal(t, kindTerminalBell, h.next().Kind, "the new stream delivers, and stream.ready does not print again")
}

// A tab that closes leaves the stream: an event of it prints nothing, and the
// stream of a Worker with no tab left stops.
func TestEventStream_ATabThatClosesLeavesTheStream(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"), agentTabRecord("ag-2", "ws-1", "worker-A"), terminalTabRecord("tm-1", "ws-1", "worker-B")))
	a, b := h.worker("worker-A"), h.worker("worker-B")
	receive(t, h.ctx, a.priv.opened)
	receive(t, h.ctx, b.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle), agentStateLevelUpdate("ag-2", statusActive, idle))
	h.bringLive(b, terminalStateLevelUpdate("tm-1"))
	h.requireReady()

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"),
		terminalTabRecord("tm-1", "ws-1", "worker-B"),
	))
	closed := h.next()
	assert.Equal(t, kindTabClosed, closed.Kind)
	assert.Equal(t, "ag-2", closed.TabID)
	assert.Equal(t, "ws-1", closed.WorkspaceID)

	a.priv.push(agentTurnEndPrivateEvent("ag-2"))
	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	assert.Equal(t, "ag-1", h.next().TabID, "an event of a closed tab prints nothing")

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"),
	))
	assert.Equal(t, "tm-1", h.next().TabID)
	receive(t, h.ctx, b.priv.cancelled)
	h.requireQuiet()
}

// A tab that moves between two watched workspaces prints tab.moved with
// both. Under --workspace, a tab that leaves for a workspace outside the
// scope prints tab.moved without the destination, which the hub does not
// send.
func TestEventStream_ATabThatMoves(t *testing.T) {
	t.Run("between two watched workspaces", func(t *testing.T) {
		h := startStreamHarness(t, streamHarnessOptions{})
		hub := h.session()
		hub.send(snapshotEvent([]string{"ws-1", "ws-2"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
		a := h.worker("worker-A")
		receive(t, h.ctx, a.priv.opened)
		h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
		assert.Equal(t, 2, h.requireReady().Workspaces)

		hub.send(layoutDeltaEvent([]string{"ws-1", "ws-2"}, agentTabRecord("ag-1", "ws-2", "worker-A")))
		moved := h.next()
		assert.Equal(t, kindTabMoved, moved.Kind)
		assert.Equal(t, "ws-1", moved.FromWorkspaceID)
		assert.Equal(t, "ws-2", moved.WorkspaceID)
		assert.Equal(t, "agent tab from workspace ws-1", moved.Summary)
		a.priv.push(agentTurnEndPrivateEvent("ag-1"))
		assert.Equal(t, "ws-2", h.next().WorkspaceID, "the tab stays in the stream, in its new workspace")
	})
	t.Run("out of the watched workspace", func(t *testing.T) {
		h := startStreamHarness(t, streamHarnessOptions{workspace: "ws-1", kinds: kindsWithoutTitles()})
		hub := h.session()
		hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
		a := h.worker("worker-A")
		receive(t, h.ctx, a.priv.opened)
		h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
		h.requireReady()

		hub.send(layoutDeltaEvent([]string{"ws-1", "ws-2"}, agentTabRecord("ag-1", "ws-2", "worker-A")))
		moved := h.next()
		assert.Equal(t, kindTabMoved, moved.Kind)
		assert.Equal(t, "ws-1", moved.FromWorkspaceID)
		assert.Empty(t, moved.WorkspaceID)
		assert.Equal(t, "agent tab left the watched workspace", moved.Summary)
		receive(t, h.ctx, a.priv.cancelled)
	})
}

// A Worker's stream that drops prints stream.unavailable, subscribes again
// after the backoff, and prints stream.gap with what it may have lost, then
// each change of state that it missed, marked reconciled.
func TestEventStream_AWorkerStreamThatDropsPrintsAGap(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, feedReconnectTimerTag)
	}})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A"), agentTabRecord("ag-2", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle), agentStateLevelUpdate("ag-2", statusActive, working))
	h.requireReady()
	dropped := h.clock.Now()

	a.priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "worker disconnected"))
	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	assert.Equal(t, "worker", down.Source)
	assert.Equal(t, "worker-A", down.WorkerID)
	assert.Equal(t, string(cli.CodeUnavailable), down.Code)
	assert.Equal(t, "worker disconnected", down.Message, "the reason that the transport reported")
	require.NotNil(t, down.Retrying)
	assert.True(t, *down.Retrying)

	wait := testutil.WaitForTimer(t, h.ctx, reconnect)
	assert.Equal(t, activityReconnectInitial, wait, "a stream that delivered reconnects after the shortest backoff")
	h.clock.Advance(wait).MustWait(h.ctx)

	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, waiting), agentStateLevelUpdate("ag-2", statusActive, working))

	gap := h.next()
	assert.Equal(t, kindStreamGap, gap.Kind)
	assert.Equal(t, "worker-A", gap.WorkerID)
	require.NotNil(t, gap.Since)
	assert.True(t, gap.Since.Equal(dropped), "since: %s, dropped: %s", gap.Since, dropped)
	assert.Equal(t, lostKinds(sourceWorker, false), gap.Lost)
	assert.Equal(t, []string{"ag-1", "ag-2"}, gap.TabIDs)
	assert.Contains(t, gap.Summary, "after a gap of 250ms")

	reconciled := h.next()
	assert.Equal(t, kindAgentActivity, reconciled.Kind)
	assert.Equal(t, "ag-1", reconciled.TabID)
	assert.Equal(t, "waiting_for_user", reconciled.State)
	assert.True(t, reconciled.Reconciled)

	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{AgentId: "ag-2", PublishedActivityState: idle}))
	live := h.next()
	assert.Equal(t, "ag-2", live.TabID, "ag-2 did not change during the gap, so nothing reconciled it")
	assert.False(t, live.Reconciled)
}

// A Worker stream that ends without a reason reports errWatchEnded, reconnects,
// emits stream.gap, and resumes delivering live updates.
func TestEventStream_AStreamThatEndsWithoutErrorReportsEndedAndRecovers(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, feedReconnectTimerTag)
	}})
	h.session().send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()

	a.priv.endStreamWithErr(nil)
	assert.Equal(t, "the Worker ended the watch", h.next().Message, "a stream that ended without a reason")
	h.clock.Advance(testutil.WaitForTimer(t, h.ctx, reconnect)).MustWait(h.ctx)
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))

	gap := h.next()
	assert.Equal(t, kindStreamGap, gap.Kind)
	assert.Equal(t, lostKinds(sourceWorker, false), gap.Lost)
	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{AgentId: "ag-1", PublishedActivityState: working}))
	assert.Equal(t, "working", h.next().State, "the watch delivers again")
}

// The hub's stream that drops prints stream.unavailable, subscribes again,
// and compares the new snapshot with the state that it held: stream.gap,
// then each workspace and tab that changed during the gap, reconciled.
func TestEventStream_TheHubStreamThatDropsPrintsAGap(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, hubReconnectTimerTag)
	}})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1", "ws-2"},
		agentTabRecord("ag-1", "ws-1", "worker-A"), agentTabRecord("ag-2", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle), agentStateLevelUpdate("ag-2", statusActive, idle))
	h.requireReady()

	hub.end(errors.New("connection reset by peer"))
	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	assert.Equal(t, "hub", down.Source)
	assert.Contains(t, down.Message, "connection reset by peer")
	h.clock.Advance(testutil.WaitForTimer(t, h.ctx, reconnect)).MustWait(h.ctx)

	again := h.session()
	again.send(snapshotEvent([]string{"ws-1", "ws-3"},
		agentTabRecord("ag-1", "ws-1", "worker-A"), agentTabRecord("ag-3", "ws-3", "worker-A")))
	gap := h.next()
	assert.Equal(t, kindStreamGap, gap.Kind)
	assert.Equal(t, "hub", gap.Source)
	assert.Empty(t, gap.Lost)
	assert.Empty(t, gap.TabIDs)

	var got []string
	for range 4 {
		ev := h.next()
		assert.True(t, ev.Reconciled, "%s happened during the gap", ev.Kind)
		got = append(got, ev.Kind+" "+ev.WorkspaceID+" "+ev.TabID)
	}
	assert.Equal(t, []string{
		"workspace.created ws-3 ",
		"tab.closed ws-1 ag-2",
		"tab.opened ws-3 ag-3",
		"workspace.deleted ws-2 ",
	}, got, "a workspace opens before its tabs, and closes after them")

	a.priv.push(agentStateLevelEvent(&leapmuxv1.AgentStateLevel{
		AgentId:                "ag-3",
		Status:                 statusActive,
		PublishedActivityState: waiting,
	}))
	status, activity := h.next(), h.next()
	assert.Equal(t, []string{"ag-3", "ag-3"}, []string{status.TabID, activity.TabID})
	assert.Equal(t, "waiting_for_user", activity.State, "a tab that joined during the gap prints its state too")
}

// An outage that lasts several sessions of the hub prints one
// stream.unavailable, and its stream.gap counts from the first drop.
func TestEventStream_AHubOutageOfSeveralSessionsPrintsOneUnavailable(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, hubReconnectTimerTag)
	}})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}))
	h.requireReady()
	dropped := h.clock.Now()

	hub.end(errors.New("connection reset by peer"))
	assert.Equal(t, kindStreamUnavailable, h.next().Kind)
	first := testutil.WaitForTimer(t, h.ctx, reconnect)
	h.clock.Advance(first).MustWait(h.ctx)
	h.session().end(errors.New("dial: connection refused"))
	second := testutil.WaitForTimer(t, h.ctx, reconnect)
	h.clock.Advance(second).MustWait(h.ctx)
	h.session().send(snapshotEvent([]string{"ws-1"}))

	gap := h.next()
	require.Equal(t, kindStreamGap, gap.Kind, "a session that fails during the outage prints nothing")
	require.NotNil(t, gap.Since)
	assert.True(t, gap.Since.Equal(dropped), "since: %s, dropped: %s", gap.Since, dropped)
	assert.Contains(t, gap.Summary, "after a gap of "+(first+second).String())
}

// An outage that lasts several sessions of a Worker's watch prints one
// stream.unavailable, and its stream.gap counts from the first drop.
func TestEventStream_AWorkerOutageOfSeveralSessionsPrintsOneUnavailable(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, feedReconnectTimerTag)
	}})
	h.session().send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	h.requireReady()
	dropped := h.clock.Now()

	a.priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "worker disconnected"))
	assert.Equal(t, kindStreamUnavailable, h.next().Kind)
	a.mu.Lock()
	a.openErr = errors.New("dial unix: connection refused")
	a.mu.Unlock()
	first := testutil.WaitForTimer(t, h.ctx, reconnect)
	h.clock.Advance(first).MustWait(h.ctx)
	second := testutil.WaitForTimer(t, h.ctx, reconnect)
	a.mu.Lock()
	a.openErr = nil
	a.mu.Unlock()
	h.clock.Advance(second).MustWait(h.ctx)
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))

	gap := h.next()
	require.Equal(t, kindStreamGap, gap.Kind, "a session that fails during the outage prints nothing")
	require.NotNil(t, gap.Since)
	assert.True(t, gap.Since.Equal(dropped), "since: %s, dropped: %s", gap.Since, dropped)
	assert.Contains(t, gap.Summary, "after a gap of "+(first+second).String())
}

// A Worker that refuses the watch for good is an event: the stream goes on
// with the other Workers, and stream.ready says that one cannot deliver.
func TestEventStream_AWorkerThatRefusesIsAnEventNotTheEnd(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	b := h.worker("worker-B")
	b.openErr = connect.NewError(connect.CodePermissionDenied, "the credential may not use worker-B")
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A"), agentTabRecord("ag-2", "ws-1", "worker-B")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))

	refused := h.next()
	assert.Equal(t, kindStreamUnavailable, refused.Kind)
	assert.Equal(t, "worker-B", refused.WorkerID)
	assert.Equal(t, string(cli.CodePermissionDenied), refused.Code)
	require.NotNil(t, refused.Retrying)
	assert.False(t, *refused.Retrying)
	assert.Contains(t, refused.Summary, "the stream does not try again")
	ready := h.next()
	assert.Equal(t, kindStreamReady, ready.Kind)
	assert.Equal(t, 1, ready.Scope.WorkersLive)
	assert.Contains(t, ready.Summary, "1 of them cannot deliver now")

	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	assert.Equal(t, kindAgentTurnEnd, h.next().Kind)
	hub.send(workersChangedEvent())
	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord("ag-1", "ws-1", "worker-A"),
		agentTabRecord("ag-2", "ws-1", "worker-B"),
		agentTabRecord("ag-3", "ws-1", "worker-A"),
	))
	assert.Equal(t, "ag-3", h.next().TabID, "a refused Worker is not woken, and the stream goes on")
}

// A Worker that is offline when the stream starts is an event, and the
// stream watches it once the hub says that a Worker came online.
func TestEventStream_AWorkerThatIsOfflineIsWatchedOnceItComesOnline(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, feedReconnectTimerTag)
	}})
	b := h.worker("worker-B")
	b.openErr = errors.New("dial unix: connection refused")
	started := h.clock.Now()
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-B")))

	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	require.NotNil(t, down.Retrying)
	assert.True(t, *down.Retrying)
	assert.Equal(t, 0, h.requireReady().WorkersLive)
	testutil.WaitForTimer(t, h.ctx, reconnect)

	b.mu.Lock()
	b.openErr = nil
	b.mu.Unlock()
	hub.send(workersChangedEvent())
	receive(t, h.ctx, b.priv.opened)
	h.bringLive(b, terminalStateLevelUpdate("tm-1"))
	gap := h.next()
	assert.Equal(t, kindStreamGap, gap.Kind)
	require.NotNil(t, gap.Since)
	assert.True(t, gap.Since.Equal(started), "a Worker that never delivered lost everything since the stream watched it")
	assert.Equal(t, []string{"tm-1"}, gap.TabIDs)
}

// A Worker that does not complete bootstrap is reported unavailable, so
// stream.ready does not wait for ever. A late BootstrapComplete is a gap.
func TestEventStream_ABootstrapThatDoesNotArriveIsAnEvent(t *testing.T) {
	var bootTimer *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		bootTimer = trapNewTimer(t, clock, feedBootstrapTimerTag)
	}})
	h.session().send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	assert.Equal(t, watchBootstrapTimeout, testutil.WaitForTimer(t, h.ctx, bootTimer))
	receive(t, h.ctx, a.priv.opened)
	h.requireQuiet()
	h.clock.Advance(watchBootstrapTimeout).MustWait(h.ctx)

	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	assert.Contains(t, down.Message, "did not complete bootstrap")
	h.requireReady()

	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	assert.Equal(t, kindStreamGap, h.next().Kind)
	a.priv.push(terminalBellPrivateEvent("tm-1"))
	assert.Equal(t, kindTerminalBell, h.next().Kind)
}

// The first failure of the hub ends the stream with its code, so a command
// that cannot reach the hub fails at once.
func TestEventStream_TheFirstHubFailureEndsTheStream(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	h.session().end(connect.NewError(connect.CodeUnauthenticated, "the token expired"))
	err := h.result()
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotLoggedIn, cli.FromError(err).Code)
	h.requireQuiet()
}

// --workspace ends the stream when its workspace is deleted, after the
// events of its tabs.
func TestEventStream_EndsWhenTheWatchedWorkspaceIsDeleted(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{workspace: "ws-1"})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()

	hub.send(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
		Delta: &leapmuxv1.UserSyncDelta{
			Rev:        2,
			Workspaces: workspacesDeltaFor(),
			Layout:     layoutSnapshotFor(nil),
		},
	}})
	assert.Equal(t, kindTabClosed, h.next().Kind)
	assert.Equal(t, kindWorkspaceDeleted, h.next().Kind)
	require.NoError(t, h.result(), "nothing can happen in a deleted workspace, so the stream ends cleanly")
}

// --workspace refuses a workspace that the first snapshot does not hold.
func TestEventStream_RefusesAWatchedWorkspaceThatTheHubDoesNotHold(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{workspace: "ws-9"})
	h.session().send(snapshotEvent([]string{"ws-1"}))
	err := h.result()
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)
	assert.Contains(t, err.Error(), "ws-9")
}

// --limit ends the stream after the events that it allows on stdout.
func TestEventStream_EndsAfterTheLimit(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"agent.turn_end"}, limit: 2})
	h.session().send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	assert.Contains(t, h.nextNotice(), " stream.ready ", "stream.ready goes to stderr, so it does not count")

	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	assert.Equal(t, kindAgentTurnEnd, h.next().Kind)
	assert.Equal(t, kindAgentTurnEnd, h.next().Kind)
	require.NoError(t, h.result())
	h.requireQuiet()
}

// --kind selects what prints on stdout. A stream event that it does not
// select prints its text line on stderr, so a filter never hides a gap.
func TestEventStream_AFilterSendsTheStreamEventsThatItDropsToStderr(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"terminal.bell"}})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A"), terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	req := receive(t, h.ctx, a.priv.opened)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS}, req.GetDomains(),
		"terminal-only filter requests only the terminals domain")
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	notice := h.nextNotice()
	assert.Contains(t, notice, " stream.ready watching 1 workspace and 2 tabs on 1 worker")

	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	a.priv.push(terminalBellPrivateEvent("tm-1"))
	assert.Equal(t, kindTerminalBell, h.next().Kind, "an agent event that --kind does not select prints nothing")
	hub.end(errors.New("connection reset by peer"))
	assert.Contains(t, h.nextNotice(), " stream.unavailable source=hub ")
	h.requireQuiet()
}

// --heartbeat prints stream.heartbeat at its interval, whatever --kind
// selects, and --limit does not count it.
func TestEventStream_PrintsAHeartbeat(t *testing.T) {
	var ticker *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"agent"}, limit: 1, heartbeat: 30 * time.Second, beforeRun: func(clock *quartz.Mock) {
		ticker = clock.Trap().NewTicker(eventHeartbeatTimerTag)
		t.Cleanup(ticker.Close)
	}})
	assert.Equal(t, 30*time.Second, testutil.WaitForTimer(t, h.ctx, ticker))
	h.session().send(snapshotEvent([]string{"ws-1"}))
	assert.Contains(t, h.nextNotice(), "stream.ready")

	for range 2 {
		h.clock.Advance(30 * time.Second).MustWait(h.ctx)
		beat := h.next()
		assert.Equal(t, kindStreamHeartbeat, beat.Kind)
		assert.Equal(t, &scopeCounts{Workspaces: 1, HubLive: true}, beat.Scope)
		assert.Equal(t, "the Hub delivers; 0 of 0 workers deliver", beat.Summary)
	}
	select {
	case err := <-h.done:
		t.Fatalf("a heartbeat counted toward --limit: %v", err)
	default:
	}
}

// Ctrl-C ends the stream without a failure, and the stream cancels every
// watch that it opened.
func TestEventStream_StopsWithItsContext(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	h.session().send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	h.requireReady()

	h.cancel()
	select {
	case err := <-h.done:
		require.NoError(t, err)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the stream did not end with its context")
	}
	receive(t, testutil.DeadlineContext(t), a.priv.cancelled)
}

// The text form prints one line per event, as TextLine states it.
func TestEventStream_TheTextFormPrintsOneLinePerEvent(t *testing.T) {
	d := newDirectStream(t)
	d.cliPrinter.Format = cli.FormatText
	d.liveCommand(t, &leapmuxv1.WorkerLiveCommand{
		Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: directAgent}},
	})
	line := strings.TrimSuffix(d.out.String(), "\n")
	assert.NotContains(t, line, "\n")
	fields := strings.Fields(line)
	require.GreaterOrEqual(t, len(fields), 5)
	assert.Equal(t, []string{"agent.turn_end", "workspace=ws-1", "tab=ag-1", "worker=worker-A"}, fields[1:5])
	assert.True(t, strings.HasSuffix(line, " the turn ended"))
}

// stream.ready waits for each Worker that hosts a tab of the scope. A watch
// that stops before it settled, because its last tab left, no longer holds
// stream.ready back.
func TestEventStream_AWatchThatStopsBeforeItSettledDoesNotHoldReadyBack(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A"), terminalTabRecord("tm-2", "ws-1", "worker-B")))
	a, b := h.worker("worker-A"), h.worker("worker-B")
	receive(t, h.ctx, a.priv.opened)
	receive(t, h.ctx, b.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	// An event prints before stream.ready too. The watch sends BootstrapComplete
	// before this bell, so the stream settled worker-A when the bell prints.
	a.priv.push(terminalBellPrivateEvent("tm-1"))
	assert.Equal(t, kindTerminalBell, h.next().Kind)
	h.requireQuiet()

	hub.send(layoutDeltaEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	assert.Equal(t, kindTabClosed, h.next().Kind)
	receive(t, h.ctx, b.priv.cancelled)
	scope := h.requireReady()
	assert.Equal(t, 1, scope.Workers)
	assert.Equal(t, 1, scope.WorkersLive)
}

func TestEventStream_HeartbeatDoesNotPrintBeforeReady(t *testing.T) {
	var ticker *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{heartbeat: 30 * time.Second, beforeRun: func(clock *quartz.Mock) {
		ticker = clock.Trap().NewTicker(eventHeartbeatTimerTag)
		t.Cleanup(ticker.Close)
	}})
	assert.Equal(t, 30*time.Second, testutil.WaitForTimer(t, h.ctx, ticker))
	// Advance before snapshot/stream.ready: must not emit stream.heartbeat.
	h.clock.Advance(30 * time.Second).MustWait(h.ctx)
	h.session().send(snapshotEvent([]string{"ws-1"}))
	ready := h.requireReady()
	assert.Equal(t, 1, ready.Workspaces)

	h.clock.Advance(30 * time.Second).MustWait(h.ctx)
	assert.Equal(t, kindStreamHeartbeat, h.next().Kind)
}

func TestEventStream_NoReconnectReportsRetryingFalseOnWorkerDisconnect(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{noReconnect: true})
	h.session().send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	h.requireReady()

	a.priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "worker stopped"))
	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	assert.Equal(t, "worker-A", down.WorkerID)
	require.NotNil(t, down.Retrying)
	assert.False(t, *down.Retrying)
}

func TestEventStream_EarlyLiveAgentEventDoesNotSuppressOtherFieldInAgentLevel(t *testing.T) {
	t.Run("early activity does not suppress initial status", func(t *testing.T) {
		d := newDirectStream(t)
		d.tabs["ag-2"] = scopedTab{ID: "ag-2", Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkspaceID: "ws-1", WorkerID: "worker-A"}
		track := d.agentTrack("ag-2")
		track.announceStatus = true
		track.announceActivity = true

		d.agentState(t, &leapmuxv1.AgentStateLevel{AgentId: "ag-2", PublishedActivityState: working})
		require.NoError(t, d.onAgentStateLevel(d.feeds["worker-A"], &leapmuxv1.AgentStateLevel{
			AgentId:                "ag-2",
			Status:                 statusActive,
			PublishedActivityState: idle,
		}, true, false))

		got := d.events(t)
		require.Equal(t, []string{kindAgentActivity, kindAgentStatus}, kindsOf(got))
		assert.Equal(t, "working", got[0].State)
		assert.Equal(t, "active", got[1].Status)
	})

	t.Run("early status does not suppress initial activity", func(t *testing.T) {
		d := newDirectStream(t)
		d.tabs["ag-2"] = scopedTab{ID: "ag-2", Type: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkspaceID: "ws-1", WorkerID: "worker-A"}
		track := d.agentTrack("ag-2")
		track.announceStatus = true
		track.announceActivity = true

		d.agentState(t, &leapmuxv1.AgentStateLevel{AgentId: "ag-2", Status: statusStarting})
		require.NoError(t, d.onAgentStateLevel(d.feeds["worker-A"], &leapmuxv1.AgentStateLevel{
			AgentId:                "ag-2",
			Status:                 statusActive,
			PublishedActivityState: working,
		}, true, false))

		got := d.events(t)
		require.Equal(t, []string{kindAgentStatus, kindAgentActivity}, kindsOf(got))
		assert.Equal(t, "starting", got[0].Status)
		assert.Equal(t, "working", got[1].State)
	})
}

func TestEventStream_KindFilterSkipsUnneededWorkerFeeds(t *testing.T) {
	t.Run("workspace-only opens the feed of one worker for the titles", func(t *testing.T) {
		h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"workspace"}})
		h.session().send(snapshotEvent([]string{"ws-1"},
			agentTabRecord("ag-1", "ws-1", "worker-A"),
			terminalTabRecord("tm-1", "ws-1", "worker-B"),
		))
		a := h.worker("worker-A")
		req := receive(t, h.ctx, a.priv.opened)
		assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ACCOUNT_STORE}, req.GetDomains())
		h.bringLive(a)
		assert.Contains(t, h.nextNotice(), " stream.ready watching 1 workspace and 2 tabs on 1 worker")
		select {
		case <-h.worker("worker-B").priv.opened:
			t.Fatal("one worker has every title, so worker-B needs no stream")
		default:
		}
	})

	t.Run("agent-only skips terminal-only worker and scopes domains", func(t *testing.T) {
		h := startStreamHarness(t, streamHarnessOptions{kinds: []string{"agent"}})
		h.session().send(snapshotEvent([]string{"ws-1"},
			agentTabRecord("ag-1", "ws-1", "worker-A"),
			terminalTabRecord("tm-1", "ws-1", "worker-B"),
		))
		a := h.worker("worker-A")
		req := receive(t, h.ctx, a.priv.opened)
		assert.Equal(t, []leapmuxv1.WorkerStateDomain{
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
			leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
		}, req.GetDomains())
		h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
		assert.Contains(t, h.nextNotice(), " stream.ready ")
		select {
		case <-h.worker("worker-B").priv.opened:
			t.Fatal("agent-only filter opened a stream on a terminal-only worker")
		default:
		}
	})
}

func TestEventStream_SingleFeedOnNonAgentWorkerAndOutageRecovery(t *testing.T) {
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{
		beforeRun: func(clock *quartz.Mock) {
			reconnect = trapNewTimer(t, clock, feedReconnectTimerTag)
		},
	})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, browserTabRecord("br-1", "ws-1", "worker-F")))
	f := h.worker("worker-F")
	receive(t, h.ctx, f.priv.opened)
	h.bringLive(f, &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId: "br-1",
				Payload: &leapmuxv1.TabPayload{
					Kind: &leapmuxv1.TabPayload_Browser{
						Browser: &leapmuxv1.BrowserTabPayload{Title: "Initial"},
					},
				},
			},
		},
	})
	scope := h.requireReady()
	assert.Equal(t, &scopeCounts{Workspaces: 1, Tabs: 1, Workers: 1, WorkersLive: 1, HubLive: true}, scope)

	f.priv.push(tabPayloadTitleEvent("br-1", "README.md"))
	renamed := h.next()
	assert.Equal(t, kindTabRenamed, renamed.Kind)
	assert.Equal(t, "br-1", renamed.TabID)
	assert.Equal(t, "README.md", renamed.Title)

	// Stream outage emits stream.unavailable, backs off, wakes on
	// WorkersChanged, and emits stream.gap on recovery.
	f.priv.endStreamWithErr(connect.NewError(connect.CodeUnavailable, "private stream lost"))
	down := h.next()
	assert.Equal(t, kindStreamUnavailable, down.Kind)
	assert.Equal(t, "worker-F", down.WorkerID)
	require.NotNil(t, down.Retrying)
	assert.True(t, *down.Retrying)

	testutil.WaitForTimer(t, h.ctx, reconnect)
	hub.send(workersChangedEvent())
	receive(t, h.ctx, f.priv.opened)
	h.bringLive(f)
	gap := h.next()
	assert.Equal(t, kindStreamGap, gap.Kind)
	assert.Equal(t, "worker-F", gap.WorkerID)
	assert.Equal(t, lostKinds(sourceWorker, false), gap.Lost)
	assert.Equal(t, []string{"br-1"}, gap.TabIDs)

	f.priv.push(tabPayloadTitleEvent("br-1", "CHANGELOG.md"))
	assert.Equal(t, "CHANGELOG.md", h.next().Title)
}

// A version switch keeps the tab and changes its title, so it renames the tab.
func TestEventStream_ArtifactVersionSwitchRenamesTheTab(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, tabRecordOn(leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-1", "ws-1", "worker-F")))
	f := h.worker("worker-F")
	receive(t, h.ctx, f.priv.opened)
	version := func(details *leapmuxv1.ArtifactTabDetails) *leapmuxv1.WorkerStateUpdate {
		return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId:           "art-1",
				Payload:         &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: &leapmuxv1.ArtifactAddress{}}},
				ArtifactDetails: details,
			},
		}}
	}
	h.bringLive(f, version(&leapmuxv1.ArtifactTabDetails{Title: "Draft", Ordinal: 1}))
	h.requireReady()

	// A payload whose details the Worker could not read says nothing about the
	// title.
	f.priv.push(privateStateEvent(version(nil)))
	f.priv.push(privateStateEvent(version(&leapmuxv1.ArtifactTabDetails{Title: "Final", Ordinal: 2})))
	renamed := h.next()
	assert.Equal(t, kindTabRenamed, renamed.Kind)
	assert.Equal(t, "art-1", renamed.TabID)
	assert.Equal(t, "Final", renamed.Title)
	h.requireQuiet()
}

// The title of a group tab comes from the details of the group.
func TestEventStream_ArtifactGroupRevisionRenamesTheTab(t *testing.T) {
	t.Parallel()
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, tabRecordOn(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, "group-1", "ws-1", "worker-F")))
	f := h.worker("worker-F")
	receive(t, h.ctx, f.priv.opened)
	titled := func(title string) *leapmuxv1.WorkerStateUpdate {
		return &leapmuxv1.WorkerStateUpdate{Update: &leapmuxv1.WorkerStateUpdate_TabPayloadRegistered{
			TabPayloadRegistered: &leapmuxv1.TabPayloadRegistered{
				TabId:                "group-1",
				Payload:              &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactGroup{ArtifactGroup: &leapmuxv1.ArtifactGroupAddress{}}},
				ArtifactGroupDetails: &leapmuxv1.ArtifactGroupTabDetails{Title: title},
			},
		}}
	}
	h.bringLive(f, titled("Draft results"))
	h.requireReady()

	f.priv.push(privateStateEvent(titled("Final results")))
	renamed := h.next()
	assert.Equal(t, kindTabRenamed, renamed.Kind)
	assert.Equal(t, "Final results", renamed.Title)
	h.requireQuiet()
}

func TestEventStream_LayoutOnlyDeltaSkipsTabEmission(t *testing.T) {
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, terminalStateLevelUpdate("tm-1"))
	h.requireReady()

	snap := layoutSnapshotFor([]string{"ws-1"}, terminalTabRecord("tm-1", "ws-1", "worker-A"))
	snap.Nodes[0].Ratios = []float64{0.4, 0.6}
	hub.send(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
		Delta: &leapmuxv1.UserSyncDelta{Rev: 2, Layout: snap},
	}})
	a.priv.push(terminalBellPrivateEvent("tm-1"))
	assert.Equal(t, kindTerminalBell, h.next().Kind)
	h.requireQuiet()
}

func TestEventStream_AbsentTabAtBootstrapEmitsPerTabUnavailable(t *testing.T) {
	t.Parallel()
	h := startStreamHarness(t, streamHarnessOptions{})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-missing", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	// Worker completes bootstrap without reporting ag-missing.
	h.bringLive(a)

	ev := h.next()
	assert.Equal(t, kindStreamUnavailable, ev.Kind)
	assert.Equal(t, "worker", ev.Source)
	assert.Equal(t, "worker-A", ev.WorkerID)
	assert.Equal(t, "ag-missing", ev.TabID)
	require.NotNil(t, ev.Retrying)
	assert.False(t, *ev.Retrying)
	h.requireReady()
}

func TestEventStream_WorkspaceScopeReconnectMovedOutSetsReconciled(t *testing.T) {
	t.Parallel()
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{
		workspace: "ws-1",
		beforeRun: func(clock *quartz.Mock) {
			reconnect = trapNewTimer(t, clock, hubReconnectTimerTag)
		},
	})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1", "ws-2"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()

	// Drop Hub and reconnect with ag-1 now in ws-2.
	hub.end(errors.New("hub drop"))
	assert.Equal(t, kindStreamUnavailable, h.next().Kind)
	h.clock.Advance(testutil.WaitForTimer(t, h.ctx, reconnect)).MustWait(h.ctx)
	hub2 := h.session()
	hub2.send(snapshotEvent([]string{"ws-1", "ws-2"}, agentTabRecord("ag-1", "ws-2", "worker-A")))
	assert.Equal(t, kindStreamGap, h.next().Kind)

	moved := h.next()
	assert.Equal(t, kindTabMoved, moved.Kind)
	assert.Equal(t, "ag-1", moved.TabID)
	assert.Equal(t, "ws-1", moved.FromWorkspaceID)
	assert.True(t, moved.Reconciled, "tab moved out of watched workspace during gap must carry Reconciled=true")
}

func TestEventStream_TabScopeReconnectWorkspaceDeletedEmitsWorkspaceDeleted(t *testing.T) {
	t.Parallel()
	var reconnect *quartz.Trap
	h := startStreamHarness(t, streamHarnessOptions{
		tabID: "ag-1",
		beforeRun: func(clock *quartz.Mock) {
			reconnect = trapNewTimer(t, clock, hubReconnectTimerTag)
		},
	})
	hub := h.session()
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()

	// Drop Hub and reconnect with ws-1 deleted.
	hub.end(errors.New("hub drop"))
	assert.Equal(t, kindStreamUnavailable, h.next().Kind)
	h.clock.Advance(testutil.WaitForTimer(t, h.ctx, reconnect)).MustWait(h.ctx)
	hub2 := h.session()
	hub2.send(snapshotEvent(nil))
	assert.Equal(t, kindStreamGap, h.next().Kind)

	closed := h.next()
	assert.Equal(t, kindTabClosed, closed.Kind)
	assert.Equal(t, "ag-1", closed.TabID)
	assert.Equal(t, "ws-1", closed.WorkspaceID)
	assert.Equal(t, "its workspace was deleted", closed.Summary)
	assert.True(t, closed.Reconciled)
}

// startArchiveStream brings a stream live that watches ag-1 of ws-1 on worker-A. ws-2 stays
// active in every test, and ws-old is archived before the stream starts.
func startArchiveStream(t *testing.T, opts streamHarnessOptions) (*streamHarness, *fakeHubSession) {
	t.Helper()
	opts.kinds = kindsWithoutTitles()
	opts.titles = map[string]string{"ws-1": "ws-1", "ws-2": "ws-2", "ws-old": "ws-old"}
	h := startStreamHarness(t, opts)
	hub := h.session()
	hub.send(archiveSnapshotEvent([]string{"ws-1", "ws-2"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	a := h.worker("worker-A")
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	h.requireReady()
	return h, hub
}

// An archive takes the workspace out of the snapshot, but its tabs still exist. So the
// stream prints no tab event for them, and it stops their feeds.
func TestEventStream_ArchiveUnarchiveAndDelete(t *testing.T) {
	h, hub := startArchiveStream(t, streamHarnessOptions{})
	a := h.worker("worker-A")

	hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"}))
	archived := h.next()
	assert.Equal(t, kindWorkspaceArchived, archived.Kind, "summary: %s", archived.Summary)
	assert.Equal(t, "ws-1", archived.WorkspaceID)
	assert.Equal(t, "ws-1", archived.Title)
	assert.False(t, archived.Reconciled)
	receive(t, h.ctx, a.priv.cancelled)

	hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	unarchived := h.next()
	assert.Equal(t, kindWorkspaceUnarchived, unarchived.Kind, "a tab event must not stand before it: %s", unarchived.Summary)
	assert.Equal(t, "ws-1", unarchived.WorkspaceID)
	assert.Equal(t, "ws-1", unarchived.Title)
	receive(t, h.ctx, a.priv.opened)
	h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
	assert.Equal(t, []string{kindAgentStatus, kindAgentActivity}, []string{h.next().Kind, h.next().Kind},
		"the tab prints no tab.opened, but it prints the state that the archive hid")
	a.priv.push(agentTurnEndPrivateEvent("ag-1"))
	assert.Equal(t, kindAgentTurnEnd, h.next().Kind)

	hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2", "ws-old"}, nil, agentTabRecord("ag-1", "ws-1", "worker-A")))
	assert.Equal(t, kindWorkspaceUnarchived, h.next().Kind, "ws-old was archived when the stream started")

	hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	assert.Equal(t, kindWorkspaceArchived, h.next().Kind)
	hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2"}, nil, agentTabRecord("ag-1", "ws-1", "worker-A")))
	deleted := h.next()
	assert.Equal(t, kindWorkspaceDeleted, deleted.Kind, "a deleted workspace has no sidebar item, also when it was archived")
	assert.Equal(t, "ws-old", deleted.WorkspaceID)

	hub.send(archiveDeltaEvent([]string{"ws-2"}, nil))
	assert.Equal(t, kindTabClosed, h.next().Kind)
	assert.Equal(t, kindWorkspaceDeleted, h.next().Kind, "an active workspace without an item was deleted")
	h.requireQuiet()
}

// A delta can carry the layout without the workspaces. Its sections already state the archive.
func TestEventStream_ALayoutThatArrivesBeforeTheWorkspacesPrintsNoTabClosed(t *testing.T) {
	h, hub := startArchiveStream(t, streamHarnessOptions{})
	event := archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"})
	event.GetDelta().Workspaces = nil
	hub.send(event)
	assert.Equal(t, kindWorkspaceArchived, h.next().Kind)
	hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"}))
	hub.send(archiveDeltaEvent([]string{"ws-2", "ws-1"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
	assert.Equal(t, kindWorkspaceUnarchived, h.next().Kind, "the second delta repeats the archive, so it prints nothing")
}

// --workspace and --tab stay with an archived workspace, and end when it is deleted.
func TestEventStream_AScopeInAnArchivedWorkspace(t *testing.T) {
	t.Run("--workspace", func(t *testing.T) {
		h, hub := startArchiveStream(t, streamHarnessOptions{workspace: "ws-1"})
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"}))
		assert.Equal(t, kindWorkspaceArchived, h.next().Kind)
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-1"}))
		hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2"}, nil, agentTabRecord("ag-1", "ws-1", "worker-A")))
		assert.Equal(t, kindWorkspaceUnarchived, h.next().Kind, "the deletion of ws-old is outside the scope")
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-1"}))
		assert.Equal(t, kindWorkspaceArchived, h.next().Kind)
		hub.send(archiveDeltaEvent([]string{"ws-2"}, nil))
		assert.Equal(t, kindWorkspaceDeleted, h.next().Kind)
		require.NoError(t, h.result())
	})
	t.Run("--workspace of a workspace that is already archived", func(t *testing.T) {
		h := startStreamHarness(t, streamHarnessOptions{workspace: "ws-old"})
		hub := h.session()
		hub.send(archiveSnapshotEvent([]string{"ws-1"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
		assert.Equal(t, 0, h.requireReady().Tabs)
		hub.send(archiveDeltaEvent([]string{"ws-1", "ws-old"}, nil))
		assert.Equal(t, kindWorkspaceUnarchived, h.next().Kind)
	})
	t.Run("--tab", func(t *testing.T) {
		h, hub := startArchiveStream(t, streamHarnessOptions{tabID: "ag-1"})
		a := h.worker("worker-A")
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"}))
		receive(t, h.ctx, a.priv.cancelled)
		hub.send(archiveDeltaEvent([]string{"ws-1", "ws-2"}, []string{"ws-old"}, agentTabRecord("ag-1", "ws-1", "worker-A")))
		receive(t, h.ctx, a.priv.opened)
		h.bringLive(a, agentStateLevelUpdate("ag-1", statusActive, idle))
		a.priv.push(agentTurnEndPrivateEvent("ag-1"))
		// --tab prints only the events of the tab, so the archive itself prints nothing.
		for _, want := range []string{kindAgentStatus, kindAgentActivity, kindAgentTurnEnd} {
			assert.Equal(t, want, h.next().Kind)
		}
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old", "ws-1"}))
		receive(t, h.ctx, a.priv.cancelled)
		hub.send(archiveDeltaEvent([]string{"ws-2"}, []string{"ws-old"}))
		last := h.next()
		assert.Equal(t, kindTabClosed, last.Kind)
		assert.Equal(t, "ag-1", last.TabID)
		assert.Equal(t, "its workspace was deleted", last.Summary)
		require.NoError(t, h.result())
	})
}

func TestEventStream_AnArchiveDuringAHubOutageIsReconciled(t *testing.T) {
	var reconnect *quartz.Trap
	h, hub := startArchiveStream(t, streamHarnessOptions{beforeRun: func(clock *quartz.Mock) {
		reconnect = trapNewTimer(t, clock, hubReconnectTimerTag)
	}})
	hub.end(errors.New("hub drop"))
	assert.Equal(t, kindStreamUnavailable, h.next().Kind)
	h.clock.Advance(testutil.WaitForTimer(t, h.ctx, reconnect)).MustWait(h.ctx)
	h.session().send(archiveSnapshotEvent([]string{"ws-2", "ws-old"}, []string{"ws-1"}))
	assert.Equal(t, kindStreamGap, h.next().Kind)
	for _, want := range []struct{ kind, workspace string }{{kindWorkspaceUnarchived, "ws-old"}, {kindWorkspaceArchived, "ws-1"}} {
		ev := h.next()
		assert.Equal(t, want.kind, ev.Kind, ev.Summary)
		assert.Equal(t, want.workspace, ev.WorkspaceID)
		assert.True(t, ev.Reconciled)
	}
}
