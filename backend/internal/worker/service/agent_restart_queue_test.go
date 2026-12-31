package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"
)

func TestRestartAgentQueuePublicGuard(t *testing.T) {
	t.Parallel()
	for _, state := range []leapmuxv1.AgentInputState{
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN,
	} {
		t.Run(state.String(), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			svc, d, starts := manualRestartFixture(t)
			const id = "guarded"
			seedRecoveryAgent(t, svc, id, "thread")
			require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
			_, err := svc.InputQueue.Pause(ctx, id, pauseStopped)
			require.NoError(t, err)
			enqueueRecoveryInput(t, svc, id, "before")
			if state != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED {
				reason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED
				if state == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN {
					reason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN
				}
				_, err = svc.DB.ExecContext(ctx, "UPDATE agent_input_queue_items SET state=?,error='previous failure' WHERE agent_id=? AND id=?", state, id, "before")
				require.NoError(t, err)
				_, err = svc.InputQueue.Pause(ctx, id, reason)
				require.NoError(t, err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			launch := svc.startAgentFn
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				close(entered)
				<-release
				return launch(ctx, opts, sink)
			}
			done := make(chan struct{})
			restart := newTestWriter()
			go func() {
				defer close(done)
				dispatchWithContext(d, ctx, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: id}, restart)
			}()
			defer func() { unblock(); testutil.Receive(t, done, "restart completion") }()
			testutil.Receive(t, entered, "restart launch after old process exit")
			require.False(t, svc.Agents.HasAgent(id))
			enqueue := func(inputID, text string, schedule time.Time) {
				w := newTestWriter()
				request := &leapmuxv1.EnqueueAgentInputRequest{AgentId: id, InputId: inputID, Text: text}
				if !schedule.IsZero() {
					request.ScheduledAt = schedule.UTC().Format(time.RFC3339)
				}
				request.Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
				dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, request, w)
				require.Empty(t, w.errors)
				require.Len(t, w.responses, 1)
			}
			enqueue("edited", "draft", time.Time{})
			_, _, _, err = svc.InputQueue.BeginEdit(ctx, id, "edited", "owner", false)
			require.NoError(t, err)
			enqueue("scheduled", "later", time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC))
			before, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			for _, call := range []struct {
				method  string
				request proto.Message
			}{
				{leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: id}},
				{leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure, &leapmuxv1.RetryQueuedAgentInputRequest{AgentId: id, InputId: "before", ConfirmDeliveryUncertain: true}},
				{leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, &leapmuxv1.SteerQueuedAgentInputRequest{AgentId: id, InputId: "before"}},
				{leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, &leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: id, InputId: "before"}},
			} {
				w := newTestWriter()
				dispatch(d, call.method, call.request, w)
				require.Empty(t, w.responses, call.method)
				require.Len(t, w.errors, 1, call.method)
				assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code, call.method)
				assert.Contains(t, w.errors[0].message, "planned agent restart", call.method)
			}
			advance := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: id}, advance)
			require.Empty(t, advance.errors)
			advanced := decodeQueueResponse(t, advance, &leapmuxv1.AdvanceAgentInputQueueResponse{}).GetSnapshot()
			assertQueueUnchanged(t, advanced, svc.queueSnapshotProto(before))
			after, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			oldInputs, _ := starts.fake(0).sent()
			assert.Empty(t, oldInputs)

			unblock()
			testutil.Receive(t, done, "restart completion")
			require.Empty(t, restart.errors)
			require.NotNil(t, decodeQueueResponse(t, restart, &leapmuxv1.RestartAgentResponse{}).GetRestarted().GetActiveStatus())
			if state == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED {
				waitForMessageCount(t, svc, id, 1)
				sent, _ := starts.fake(1).sent()
				assert.Equal(t, []string{"continue"}, sent)
			} else {
				sent, _ := starts.fake(1).sent()
				assert.Empty(t, sent)
			}
			after, err = svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			if state != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED {
				require.Len(t, after.Items, 3)
				assert.Equal(t, "before", after.Items[0].ID)
				assert.Equal(t, state, after.Items[0].State)
				after.Items = after.Items[1:]
			}
			require.Len(t, after.Items, 2)
			assert.Equal(t, "edited", after.Items[0].ID)
			assert.Equal(t, "owner", after.Items[0].EditOwner)
			assert.Equal(t, "scheduled", after.Items[1].ID)
			require.NotNil(t, after.Items[1].ScheduledAt)
			assert.Equal(t, 2099, after.Items[1].ScheduledAt.Year())
		})
	}
}

type restartChildQueueAgent struct {
	*recoveryAgent
	children       *recordingChildSteererAgent
	stopBeforeExit func()
	routeReady     func(string) bool
	steer          func(string, agent.SteerRequest) (agent.NativeInputReceipt, error)
	send           func(string)
	calls          atomic.Int32
	crashed        atomic.Bool
}

func (a *restartChildQueueAgent) Stop() {
	if a.stopBeforeExit != nil {
		a.stopBeforeExit()
	}
	a.recoveryAgent.Stop()
}

func (*restartChildQueueAgent) SupportsSteering() bool { return true }

func (*restartChildQueueAgent) SteerInput(agent.SteerRequest) (agent.InputDelivery, error) {
	return agent.InputDelivery{}, agent.ErrSteeringUnsupported
}

func (a *restartChildQueueAgent) IsStopped() bool {
	return !a.crashed.Load() && a.recoveryAgent.IsStopped()
}

func (a *restartChildQueueAgent) crash() {
	a.crashed.Store(true)
	a.stopOnce.Do(func() { close(a.stopped) })
}

func (*restartChildQueueAgent) ChildSteerPolicy() agent.SteerPolicy {
	return agent.SteerPolicy{Disposition: agent.InputPendingEcho, SurvivesTurnEnd: true}
}

func (a *restartChildQueueAgent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	text, attachments := input.Text, input.Attachments
	if a.send != nil {
		a.send(text)
	}
	return a.recoveryAgent.SendInput(agent.Input{Text: text, Attachments: attachments})
}

func (a *restartChildQueueAgent) SendChildInput(key string, input agent.ChildInput) (agent.InputDelivery, error) {
	if a.send != nil {
		a.send(input.Content)
	}
	return a.children.SendChildInput(key, input)
}

func (a *restartChildQueueAgent) SteerChildInput(key string, request agent.SteerRequest) (agent.InputDelivery, error) {
	a.calls.Add(1)
	if a.steer != nil {
		return agent.InputPendingEcho.WithReceipt(a.steer(key, request))
	}
	return agent.InputDelivery{Disposition: agent.InputPendingEcho}, nil
}

func (*restartChildQueueAgent) ActiveChildTurnState(string) agent.TurnState {
	return agent.TurnState{}
}

func (a *restartChildQueueAgent) ChildRouteReady(key string) bool {
	return a.routeReady != nil && a.routeReady(key)
}

func addRestartQueueChild(t *testing.T, sink agent.ProviderServices, key string) string {
	t.Helper()
	id, err := sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: key, Title: key, RegistryRole: bgtask.RoleChildTask})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask(key, bgtask.StatusSucceeded))
	return id
}

func newRestartChildQueueFixture(t *testing.T, configure func(int, *restartChildQueueAgent)) (*Service, *testServiceDispatcher, db.Agent, *recoveryStarts) {
	t.Helper()
	svc, d, _ := setupTestService(t, retentionDatabase(t))
	svc.Agents.SetOnExit(svc.HandleAgentProcessExit)
	const id = "owner"
	seedTranscriptSource(t, svc, id, t.TempDir(), "thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, false)
	starts := &recoveryStarts{prepareFor: func(int) func(int) error { return nil }}
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			if opts.ResumeOutput != nil {
				if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: "thread", ObservedID: "thread"}); err != nil {
					return nil, err
				}
			}
			inner, err := starts.start(ctx, opts, sink)
			if err != nil {
				return nil, err
			}
			a := &restartChildQueueAgent{
				recoveryAgent: inner.(*recoveryAgent),
				children:      &recordingChildSteererAgent{Agent: inner},
			}
			configure(starts.count(), a)
			return a, nil
		})
	}
	return svc, d, requireAgentRow(t, svc, id), starts
}

func TestRestartAgentChildReadinessEchoAdmission(t *testing.T) {
	t.Parallel()
	for _, steerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("steer first %v", steerFirst), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var old *restartChildQueueAgent
			svc, d, root, starts := newRestartChildQueueFixture(t, func(launch int, a *restartChildQueueAgent) {
				if launch != 1 {
					return
				}
				old = a
				if steerFirst {
					a.steer = func(_ string, request agent.SteerRequest) (agent.NativeInputReceipt, error) {
						assert.NotEmpty(t, request.AttemptID)
						close(entered)
						<-release
						return agent.NativeInputReceipt{}, nil
					}
				} else {
					a.stopBeforeExit = sync.OnceFunc(func() { close(entered); <-release })
				}
			})
			require.NoError(t, svc.ensureAgentRunning(root.ID, resumeStoredSession, interactiveStart))
			child := addRestartQueueChild(t, starts.sinkOf(1), "echo-route")
			holdSettles(t, svc.Output).close()
			testutil.Receive(t, svc.Output.activityRefreshes.DoneChan(), "fixture activity settlement")
			enqueue := func() {
				_, err := svc.InputQueue.TurnStarted(ctx, child, true)
				require.NoError(t, err)
				enqueueRecoveryInput(t, svc, child, "echo")
			}
			sendSteer := func(w *testResponseWriter) {
				dispatch(d, leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, &leapmuxv1.SteerQueuedAgentInputRequest{AgentId: child, InputId: "echo"}, w)
			}
			if steerFirst {
				enqueue()
				w, done := newTestWriter(), make(chan struct{})
				go func() { defer close(done); sendSteer(w) }()
				defer func() { unblock(); testutil.Receive(t, done, "steer RPC completion") }()
				testutil.Receive(t, entered, "provider steer after echo reservation")
				refused := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, refused)
				require.Len(t, refused.errors, 1)
				assert.Equal(t, int32(codes.FailedPrecondition), refused.errors[0].code)
				assert.Zero(t, old.stopCalls.Load())
				unblock()
				testutil.Receive(t, done, "steer RPC result")
				require.Empty(t, w.errors)
				pending, err := svc.InputQueue.Snapshot(ctx, child)
				require.NoError(t, err)
				require.Len(t, pending.Items, 1)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, pending.Items[0].State)
				// The fake exits on its own, so the manager invokes the real crash callback.
				old.crash()
				require.NoError(t, svc.Agents.WaitForAgentExit(ctx, root.ID))
				after, err := svc.InputQueue.Snapshot(ctx, child)
				require.NoError(t, err)
				require.Len(t, after.Items, 1)
				assert.Equal(t, "echo", after.Items[0].ID)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, after.Items[0].State)
				assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN, after.PauseReason)
				assert.EqualValues(t, 1, old.calls.Load())
				return
			}
			restart, done := newTestWriter(), make(chan struct{})
			go func() {
				defer close(done)
				dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, restart)
			}()
			defer func() { unblock(); testutil.Receive(t, done, "restart RPC completion") }()
			testutil.Receive(t, entered, "restart admission before old process exit")
			enqueue()
			w := newTestWriter()
			sendSteer(w)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
			assert.Contains(t, w.errors[0].message, "planned agent restart")
			advance := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: child}, advance)
			require.Len(t, advance.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), advance.errors[0].code)
			assert.Contains(t, advance.errors[0].message, "planned agent restart")
			var attempt string
			require.NoError(t, svc.DB.QueryRowContext(ctx, "SELECT steer_attempt_id FROM agent_input_queue_items WHERE agent_id=? AND id=?", child, "echo").Scan(&attempt))
			assert.Empty(t, attempt)
			assert.Zero(t, old.calls.Load())
			unblock()
			testutil.Receive(t, done, "restart RPC result")
			require.Empty(t, restart.errors)
			reply := decodeQueueResponse(t, restart, &leapmuxv1.RestartAgentResponse{})
			require.NotNil(t, reply.GetRestarted().GetActiveStatus())
			assert.Equal(t, []string{child}, reply.GetRestarted().GetPausedChildIds())
			after, err := svc.InputQueue.Snapshot(ctx, child)
			require.NoError(t, err)
			require.Len(t, after.Items, 1)
			assert.Equal(t, "echo", after.Items[0].ID)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, after.Items[0].State)
			assert.Equal(t, pauseStopped, after.PauseReason)
		})
	}
}

// heldLateChildDispatch stops the real service adapter after the queue has
// committed its reservation and before the adapter checks the owner's claim.
type heldLateChildDispatch struct {
	db.DBTX
	id      string
	entered chan<- struct{}
	release <-chan struct{}
	held    atomic.Bool
}

func (q *heldLateChildDispatch) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetAgentBackgroundTaskByChildAgentID ") &&
		len(args) > 0 && args[0] == q.id && !q.held.Load() {
		var reserved bool
		err := q.DBTX.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_input_queue_items WHERE agent_id=? AND state=?)",
			q.id, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING).Scan(&reserved)
		if err == nil && reserved && q.held.CompareAndSwap(false, true) {
			close(q.entered)
			<-q.release
		}
	}
	return q.DBTX.QueryRowContext(ctx, query, args...)
}

func TestRestartAgentChildReadinessDispatchThroughHandoff(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ready", "changed route", "manual pause", "requeue failure", "replacement exits", "replacement changes"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			prepareEntered, prepareRelease := make(chan struct{}), make(chan struct{})
			dispatchEntered, dispatchRelease := make(chan struct{}), make(chan struct{})
			routeEntered, routeRelease := make(chan struct{}), make(chan struct{})
			unblockPrepare := sync.OnceFunc(func() { close(prepareRelease) })
			unblockDispatch := sync.OnceFunc(func() { close(dispatchRelease) })
			unblockRoute := sync.OnceFunc(func() { close(routeRelease) })
			var replacement *restartChildQueueAgent
			svc, d, root, starts := newRestartChildQueueFixture(t, func(launch int, a *restartChildQueueAgent) {
				switch launch {
				case 2:
					replacement = a
					a.prepareScript = func(int) error { close(prepareEntered); <-prepareRelease; return nil }
					a.routeReady = func(key string) bool {
						close(routeEntered)
						<-routeRelease
						return key == "late-route"
					}
				case 3:
					replacement = a
					a.routeReady = func(key string) bool { return key == "late-route" }
				}
			})
			require.NoError(t, svc.ensureAgentRunning(root.ID, resumeStoredSession, interactiveStart))
			child := addRestartQueueChild(t, starts.sinkOf(1), "late-route")
			holdSettles(t, svc.Output).close()
			testutil.Receive(t, svc.Output.activityRefreshes.DoneChan(), "fixture activity settlement")
			done, restart := make(chan struct{}), newTestWriter()
			svc.Queries = db.New(&heldLateChildDispatch{DBTX: svc.DB, id: child, entered: dispatchEntered, release: dispatchRelease})
			go func() {
				defer close(done)
				dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, restart)
			}()
			defer func() {
				unblockRoute()
				unblockDispatch()
				unblockPrepare()
				testutil.Receive(t, done, "restart completion")
			}()
			testutil.Receive(t, prepareEntered, "replacement readiness")
			if mode == "requeue failure" {
				_, err := svc.DB.ExecContext(ctx, fmt.Sprintf(
					"CREATE TRIGGER fail_late_child_requeue BEFORE UPDATE OF state ON agent_input_queue_items "+
						"WHEN OLD.id = 'first' AND OLD.agent_id = '%s' AND OLD.state = %d AND NEW.state = %d "+
						"BEGIN SELECT RAISE(ABORT, 'requeue fault'); END",
					child, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED))
				require.NoError(t, err)
				t.Cleanup(func() { _, _ = svc.DB.Exec("DROP TRIGGER IF EXISTS fail_late_child_requeue") })
			}
			enqueueRecoveryInput(t, svc, child, "first")
			testutil.Receive(t, dispatchEntered, "child dispatch reservation before checking the owner")
			unblockPrepare()
			testutil.RequireEventually(t, func() bool {
				s, err := svc.InputQueue.Snapshot(ctx, child)
				return err == nil && s.Paused
			}, "late handoff holds the child queue before waiting for dispatch")
			enqueueRecoveryInput(t, svc, child, "second")
			_, err := svc.InputQueue.Steer(ctx, child, "second")
			require.ErrorIs(t, err, inputqueue.ErrPlannedRestart)
			s, err := svc.InputQueue.Snapshot(ctx, child)
			require.NoError(t, err)
			require.Len(t, s.Items, 2)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, s.Items[0].State)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, s.Items[1].State)
			assert.Empty(t, replacement.children.sentChildInputs())
			assert.True(t, svc.AgentStartup.hasUnfinishedClaim(root.ID))
			unblockDispatch()
			if mode == "requeue failure" {
				testutil.Receive(t, done, "failed handoff")
				require.Len(t, restart.errors, 1)
				assert.Contains(t, restart.errors[0].message, "requeue fault")
				s, err = svc.InputQueue.Snapshot(ctx, child)
				require.NoError(t, err)
				require.Len(t, s.Items, 2)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, s.Items[0].State)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, s.Items[1].State)
				assert.Empty(t, replacement.children.sentChildInputs())
				_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER fail_late_child_requeue")
				require.NoError(t, err)
				reply := restartRPC(t, d, root.ID, nil)
				assert.Empty(t, reply.GetRestarted().GetPausedChildIds())
				waitForMessageCount(t, svc, child, 2)
				assert.Equal(t, []string{"late-route:continue", "late-route:continue"}, replacement.children.sentChildInputs())
				return
			}
			testutil.Receive(t, routeEntered, "native route readiness check")
			if mode == "changed route" {
				_, err = svc.DB.ExecContext(ctx, "UPDATE agent_background_tasks SET row_key='new-route' WHERE owner_agent_id=? AND child_agent_id=?", root.ID, child)
				require.NoError(t, err)
			}
			if mode == "manual pause" {
				_, err = svc.InputQueue.SetPaused(ctx, child, true)
				require.NoError(t, err)
			}
			routeOwner := replacement
			if mode == "replacement exits" || mode == "replacement changes" {
				routeOwner.crash()
				require.NoError(t, svc.Agents.WaitForAgentExit(ctx, root.ID))
			}
			if mode == "replacement changes" {
				// Install a new registration while the route report still holds
				// the previous target. The stale report cannot release its queue.
				sink := newTestRootOutputSink(t, svc.Output, root.ID, root.AgentProvider)
				_, err := svc.startAgentFn(ctx, agent.Options{
					AgentID: root.ID, WorkingDir: root.WorkingDir, Session: agent.ResumeSession(root.AgentSessionID),
				}, sink)
				require.NoError(t, err)
			}
			unblockRoute()
			testutil.Receive(t, done, "completed handoff")
			if mode == "replacement exits" || mode == "replacement changes" {
				require.Len(t, restart.errors, 1)
				assert.Empty(t, restart.responses)
				assert.Empty(t, routeOwner.children.sentChildInputs())
				snapshot, err := svc.InputQueue.Snapshot(ctx, child)
				require.NoError(t, err)
				require.Len(t, snapshot.Items, 2)
				assert.Equal(t, pauseStopped, snapshot.PauseReason)
				assert.Equal(t, "first", snapshot.Items[0].ID)
				assert.Equal(t, "second", snapshot.Items[1].ID)
				if mode == "replacement changes" {
					assert.True(t, svc.Agents.AgentAlive(root.ID))
					assert.Zero(t, replacement.stopCalls.Load())
					assert.Empty(t, replacement.children.sentChildInputs())
					return
				}
				require.NotNil(t, restartRPC(t, d, root.ID, nil).GetRestarted().GetActiveStatus())
				waitForMessageCount(t, svc, child, 2)
				assert.Equal(t, []string{"late-route:continue", "late-route:continue"}, replacement.children.sentChildInputs())
				return
			}
			require.Empty(t, restart.errors)
			reply := decodeQueueResponse(t, restart, &leapmuxv1.RestartAgentResponse{})
			require.NotNil(t, reply.GetRestarted().GetActiveStatus())
			if mode == "ready" {
				waitForMessageCount(t, svc, child, 2)
				assert.Equal(t, []string{"late-route:continue", "late-route:continue"}, replacement.children.sentChildInputs())
				assert.Empty(t, reply.GetRestarted().GetPausedChildIds())
				rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: child})
				require.NoError(t, err)
				require.Len(t, rows, 2)
				assert.Equal(t, "first", rows[0].ID)
				assert.Equal(t, "second", rows[1].ID)
				return
			}
			s, err = svc.InputQueue.Snapshot(ctx, child)
			require.NoError(t, err)
			require.Len(t, s.Items, 2)
			assert.Equal(t, "first", s.Items[0].ID)
			assert.Equal(t, "second", s.Items[1].ID)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, s.Items[0].State)
			assert.Empty(t, replacement.children.sentChildInputs())
			if mode == "changed route" {
				assert.Equal(t, pauseStopped, s.PauseReason)
				assert.Equal(t, []string{child}, reply.GetRestarted().GetPausedChildIds())
			} else {
				assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, s.PauseReason)
				assert.Empty(t, reply.GetRestarted().GetPausedChildIds())
			}
		})
	}
}

func TestRestartAgentChildReadinessEnqueueAtFinalInventory(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	readyToInventory, releaseInventory := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(releaseInventory) })
	defer unblock()
	var replacement *restartChildQueueAgent
	svc, d, root, starts := newRestartChildQueueFixture(t, func(launch int, a *restartChildQueueAgent) {
		if launch == 2 {
			replacement = a
			a.routeReady = func(key string) bool { return key == "late-route" }
		}
	})
	require.NoError(t, svc.ensureAgentRunning(root.ID, resumeStoredSession, interactiveStart))
	child := addRestartQueueChild(t, starts.sinkOf(1), "late-route")
	holdSettles(t, svc.Output).close()
	testutil.Receive(t, svc.Output.activityRefreshes.DoneChan(), "fixture activity settlement")
	var once atomic.Bool
	useRestartSQLiteConnections(t, svc, func(raw any) error {
		sawStartupErrorWrite := false
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthUpdate && table == "agents" && column == "startup_error" {
				sawStartupErrorWrite = true
			}
			if sawStartupErrorWrite && action == sqlite.AuthRead && table == "agent_input_queue_items" && column == "agent_id" && once.CompareAndSwap(false, true) {
				close(readyToInventory)
				<-releaseInventory
			}
			return sqlite.AuthorizerOK
		})
	})
	done, restart := make(chan struct{}), newTestWriter()
	go func() {
		defer close(done)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, restart)
	}()
	defer func() { unblock(); testutil.Receive(t, done, "restart completion") }()
	testutil.Receive(t, readyToInventory, "restart's locked inventory")
	enqueueDone, enqueued := make(chan struct{}), newTestWriter()
	go func() {
		defer close(enqueueDone)
		dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure,
			&leapmuxv1.EnqueueAgentInputRequest{AgentId: child, InputId: "racing", Text: "after readiness", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE}, enqueued)
	}()
	defer func() { unblock(); testutil.Receive(t, enqueueDone, "enqueue completion") }()
	testutil.RequireEventually(t, func() bool { return svc.DB.Stats().InUse >= 2 }, "enqueue reaches a second SQLite connection")
	assert.True(t, svc.AgentStartup.hasUnfinishedClaim(root.ID))
	assert.Empty(t, replacement.children.sentChildInputs())
	select {
	case <-enqueueDone:
		t.Fatal("enqueue committed while the inventory held its transaction")
	default:
	}
	unblock()
	testutil.Receive(t, done, "restart result")
	testutil.Receive(t, enqueueDone, "enqueue result")
	require.Empty(t, restart.errors)
	require.Empty(t, enqueued.errors)
	assert.Empty(t, decodeQueueResponse(t, restart, &leapmuxv1.RestartAgentResponse{}).GetRestarted().GetPausedChildIds())
	waitForMessageCount(t, svc, child, 1)
	assert.Equal(t, []string{"late-route:after readiness"}, replacement.children.sentChildInputs())
	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: child})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "racing", rows[0].ID)
}

func TestAgentInputQueueRetryAfterRecoveryIsExplicit(t *testing.T) {
	t.Parallel()
	for _, state := range []leapmuxv1.AgentInputState{
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN,
	} {
		t.Run(state.String(), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			svc, d, starts := newInputRecoveryFixture(t, staleFirstInputPreparation)
			const id = "login"
			seedRecoveryAgent(t, svc, id, "thread")
			enqueueRecoveryInput(t, svc, id, "prior")
			recoveryQueuedItem(t, svc, id, "prior")
			_, err := svc.DB.ExecContext(ctx, "UPDATE agent_input_queue_items SET state=?,error='prior attempt' WHERE agent_id=? AND id=?", state, id, "prior")
			require.NoError(t, err)
			before, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			retry := func() *testResponseWriter {
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure,
					&leapmuxv1.RetryQueuedAgentInputRequest{AgentId: id, InputId: "prior", ConfirmDeliveryUncertain: true}, w)
				return w
			}
			refused := retry()
			require.Len(t, refused.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), refused.errors[0].code)
			afterRefusal, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before, afterRefusal)
			proposal := svc.inputProcessRecovery(id)
			require.NotNil(t, proposal)
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure,
				&leapmuxv1.RecoverAgentInputProcessRequest{AgentId: id, Recovery: proposal}, w)
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)
			afterRecovery, err := svc.InputQueue.Snapshot(ctx, id)
			require.NoError(t, err)
			require.Len(t, afterRecovery.Items, 1)
			assert.Equal(t, "prior", afterRecovery.Items[0].ID)
			assert.Equal(t, state, afterRecovery.Items[0].State)
			assert.Equal(t, "prior attempt", afterRecovery.Items[0].Error)
			sent, _ := starts.fake(1).sent()
			assert.Empty(t, sent)
			require.Empty(t, retry().errors)
			waitForMessageCount(t, svc, id, 1)
			sent, _ = starts.fake(1).sent()
			assert.Equal(t, []string{"continue"}, sent)
			oldSent, _ := starts.fake(0).sent()
			assert.Empty(t, oldSent)
		})
	}
}

func TestRestartAgentQueueRefusesRootOrChildDispatchBeforeStop(t *testing.T) {
	t.Parallel()
	for _, childDispatch := range []bool{false, true} {
		t.Run(fmt.Sprintf("child dispatch %v", childDispatch), func(t *testing.T) {
			t.Parallel()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			svc, d, root, starts := newRestartChildQueueFixture(t, func(launch int, a *restartChildQueueAgent) {
				if launch == 1 {
					a.send = func(string) { close(entered); <-release }
				}
			})
			require.NoError(t, svc.ensureAgentRunning(root.ID, resumeStoredSession, interactiveStart))
			target := root.ID
			if childDispatch {
				target = addRestartQueueChild(t, starts.sinkOf(1), "delivery")
				holdSettles(t, svc.Output).close()
			}
			testutil.Receive(t, svc.Output.activityRefreshes.DoneChan(), "fixture activity settlement")
			enqueueRecoveryInput(t, svc, target, "one")
			testutil.Receive(t, entered, "native input call")
			before, err := svc.InputQueue.Snapshot(t.Context(), target)
			require.NoError(t, err)
			require.Len(t, before.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, before.Items[0].State)
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, w)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
			assert.Empty(t, w.responses)
			assert.Zero(t, starts.fake(0).stopCalls.Load())
			assert.Equal(t, 1, starts.count())
			after, err := svc.InputQueue.Snapshot(t.Context(), target)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			unblock()
			rows := waitForMessageCount(t, svc, target, 1)
			assert.Equal(t, "one", rows[0].ID)
		})
	}
}

func TestRestartAgentChildReadinessAfterOwnerCrashAndFailedLaunch(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	var owner, replacement *restartChildQueueAgent
	svc, d, root, starts := newRestartChildQueueFixture(t, func(launch int, a *restartChildQueueAgent) {
		if launch == 1 {
			owner = a
		} else {
			replacement = a
			a.routeReady = func(key string) bool { return key == "restored" }
		}
	})
	require.NoError(t, svc.ensureAgentRunning(root.ID, resumeStoredSession, interactiveStart))
	child := addRestartQueueChild(t, starts.sinkOf(1), "restored")
	holdSettles(t, svc.Output).close()
	testutil.Receive(t, svc.Output.activityRefreshes.DoneChan(), "fixture activity settlement")
	_, err := svc.InputQueue.TurnStarted(ctx, child, true)
	require.NoError(t, err)
	enqueueRecoveryInput(t, svc, child, "before-crash")
	owner.crash()
	require.NoError(t, svc.Agents.WaitForAgentExit(ctx, root.ID))
	before, err := svc.InputQueue.Snapshot(ctx, child)
	require.NoError(t, err)
	require.Len(t, before.Items, 1)
	assert.Equal(t, pauseStopped, before.PauseReason)
	launch := svc.startAgentFn
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, assert.AnError
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: root.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_AGENT_RESTART_FAILED, w.errors[0].reason)
	enqueueRecoveryInput(t, svc, child, "after-failure")
	after, err := svc.InputQueue.Snapshot(ctx, child)
	require.NoError(t, err)
	require.Len(t, after.Items, 2)
	assert.Equal(t, pauseStopped, after.PauseReason)
	assert.Empty(t, owner.children.sentChildInputs())
	svc.startAgentFn = launch
	require.NotNil(t, restartRPC(t, d, root.ID, nil).GetRestarted().GetActiveStatus())
	rows := waitForMessageCount(t, svc, child, 2)
	assert.Equal(t, "before-crash", rows[0].ID)
	assert.Equal(t, "after-failure", rows[1].ID)
	assert.Equal(t, []string{"restored:continue", "restored:continue"}, replacement.children.sentChildInputs())
}
