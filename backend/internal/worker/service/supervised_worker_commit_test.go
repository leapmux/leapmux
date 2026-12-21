package service

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/lifecycle"
)

func TestSupervisedWorkerCommitRefusalAllowsFreshReview(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name      string
		commitErr error
		outcome   v1.WorkerLifecycleOutcome
	}{
		{"definite refusal", lifecycle.ErrWorkerCommitRefused, lifecycleUnavailable},
		{"lost commit response", io.EOF, lifecycleUnconfirmed},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
				return &LifecycleInventory{}, nil
			}
			caller := channel.LocalAgentCaller(svc.RegisteredBy())
			caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
			var commits, aborts, stops int
			svc.WorkerControl = lifecycle.WorkerControl{
				LaunchKind: v1.WorkerLaunchKind_WORKER_LAUNCH_KIND_FOREGROUND, AttemptID: fixtureInstance,
				Prepare: func(context.Context, v1.WorkerLifecycleAction, string) (*lifecycle.WorkerReservation, error) {
					return &lifecycle.WorkerReservation{
						Commit: func() error {
							commits++
							if commits == 1 {
								return scenario.commitErr
							}
							return nil
						},
						Abort: func() error { aborts++; return nil },
					}, nil
				},
				RequestStop: func() { stops++ },
			}
			send := func(method string, message proto.Message) *testResponseWriter {
				t.Helper()
				payload, err := proto.Marshal(message)
				require.NoError(t, err)
				w := newTestWriter()
				dispatchTestRequest(dispatcher, t.Context(), caller, &v1.InnerRpcRequest{Method: method, Payload: payload}, w)
				return w
			}
			review := &v1.ReviewWorkerLifecycleRequest{Action: restartWorker, AttemptId: fixtureInstance}
			first := decodeQueueResponse(t, send(rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, review), &v1.ReviewWorkerLifecycleResponse{})
			confirm := func(id string) v1.WorkerLifecycleOutcome {
				t.Helper()
				reply := send(rpc.WorkerSystemServiceApplyWorkerLifecycleProcedure, &v1.ApplyWorkerLifecycleRequest{ReviewId: id})
				return decodeQueueResponse(t, reply, &v1.ApplyWorkerLifecycleResponse{}).Outcome
			}
			assert.Equal(t, scenario.outcome, confirm(first.ReviewId))
			assert.Zero(t, stops)
			assert.Zero(t, aborts)
			next := send(rpc.WorkerSystemServiceReviewWorkerLifecycleProcedure, review)
			if scenario.outcome == lifecycleUnconfirmed {
				require.NotEmpty(t, next.errors)
				assert.Equal(t, lifecycleBusy, confirm(first.ReviewId))
				assert.Equal(t, 1, commits)
				return
			}
			fresh := decodeQueueResponse(t, next, &v1.ReviewWorkerLifecycleResponse{})
			require.Equal(t, first.AttemptId, fresh.AttemptId)
			require.NotEqual(t, first.OperationId, fresh.OperationId)
			assert.Equal(t, lifecycleStale, confirm(first.ReviewId))
			assert.Equal(t, lifecycleAccepted, confirm(fresh.ReviewId))
			assert.Equal(t, 2, commits)
			assert.Equal(t, 1, stops)
		})
	}
}
