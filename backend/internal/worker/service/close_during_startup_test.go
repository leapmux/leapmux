package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func TestCloseAgentBlocksNewStartBeforeTeardown(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	svc, _, _ := setupTestService(t)
	recorder := newStartRecorder()
	recorder.install(svc)
	const agentID = "agent-close-admission"
	seedOpenAgent(t, svc, agentID, true)

	closeBeforeTeardown := make(chan struct{})
	releaseClose := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseClose) }) }
	defer release()
	svc.beforeAgentCloseTeardownFn = func(string) {
		close(closeBeforeTeardown)
		<-releaseClose
	}
	closed := make(chan struct{})
	go func() {
		svc.closeAgentTabCommon("", agentID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED}, nil)
		close(closed)
	}()
	select {
	case <-closeBeforeTeardown:
	case <-ctx.Done():
		t.Fatal("the close did not reach its held teardown")
	}

	err := svc.ensureAgentRunning(agentID, resumeIfConversation, interactiveStart)
	assert.ErrorContains(t, err, "closing", "a close must refuse a new startup before teardown")
	assert.Empty(t, recorder.ids(), "no new provider start can escape the earlier cancellation")
	release()
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("the close did not finish after teardown was released")
	}
}

func TestAgentResumeCloseBeforeRegistrationStopsLateProcess(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	svc, dispatcher, _ := setupTestService(t)
	const agentID = "agent-late-resume"
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	seedOpenAgent(t, svc, agentID, true)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	watcher := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{
			AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST,
			ReplayId: 1,
		}},
	}, watcher)
	waitAgentWatchLive(t, svc, agentID)

	late := newNativeRestartProbeAgent(agentID)
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseStart) }) }
	defer release()
	svc.startBackgroundAgentFn = func(startCtx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(startCtx, opts, sink,
			func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				// The native start is already owned when close cancels its context.
				// Returning late models a handshake that finishes despite that cancellation.
				close(startEntered)
				<-releaseStart
				return late, nil
			})
	}
	resumer := svc.AgentResumer()
	resumer.Start(ctx)
	select {
	case <-startEntered:
	case <-ctx.Done():
		t.Fatal("the resume did not enter the held provider start")
	}
	// The real CloseTab RPC joins the startup that it cancels. It runs on its
	// own goroutine because that startup is still held.
	closing := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	})
	testutil.RequireEventually(t, func() bool {
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		return err == nil && row.ClosedAt.Valid
	}, "the Worker did not record the admitted close")
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	require.True(t, row.ClosedAt.Valid, "close stamps the row before the provider registers")
	release()
	resumer.WaitForSweepForTest()
	assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "the Worker did not join the late process")

	assert.True(t, late.IsStopped(), "a process that registers after close cannot survive")
	assert.False(t, svc.Agents.HasAgent(agentID))
	// The catch-up replays on the session goroutine after the watch registers,
	// so it can still run here. Wait for its end, so the assertion below covers
	// its status marker on every run and the replay does not outlive the test.
	require.Eventually(t, func() bool {
		for _, event := range watchedAgentEvents(watcher) {
			if event.GetCatchUpComplete() != nil {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond, "the catch-up never completed")
	svc.PrivateEvents.PublishAgentInputReplyChanged(svc.RegisteredBy(), "sync-sentinel")
	for evt := range rec.ch {
		if evt.GetCommand().GetAgentInputReplyChanged().GetAgentId() == "sync-sentinel" {
			break
		}
	}
	for _, evt := range rec.snapshot() {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID {
			assert.NotEqual(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, st.GetStatus(),
				"a closed tab cannot publish ACTIVE after its late provider start")
		}
	}
}

// stopGatedAgent is a probe agent whose Stop waits for the test. It keeps a
// late process registered in the manager for as long as the test needs it.
type stopGatedAgent struct {
	*nativeRestartProbeAgent
	stopEntered chan struct{}
	releaseStop chan struct{}
	enterOnce   sync.Once
}

func (a *stopGatedAgent) Stop() {
	a.enterOnce.Do(func() { close(a.stopEntered) })
	<-a.releaseStop
	a.nativeRestartProbeAgent.Stop()
}

// watchedAgentEvents decodes every agent event that w received.
func watchedAgentEvents(w *testResponseWriter) []*leapmuxv1.AgentEvent {
	var events []*leapmuxv1.AgentEvent
	for _, payload := range w.streamsSnapshot() {
		var event leapmuxv1.WatchEventsResponse
		if proto.Unmarshal(payload.GetPayload(), &event) != nil {
			continue
		}
		if agentEvent := event.GetAgentEvent(); agentEvent != nil {
			events = append(events, agentEvent)
		}
	}
	return events
}

// TestCatchUpReplayDoesNotReportALateProcessOfAClosedTab reproduces, with
// gates instead of timing, the interleaving that
// TestAgentResumeCloseBeforeRegistrationStopsLateProcess hits under load.
//
// The WatchEvents catch-up registers the watch first and replays after it, on
// the session goroutine. It reads the agent row when it resolves the watch,
// and it asks the manager whether a process runs only at its closing status
// marker. Between the two reads, the resume sweep's provider start ends after
// a close: the late process registers, and it stays registered until the
// launch validation stops it. A marker that combined the row from before the
// close with the process from after it reported ACTIVE for a closed tab.
func TestCatchUpReplayDoesNotReportALateProcessOfAClosedTab(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	svc, dispatcher, _ := setupTestService(t)
	const agentID = "agent-late-replay"
	seedOpenAgent(t, svc, agentID, true)

	// Capture the pre-close agent row before the close lands, and subscribe to
	// PrivateEvents so any accidental ACTIVE publication is observed.
	rowBeforeClose := requireAgentRow(t, svc, agentID)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	watcher := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{
			AgentId: agentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST,
			ReplayId: 1,
		}},
	}, watcher)
	waitAgentWatchLive(t, svc, agentID)

	// Gate 2: the resume sweep's provider start waits until after the close.
	// Gate 3: the late process stays registered until the test lets the launch
	// validation stop it.
	late := &stopGatedAgent{
		nativeRestartProbeAgent: newNativeRestartProbeAgent(agentID),
		stopEntered:             make(chan struct{}),
		releaseStop:             make(chan struct{}),
	}
	var releaseStopOnce sync.Once
	letStopGo := func() { releaseStopOnce.Do(func() { close(late.releaseStop) }) }
	defer letStopGo()
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	letStartGo := sync.OnceFunc(func() { close(releaseStart) })
	defer letStartGo()
	svc.startBackgroundAgentFn = func(startCtx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(startCtx, opts, sink,
			func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				// The native start is already owned when close cancels its context.
				// Returning late models a handshake that finishes despite that cancellation.
				close(startEntered)
				<-releaseStart
				return late, nil
			})
	}
	resumer := svc.AgentResumer()
	resumer.Start(ctx)
	select {
	case <-startEntered:
	case <-ctx.Done():
		require.FailNow(t, "the resume never entered its provider start")
	}
	// The real CloseTab RPC joins the startup that it cancels. It runs on its
	// own goroutine because that startup is still held.
	closing := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	})
	testutil.RequireEventually(t, func() bool {
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		return err == nil && row.ClosedAt.Valid
	}, "the Worker did not record the admitted close")
	require.True(t, requireAgentRow(t, svc, agentID).ClosedAt.Valid, "fixture check: the close stamped the row")
	letStartGo()
	select {
	case <-late.stopEntered:
	case <-ctx.Done():
		require.FailNow(t, "the launch validation never stopped the late process")
	}
	require.True(t, svc.Agents.HasAgent(agentID), "fixture check: the late process is registered")

	// Compute a state snapshot from the pre-close row while the late process of
	// the closed tab is still registered in the manager.
	level := svc.agentStateLevel(ctx, &rowBeforeClose, nil, nil, nil)
	assert.NotEqual(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE.String(), level.GetStatus().String(),
		"the state snapshot reported ACTIVE for a closed tab, from the row it read before the close")

	require.Eventually(t, func() bool {
		for _, event := range watchedAgentEvents(watcher) {
			if event.GetCatchUpComplete() != nil {
				return true
			}
		}
		return false
	}, inputQueueWait, 10*time.Millisecond, "the catch-up never completed")
	letStopGo()
	resumer.WaitForSweepForTest()
	assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "the Worker did not join the late process")

	svc.PrivateEvents.PublishAgentInputReplyChanged(svc.RegisteredBy(), "sync-sentinel")
	for evt := range rec.ch {
		if evt.GetCommand().GetAgentInputReplyChanged().GetAgentId() == "sync-sentinel" {
			break
		}
	}
	for _, evt := range rec.snapshot() {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID {
			assert.NotEqual(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE.String(), st.GetStatus().String(),
				"PrivateEvents reported ACTIVE for a closed tab")
		}
	}
	assert.True(t, late.IsStopped(), "the late process of a closed tab must not survive")
}

// holdCloseBeforeTeardown starts a close of agentID and holds it after its
// admission, before it stops the process and stamps closed_at. The returned
// function lets the close finish and waits for it.
func holdCloseBeforeTeardown(t *testing.T, svc *Service, agentID string) func() {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	held := make(chan struct{})
	releaseClose := make(chan struct{})
	svc.beforeAgentCloseTeardownFn = func(string) {
		close(held)
		<-releaseClose
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		svc.closeAgentTabCommon("", agentID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED}, nil)
	}()
	select {
	case <-held:
	case <-ctx.Done():
		require.FailNow(t, "the close never reached its held teardown")
	}
	var once sync.Once
	finish := func() {
		once.Do(func() {
			close(releaseClose)
			// Not ctx: finish also runs as a cleanup, and the test context ends
			// before the cleanups run. The limit is a deadlock guard only.
			select {
			case <-closed:
			case <-time.After(inputQueueWait):
				require.FailNow(t, "the close never finished after its teardown was released")
			}
		})
	}
	t.Cleanup(finish)
	return finish
}

// TestSinkStatusIsNotActiveWhileACloseIsInProgress pins the guard on the
// status that a provider pushes through its sink. A close stamps closed_at only
// after it stopped the process, so the row that a late provider push reads
// still says open inside that window. The close admission must answer for it.
func TestSinkStatusIsNotActiveWhileACloseIsInProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const agentID = "agent-sink-close"
	seedOpenAgent(t, svc, agentID, true)
	newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, agentID)

	row := requireAgentRow(t, svc, agentID)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE.String(),
		sink.buildStatusChange(row, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, "").GetStatus().String(),
		"fixture check: an open tab with no close reports ACTIVE")

	finish := holdCloseBeforeTeardown(t, svc, agentID)
	row = requireAgentRow(t, svc, agentID)
	require.False(t, row.ClosedAt.Valid, "fixture check: the held close did not stamp the row yet")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE.String(),
		sink.buildStatusChange(row, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, "").GetStatus().String(),
		"a provider push reported ACTIVE while a close of its tab was in progress")

	finish()
	row = requireAgentRow(t, svc, agentID)
	require.True(t, row.ClosedAt.Valid)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE.String(),
		sink.buildStatusChange(row, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, "").GetStatus().String(),
		"a provider push reported ACTIVE for a closed tab")
}

// TestSinkStatusOfAClosingAgentOffersNoQueuedInputDispatch pins the queue-head
// dispatch beside the status that the close downgrades. Inside the close window
// the process still runs and can steer, but the status says INACTIVE, and an
// agent that does not run answers NONE. A status that said INACTIVE and STEER
// offered a Steer action that the next RPC refused.
func TestSinkStatusOfAClosingAgentOffersNoQueuedInputDispatch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const agentID = "agent-sink-close-steer"
	seedOpenAgent(t, svc, agentID, true)
	services := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, agentID)
	_, err := svc.Agents.StartAgentWith(testutil.WallClockContext(t), agent.Options{
		AgentID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, services, claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	require.True(t, svc.Agents.SupportsSteering(agentID), "fixture check: the running provider steers")

	open := sink.buildStatusChange(requireAgentRow(t, svc, agentID), leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, "")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE.String(), open.GetStatus().String())
	assert.Equal(t, leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_STEER.String(), open.GetQueuedInputDispatch().String(),
		"fixture check: an open tab whose provider steers offers STEER")

	finish := holdCloseBeforeTeardown(t, svc, agentID)
	require.True(t, svc.Agents.SupportsSteering(agentID), "fixture check: the held close did not stop the process yet")
	closing := sink.buildStatusChange(requireAgentRow(t, svc, agentID), leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, "")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE.String(), closing.GetStatus().String())
	assert.Equal(t, leapmuxv1.QueuedInputDispatch_QUEUED_INPUT_DISPATCH_NONE.String(), closing.GetQueuedInputDispatch().String(),
		"an INACTIVE status must not offer a way to dispatch a queued input")
	finish()
}

// waitForAgentPrivateSync publishes a command and waits until the private-event
// subscriber has delivered it. State recorded before the command is in the
// recorder by the time this returns: the subscriber sends queued state before
// queued commands.
func waitForAgentPrivateSync(t *testing.T, svc *Service, rec *privateEventRecorder, marker string) {
	t.Helper()
	svc.PrivateEvents.PublishAgentInputReplyChanged(svc.RegisteredBy(), marker)
	for evt := range rec.ch {
		if evt.GetCommand().GetAgentInputReplyChanged().GetAgentId() == marker {
			return
		}
	}
}

// TestBroadcastAgentActiveSkipsATabThatMayNotReportActive pins the guard on the
// service's own ACTIVE broadcast. Its callers validate the row first, and a
// close or an archive can land between that check and the broadcast.
func TestBroadcastAgentActiveSkipsATabThatMayNotReportActive(t *testing.T) {
	t.Parallel()

	activeCount := func(events []*leapmuxv1.WorkerPrivateEvent, agentID string) int {
		count := 0
		for _, evt := range events {
			if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID && st.GetStatus() == leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE {
				count++
			}
		}
		return count
	}
	for _, tc := range []struct {
		name      string
		end       func(t *testing.T, svc *Service, agentID string)
		broadcast bool
	}{
		{name: "open tab", end: func(*testing.T, *Service, string) {}, broadcast: true},
		{name: "close in progress", end: func(t *testing.T, svc *Service, agentID string) {
			holdCloseBeforeTeardown(t, svc, agentID)
		}},
		{name: "closed tab", end: func(t *testing.T, svc *Service, agentID string) {
			holdCloseBeforeTeardown(t, svc, agentID)()
		}},
		{name: "archived workspace", end: func(t *testing.T, svc *Service, agentID string) {
			_, err := svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{
				WorkspaceArchived: true, ID: agentID,
			})
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			const agentID = "agent-active-guard"
			seedOpenAgent(t, svc, agentID, true)
			rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
			// The row as a caller read it before the close or the archive.
			row := requireAgentRow(t, svc, agentID)
			opts := svc.baseAgentOptions(agentID, row.WorkingDir, row.AgentProvider)
			_, err := svc.Agents.StartAgentWith(t.Context(), opts, newTestRootOutputSink(t, svc.Output, agentID, row.AgentProvider),
				func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return agenttest.NewRunningAgent(agentID), nil
				})
			require.NoError(t, err)
			t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
			tc.end(t, svc, agentID)
			// Starting the process publishes goal capabilities, and that record
			// says ACTIVE while the tab is still open. The subscriber delivers
			// it on its own goroutine. Wait for that delivery before opening
			// the window, so a late record is not attributed to the broadcast.
			waitForAgentPrivateSync(t, svc, rec, "startup-settled")
			before := len(rec.snapshot())
			watch := newTestWriter()
			registerAgentWatch(svc, watch.channelID, agentID, watch)

			svc.broadcastAgentActive(&row, nil)
			// An early watcher needs exactly one live catalog when startup succeeds.
			changes := agentOptionGroupChanges(watch, agentID)
			if tc.broadcast {
				require.Len(t, changes, 1)
				assert.NotEmpty(t, changes[0].GetOptionGroups())
				require.Eventually(t, func() bool {
					return activeCount(rec.snapshot()[before:], agentID) == 1
				}, inputQueueWait, 10*time.Millisecond)
				return
			}
			assert.Empty(t, changes, "an unavailable tab must not receive an active catalog")
			waitForAgentPrivateSync(t, svc, rec, "broadcast-settled")
			assert.Zero(t, activeCount(rec.snapshot()[before:], agentID), "the tab may not report ACTIVE, and the broadcast reported it")
		})
	}
}

func TestCloseAgentReleasesAdmissionAfterDatabaseFailure(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	svc, _, _ := setupTestService(t)
	const agentID = "agent-close-write-fault"
	seedOpenAgent(t, svc, agentID, true)
	_, err := svc.DB.ExecContext(ctx, `CREATE TRIGGER reject_agent_close BEFORE UPDATE OF closed_at ON agents
		WHEN NEW.id = 'agent-close-write-fault' BEGIN SELECT RAISE(ABORT, 'the close write failed'); END`)
	require.NoError(t, err)
	result := svc.closeAgentTabCommon("", agentID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED}, nil)
	_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER reject_agent_close")
	require.NoError(t, err)
	require.Contains(t, result.GetFailureDetail(), "the close write failed")
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.False(t, row.ClosedAt.Valid, "the database failure leaves the tab open")

	recorder := newStartRecorder()
	recorder.install(svc)
	require.NoError(t, svc.ensureAgentRunning(agentID, resumeIfConversation, interactiveStart))
	assert.Equal(t, []string{agentID}, recorder.ids(),
		"the failed close releases its admission guard for a later start")
}

func TestCloseAgentReleasesAdmissionAfterPanic(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const agentID = "agent-close-panic"
	seedOpenAgent(t, svc, agentID, true)
	svc.beforeAgentCloseTeardownFn = func(string) {
		panic("close teardown probe failed")
	}
	func() {
		defer func() { assert.Equal(t, "close teardown probe failed", recover()) }()
		svc.closeAgentTabCommon("", agentID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED}, nil)
	}()
	svc.beforeAgentCloseTeardownFn = nil

	recorder := newStartRecorder()
	recorder.install(svc)
	require.NoError(t, svc.ensureAgentRunning(agentID, resumeIfConversation, interactiveStart))
	assert.Equal(t, []string{agentID}, recorder.ids(),
		"a panic before the database close releases the admission guard")
}

// TestCloseAgent_DuringStartup_SuppressesActiveAndCleansUp pins the
// post-spawn close-detection path at agent.go:1179-1193: the user
// clicks close while the runAgentStartup goroutine is parked inside
// phase 2 (subprocess startup handshake). Contract points verified:
//
//  1. CloseTab cancels the startup context so a startAgentFn that
//     parks on `<-ctx.Done()` unblocks — no orphan goroutine.
//  2. The post-spawn closed_at re-check suppresses ACTIVE: a client
//     must never see ACTIVE for a tab the user already asked to close.
//  3. DB row is soft-deleted; the agent manager has no subprocess
//     registered; any git-mode mutation from phase 0 is rolled back.
//
// The test dispatches close while the provider start waits for cancellation.
// Close joins startup before retiring the row. The test joins both operations
// before checking that no process or ACTIVE status survived.
func TestCloseAgent_DuringStartup_SuppressesActiveAndCleansUp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	// Subscribe before OpenAgent so an accidental ACTIVE broadcast would
	// be captured regardless of where in the sequence it fires.
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	wWatch := newTestWriter()

	var (
		closeOnce    sync.Once
		startEntered = make(chan string, 1)
	)
	closeStarted := make(chan *startedClose, 1)
	svc.startAgentFn = func(sCtx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		closeOnce.Do(func() {
			startEntered <- opts.AgentID
			// Subscribe here — by this point the DB row exists, so
			// WatchEvents accepts the subscription.
			dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
				Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: opts.AgentID, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_LATEST, ReplayId: 1}},
			}, wWatch)
			// The subscription lands on the session goroutine, after dispatch
			// returns. Without this wait the CloseTab below could broadcast to
			// nobody, and the "ACTIVE never arrived" assertion at the end would
			// pass having observed nothing.
			waitAgentWatchLive(t, svc, opts.AgentID)

			// Close joins startup, so run it independently of this provider call.
			// The canceled context releases startup before the close can finish.
			closeStarted <- startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(opts.AgentID)})
		})
		<-sCtx.Done()
		return nil, sCtx.Err()
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	agentID := openResp.GetAgent().GetId()
	require.NotEmpty(t, agentID)

	// Sanity-check: the mock was invoked (runAgentStartup reached phase 2).
	select {
	case got := <-startEntered:
		require.Equal(t, agentID, got)
	case <-time.After(5 * time.Second):
		t.Fatal("startAgentFn never invoked — runAgentStartup did not reach phase 2")
	}

	waitForStartedClose(t, svc, closeStarted)
	// Under Eventually: DB row is closed after CloseTab completes,
	// manager has no subprocess, and the startup registry has been
	// cleared. The close-detection branch ends with AgentStartup.succeed
	// which deletes the entry; it does NOT re-insert like the failure
	// branch does.
	require.Eventually(t, func() bool {
		_, _, _, registered := svc.AgentStartup.status(agentID)
		if registered {
			return false
		}
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		if err != nil || !row.ClosedAt.Valid {
			return false
		}
		return !svc.Agents.HasAgent(agentID)
	}, 5*time.Second, 20*time.Millisecond,
		"agent should be fully closed: registry empty, closed_at set, no subprocess")

	// Assert no ACTIVE broadcast ever arrived on PrivateEvents.
	svc.PrivateEvents.PublishAgentInputReplyChanged(svc.RegisteredBy(), "sync-sentinel")
	for evt := range rec.ch {
		if evt.GetCommand().GetAgentInputReplyChanged().GetAgentId() == "sync-sentinel" {
			break
		}
	}
	for _, evt := range rec.snapshot() {
		st := evt.GetStateUpdate().GetAgentState()
		if st == nil || st.GetAgentId() != agentID {
			continue
		}
		assert.NotEqual(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, st.GetStatus(),
			"CloseTab during startup must suppress ACTIVE broadcast (got status=%s)", st.GetStatus())
	}
}

// closeAgentDuringStartup drives the shared shape of the two tests below:
// phase 0 creates a worktree and branch, phase 2 parks inside startAgentFn,
// and a CloseTab carrying `action` lands mid-phase-2 so the post-spawn
// close-detection branch runs deterministically. Returns the agent id once
// the startup goroutine (and its trailing git work) has returned.
func closeAgentDuringStartup(t *testing.T, repoDir, branchName, worktreePath string, action leapmuxv1.WorktreeAction) (*Service, string) {
	t.Helper()

	svc, d, w := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })

	var closeOnce sync.Once
	closeStarted := make(chan *startedClose, 1)
	svc.startAgentFn = func(sCtx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		closeOnce.Do(func() {
			// Worktree must exist by the time we get here — phase 0
			// ran to completion before phase 2 was entered.
			require.DirExists(t, worktreePath)
			require.True(t, localBranchExists(t, repoDir, branchName))

			closeStarted <- startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{
				Tab:            agentTabIdent(opts.AgentID),
				WorktreeAction: action,
			})
		})
		<-sCtx.Done()
		return nil, sCtx.Err()
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    repoDir,
			GitSetup:      createWorktreeSetup(branchName, ""),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))

	// The worktree work happens in the goroutine after startAgentFn returns.
	// Wait for that goroutine deterministically rather than polling under
	// Eventually — Windows CI takes several seconds for `git worktree add`
	// + `git worktree remove` + `git branch -D`, so a fixed polling budget
	// flakes when the cumulative git time outruns it.
	svc.AgentStartup.WaitForInFlight()
	waitForStartedClose(t, svc, closeStarted)
	return svc, openResp.GetAgent().GetId()
}

// TestCloseAgent_DuringStartup_UnlinkedRemoveStillRollsBack verifies that a
// pending REMOVE close can recover the tracked worktree by its root directory
// after the tab link disappears. Cancellation joins startup with KEEP and then
// owns the recorded removal; startup cannot delete the worktree independently.
func TestCloseAgent_DuringStartup_UnlinkedRemoveStillRollsBack(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/unlinked-remove"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	var closeOnce sync.Once
	closeStarted := make(chan *startedClose, 1)
	svc.startAgentFn = func(sCtx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		closeOnce.Do(func() {
			require.DirExists(t, worktreePath)
			// Drop the link phase 0 just wrote, so the close below is the
			// pre-link shape: it can see the tab but not its worktree.
			require.NoError(t, svc.Queries.DeleteWorktreeTabsByTabID(ctx, db.DeleteWorktreeTabsByTabIDParams{
				TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
				TabID:   opts.AgentID,
				UserID:  "",
			}))
			closeStarted <- startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{
				Tab:            agentTabIdent(opts.AgentID),
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			})
		})
		<-sCtx.Done()
		return nil, sCtx.Err()
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    repoDir,
			GitSetup:      createWorktreeSetup(branchName, ""),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	svc.AgentStartup.WaitForInFlight()
	waitForStartedClose(t, svc, closeStarted)

	_, statErr := os.Stat(worktreePath)
	assert.True(t, os.IsNotExist(statErr),
		"the pending REMOVE close must remove the worktree after startup ends (stat err=%v)", statErr)
	assert.False(t, localBranchExists(t, repoDir, branchName), "branch must be deleted")
	_, wtErr := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, wtErr, sql.ErrNoRows, "worktree DB row must be cleaned up")
}

// TestCloseAgent_DuringStartup_RollsBackCreatedWorktree verifies that pending
// cancellation removes the tracked worktree after joining provider startup.
func TestCloseAgent_DuringStartup_RollsBackCreatedWorktree(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/close-during-startup"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, agentID := closeAgentDuringStartup(t, repoDir, branchName, worktreePath,
		leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE)

	_, statErr := os.Stat(worktreePath)
	assert.True(t, os.IsNotExist(statErr), "worktree directory must be removed (stat err=%v)", statErr)
	assert.False(t, localBranchExists(t, repoDir, branchName), "branch must be deleted")
	_, wtErr := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, wtErr, sql.ErrNoRows, "worktree DB row must be cleaned up")
	_, _, _, registered := svc.AgentStartup.status(agentID)
	assert.False(t, registered, "AgentStartup registry entry must be cleared")

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid)
}

// TestCloseAgent_DuringStartup_KeepPreservesCreatedWorktree is the other half,
// and the regression this pair exists for: closing a tab must have the SAME
// effect on the worktree whether or not the close raced startup.
//
// A KEEP close is what "Close anyway" in the last-tab dialog sends, what an
// ordinary close of a non-last tab sends, and what the unreachable-worker path
// pins. The close-detection branch used to roll the worktree back regardless,
// so a user who was shown the dialog and explicitly chose to keep the
// directory lost it — along with any uncommitted work in it — purely because
// the agent was still starting. `git worktree remove --force` there is silent
// on success, so nothing in the log said where it went.
func TestCloseAgent_DuringStartup_KeepPreservesCreatedWorktree(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/keep-during-startup"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, agentID := closeAgentDuringStartup(t, repoDir, branchName, worktreePath,
		leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)

	assert.DirExists(t, worktreePath, "a KEEP close must leave the worktree directory on disk")
	assert.True(t, localBranchExists(t, repoDir, branchName), "a KEEP close must leave the branch")

	// The row survives too, and with zero links -- the same shape an online
	// KEEP close of a fully-started tab leaves, which
	// ListOrphanCandidateWorktrees deliberately excludes so nothing reclaims
	// it behind the user's back.
	wt, wtErr := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	require.NoError(t, wtErr, "the worktree row must survive a KEEP close")
	links, err := svc.Queries.CountWorktreeTabs(ctx, wt.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(0), links, "no strand link may be left behind")
	orphans, err := svc.Queries.ListOrphanCandidateWorktrees(ctx)
	require.NoError(t, err)
	for _, o := range orphans {
		assert.NotEqual(t, wt.ID, o.ID, "a KEEP-closed worktree must never become a GC candidate")
	}

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid, "the tab still closes")
}

// TestCloseTerminal_DuringStartup_SuppressesReadyAndCleansUp is the
// terminal-side analog of the close-during-startup test. It pins the
// post-spawn closed_at re-check in runTerminalStartup: when
// CloseTab lands while startTerminalFn is still in flight, the
// goroutine must stop the PTY it just spawned, skip the READY
// broadcast, roll back any phase-0 git mutation, and leave DB state
// consistent (closed_at set, worktree DB row cleaned).
//
// Close runs independently of the held terminal start. The start observes
// cancellation and returns before close retires the row and removes the worktree.
func TestCloseTerminal_DuringStartup_SuppressesReadyAndCleansUp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/close-term-during-startup"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	termRec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS)
	wWatch := newTestWriter()

	var closeOnce sync.Once
	closeStarted := make(chan *startedClose, 1)
	svc.startTerminalFn = func(sCtx context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
		closeOnce.Do(func() {
			// Worktree and branch were created in phase 0 before we got here.
			require.DirExists(t, worktreePath)
			require.True(t, localBranchExists(t, repoDir, branchName))

			dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
				Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: opts.ID}},
			}, wWatch)
			// See the agent-side test: the subscription is asynchronous, and a
			// "READY never arrived" assertion over an unregistered watcher is
			// vacuous.
			waitTerminalWatchLive(t, svc, opts.ID)

			closeStarted <- startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{
				Tab:            terminalTabIdent(opts.ID),
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			})
		})
		// Return sCtx.Err() to simulate "spawn aborted" — exercises the
		// close-detected branch with startErr != nil. The branch must
		// still suppress READY and roll back the worktree.
		<-sCtx.Done()
		return sCtx.Err()
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: repoDir,
		GitSetup:   createWorktreeSetup(branchName, ""),
		Shell:      "/bin/zsh",
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var openResp leapmuxv1.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &openResp))
	terminalID := openResp.GetTerminalId()
	require.NotEmpty(t, terminalID)

	// Rollback + cleanup happen in the goroutine after startTerminalFn
	// returns. Wait for that goroutine deterministically rather than
	// polling — see the agent-side test above for why the fixed polling
	// budget flakes on Windows CI.
	svc.TerminalStartup.WaitForInFlight()
	waitForStartedClose(t, svc, closeStarted)

	_, statErr := os.Stat(worktreePath)
	assert.True(t, os.IsNotExist(statErr), "worktree directory must be removed (stat err=%v)", statErr)
	assert.False(t, localBranchExists(t, repoDir, branchName), "branch must be deleted")
	_, wtErr := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, wtErr, sql.ErrNoRows, "worktree DB row must be cleaned up")
	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid, "terminal DB row must have closed_at set")
	_, _, _, registered := svc.TerminalStartup.status(terminalID)
	assert.False(t, registered, "TerminalStartup registry entry must be cleared")
	assert.False(t, svc.Terminals.HasTerminal(terminalID), "PTY must be dropped from the manager")

	// READY must never have been broadcast — the post-spawn closed_at
	// re-check in runTerminalStartup has to short-circuit that path.
	for _, s := range wWatch.streamsSnapshot() {
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		sc := resp.GetTerminalEvent().GetStatusChange()
		if sc == nil {
			continue
		}
		assert.NotEqual(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY, sc.GetStatus(),
			"CloseTab during startup must suppress READY broadcast (got status=%s)", sc.GetStatus())
	}
	svc.PrivateEvents.PublishTerminalSignal(svc.RegisteredBy(), &leapmuxv1.TerminalSignalEvent{TerminalId: "sync-sentinel"})
	for evt := range termRec.ch {
		if evt.GetCommand().GetTerminalSignal().GetTerminalId() == "sync-sentinel" {
			break
		}
	}
	for _, evt := range termRec.snapshot() {
		st := evt.GetStateUpdate().GetTerminalState()
		if st == nil || st.GetTerminalId() != terminalID {
			continue
		}
		assert.NotEqual(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY, st.GetStatus(),
			"CloseTab during startup must suppress READY state on PrivateEvents (got status=%s)", st.GetStatus())
	}
}

// TestFailStartup_KeepCloseLeavesWorktreeAlone pins the startup-FAILURE half of
// the close-disposition contract, which is the half the close-detected branch
// cannot cover.
//
// closeTabCommon runs stopProcess -- and so cancelAndClear, which records the
// disposition -- BEFORE closeDB writes closed_at. A cancelled startup therefore
// usually surfaces as an error out of phase 0 or startAgent while closed_at is
// still unreadable, which routes it to failStartup rather than to the
// close-detected branch. failStartup used to call rollbackGitMode
// unconditionally, so "Close anyway" (= KEEP my worktree) on the last-tab
// dialog destroyed the worktree and its branch whenever it landed in that
// window -- silently, since that path only logs on failure.
func TestFailStartup_KeepCloseLeavesWorktreeAlone(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		branch      string
		disposition closeWorktreeDisposition
		wantRemoved bool
	}{
		{"keep close leaves it", "feat/fail-keep", keepWorktreeOnClose, false},
		{"remove close still rolls back", "feat/fail-remove", removeWorktreeOnClose, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			svc, _, _ := setupTestService(t)
			defer drainAllInFlight(svc)

			repoDir := testutil.NewGitRepo(t)
			branchName := tc.branch
			gm := createWorktreeForTest(t, svc, repoDir, branchName)
			require.DirExists(t, gm.Rollback.CreatedWorktree.WorktreePath)

			dbAgent := createAgentRowForTest(t, svc, gm.WorkingDir)

			// Record the close the way a real CloseTab does: cancelAndClear
			// runs while the startup is still in flight, before closed_at.
			h := svc.AgentStartup.begin(dbAgent.ID, func() {})
			bindAgentWorktreeStartupForTest(svc, &gm, dbAgent.ID, h)
			svc.AgentStartup.cancelAndClear(dbAgent.ID, tc.disposition)
			require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, dbAgent.ID)))

			svc.failAgentStartup(&dbAgent, gm, context.Canceled, nil, h)

			_, statErr := os.Stat(gm.Rollback.CreatedWorktree.WorktreePath)
			if tc.wantRemoved {
				assert.True(t, os.IsNotExist(statErr), "worktree must be removed (stat err=%v)", statErr)
				assert.False(t, localBranchExists(t, repoDir, branchName), "branch must be deleted")
			} else {
				assert.NoError(t, statErr, "worktree the user asked to keep must survive a failed startup")
				assert.True(t, localBranchExists(t, repoDir, branchName), "its branch must survive too")
				_, wtErr := svc.Queries.GetWorktreeByPath(ctx, gm.Rollback.CreatedWorktree.WorktreePath)
				assert.NoError(t, wtErr, "the tracked worktree row must survive")
			}
			svc.AgentStartup.finishEntry(h)
		})
	}
}

// TestFailStartup_RollsBackOnlyIncompleteGitMutation covers a failure without a
// close. Automatic cleanup removes the worktree of a creation that did not
// finish. After the creation finished, the tab is linked to the worktree, and a
// restart needs it.
func TestFailStartup_RollsBackOnlyIncompleteGitMutation(t *testing.T) {
	t.Parallel()
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprintf("complete=%t", complete), func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repoDir := testutil.NewGitRepo(t)
			branchName := fmt.Sprintf("feat/uncontested-%t", complete)
			gm := createWorktreeForTest(t, svc, repoDir, branchName)
			dbAgent := createAgentRowForTest(t, svc, gm.WorkingDir)
			handle := svc.AgentStartup.begin(dbAgent.ID, func() {})
			require.NotNil(t, handle)
			bindAgentWorktreeStartupForTest(svc, &gm, dbAgent.ID, handle)
			if complete {
				svc.linkWorktreeAfterPhase0(&svc.AgentStartup.startupCore, handle, gm.WorktreeID,
					leapmuxv1.TabType_TAB_TYPE_AGENT, dbAgent.ID, false)
			}

			callbacks := svc.agentStartupCallbacks(&dbAgent, nil, handle)
			var labels []string
			callbacks.broadcastStarting = func(label string) { labels = append(labels, label) }
			svc.failStartup(gm, errors.New("failed"), callbacks)
			svc.AgentStartup.finishEntry(handle)

			if complete {
				assert.Empty(t, labels)
			} else {
				assert.Equal(t, []string{fmt.Sprintf("Rolling back worktree %q…", branchName)}, labels)
			}
			assert.Equal(t, complete, directoryExists(gm.Rollback.CreatedWorktree.WorktreePath))
			assert.Equal(t, complete, localBranchExists(t, repoDir, branchName))
			row, err := svc.Queries.GetAgentByID(t.Context(), dbAgent.ID)
			require.NoError(t, err)
			assert.Equal(t, "failed", row.StartupError)
		})
	}
}

func TestFailStartup_ArchiveRollsBackOnlyIncompleteGitMutation(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name           string
		phase0Complete bool
		wantRemoved    bool
	}{
		{name: "incomplete", wantRemoved: true},
		{name: "complete", phase0Complete: true, wantRemoved: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			repoDir := testutil.NewGitRepo(t)
			gm := createWorktreeForTest(t, svc, repoDir, "feat/archive-"+testCase.name)
			dbAgent := createAgentRowForTest(t, svc, gm.WorkingDir)
			handle := svc.AgentStartup.begin(dbAgent.ID, func() {})
			require.NotNil(t, handle)
			bindAgentWorktreeStartupForTest(svc, &gm, dbAgent.ID, handle)
			if testCase.phase0Complete {
				svc.linkWorktreeAfterPhase0(&svc.AgentStartup.startupCore, handle, gm.WorktreeID,
					leapmuxv1.TabType_TAB_TYPE_AGENT, dbAgent.ID, false)
			}
			svc.AgentStartup.cancelForArchive(dbAgent.ID)

			svc.failAgentStartup(&dbAgent, gm, context.Canceled, nil, handle)
			svc.AgentStartup.finishEntry(handle)

			_, statErr := os.Stat(gm.Rollback.CreatedWorktree.WorktreePath)
			if testCase.wantRemoved {
				assert.True(t, os.IsNotExist(statErr), "an incomplete archive startup must roll back")
				return
			}
			assert.NoError(t, statErr, "a completed worktree association must survive archive")
			links, err := svc.Queries.CountWorktreeTabs(context.Background(), gm.WorktreeID)
			require.NoError(t, err)
			assert.Equal(t, int64(1), links)
		})
	}
}

// These fixtures call failure directly, so they must supply the startup
// ownership record that runAgentPhase0 normally attaches to the result.
func bindAgentWorktreeStartupForTest(svc *Service, result *gitModeResult, agentID string, entry *startupEntry) {
	result.bindCreatedWorktreeStartup(worktreeRollbackStartup{
		key:      newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, ""),
		registry: &svc.AgentStartup.startupCore, entry: entry,
	})
}

// createWorktreeForTest runs the real create-worktree git mode and returns its
// result, so the rollback metadata under test is the metadata production
// builds rather than a hand-assembled struct.
func createWorktreeForTest(t *testing.T, svc *Service, repoDir, branchName string) gitModeResult {
	t.Helper()
	plan, err := svc.validateGitMode(context.Background(), repoDir, createWorktreeSetup(branchName, ""))
	require.NoError(t, err)
	gm, err := svc.executeGitMode(context.Background(), plan)
	require.NoError(t, err)
	require.NotNil(t, gm.Rollback.CreatedWorktree, "create-worktree must record rollback metadata")
	// The creation schedules a background status probe of the worktree. It runs the repository's Git
	// filters, and a test that changes the filters or the worktree must not race with it.
	svc.GitRepos.Stop()
	return gm
}

func createAgentRowForTest(t *testing.T, svc *Service, workingDir string) db.Agent {
	t.Helper()
	agentID := "a-" + t.Name()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: agentID, WorkingDir: workingDir,
	}))
	row, err := svc.getAgentByID(context.Background(), agentID)
	require.NoError(t, err)
	return row
}

func TestNestedRemoveDuringStartupCannotAuthorizeRollback(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "agent", true: "terminal"}[terminal], func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			checkout := existingCheckoutForSafetyTest(t)
			nested := checkout.nested
			var disposition closeWorktreeDisposition
			if terminal {
				createTerminalForPath(t, svc, "nested", nested)
				h := svc.TerminalStartup.begin("nested", func() {})
				svc.closeTerminalTabCommon("user-1", "nested", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
				disposition, _ = svc.TerminalStartup.dispositionOf(h)
				svc.TerminalStartup.finishEntry(h)
			} else {
				createAgentForPath(t, svc, "nested", nested)
				h := svc.AgentStartup.begin("nested", func() {})
				svc.closeAgentTabCommon("user-1", "nested", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
				disposition, _ = svc.AgentStartup.dispositionOf(h)
				svc.AgentStartup.finishEntry(h)
			}
			assert.Equal(t, keepWorktreeOnClose, disposition)
			checkout.assertPreserved(t)
		})
	}
}

// TestWorkspaceDeletionDuringStartupPreservesCreatedWorktree closes a tab
// through the real CleanupWorkspace RPC while the startup that created its
// worktree is still held. The close must race that startup as a KEEP close and
// drop the tab's worktree link. The worktree and its branch must survive.
func TestWorkspaceDeletionDuringStartupPreservesCreatedWorktree(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	gm := createWorktreeForTest(t, svc, repo, "startup-workspace")
	row := createAgentRowForTest(t, svc, gm.WorkingDir)
	publication, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: creationIntent(row.ID), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{
		UserID: "user-1", WorkerID: svc.WorkerID, TabID: row.ID, TabType: int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
		RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: publication,
		RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
	}))

	// The Git phase of the startup wrote the tab's link to the checkout it created.
	svc.registerTabForWorktree(gm.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, row.ID)
	links, err := svc.Queries.CountWorktreeTabs(t.Context(), gm.WorktreeID)
	require.NoError(t, err)
	require.Equal(t, int64(1), links)

	cancelled := make(chan struct{})
	var cancelledOnce sync.Once
	h := svc.AgentStartup.begin(row.ID, func() { cancelledOnce.Do(func() { close(cancelled) }) })
	bindAgentWorktreeStartupForTest(svc, &gm, row.ID, h)
	finishStartup := sync.OnceFunc(func() {
		svc.failAgentStartup(&row, gm, context.Canceled, nil, h)
		svc.AgentStartup.finishEntry(h)
	})

	// The cleanup joins the held startup, so it runs on its own goroutine.
	cleanupWriter := newTestWriter()
	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{
			Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: row.ID}},
		}, cleanupWriter)
	}()
	// A failed assertion must not leave the handler joined to a startup that
	// never ends. The startup ends first, and then the handler returns.
	defer func() {
		finishStartup()
		select {
		case <-cleanupDone:
		case <-testutil.DeadlineContext(t).Done():
		}
	}()

	// An early reply means that the cleanup never reached the startup. Waiting
	// for its cancellation alone would then hang until the package deadline.
	select {
	case <-cancelled:
	case <-cleanupDone:
		t.Fatal("the cleanup returned before it cancelled the held startup")
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the cleanup did not cancel the held startup")
	}
	disposition, raced := svc.AgentStartup.dispositionOf(h)
	require.True(t, raced, "the startup must see its interruption as a close")
	assert.Equal(t, keepWorktreeOnClose, disposition, "a workspace close must race the startup as KEEP")
	finishStartup()
	waitForStartupClose(t, cleanupDone)

	response := readCleanupWorkspace(t, cleanupWriter)
	assert.Empty(t, response.GetPendingTabs(), "the cleanup must finish every tab")
	assert.Empty(t, response.GetFailedTabs(), "the cleanup must not fail a tab")
	closed, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.True(t, closed.ClosedAt.Valid, "the cleanup must close the tab row")
	links, err = svc.Queries.CountWorktreeTabs(t.Context(), gm.WorktreeID)
	require.NoError(t, err)
	assert.Zero(t, links, "the cleanup must drop the tab's worktree link")
	assert.DirExists(t, gm.WorkingDir)
	assert.True(t, localBranchExists(t, repo, "startup-workspace"))
}

func TestConfirmedCloseRollsBackNewWorktreeAfterTrackingFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := context.Background()
	repo := initRepo(t)
	plan, err := svc.validateGitMode(ctx, repo, createWorktreeSetup("tracking-failure", ""))
	require.NoError(t, err)
	queries := svc.Queries
	svc.Queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "FROM worktrees WHERE worktree_path"})
	result, err := svc.executeGitMode(ctx, plan)
	require.ErrorContains(t, err, "failed to track worktree")
	svc.Queries = queries
	require.NotNil(t, result.Rollback.CreatedWorktree)
	require.DirExists(t, plan.WorktreePath)
	svc.rollbackGitModeAfterStartup(result, removeWorktreeOnClose, true)
	assert.NoDirExists(t, plan.WorktreePath)
	assert.False(t, localBranchExists(t, repo, "tracking-failure"))
}

// waitForStartedClose waits for the close that a held startup sent, and
// returns its outcome.
func waitForStartedClose(t *testing.T, svc *Service, started <-chan *startedClose) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	select {
	case closing := <-started:
		return closing.wait(t, svc)
	case <-testutil.DeadlineContext(t).Done():
		require.FailNow(t, "the startup never sent its close")
		return nil
	}
}

// waitForStartupClose joins the independently dispatched close after startup returns.
func waitForStartupClose(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-testutil.WallClockContext(t).Done():
		t.Fatal("the close did not finish after startup observed cancellation")
	}
}
