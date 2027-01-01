package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/lifecycle"
)

func TestWorkerLifecycleAdmission(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	for _, scenario := range []string{"success", "lost reply", "busy", "cancel", "expired", "owner", "changed", "shutdown", "wrong channel", "desktop", "ssh", "refresh", "simultaneous"} {
		t.Run(scenario, func(t *testing.T) {
			clock := testutil.NewQuartzMock(t)
			svc, d, _ := setupTestService(t, withClock(clock))
			caller := channel.LocalAgentCaller(svc.RegisteredBy())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
			var commits, aborts, shutdowns atomic.Int32
			svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND, AttemptID: fixtureInstance,
				Prepare: func(context.Context, v1.WorkerLifecycleAction, string) (*lifecycle.WorkerReservation, error) {
					if scenario == "busy" {
						return nil, lifecycle.ErrOperationInUse
					}
					return &lifecycle.WorkerReservation{Commit: func() error {
						commits.Add(1)
						return nil
					}, Abort: func() error { aborts.Add(1); return nil }}, nil
				},
				RequestStop: func() { shutdowns.Add(1) },
			}
			var changed bool
			svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
				inv := &LifecycleInventory{Tabs: []*v1.TabIdent{{TabType: v1.TabType_TAB_TYPE_FILE, TabId: "private-lifecycle-tab"}}}
				if changed {
					inv.Tabs = nil
				}
				return inv, nil
			}
			send := func(c channel.Caller, method string, msg proto.Message) *testResponseWriter {
				payload, err := proto.Marshal(msg)
				require.NoError(t, err)
				w := newTestWriter()
				dispatchTestRequest(d, t.Context(), c, &v1.InnerRpcRequest{Method: method, Payload: payload}, w)
				return w
			}
			const read = rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure
			const apply = rpc.WorkerSystemServiceApplyWorkerLifecycleProcedure
			request := &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}
			switch scenario {
			case "desktop":
				svc.WorkerControl.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP
			case "ssh", "refresh":
				svc.WorkerControl.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH
				svc.WorkerControl.SshManaged = true
				if scenario == "refresh" {
					request.Action = refreshWorker
					request.StageId = "0000000000000001aabbccddaabbccdd"
				}
			}
			if scenario == "success" {
				for _, invalid := range []channel.Caller{{}, channel.LocalIPCCaller(svc.RegisteredBy()), channel.LocalAgentCaller(userid.MustNew("other")), channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(v1.Scope_SCOPE_WORKER_READ))} {
					invalid.ChannelLifetime = caller.ChannelLifetime
					require.NotEmpty(t, send(invalid, read, request).errors)
				}
				for _, field := range []string{"source", "relay", "channel"} {
					invalid := caller
					switch field {
					case "source":
						invalid.SourceTabID = "tab"
					case "relay":
						invalid.RelayWorkerID = "relay"
					case "channel":
						invalid.ChannelLifetime = nil
					}
					require.NotEmpty(t, send(invalid, read, request).errors)
				}
				for _, bad := range []v1.WorkerLifecycleAction{0, 99, refreshWorker} {
					require.NotEmpty(t, send(caller, read, &v1.ReviewWorkerLifecycleRequest{Action: bad, AttemptId: fixtureInstance}).errors)
				}
			}
			r := decodeQueueResponse(t, send(caller, read, request), &v1.ReviewWorkerLifecycleResponse{})
			require.Equal(t, uint32(60), r.ValidForSeconds)
			require.Len(t, r.Tabs, 1)
			require.NotEqual(t, r.ReviewId, r.OperationId)
			require.Regexp(t, lifecycleID, r.ReviewId)
			confirm := &v1.ApplyWorkerLifecycleRequest{ReviewId: r.ReviewId}
			submit := func(c channel.Caller) v1.WorkerLifecycleOutcome {
				return decodeQueueResponse(t, send(c, apply, confirm), &v1.ApplyWorkerLifecycleResponse{}).Outcome
			}
			switch scenario {
			case "expired":
				clock.Advance(time.Minute).MustWait(t.Context())
				assert.Equal(t, lifecycleStale, submit(caller))
			case "changed":
				changed = true
				assert.Equal(t, lifecycleStale, submit(caller))
				assert.Equal(t, int32(1), aborts.Load())
				assert.Equal(t, lifecycleStale, submit(caller))
			case "busy":
				assert.Equal(t, lifecycleBusy, submit(caller))
			case "owner":
				svc.SetRegisteredBy(userid.MustNew("new-owner"))
				require.NotEmpty(t, send(caller, apply, confirm).errors)
			case "shutdown":
				svc.Shutdown()
				require.NotEmpty(t, send(caller, apply, confirm).errors)
			case "cancel":
				cancel()
				require.NotEmpty(t, send(caller, apply, confirm).errors)
			case "wrong channel":
				other := caller
				other.ChannelLifetime = channel.NewChannelLifetime(ctx)
				assert.Equal(t, lifecycleStale, submit(other))
			case "desktop", "ssh", "refresh":
				assert.Equal(t, lifecycleStale, submit(caller))
				admit := func() error { commits.Add(1); return nil }
				_, err := svc.AdmitWorkerLifecycle(ctx, r.ReviewId, "wrong", request.Action, admit)
				require.Error(t, err)
				op, err := svc.AdmitWorkerLifecycle(ctx, r.ReviewId, request.StageId, request.Action, admit)
				require.NoError(t, err)
				require.Equal(t, r.OperationId, op)
				_, err = svc.AdmitWorkerLifecycle(ctx, r.ReviewId, request.StageId, request.Action, admit)
				require.Error(t, err)
				assert.Equal(t, int32(1), commits.Load())
			case "lost reply":
				payload, err := proto.Marshal(confirm)
				require.NoError(t, err)
				w := &failedLifecycleResponse{testResponseWriter: newTestWriter()}
				dispatchTestRequest(d, ctx, caller, &v1.InnerRpcRequest{Method: apply, Payload: payload}, w)
				require.NotNil(t, w.failed)
				var accepted v1.ApplyWorkerLifecycleResponse
				require.NoError(t, proto.Unmarshal(w.failed.GetPayload(), &accepted))
				require.Equal(t, lifecycleAccepted, accepted.Outcome)
				require.EqualValues(t, 1, commits.Load())
				require.EqualValues(t, 1, shutdowns.Load())
				require.Equal(t, lifecycleBusy, submit(caller))
				require.EqualValues(t, 1, shutdowns.Load())
			case "simultaneous":
				var wg sync.WaitGroup
				var accepted atomic.Int32
				for range 2 {
					wg.Go(func() {
						_, outcome := svc.applyWorkerReview(ctx, &caller, r.ReviewId, "", 0, nil)
						if outcome == lifecycleAccepted {
							accepted.Add(1)
						}
					})
				}
				wg.Wait()
				assert.Equal(t, int32(1), accepted.Load())
				assert.Equal(t, int32(1), commits.Load())
			default:
				assert.Equal(t, lifecycleAccepted, submit(caller))
				assert.Equal(t, int32(1), commits.Load())
				assert.Equal(t, int32(1), shutdowns.Load())
				if scenario == "success" {
					assert.Equal(t, lifecycleBusy, submit(caller))
				}
			}
			if scenario != "success" && scenario != "lost reply" {
				assert.Zero(t, shutdowns.Load())
			}
			assert.NotContains(t, logs.String(), r.ReviewId)
			assert.NotContains(t, logs.String(), "private-lifecycle-tab")
			if request.StageId != "" {
				assert.NotContains(t, logs.String(), request.StageId)
			}
		})
	}
}

// Stop between retireTabResource and FinishTabTeardown. The closed shell
// has already disappeared from the ordinary inventory in this interval.
func TestWorkerLifecycleAdmissionPendingTeardown(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	owner := svc.RegisteredBy()
	caller := channel.LocalAgentCaller(owner)
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	var commits int
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	svc.LifecycleInventory = func(ctx context.Context, user userid.UserID, worker string) (*LifecycleInventory, error) {
		var sample LifecycleInventory
		err := sample.Load(ctx, svc.Queries, user, worker, nil, nil)
		return &sample, err
	}
	request := &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}
	read := func() *testResponseWriter {
		w := newTestWriter()
		svc.handleReviewWorkerLifecycle(ctx, caller, request, w)
		return w
	}
	confirm := func(id string) error {
		_, err := svc.AdmitWorkerLifecycle(ctx, id, "", stopWorker, func() error { commits++; return nil })
		return err
	}
	short := newTestWriter()
	svc.handleReviewWorkerLifecycle(ctx, caller, request, &budgetWriter{ResponseWriter: short, budget: 1})
	require.NotEmpty(t, short.errors)
	before, err := svc.inspectWorkerImpact(ctx)
	require.NoError(t, err)
	receipt := decodeQueueResponse(t, read(), &v1.ReviewWorkerLifecycleResponse{})
	require.Empty(t, receipt.Tabs)
	const kind = v1.TabType_TAB_TYPE_TERMINAL
	const id = "short-lived"
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{ID: id, Cols: 80, Rows: 24, Screen: []byte{}}))
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{UserID: owner.String(), WorkerID: svc.WorkerID, TabID: id, TabType: int64(kind), RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{}, RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted}))
	p := db.SetTabTeardownPendingParams{UserID: owner.String(), WorkerID: svc.WorkerID, TabID: id, TabType: int64(kind)}
	n, err := svc.Queries.SetTabTeardownPending(ctx, p)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	retirement, err := svc.retireTabResource(ctx, svc.Queries, ownedTabKey{tabID: id, tabType: kind, userID: owner.String()})
	require.NoError(t, err)
	require.True(t, retirement.RetiredLiveRow)
	require.Empty(t, svc.Terminals.ListTerminalIDs())
	require.NotEmpty(t, read().errors)
	svc.workerLifecycle.mu.Lock()
	current := svc.workerLifecycle.pending
	svc.workerLifecycle.mu.Unlock()
	require.NotNil(t, current)
	require.Equal(t, receipt.ReviewId, current.id)
	require.True(t, svc.Clock.Now().Before(current.expires))
	require.Error(t, confirm(receipt.ReviewId))
	require.Zero(t, commits)
	n, err = svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(p))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	after, err := svc.inspectWorkerImpact(ctx)
	require.NoError(t, err)
	require.True(t, before.equal(after))
	fresh := decodeQueueResponse(t, read(), &v1.ReviewWorkerLifecycleResponse{})
	require.NoError(t, confirm(fresh.ReviewId))
	require.Equal(t, 1, commits)
}

func TestWorkerLifecycleAdmissionMatrix(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	c := channel.LocalAgentCaller(svc.RegisteredBy())
	c.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	var inspected int
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		inspected++
		return &LifecycleInventory{}, nil
	}
	svc.WorkerControl = lifecycle.WorkerControl{
		AttemptID: fixtureInstance, RequestStop: func() { t.Error("review stopped a process") },
		Prepare: func(context.Context, v1.WorkerLifecycleAction, string) (*lifecycle.WorkerReservation, error) {
			t.Fatal("review reserved a process")
			return nil, nil
		},
	}
	advertised := func(caller channel.Caller) []v1.WorkerLifecycleAction {
		t.Helper()
		w := newTestWriter()
		dispatchTestRequest(d, t.Context(), caller, &v1.InnerRpcRequest{Method: rpc.WorkerSystemServiceGetWorkerSystemInfoProcedure}, w)
		return decodeQueueResponse(t, w, &v1.GetWorkerSystemInfoResponse{}).ReviewableLifecycleActions
	}
	allowed := map[v1.WorkerLaunchKind][]v1.WorkerLifecycleAction{
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_LOGIN:      {restartWorker, stopWorker},
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_BOOT:       {restartWorker, stopWorker},
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND: {restartWorker, stopWorker},
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP:    {stopWorker},
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_CONTAINER:  {restartWorker},
		v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH:        {restartWorker, stopWorker, refreshWorker},
	}
	for _, kind := range []v1.WorkerLaunchKind{0, 999, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_LOGIN, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_BOOT, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_CONTAINER, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_COMBINED, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_PRIVILEGED, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_EPHEMERAL, v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH} {
		svc.WorkerControl.LaunchKind = kind
		svc.WorkerControl.SshManaged = kind == v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH
		require.ElementsMatch(t, allowed[kind], advertised(c), kind.String())
		for _, action := range []v1.WorkerLifecycleAction{0, 999, restartWorker, stopWorker, refreshWorker} {
			request := &v1.ReviewWorkerLifecycleRequest{AttemptId: fixtureInstance, Action: action}
			if action == refreshWorker {
				request.StageId = "0000000000000001aabbccddaabbccdd"
			}
			previous := inspected
			w := newTestWriter()
			svc.handleReviewWorkerLifecycle(t.Context(), c, request, w)
			if slices.Contains(allowed[kind], action) {
				require.Empty(t, w.errors)
				require.Equal(t, previous+1, inspected)
			} else {
				require.NotEmpty(t, w.errors)
				require.Equal(t, previous, inspected)
			}
		}
	}
	svc.WorkerControl.LaunchKind = v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND
	reader := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(v1.Scope_SCOPE_WORKER_READ))
	reader.ChannelLifetime = c.ChannelLifetime
	require.Empty(t, advertised(reader))
	svc.WorkerControl.Prepare = nil
	require.Empty(t, advertised(c))
}

func TestApplyWorkerReviewRefusesZeroAndForeignCallers(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := svc.RegisteredBy()
	lifetime := channel.NewChannelLifetime(t.Context())
	ownerCaller := channel.LocalAgentCaller(owner)
	ownerCaller.ChannelLifetime = lifetime
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return &LifecycleInventory{}, nil
	}
	var commits int
	svc.WorkerControl = lifecycle.WorkerControl{
		LaunchKind:  v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND,
		AttemptID:   fixtureInstance,
		RequestStop: func() {},
		Prepare: func(context.Context, v1.WorkerLifecycleAction, string) (*lifecycle.WorkerReservation, error) {
			return &lifecycle.WorkerReservation{
				Commit: func() error { commits++; return nil },
				Abort:  func() error { return nil },
			}, nil
		},
	}

	w := newTestWriter()
	svc.handleReviewWorkerLifecycle(t.Context(), ownerCaller, &v1.ReviewWorkerLifecycleRequest{
		Action:    restartWorker,
		AttemptId: fixtureInstance,
	}, w)
	require.Empty(t, w.errors)
	review := decodeQueueResponse(t, w, &v1.ReviewWorkerLifecycleResponse{})

	zeroCaller := channel.Caller{ChannelLifetime: lifetime}
	_, outcome := svc.applyWorkerReview(t.Context(), &zeroCaller, review.ReviewId, "", 0, nil)
	require.Equal(t, lifecycleStale, outcome)
	require.Zero(t, commits)

	foreignCaller := channel.LocalAgentCaller(userid.MustNew("foreign-user"))
	foreignCaller.ChannelLifetime = lifetime
	_, outcome = svc.applyWorkerReview(t.Context(), &foreignCaller, review.ReviewId, "", 0, nil)
	require.Equal(t, lifecycleStale, outcome)
	require.Zero(t, commits)

	// Confirm the pending review is still consumable by the verified owner.
	_, outcome = svc.applyWorkerReview(t.Context(), &ownerCaller, review.ReviewId, "", 0, nil)
	require.Equal(t, v1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_ACCEPTED, outcome)
	require.Equal(t, 1, commits)
}

// A client can act on a reply before its handler returns. So the Worker must be
// ready for the next step when it sends the reply, and not only afterwards.
func TestReviewWorkerLifecycleIsFinishedWhenItReplies(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*Service, channel.Caller) {
		svc, _, _ := setupTestService(t)
		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
		svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
		return svc, caller
	}
	request := &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}

	t.Run("a confirmation during the reply", func(t *testing.T) {
		t.Parallel()
		svc, caller := setup(t)
		svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
			return &LifecycleInventory{}, nil
		}
		var replies, commits int
		w := &replyHookWriter{testResponseWriter: newTestWriter()}
		w.onReply = func() {
			replies++
			review := decodeQueueResponse(t, w.testResponseWriter, &v1.ReviewWorkerLifecycleResponse{})
			operation, err := svc.AdmitWorkerLifecycle(t.Context(), review.ReviewId, "", stopWorker, func() error { commits++; return nil })
			assert.NoError(t, err)
			assert.Equal(t, review.OperationId, operation)
		}
		svc.handleReviewWorkerLifecycle(t.Context(), caller, request, w)
		assert.Equal(t, 1, replies)
		assert.Equal(t, 1, commits)
	})

	t.Run("a new review during a refusal", func(t *testing.T) {
		t.Parallel()
		svc, caller := setup(t)
		var inspections, replies int
		svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
			inspections++
			if inspections == 1 {
				return nil, errors.New("the inventory is not available")
			}
			return &LifecycleInventory{}, nil
		}
		retry := newTestWriter()
		w := &replyHookWriter{testResponseWriter: newTestWriter()}
		w.onReply = func() {
			replies++
			svc.handleReviewWorkerLifecycle(t.Context(), caller, request, retry)
		}
		svc.handleReviewWorkerLifecycle(t.Context(), caller, request, w)
		assert.Equal(t, 1, replies)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Equal(t, "could not verify all affected work", w.errors[0].message)
		assert.NotEmpty(t, decodeQueueResponse(t, retry, &v1.ReviewWorkerLifecycleResponse{}).ReviewId)
	})
}

// A review that began before the shutdown of the Worker must not become valid during it.
func TestReviewWorkerLifecycleRefusesAWorkerThatStopsMeanwhile(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	svc.WorkerControl = lifecycle.WorkerControl{LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP, AttemptID: fixtureInstance}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		svc.shuttingDown.Store(true)
		return &LifecycleInventory{}, nil
	}
	w := newTestWriter()
	svc.handleReviewWorkerLifecycle(t.Context(), caller, &v1.ReviewWorkerLifecycleRequest{Action: stopWorker, AttemptId: fixtureInstance}, w)
	assert.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Equal(t, "the Worker changed during review", w.errors[0].message)
	svc.workerLifecycle.mu.Lock()
	defer svc.workerLifecycle.mu.Unlock()
	assert.Nil(t, svc.workerLifecycle.pending, "the refused review is not stored")
	assert.Nil(t, svc.workerLifecycle.cancel, "the inspection ended")
}

// replyHookWriter calls onReply after it records a reply, while the handler
// still waits for the send to return.
type replyHookWriter struct {
	*testResponseWriter
	onReply func()
}

func (w *replyHookWriter) SendResponse(r *v1.InnerRpcResponse) error {
	err := w.testResponseWriter.SendResponse(r)
	w.onReply()
	return err
}

func (w *replyHookWriter) SendError(code int32, message string) error {
	return w.SendErrorWithDetails(code, message, v1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, v1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (w *replyHookWriter) SendErrorWithDetails(code int32, message string, domain v1.RpcErrorDomain, reason v1.RpcErrorReason) error {
	err := w.testResponseWriter.SendErrorWithDetails(code, message, domain, reason)
	w.onReply()
	return err
}

type failedLifecycleResponse struct {
	*testResponseWriter
	failed *v1.InnerRpcResponse
}

func (w *failedLifecycleResponse) SendResponse(r *v1.InnerRpcResponse) error {
	w.failed = r
	return errors.New("response transport closed")
}
