package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type restartActivityRead struct {
	db.DBTX
	finalRead func()
	samples   atomic.Int32
}

func (s *restartActivityRead) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "-- name: ListControlRequestsByAgentIDs :many") && s.samples.Add(1) == 2 {
		s.finalRead()
	}
	return s.DBTX.QueryContext(ctx, query, args...)
}

func TestRestartAgentFinalObservationSeesWorkWhileWaitingForTranscript(t *testing.T) {
	t.Parallel()
	for _, work := range []string{"root prompt", "reviewed prompt", "child prompt", "open span"} {
		t.Run(work, func(t *testing.T) {
			t.Parallel()
			svc, _, starts := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "late-transcript", "thread")
			ctx := testutil.DeadlineContext(t)
			require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			target := row.ID
			if work == "child prompt" {
				target = "native-child"
				_, err := svc.DB.ExecContext(ctx, "INSERT INTO agents(id, parent_agent_id, agent_provider, working_dir) VALUES (?, ?, ?, ?)",
					target, row.ID, row.AgentProvider, row.WorkingDir)
				require.NoError(t, err)
			}
			request := &leapmuxv1.RestartAgentRequest{AgentId: row.ID}
			if work == "reviewed prompt" {
				before, err := svc.inspectAgentRestart(ctx, row.ID)
				require.NoError(t, err)
				request.Approval = before.Snapshot
			}
			mutation := svc.Output.transcriptMutationMutex(row.ID)
			waiting := make(chan struct{})
			release := sync.OnceFunc(mutation.Unlock)
			svc.Output.queries = db.New(&restartActivityRead{DBTX: svc.DB, finalRead: func() {
				mutation.Lock()
				close(waiting)
			}})
			type outcome struct {
				reply *leapmuxv1.RestartAgentResponse
				err   error
			}
			done := make(chan outcome, 1)
			go func() {
				reply, err := svc.restartAgent(ctx, request)
				done <- outcome{reply, err}
			}()
			select {
			case <-waiting:
			case got := <-done:
				t.Fatalf("restart returned before final activity read: %v", got.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			defer release()
			switch work {
			case "root prompt", "reviewed prompt", "child prompt":
				createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
					AgentID: target, RequestID: "late", Payload: []byte("{}"), ClaimToken: "kept-token",
				})
			case "open span":
				root := requireRootOutputSink(t, svc.Output, row.ID)
				root.currentSpanTracker().OpenSpan("late", "")
			}
			release()
			select {
			case got := <-done:
				if work == "reviewed prompt" {
					var stale *replacementError
					require.ErrorAs(t, got.err, &stale)
					assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, stale.reason)
					break
				}
				require.NoError(t, got.err)
				review := got.reply.GetConfirmationRequired()
				require.NotNil(t, review)
				if work == "open span" {
					assert.True(t, review.OtherWork)
				} else {
					assert.True(t, review.PromptPending)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			assert.Zero(t, starts.fake(0).stopCalls.Load())
			assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
			if work != "open span" {
				assert.Equal(t, "kept-token", requireLookupControlRequest(t, ctx, svc.Output, target, "late").ClaimToken)
			}
		})
	}
}

func TestRestartAgentColdInspectionDoesNotSeedOrTrim(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "cold-full", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	entry, ok := svc.Output.activity.Load(row.ID)
	require.True(t, ok)
	activity := entry.(*agentActivity)
	activity.mu.Lock()
	scope := activity.scope
	activity.mu.Unlock()
	cache := svc.Output.bgTaskCache(row.ID)
	cache.Mu.Lock()
	cache.seeded = false
	cache.Mu.Unlock()
	seedRestartFinishedShells(t, svc, row.ID)
	const child = "hidden-working-child"
	_, err := svc.DB.ExecContext(ctx, "INSERT INTO agents(id, parent_agent_id, agent_provider, working_dir) VALUES (?, ?, ?, ?)",
		child, row.ID, row.AgentProvider, row.WorkingDir)
	require.NoError(t, err)
	writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
		OwnerAgentID: row.ID, RowKey: "working-child", Seq: int64(bgtask.MaxTasks + 3),
		Kind: leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent), Role: leapmuxv1.BackgroundTaskRole(bgtask.RoleChildTask),
		ChildAgentID: child, ParentAgentID: row.ID, Status: leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
	})
	before, err := svc.Queries.ListAllAgentBackgroundTasksForResume(ctx, row.ID)
	require.NoError(t, err)
	require.Len(t, before, bgtask.MaxTasks+3)
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	var published atomic.Int32
	record := svc.Watchers.recordAgentFact
	svc.Watchers.recordAgentFact = func(id string, input semanticevents.AgentFactInput) {
		if id == row.ID {
			published.Add(1)
		}
		record(id, input)
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: row.ID}, w)
	require.Empty(t, w.errors)
	reply := decodeQueueResponse(t, w, &leapmuxv1.InspectAgentRestartResponse{})
	assert.True(t, reply.Snapshot.BackgroundWork)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = svc.inspectAgentRestart(canceled, row.ID)
	require.ErrorIs(t, err, context.Canceled)
	after, err := svc.Queries.ListAllAgentBackgroundTasksForResume(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	cache.Mu.Lock()
	assert.False(t, cache.seeded)
	cache.Mu.Unlock()
	activity.mu.Lock()
	assert.True(t, scope == activity.scope)
	activity.mu.Unlock()
	assert.Zero(t, published.Load())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	assert.Zero(t, ipc.mints)
}

func TestRestartAgentCallerDisconnectDoesNotEndClaim(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "request-disconnect", "thread")
	other := seedRecoveryAgent(t, svc, "independent", "second")
	deadline := testutil.DeadlineContext(t)
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	ready, releaseReady := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseReady) })
	defer release()
	starts.prepareFor = func(launch int) func(int) error {
		if launch != 1 {
			return nil
		}
		return func(int) error {
			close(ready)
			<-releaseReady
			return nil
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		done <- err
	}()
	select {
	case <-ready:
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	cancel()
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, listAgentInfo(t, d, row.ID).Status)
	replay := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	states := agentStatesAll(replay, row.ID)
	require.NotEmpty(t, states)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, states[len(states)-1].Status)
	require.NotNil(t, restartRPC(t, d, other.ID, nil).GetRestarted().GetActiveStatus())
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-deadline.Done():
		t.Fatal(deadline.Err())
	}
	assert.Equal(t, 2, starts.count())
	assert.True(t, svc.Agents.AgentAlive(row.ID))
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(row.ID))
}

func TestRestartAgentActivityRechecksChildMembershipAfterSpanSample(t *testing.T) {
	t.Parallel()
	for _, retirement := range []bool{false, true} {
		t.Run(fmt.Sprint(retirement), func(t *testing.T) {
			t.Parallel()
			svc, _, starts := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "membership", "thread")
			ctx := testutil.DeadlineContext(t)
			require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			const child = "idle-child"
			_, err := svc.DB.ExecContext(ctx, "INSERT INTO agents(id, parent_agent_id, agent_provider, working_dir) VALUES (?, ?, ?, ?)",
				child, row.ID, row.AgentProvider, row.WorkingDir)
			require.NoError(t, err)
			h := svc.Output
			target, err := svc.Agents.CaptureStopTarget(row.ID)
			require.NoError(t, err)
			sink := requireRootOutputSink(t, h, row.ID)
			o := &restartObservation{row: row, target: target, sink: sink,
				session: sink.currentMessageSessionFact(), snapshot: &leapmuxv1.AgentRestartConfirmation{}}
			sample, err := h.sampleRestartActivity(ctx, row.ID)
			require.NoError(t, err)
			mutation := h.transcriptMutationMutex(row.ID)
			mutation.Lock()
			var release func()
			readSpans := func() bool {
				if retirement {
					// Both scans see an absent child. The retirement generation
					// must detect the completed insertion and retirement.
					h.retireActivity(child, h.activityFor(child, row.ID))
				} else {
					_, _, release = h.lockControlMutationLease(child, row.ID, false)
				}
				return h.hasOpenRootSpans(row.ID)
			}
			err = h.restartActivity(o, sample, false, readSpans)
			mutation.Unlock()
			if release != nil {
				release()
			}
			require.ErrorIs(t, err, errRestartActivity)
			assert.Zero(t, starts.fake(0).stopCalls.Load())
			assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
			if !retirement {
				createTestControlRequest(t, ctx, h, testControlRequestParams{AgentID: child, RequestID: "child-prompt", ClaimToken: "held", Payload: []byte("{}")})
				reply, err := svc.inspectAgentRestart(ctx, row.ID)
				require.NoError(t, err)
				assert.True(t, reply.Snapshot.PromptPending)
			}
		})
	}
}

func TestRestartAgentInspectionRefusesUnownedActivityScope(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "activity-scope", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	value, exists := svc.Output.activity.Load(row.ID)
	require.True(t, exists)
	st := value.(*agentActivity)
	st.mu.Lock()
	original, active := st.scope, st.turnActive
	st.turnActive = true
	st.mu.Unlock()
	for _, scope := range []*activityScope{nil, {publisher: &agentOutputSink{}}} {
		st.mu.Lock()
		st.scope = scope
		st.mu.Unlock()
		_, err := svc.inspectAgentRestart(ctx, row.ID)
		require.ErrorIs(t, err, errRestartActivity)
		st.mu.Lock()
		assert.True(t, scope == st.scope)
		st.mu.Unlock()
	}
	st.mu.Lock()
	st.scope, st.turnActive = original, active
	_, err := svc.inspectAgentRestart(ctx, row.ID)
	st.mu.Unlock()
	require.ErrorIs(t, err, errRestartActivity)
	reply, err := svc.inspectAgentRestart(ctx, row.ID)
	require.NoError(t, err)
	require.NotNil(t, reply.Snapshot)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
}

func TestRestartAgentInspectionRefusesAnExitingRegistration(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "exit-inspection", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	enter, leave := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(leave) })
	defer release()
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		close(enter)
		<-leave
		svc.HandleAgentProcessExit(exit)
	})
	fake := starts.fake(0)
	fake.stopOnce.Do(func() { close(fake.stopped) })
	select {
	case <-enter:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Empty(t, w.responses)
	assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
	assert.Zero(t, ipc.mints)
	release()
	require.NoError(t, svc.Agents.WaitForAgentExit(ctx, row.ID))
}

func seedRestartFinishedShells(t *testing.T, svc *Service, owner string) {
	t.Helper()
	for i := range bgtask.MaxTasks + 2 {
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			OwnerAgentID: owner, RowKey: fmt.Sprintf("shell-%d", i), Seq: int64(i + 1),
			Kind: leapmuxv1.BackgroundTaskKind(bgtask.KindShell), Role: leapmuxv1.BackgroundTaskRole(bgtask.RoleTaskOutcome),
			Status: leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
		})
	}
}

func TestRestartAgentDisplayLoaderTrimsColdRegistry(t *testing.T) {
	t.Parallel()
	svc, _, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "display-loader", "thread")
	seedRestartFinishedShells(t, svc, row.ID)
	before, err := svc.Queries.ListAllAgentBackgroundTasksForResume(t.Context(), row.ID)
	require.NoError(t, err)
	require.Len(t, before, bgtask.MaxTasks+2)
	display, err := svc.Output.LoadBackgroundTasks(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Len(t, display, bgtask.MaxTasks)
	after, err := svc.Queries.ListAllAgentBackgroundTasksForResume(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Len(t, after, bgtask.MaxTasks)
}

type restartColdCacheRead struct {
	db.DBTX
	beforeColdRead func()
}

func (s *restartColdCacheRead) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "-- name: ListWorkingAgentBackgroundTaskActivity :many") {
		s.beforeColdRead()
	}
	return s.DBTX.QueryContext(ctx, query, args...)
}

func TestRestartAgentFinalObservationUsesNewlyWarmCache(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "warming-inspection", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	cache := svc.Output.bgTaskCache(row.ID)
	cache.Mu.Lock()
	cache.seeded = false
	cache.Mu.Unlock()
	writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
		OwnerAgentID: row.ID, RowKey: "shell", Seq: 1,
		Kind: leapmuxv1.BackgroundTaskKind(bgtask.KindShell), Role: leapmuxv1.BackgroundTaskRole(bgtask.RoleTaskOutcome),
		Status: leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
	})
	mutation := svc.Output.transcriptMutationMutex(row.ID)
	sampled := make(chan struct{})
	svc.Output.queries = db.New(&restartColdCacheRead{DBTX: svc.DB, beforeColdRead: func() {
		mutation.Lock()
		close(sampled)
	}})
	type inspection struct {
		reply *leapmuxv1.InspectAgentRestartResponse
		err   error
	}
	done := make(chan inspection, 1)
	go func() {
		reply, err := svc.inspectAgentRestart(ctx, row.ID)
		done <- inspection{reply, err}
	}()
	select {
	case <-sampled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	release := sync.OnceFunc(mutation.Unlock)
	defer release()
	cache.Mu.Lock()
	_, err := svc.DB.ExecContext(ctx, "UPDATE agent_background_tasks SET status = ? WHERE owner_agent_id = ? AND row_key = 'shell'",
		leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), row.ID)
	if err == nil {
		err = cache.on(svc.Queries, row.ID).ensureSeededLocked(ctx)
	}
	cache.Mu.Unlock()
	require.NoError(t, err)
	release()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		assert.False(t, got.reply.GetSnapshot().GetBackgroundWork())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Zero(t, starts.fake(0).stopCalls.Load())
}

func TestRestartAgentInspectionRefusesExitDuringFinalActivityRead(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "exit-during-inspection", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	exiting, finishExit := make(chan struct{}), make(chan struct{})
	releaseExit := sync.OnceFunc(func() { close(finishExit) })
	defer releaseExit()
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		close(exiting)
		<-finishExit
		svc.HandleAgentProcessExit(exit)
	})
	fake := starts.fake(0)
	mutation := svc.Output.transcriptMutationMutex(row.ID)
	var injected atomic.Bool
	useRestartSQLiteConnections(t, svc, func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthRead && table == "agent_input_queue_state" && column == "active_turn" &&
				mutation.writerAdmissions.Load() > 0 && injected.CompareAndSwap(false, true) {
				fake.stopOnce.Do(func() { close(fake.stopped) })
				testutil.Receive(t, exiting, "the manager marks the inspected registration as exiting")
			}
			return sqlite.AuthorizerOK
		})
	})
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: row.ID}, w)
	require.True(t, injected.Load())
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	releaseExit()
	require.NoError(t, svc.Agents.WaitForAgentExit(ctx, row.ID))
}
