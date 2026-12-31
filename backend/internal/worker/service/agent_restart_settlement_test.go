package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"
)

func TestRestartAgentOwnerChangesDuringInspection(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "owner-inspect", "thread")
	resolve := svc.ResolveTabPublication
	svc.ResolveTabPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		result, err := resolve(ctx, publication)
		svc.SetRegisteredBy(userid.MustNew("new-owner"))
		return result, err
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: row.ID}, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Zero(t, starts.count())
	assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
}

func watchOtherRestartOwner(t *testing.T, svc *Service, id string) *atomic.Int32 {
	t.Helper()
	var published atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	done := subscribeReady(t, ctx, svc.PrivateEvents, "new-owner", PrivateSubscribeOptions{
		ClientID: "new-owner-watcher",
		Visible: func(event *leapmuxv1.WorkerPrivateEvent) bool {
			if update := event.GetStateUpdate(); update != nil &&
				(update.GetAgentState().GetAgentId() == id || update.GetAgentInputQueueRevision().GetAgentId() == id || update.GetTabAttention().GetTab().GetTabId() == id) {
				published.Add(1)
			}
			return true
		},
	}, func(*leapmuxv1.WorkerPrivateEvent) error { return nil })
	t.Cleanup(func() { cancel(); <-done })
	return &published
}

func TestRestartAgentOwnerChangesDuringStop(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "owner-stop", "thread")
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	published := watchOtherRestartOwner(t, svc, row.ID)
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
		svc.HandleAgentProcessExit(exit)
		svc.SetRegisteredBy(userid.MustNew("new-owner"))
	})
	_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
	assert.ErrorIs(t, err, errAgentNotHosted)
	assert.Equal(t, 1, starts.count())
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1"}, ipc.log())
	assert.Zero(t, published.Load())
	assert.Equal(t, row.AgentSessionID, requireAgentRow(t, svc, row.ID).AgentSessionID)
}

func TestRestartAgentOwnerChangesDuringAdmission(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "owner-restart", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	inspection, err := svc.inspectAgentRestart(t.Context(), row.ID)
	require.NoError(t, err)
	ipc := &agentIPCRecorder{}
	svc.ControlIPC = ipc
	published := watchOtherRestartOwner(t, svc, row.ID)
	svc.Output.queries = db.New(&restartActivityRead{DBTX: svc.DB, finalRead: func() {
		svc.SetRegisteredBy(userid.MustNew("new-owner"))
	}})
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: inspection.Snapshot}, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Equal(t, 1, starts.count())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	assert.Zero(t, published.Load())
	assert.Zero(t, ipc.mints)
	assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
}

func TestRestartAgentUnpublishedAcceptedTurn(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "accepted", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	store := inputqueue.NewStore(svc.DB, nil)
	_, err := store.Enqueue(t.Context(), inputqueue.NewItem{
		AgentID: row.ID, ID: "accepted-input", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "work",
	})
	require.NoError(t, err)
	dispatching, _, err := store.PrepareDispatch(t.Context(), row.ID, false)
	require.NoError(t, err)
	require.NotNil(t, dispatching)
	_, queued, err := store.Accept(t.Context(), *dispatching, inputqueue.DispatchResult{Disposition: agent.InputStartedTurn})
	require.NoError(t, err)
	require.True(t, queued.ActiveTurn)
	require.Empty(t, queued.Items)
	inspection, err := svc.inspectAgentRestart(t.Context(), row.ID)
	require.NoError(t, err)
	assert.False(t, inspection.Snapshot.TurnActive)
	assert.True(t, inspection.Snapshot.OtherWork)
	challenge := restartRPC(t, d, row.ID, nil).GetConfirmationRequired()
	require.True(t, challenge.GetOtherWork())
	assert.Equal(t, 1, starts.count())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	require.NotNil(t, restartRPC(t, d, row.ID, challenge).GetRestarted().GetActiveStatus())
}

func TestRestartAgentRefusesGuardBeforeChallenge(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "guarded", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	starts.sinkOf(1).SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	svc.Output.WaitActivityRefreshes()
	guard, err := svc.InputQueue.BeginInputRecovery(t.Context(), row.ID)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, guard.FinishInputRecovery(t.Context(), false, pauseLogin))
	}()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.errors[0].reason)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	assert.False(t, requireAgentRow(t, svc, row.ID).RestartResume)
}

type restartQueuePublication struct {
	*testResponseWriter
	onSnapshot func(*leapmuxv1.AgentInputQueueSnapshot)
}

func (w *restartQueuePublication) SendStream(ctx context.Context, stream *leapmuxv1.InnerStreamMessage) error {
	var response leapmuxv1.WatchEventsResponse
	if proto.Unmarshal(stream.GetPayload(), &response) == nil {
		if snapshot := response.GetAgentEvent().GetInputQueueChanged().GetSnapshot(); snapshot != nil {
			w.onSnapshot(snapshot)
		}
	}
	return w.testResponseWriter.SendStream(ctx, stream)
}

func TestRestartAgentReplacementExitDuringSettlement(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "settling", "thread")
	ctx := testutil.DeadlineContext(t)
	var triggered atomic.Bool
	var exitErr error
	watch := &restartQueuePublication{testResponseWriter: newTestWriter(), onSnapshot: func(queue *leapmuxv1.AgentInputQueueSnapshot) {
		if queue.PauseReason != leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED ||
			starts.count() != 1 || !triggered.CompareAndSwap(false, true) {
			return
		}
		process := starts.fake(0)
		process.stopOnce.Do(func() { close(process.stopped) })
		exitErr = svc.Agents.WaitForAgentExit(ctx, row.ID)
	}}
	registerAgentWatch(svc, "queue-release", row.ID, watch)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.True(t, triggered.Load())
	require.NoError(t, exitErr)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	assert.NotEmpty(t, requireAgentRow(t, svc, row.ID).StartupError)
	snapshot, found := svc.AgentStartup.readSnapshot(row.ID)
	assert.True(t, found)
	assert.NotEmpty(t, snapshot.startupError)
	assert.False(t, svc.Agents.AgentAlive(row.ID))
	queue, err := svc.InputQueue.Snapshot(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, pauseStopped, queue.PauseReason)
}

func TestRestartAgentReturnsLatestHandle(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "moved-during-readiness", "thread")
	starts.prepareFor = func(int) func(int) error {
		return func(int) error {
			starts.sinkOf(1).UpdateSessionHandle("current-handle")
			return nil
		}
	}
	reply := restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus()
	require.NotNil(t, reply)
	assert.Equal(t, "thread", reply.AgentSessionId)
	assert.Equal(t, "current-handle", requireAgentRow(t, svc, row.ID).ResumeHandle)
	assert.Equal(t, "current-handle", reply.ResumeHandle)
}

func TestRestartAgentInterruptionDuringFailureWrite(t *testing.T) {
	t.Parallel()
	for _, interrupt := range []string{"close", "archive", "store fault"} {
		t.Run(interrupt, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "interrupted", "thread")
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, assert.AnError
			}
			var failures atomic.Int32
			record := svc.Watchers.recordAgentFact
			svc.Watchers.recordAgentFact = func(id string, input semanticevents.AgentFactInput) {
				if id == row.ID && input.Status != nil && input.Status.Status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
					failures.Add(1)
				}
				record(id, input)
			}
			var injected atomic.Bool
			useRestartSQLiteConnections(t, svc, func(raw any) error {
				return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
					if action == sqlite.AuthUpdate && table == "agents" && column == "startup_error" && injected.CompareAndSwap(false, true) {
						switch interrupt {
						case "close":
							svc.AgentStartup.cancelAndClear(row.ID, keepWorktreeOnClose)
						case "archive":
							svc.AgentStartup.cancelForArchive(row.ID)
						case "store fault":
							return sqlite.AuthorizerDeny
						}
					}
					return sqlite.AuthorizerOK
				})
			})
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
			require.Empty(t, w.responses)
			require.Len(t, w.errors, 1)
			_, found := svc.AgentStartup.readSnapshot(row.ID)
			if interrupt == "store fault" {
				assert.True(t, found)
				assert.EqualValues(t, 1, failures.Load())
				assert.EqualValues(t, codes.Internal, w.errors[0].code)
				assert.Equal(t, "the Worker could not save the restart failure", w.errors[0].message)
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
			} else {
				assert.False(t, found)
				assert.Zero(t, failures.Load())
				assert.Empty(t, requireAgentRow(t, svc, row.ID).StartupError)
				assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.errors[0].reason)
			}
		})
	}
}

type restartAdmissionCancelContext struct {
	context.Context
	armed  atomic.Bool
	cancel func()
}

func (ctx *restartAdmissionCancelContext) Err() error {
	err := ctx.Context.Err()
	if ctx.armed.Swap(false) {
		ctx.cancel()
	}
	return err
}

func TestRestartAgentCancellationAtFinalOwnerCheck(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "canceled-before-admission", "")
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &restartAdmissionCancelContext{Context: base}
	ctx.cancel = func() {
		cancel()
		svc.ownerChangeMu.Unlock()
	}
	read := svc.getAgentByIDFn
	svc.getAgentByIDFn = func(readCtx context.Context, id string) (db.Agent, error) {
		if id == row.ID && base.Err() == nil && svc.AgentStartup.hasUnfinishedClaim(row.ID) &&
			svc.Output.transcriptMutationMutex(row.ID).writerAdmissions.Load() > 0 {
			svc.ownerChangeMu.Lock()
			ctx.armed.Store(true)
		}
		return read(readCtx, id)
	}
	var startsPublished atomic.Int32
	record := svc.Watchers.recordAgentFact
	svc.Watchers.recordAgentFact = func(id string, input semanticevents.AgentFactInput) {
		if id == row.ID && input.Status != nil && input.Status.Status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTING {
			startsPublished.Add(1)
		}
		record(id, input)
	}
	reply, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
	require.ErrorIs(t, base.Err(), context.Canceled, "the final owner check must have been interrupted")
	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, reply)
	assert.Zero(t, starts.count())
	assert.Zero(t, startsPublished.Load())
}

func TestRestartAgentShutdownDuringFailureWrite(t *testing.T) {
	t.Parallel()
	svc, d, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "shutdown-during-failure", "thread")
	const prior = "prior saved diagnostic"
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET startup_error = ? WHERE id = ?", prior, row.ID)
	require.NoError(t, err)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	var failures atomic.Int32
	record := svc.Watchers.recordAgentFact
	svc.Watchers.recordAgentFact = func(id string, input semanticevents.AgentFactInput) {
		if id == row.ID && input.Status != nil && input.Status.Status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
			failures.Add(1)
		}
		record(id, input)
	}
	writing, finishWrite := make(chan struct{}), make(chan struct{})
	releaseWrite := sync.OnceFunc(func() { close(finishWrite) })
	defer releaseWrite()
	var held atomic.Bool
	useRestartSQLiteConnections(t, svc, func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthUpdate && table == "agents" && column == "startup_error" && held.CompareAndSwap(false, true) {
				close(writing)
				<-finishWrite
			}
			return sqlite.AuthorizerOK
		})
	})
	w := newTestWriter()
	restarted := make(chan struct{})
	go func() {
		defer close(restarted)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	}()
	testutil.Receive(t, writing, "the startup failure write")
	shutdown := make(chan struct{})
	go func() { defer close(shutdown); svc.Shutdown() }()
	testutil.RequireEventually(t, func() bool {
		svc.AgentStartup.mu.Lock()
		defer svc.AgentStartup.mu.Unlock()
		return svc.AgentStartup.promptsClosed
	}, "shutdown retires the manual claim")
	releaseWrite()
	testutil.Receive(t, restarted, "interrupted restart")
	testutil.Receive(t, shutdown, "Worker shutdown")
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Equal(t, prior, requireAgentRow(t, svc, row.ID).StartupError)
	assert.Zero(t, failures.Load())
}
