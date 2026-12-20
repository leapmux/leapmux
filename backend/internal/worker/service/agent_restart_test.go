package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/pathutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func manualRestartFixture(t *testing.T, options ...setupOption) (*Service, *testServiceDispatcher, *recoveryStarts) {
	t.Helper()
	svc, d, starts := newInputRecoveryFixture(t, nil, options...)
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
			if opts.ResumeOutput != nil {
				id := opts.Session.ResumeID()
				if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: id, ObservedID: id}); err != nil {
					return nil, err
				}
			}
			return starts.start(ctx, opts, destination)
		})
	}
	return svc, d, starts
}

func restartRPC(t *testing.T, d testRPCDispatcher, id string, approval *leapmuxv1.AgentRestartConfirmation) *leapmuxv1.RestartAgentResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id, Approval: approval}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	return decodeQueueResponse(t, w, &leapmuxv1.RestartAgentResponse{})
}

func TestRestartAgentWarningsBelongToSuccess(t *testing.T) {
	t.Parallel()
	desc := (&leapmuxv1.RestartAgentResponse{}).ProtoReflect().Descriptor()
	require.Equal(t, 2, desc.Fields().Len())
	require.Equal(t, 2, desc.Oneofs().ByName("result").Fields().Len())
	success := desc.Fields().ByName("restarted").Message()
	require.NotNil(t, success.Fields().ByName("active_status"))
	require.NotNil(t, success.Fields().ByName("identity_pending"))
	require.NotNil(t, success.Fields().ByName("paused_child_ids"))
}

func TestRestartAgentSession(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "empty", "thread-a")
	for i := range 2 {
		reply := restartRPC(t, d, row.ID, nil)
		require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, reply.GetRestarted().GetActiveStatus().GetStatus())
		assert.False(t, reply.GetRestarted().GetIdentityPending())
		assert.Equal(t, "thread-a", starts.launches()[i])
	}
	assert.True(t, starts.fake(0).wasStopped())
	assert.False(t, starts.fake(1).wasStopped())
	after, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.True(t, after.RestartResume)
	assert.Zero(t, after.Resumed)
	assert.Equal(t, row.MessageSeqHwm, after.MessageSeqHwm)
}

func TestRestartAgentRetry(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "failed", "thread-a")
	start := svc.startAgentFn
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		assert.Equal(t, "thread-a", opts.Session.ResumeID())
		return nil, assert.AnError
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	after, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, "thread-a", after.AgentSessionID)
	assert.NotEmpty(t, after.StartupError)
	assert.Equal(t, row.MessageSeqHwm, after.MessageSeqHwm)
	svc.startAgentFn = start
	reply := restartRPC(t, d, row.ID, nil)
	require.NotNil(t, reply.GetRestarted().GetActiveStatus())
	assert.Equal(t, []string{"thread-a"}, starts.launches())
	after, err = svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Empty(t, after.StartupError)
}
func TestRestartAgentInspection(t *testing.T) {
	t.Parallel()
	svc, d, starts := newInputRecoveryFixture(t, nil)
	const id = "inspect"
	seedRecoveryAgent(t, svc, id, "thread-a")
	inspect := func() *leapmuxv1.AgentRestartConfirmation {
		t.Helper()
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: id}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var reply leapmuxv1.InspectAgentRestartResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &reply))
		require.NotNil(t, reply.Snapshot)
		assert.Equal(t, id, reply.Snapshot.AgentId)
		assert.Equal(t, "thread-a", reply.Snapshot.AgentSessionId)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, reply.Snapshot.AgentProvider)
		return reply.Snapshot
	}
	stopped := inspect()
	assert.True(t, stopped.Stopped)
	assert.Zero(t, stopped.OutputGeneration)
	assert.Empty(t, stopped.ProcessInstanceId)
	assert.Zero(t, starts.count())
	require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
	svc.Output.WaitActivityRefreshes()
	before, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	idle := inspect()
	assert.False(t, idle.Stopped)
	assert.Positive(t, idle.OutputGeneration)
	assert.NotEmpty(t, idle.SessionLifetimeId)
	assert.NotEmpty(t, idle.ProcessInstanceId)
	assert.False(t, idle.TurnActive)
	assert.True(t, proto.Equal(idle, inspect()))
	after, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	starts.sinkOf(1).SetTurnState(agent.TurnState{Active: true, TurnSequence: 23}, 57)
	svc.Output.WaitActivityRefreshes()
	busy := inspect()
	assert.True(t, busy.TurnActive)
	assert.EqualValues(t, 23, busy.TurnSequence)
	assert.Equal(t, idle.ProcessInstanceId, busy.ProcessInstanceId)
	assert.Equal(t, 1, starts.count())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
}

func TestRestartAgentConfirmation(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "exit", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	old := starts.sinkOf(1)
	old.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 1)
	svc.Output.WaitActivityRefreshes()
	challenge := restartRPC(t, d, row.ID, nil).GetConfirmationRequired()
	require.True(t, challenge.GetTurnActive())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	old.AdoptNativeSession("thread")
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: challenge}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, w.errors[0].reason)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	next := restartRPC(t, d, row.ID, nil).GetConfirmationRequired()
	require.NotNil(t, next)
	require.NotNil(t, restartRPC(t, d, row.ID, next).GetRestarted().GetActiveStatus())
	assert.True(t, starts.fake(0).wasStopped())
	old.AdoptNativeSession("late")
	old.UpdateSessionHandle("late-file")
	after, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, "thread", after.AgentSessionID)
	assert.Empty(t, after.ResumeHandle)
}

func TestRestartAgentContinuity(t *testing.T) {
	t.Parallel()
	svc, _ := newInputRecoveryService(t, nil)
	row := seedRecoveryAgent(t, svc, "proof", "thread")
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{AgentID: row.ID, RequestID: "question", Payload: []byte(`{}`), NonBlocking: true, AgentSessionID: "thread"})
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, _ agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
			destination.AdoptNativeSession("wrong")
			destination.UpdateSessionHandle("wrong-file")
			return nil, assert.AnError
		})
	}
	_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
	require.Error(t, err)
	after, err := svc.Queries.GetAgentByID(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, "thread", after.AgentSessionID)
	assert.Empty(t, after.ResumeHandle)
	requireLookupControlRequest(t, t.Context(), svc.Output, row.ID, "question")
}

func TestRestartAgentDeferredSettings(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "raw", "thread")
	require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
	h := svc.AgentStartup.beginManualRestart(row.ID, func() {})
	require.NotNil(t, h)
	defer svc.AgentStartup.finishEntry(h)
	defer svc.AgentStartup.succeed(row.ID, h)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: row.ID, Content: `{"type":"user"}`}, w)
	assert.Len(t, w.errors, 1)
	assert.Equal(t, 1, starts.count())
}

func TestRestartAgentAccess(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "viewer", WorkingDir: t.TempDir(), AgentProvider: gatewayProvider}))
	for _, live := range []bool{false, true} {
		if live {
			svc.Agents.PutAgentForTest("viewer", gatewayTestViewer{})
		}
		_, err := svc.inspectAgentRestart(t.Context(), "viewer")
		require.ErrorIs(t, err, inputqueue.ErrConflict)
		_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: "viewer"})
		require.ErrorIs(t, err, inputqueue.ErrConflict)
		assert.Equal(t, live, svc.Agents.AgentAlive("viewer"))
	}
	const id = "access"
	seedRecoveryAgent(t, svc, id, "session")
	for _, inspect := range []bool{true, false} {
		call := func(caller channel.Caller, target string, allow bool, want int32) {
			t.Helper()
			method := leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure
			var msg proto.Message = &leapmuxv1.RestartAgentRequest{AgentId: target, AllowSelf: allow}
			if inspect {
				method = leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure
				msg = &leapmuxv1.InspectAgentRestartRequest{AgentId: target}
			}
			payload, err := proto.Marshal(msg)
			require.NoError(t, err)
			w := newTestWriter()
			dispatchTestRequest(d, t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
			if want == 0 {
				require.Empty(t, w.errors)
				require.Len(t, w.responses, 1)
				return
			}
			require.Empty(t, w.responses)
			require.Len(t, w.errors, 1)
			assert.Equal(t, want, w.errors[0].code)
		}
		owner := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE))
		call(owner, "", false, codeInvalidArgument)
		call(owner, "missing", false, codeNotFound)
		call(channel.LocalAgentCaller(userid.MustNew("other")), id, true, codePermissionDenied)
		call(channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_READ)), id, true, codePermissionDenied)
		owner.SourceTabID = id
		if inspect {
			call(owner, id, false, 0)
		} else {
			call(owner, id, false, codeFailedPrecondition)
		}
		assert.Zero(t, starts.count())
		call(owner, id, true, 0)
	}
	require.Equal(t, 1, starts.count())
}

func TestRestartAgentLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "busy"
	seedRecoveryAgent(t, svc, id, "session")
	ctx := testutil.DeadlineContext(t)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	starts.prepareFor = func(int) func(int) error { return func(int) error { close(entered); <-release; return nil } }
	done := make(chan error, 1)
	go func() { _, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: id}); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	snap, _ := svc.AgentStartup.readSnapshot(id)
	assert.True(t, snap.manualRestart)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, snap.status)
	_, err := svc.InputQueue.SetPaused(ctx, id, false)
	assert.ErrorIs(t, err, inputqueue.ErrPlannedRestart)
	unblock()
	require.NoError(t, <-done)
	assert.Equal(t, 1, starts.count())
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(id))
}

func TestRestartAgentIPC(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	recorder := &agentIPCRecorder{}
	svc.ControlIPC = recorder
	const id = "socket"
	seedRecoveryAgent(t, svc, id, "thread")
	restartRPC(t, d, id, nil)
	restartRPC(t, d, id, nil)
	assert.Equal(t, 2, recorder.mints)
	assert.True(t, starts.fake(0).wasStopped())
	recorder.failWith = assert.AnError
	_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.Error(t, err)
	assert.Equal(t, 2, starts.count())
	assert.True(t, starts.fake(1).wasStopped())
}

func TestRestartAgentQueue(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "paused"
	seedRecoveryAgent(t, svc, id, "thread")
	_, err := svc.InputQueue.SetPaused(t.Context(), id, true)
	require.NoError(t, err)
	enqueueRecoveryInput(t, svc, id, "queued")
	restartRPC(t, d, id, nil)
	held, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, held.PauseReason)
	require.Len(t, held.Items, 1)
	assert.Equal(t, "queued", held.Items[0].ID)
	sent, _ := starts.fake(0).sent()
	assert.Empty(t, sent)
	_, err = svc.InputQueue.SetPaused(t.Context(), id, false)
	require.NoError(t, err)
	waitForMessageCount(t, svc, id, 1)
	sent, _ = starts.fake(0).sent()
	assert.Equal(t, []string{"continue"}, sent)
}

func TestRestartAgentLogin(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "auth"
	starts.prepareFor = func(launch int) func(int) error {
		if launch <= 2 {
			return func(int) error { return fmtRestartRequired() }
		}
		return nil
	}
	seedRecoveryAgent(t, svc, id, "thread")
	enqueueRecoveryInput(t, svc, id, "queued")
	recoveryQueuedItem(t, svc, id, "queued")
	old := svc.inputProcessRecovery(id)
	require.NotNil(t, old)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_LOGIN_REQUIRED, w.errors[0].reason)
	assert.ErrorIs(t, svc.recoverAgentInputProcess(id, old), inputqueue.ErrConflict)
	assert.False(t, starts.fake(1).wasStopped())
	held, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, pauseLogin, held.PauseReason)
	require.NotNil(t, svc.inputProcessRecovery(id))
	approveRecoveryInput(t, svc, id)
	waitForMessageCount(t, svc, id, 1)
	assert.Equal(t, []string{"", "thread", "thread"}, starts.launches())
}

func TestRestartAgentOptions(t *testing.T) {
	t.Parallel()
	svc, d, _ := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "directories", "thread")
	additional := pathutil.Canonicalize(t.TempDir())
	dirs, err := json.Marshal([]string{additional})
	require.NoError(t, err)
	count, err := svc.Queries.SetAgentDirectories(t.Context(), db.SetAgentDirectoriesParams{ID: row.ID, AdditionalDirs: string(dirs)})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	start := svc.startAgentFn
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		assert.Equal(t, row.WorkingDir, opts.WorkingDir)
		assert.Equal(t, []string{additional}, opts.AdditionalDirs)
		return start(ctx, opts, sink)
	}
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	_, err = svc.Queries.SetAgentDirectories(t.Context(), db.SetAgentDirectoriesParams{ID: row.ID, AdditionalDirs: "[1]"})
	require.NoError(t, err)
	_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
	require.Error(t, err)
	assert.True(t, svc.Agents.AgentAlive(row.ID))
}

// A manual restart can fail after a login issue and leave no live
// registration. The user still needs an explicit way to clear the session.
func TestRestartAgentLoginClearAfterFailedLaunch(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	const id = "login-clear"
	starts.prepareFor = staleFirstInputPreparation
	seedRecoveryAgent(t, svc, id, "thread")
	enqueueRecoveryInput(t, svc, id, "held")
	recoveryQueuedItem(t, svc, id, "held")
	require.NotNil(t, svc.inputProcessRecovery(id))
	// The user removes their original message before choosing to clear.
	_, err := svc.InputQueue.Delete(t.Context(), id, "held")
	require.NoError(t, err)
	start := svc.startAgentFn
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	_, err = svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.ErrorIs(t, err, assert.AnError)
	require.False(t, svc.Agents.HasAgent(id))
	require.Nil(t, svc.inputProcessRecovery(id))
	svc.startAgentFn = start
	_, err = svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "clear", AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, Text: "/clear"})
	require.NoError(t, err)
	snap, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, snap.Items, 1)
	require.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, snap.Items[0].Kind)
	assert.True(t, snap.Paused)
	assert.Equal(t, pauseStopped, snap.PauseReason)
	assert.Nil(t, svc.queueSnapshotProto(snap).ProcessRecovery)
	assert.Equal(t, 1, starts.count())
	_, err = svc.InputQueue.SetPaused(t.Context(), id, false)
	require.NoError(t, err)
	messages := waitForMessageCount(t, svc, id, 2)
	assert.Equal(t, "clear", messages[0].ID)
	row := requireAgentRow(t, svc, id)
	assert.Empty(t, row.AgentSessionID)
	assert.Empty(t, row.StartupError)
	assert.Equal(t, []string{"", ""}, starts.launches())
}

func TestRestartAgentLateProof(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	const id = "late"
	seedRecoveryAgent(t, svc, id, "thread")
	var proof *agent.ResumeOutput
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.Agent, error) {
			proof = opts.ResumeOutput
			proof.AwaitFirstInput()
			return starts.start(ctx, opts, services)
		})
	}
	exited := make(chan struct{})
	svc.Agents.SetOnExit(func(exit agent.ProcessExit) { svc.HandleAgentProcessExit(exit); close(exited) })
	reply := restartRPC(t, d, id, nil)
	require.True(t, reply.GetRestarted().GetIdentityPending())
	require.False(t, proof.SettingsReady())
	require.Error(t, proof.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "wrong"}))
	starts.fake(0).Stop()
	<-exited
	row := requireAgentRow(t, svc, id)
	assert.Equal(t, "thread", row.AgentSessionID)
	assert.NotEmpty(t, row.StartupError)
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED, deriveAgentStatus(&row, svc.agentLivenessOf(&row)).status)
}

func TestRestartAgentShutdown(t *testing.T) {
	t.Parallel()
	svc, _, _ := manualRestartFixture(t)
	const id = "shutdown"
	seedRecoveryAgent(t, svc, id, "thread")
	entered := make(chan struct{})
	svc.startAgentFn = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
		done <- err
	}()
	<-entered
	svc.AgentStartup.cancelPendingPromptsForShutdown()
	require.Error(t, <-done)
	assert.Empty(t, requireAgentRow(t, svc, id).StartupError)
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(id))
}

func TestRestartAgentCreation(t *testing.T) {
	for _, state := range []int64{creationPending, creationPublished} {
		t.Run(leapmuxv1.TabCreationState(state).String(), func(t *testing.T) {
			svc, d, starts := manualRestartFixture(t)
			const id = "uncommitted"
			repository := initRepo(t)
			ctx := t.Context()
			seedTranscriptSource(t, svc, id, repository, "thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
			row := requireAgentRow(t, svc, id)
			key := db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: id}
			committed, err := svc.readTabCreationIdentity(ctx, key)
			require.NoError(t, err)
			require.Equal(t, creationCommitted, committed.State)
			_, err = svc.DB.ExecContext(ctx, "UPDATE tab_creations SET state = ? WHERE user_id = ? AND worker_id = ? AND tab_id = ?",
				state, key.UserID, key.WorkerID, id)
			require.NoError(t, err)
			var publications, resolutions atomic.Int32
			svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				publications.Add(1)
				return nil, assert.AnError
			}
			svc.ResolveTabPublication = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
				resolutions.Add(1)
				return nil, assert.AnError
			}
			ipc := &agentIPCRecorder{}
			svc.ControlIPC = ipc
			trace := filepath.Join(t.TempDir(), "git.json")
			t.Setenv("GIT_TRACE2_EVENT", trace)
			for _, inspect := range []bool{true, false} {
				w := newTestWriter()
				if inspect {
					dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: id}, w)
				} else {
					dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, w)
				}
				require.Len(t, w.errors, 1)
				assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
				assert.Contains(t, w.errors[0].message, "no committed creation")
			}
			_, err = os.Stat(trace)
			require.ErrorIs(t, err, os.ErrNotExist)
			after, err := svc.Queries.GetTabCreation(ctx, key)
			require.NoError(t, err)
			assert.Equal(t, state, after.State)
			assert.Equal(t, row, requireAgentRow(t, svc, id))
			assert.Zero(t, publications.Load())
			assert.Zero(t, resolutions.Load())
			assert.Zero(t, starts.count())
			assert.Zero(t, ipc.mints)
			require.ErrorContains(t, svc.awaitAgentCreationCheckpoint(id), "decode tab creation recovery inputs")
		})
	}
}

func TestRestartAgentSemanticStatus(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	const id = "semantic"
	seedRecoveryAgent(t, svc, id, "thread")
	starts.prepareFor = func(int) func(int) error {
		return func(int) error {
			row := requireAgentRow(t, svc, id)
			starts.sinkOf(1).BroadcastStatusActive(row.AgentSessionID)
			assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, deriveAgentStatus(&row, svc.agentLivenessOf(&row)).status)
			return nil
		}
	}
	reply, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: id})
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, reply.GetRestarted().GetActiveStatus().GetStatus())
}

func TestRestartAgentChildReadiness(t *testing.T) {
	t.Parallel()
	svc, d, _ := manualRestartFixture(t)
	const id = "parent"
	row := seedRecoveryAgent(t, svc, id, "thread")
	sink := newTestRootOutputSink(t, svc.Output, id, row.AgentProvider)
	child, err := sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: "task", Title: "Child", RegistryRole: bgtask.RoleChildTask})
	require.NoError(t, err)
	_, err = svc.InputQueue.Pause(t.Context(), child, pauseStopped)
	require.NoError(t, err)
	store := inputqueue.NewStore(svc.DB, nil)
	_, err = store.Enqueue(t.Context(), inputqueue.NewItem{AgentID: child, ID: "queued", Text: "child", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	reply := restartRPC(t, d, id, nil)
	assert.Equal(t, []string{child}, reply.GetRestarted().GetPausedChildIds())
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), child)
	require.NoError(t, err)
	assert.Equal(t, pauseStopped, snapshot.PauseReason)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
}

func TestRestartAgentHostedReadError(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "check-host", "thread")
	read := fixtureTabCreationIdentity(svc)
	lookups := 0
	svc.readTabCreationIdentityFn = func(ctx context.Context, k db.GetTabCreationParams) (db.TabCreation, error) {
		lookups++
		if lookups == 2 {
			return db.TabCreation{}, assert.AnError
		}
		return read(ctx, k)
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Internal), w.errors[0].code)
	assert.Zero(t, starts.count())
}

func TestRestartAgentInspectionActivity(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"cold cache", "cold fault", "hidden", "root prompt", "child prompt", "pending shell", "wake", "mutating", "changed provider", "changed sequence", "stopped copy"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			svc, d, starts := manualRestartFixture(t)
			const id = "observe"
			row := seedRecoveryAgent(t, svc, id, "thread")
			ctx := t.Context()
			if kind == "stopped copy" {
				other := seedRecoveryAgent(t, svc, "another", "thread-b")
				approval, err := svc.inspectAgentRestart(ctx, other.ID)
				require.NoError(t, err)
				_, err = svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: id, Approval: approval.Snapshot})
				var failure *replacementError
				require.ErrorAs(t, err, &failure)
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, failure.reason)
				assert.Zero(t, starts.count())
				return
			}
			require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			original, err := svc.inspectAgentRestart(ctx, id)
			require.NoError(t, err)
			sink := starts.sinkOf(1)
			switch kind {
			case "cold cache", "cold fault", "pending shell", "hidden":
				require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "running", Kind: bgtask.KindShell, Status: bgtask.StatusPending}))
				if kind == "hidden" {
					for i := range bgtask.MaxTasks {
						key := fmt.Sprintf("shell-%d", i)
						require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: key, Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
						require.NoError(t, sink.CloseBackgroundTask(key, bgtask.StatusSucceeded))
					}
				}
				svc.Output.WaitActivityRefreshes()
				if kind == "cold cache" || kind == "cold fault" {
					cache := svc.Output.bgTaskCache(id)
					cache.Mu.Lock()
					cache.seeded = false
					cache.Mu.Unlock()
					if kind == "cold fault" {
						svc.Output.queries = db.New(workingBackgroundTaskReadFault{DBTX: svc.DB})
						_, err = svc.inspectAgentRestart(ctx, id)
						require.ErrorIs(t, err, assert.AnError)
						svc.Output.queries = svc.Queries
						assert.Zero(t, starts.fake(0).stopCalls.Load())
						return
					}
					check, err := svc.inspectAgentRestart(ctx, id)
					require.NoError(t, err)
					assert.True(t, check.Snapshot.BackgroundWork)
					cache.Mu.Lock()
					assert.False(t, cache.seeded)
					cache.Mu.Unlock()
				}
			case "root prompt", "child prompt":
				owner := id
				if kind == "child prompt" {
					owner, err = sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: "child", Title: "child", RegistryRole: bgtask.RoleChildTask})
					require.NoError(t, err)
				}
				createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{AgentID: owner, RequestID: "prompt", Payload: []byte("{}")})
			case "wake":
				sink.SetTurnState(agent.TurnState{WakeupPending: true}, 1)
			case "mutating":
				_, _, unlock := svc.Output.lockControlMutationLease(id, id, false)
				_, err := svc.inspectAgentRestart(ctx, id)
				unlock()
				require.ErrorIs(t, err, errRestartActivity)
				return
			case "changed provider":
				original.Snapshot.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
			case "changed sequence":
				sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
			}
			svc.Output.WaitActivityRefreshes()
			before, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			if kind != "changed provider" {
				observed := restartRPC(t, d, id, nil).GetConfirmationRequired()
				require.NotNil(t, observed)
				switch kind {
				case "root prompt", "child prompt":
					assert.True(t, observed.PromptPending)
				case "wake":
					assert.True(t, observed.OtherWork)
				case "changed sequence":
					assert.True(t, observed.TurnActive)
				default:
					assert.True(t, observed.BackgroundWork)
				}
			}
			_, err = svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: id, Approval: original.Snapshot})
			var failure *replacementError
			require.ErrorAs(t, err, &failure)
			assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, failure.reason)
			assert.Zero(t, starts.fake(0).stopCalls.Load())
			assert.Equal(t, row.RestartResume, requireAgentRow(t, svc, id).RestartResume)
			after, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before.Revision, after.Revision)
		})
	}
}

type restartRouteProvider struct {
	*recordingChildSteererAgent
	prepare func() error
}

func (p *restartRouteProvider) ChildRouteReady(key string) bool  { return key == "available" }
func (p *restartRouteProvider) PrepareInputProcess() error       { return p.prepare() }
func (*restartRouteProvider) InputProcessRecoveryRequired() bool { return false }

func TestRestartAgentChildReadinessLateRoutes(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	ctx := testutil.DeadlineContext(t)
	seedTranscriptSource(t, svc, "parent-late", t.TempDir(), "thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, false)
	row := requireAgentRow(t, svc, "parent-late")
	sink := newTestRootOutputSink(t, svc.Output, row.ID, row.AgentProvider)
	children := map[string]string{}
	for _, key := range []string{"available", "missing", "late", "manual", "empty"} {
		id, err := sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: key, Title: key, RegistryRole: bgtask.RoleChildTask})
		require.NoError(t, err)
		children[key] = id
		require.NoError(t, sink.CloseBackgroundTask(key, bgtask.StatusSucceeded))
		if key == "late" {
			continue
		}
		if key == "manual" {
			_, err = svc.InputQueue.SetPaused(ctx, id, true)
		} else {
			_, err = svc.InputQueue.Pause(ctx, id, pauseStopped)
		}
		require.NoError(t, err)
		if key != "empty" {
			enqueueRecoveryInput(t, svc, id, "input-"+key)
		}
	}
	var provider *recordingChildSteererAgent
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, services, func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.Agent, error) {
			if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"}); err != nil {
				return nil, err
			}
			inner, err := starts.start(ctx, opts, services)
			if err != nil {
				return nil, err
			}
			provider = &recordingChildSteererAgent{Agent: inner}
			return &restartRouteProvider{recordingChildSteererAgent: provider, prepare: func() error {
				enqueueRecoveryInput(t, svc, children["late"], "late-input")
				assert.Empty(t, provider.sentChildInputs())
				return nil
			}}, nil
		})
	}
	reply := restartRPC(t, d, row.ID, nil)
	want := []string{children["late"], children["missing"]}
	slices.Sort(want)
	assert.Equal(t, want, reply.GetRestarted().GetPausedChildIds())
	testutil.AssertEventually(t, func() bool { return len(provider.sentChildInputs()) != 0 }, "the restored route receives its input")
	assert.Equal(t, []string{"available:continue"}, provider.sentChildInputs())
	for _, key := range []string{"late", "missing", "manual", "empty"} {
		snapshot, err := svc.InputQueue.Snapshot(ctx, children[key])
		require.NoError(t, err)
		if key == "manual" {
			assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, snapshot.PauseReason)
		} else {
			assert.Equal(t, pauseStopped, snapshot.PauseReason)
		}
		if key == "empty" {
			assert.Empty(t, snapshot.Items)
		} else {
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
		}
	}
}

type restartTreeRead struct {
	db.DBTX
	reads       atomic.Int32
	beforeFinal func()
}

func (s *restartTreeRead) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "-- name: ListAgentTreeIDs :many") && s.reads.Add(1) == 3 {
		s.beforeFinal()
	}
	return s.DBTX.QueryContext(ctx, query, args...)
}

func TestRestartAgentLateActivity(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"turn", "prompt", "background", "same ID", "different ID", "cancellation"} {
		for _, reviewed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s reviewed=%t", change, reviewed), func(t *testing.T) {
				t.Parallel()
				svc, _, starts := manualRestartFixture(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				const id = "late-work"
				seedRecoveryAgent(t, svc, id, "thread")
				require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
				svc.Output.WaitActivityRefreshes()
				before, err := svc.inspectAgentRestart(ctx, id)
				require.NoError(t, err)
				request := &leapmuxv1.RestartAgentRequest{AgentId: id}
				if reviewed {
					request.Approval = before.Snapshot
				}
				sink := starts.sinkOf(1)
				store := &restartTreeRead{DBTX: svc.DB, beforeFinal: func() {
					switch change {
					case "turn":
						sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 8}, 7)
					case "prompt":
						createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{AgentID: id, RequestID: "approval", Payload: []byte("{}")})
					case "background":
						require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "late", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
					case "same ID":
						sink.AdoptNativeSession("thread")
					case "different ID":
						sink.AdoptNativeSession("other")
					case "cancellation":
						cancel()
					}
					svc.Output.WaitActivityRefreshes()
				}}
				svc.Queries = db.New(store)
				result, err := svc.restartAgent(ctx, request)
				require.GreaterOrEqual(t, store.reads.Load(), int32(3))
				switch change {
				case "same ID", "cancellation":
					require.Error(t, err)
				case "different ID":
					if !reviewed {
						require.ErrorIs(t, err, errRestartActivity)
						break
					}
					var refusal *replacementError
					require.ErrorAs(t, err, &refusal)
					assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, refusal.reason)
				default:
					if reviewed {
						var refusal *replacementError
						require.ErrorAs(t, err, &refusal)
						assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, refusal.reason)
					} else {
						require.NoError(t, err)
						require.NotNil(t, result.GetConfirmationRequired())
						assert.Empty(t, result.GetRestarted().GetPausedChildIds())
					}
				}
				assert.Equal(t, 1, starts.count())
				assert.Zero(t, starts.fake(0).stopCalls.Load())
				assert.False(t, svc.AgentStartup.hasUnfinishedClaim(id))
				row := requireAgentRow(t, svc, id)
				assert.False(t, row.RestartResume)
				assert.Zero(t, row.Resumed)
				snapshot, err := svc.InputQueue.Snapshot(t.Context(), id)
				require.NoError(t, err)
				assert.False(t, snapshot.Paused)
			})
		}
	}
}

func TestRestartAgentApprovalShape(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "snapshot", "native")
	for _, stopped := range []bool{true, false} {
		if !stopped {
			require.NoError(t, svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart))
			svc.Output.WaitActivityRefreshes()
		}
		before, err := svc.inspectAgentRestart(t.Context(), row.ID)
		require.NoError(t, err)
		invalid := []func(*leapmuxv1.AgentRestartConfirmation){
			func(a *leapmuxv1.AgentRestartConfirmation) { a.OutputGeneration = -1 },
			func(a *leapmuxv1.AgentRestartConfirmation) { a.AgentProvider = 999999 },
			func(a *leapmuxv1.AgentRestartConfirmation) { a.AgentProvider = 0 },
			func(a *leapmuxv1.AgentRestartConfirmation) { a.Stopped = !a.Stopped },
			func(a *leapmuxv1.AgentRestartConfirmation) { a.AgentId = "" },
		}
		if stopped {
			invalid = append(invalid, func(a *leapmuxv1.AgentRestartConfirmation) { a.OtherWork = true }, func(a *leapmuxv1.AgentRestartConfirmation) { a.TurnSequence = 1 })
		} else {
			invalid = append(invalid, func(a *leapmuxv1.AgentRestartConfirmation) { a.OutputGeneration = 0 }, func(a *leapmuxv1.AgentRestartConfirmation) { a.SessionLifetimeId = "" }, func(a *leapmuxv1.AgentRestartConfirmation) { a.ProcessInstanceId = "" })
		}
		for _, edit := range invalid {
			snapshot := proto.CloneOf(before.Snapshot)
			edit(snapshot)
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: snapshot}, w)
			require.Len(t, w.errors, 1)
			assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		}
		before.Snapshot.OutputGeneration = math.MaxInt64
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID, Approval: before.Snapshot}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_STALE, w.errors[0].reason)
	}
	require.Equal(t, 1, starts.count())
	assert.Zero(t, starts.fake(0).stopCalls.Load())
}
