package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"
	"github.com/leapmux/leapmux/lifecycle"
)

// accept_worker_calls crosses three structs between the flag and the channel manager. The
// Hub of this test relays one channel for another Worker, and the answer shows whether the
// option arrived.
func TestWorkerForegroundAppliesAcceptWorkerCalls(t *testing.T) {
	t.Parallel()
	for name, accept := range map[string]bool{"on": true, "off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answered := make(chan *leapmuxv1.ChannelOpenResponse, 1)
			hubURL := fakehubtest.Start(t, func(ctx context.Context, stream *fakehubtest.Stream) {
				if _, err := stream.Receive(ctx); err != nil {
					return
				}
				if stream.Greet(ctx, "owner") != nil {
					return
				}
				if stream.Send(ctx, &leapmuxv1.ConnectResponse{RequestId: "open", Payload: &leapmuxv1.ConnectResponse_ChannelOpen{ChannelOpen: &leapmuxv1.ChannelOpenRequest{
					ChannelId: "relayed", UserId: "owner", RelayWorkerId: "another-worker",
					ChannelClass:   leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
					MaxMessageSize: uint64(contracts.MaxMessageSize), GrantedScopes: []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_ALL},
				}}}) != nil {
					return
				}
				for {
					msg, err := stream.Receive(ctx)
					if err != nil {
						return
					}
					if opened := msg.GetChannelOpenResp(); opened != nil {
						select {
						case answered <- opened:
						default:
						}
					}
				}
			})
			state := writeRegisteredStateAgainst(t, hubURL)
			cfg := preparedWorkerConfig(t, state.DataDir)
			cfg.AcceptWorkerCalls = accept
			rt, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: state.DataDir, Execution: lifecycle.ExecutionForeground})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runWorkerForeground(ctx, rt, cfg) }()
			select {
			case resp := <-answered:
				assert.Equal(t, !accept, resp.GetErrorCode() == leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED, resp.GetError())
			case <-ctx.Done():
				t.Error("the Worker never answered the channel")
			}
			cancel()
			require.NoError(t, <-done)
			require.NoError(t, rt.Shutdown())
		})
	}
}
