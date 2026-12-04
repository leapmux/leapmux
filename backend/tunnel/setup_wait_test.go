package tunnel

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/setupreply"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupReplyWaitKeepsCallerAndChannelLifetimes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		end    string
	}{
		{name: "waits for Apply", method: rpc.WorkerSystemServiceApplySetupProcedure, end: "reply"},
		{name: "waits for Resume", method: rpc.WorkerSystemServiceResumeSetupProcedure, end: "reply"},
		{name: "limits an ordinary receipt read", method: rpc.WorkerSystemServiceGetSetupResultProcedure, end: "fallback"},
		{name: "keeps caller cancellation", method: rpc.WorkerSystemServiceApplySetupProcedure, end: "caller"},
		{name: "reports a lost reply when the channel closes", method: rpc.WorkerSystemServiceResumeSetupProcedure, end: "channel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				callCtx, stopCall := context.WithCancel(t.Context())
				defer stopCall()
				channelCtx, stopChannel := context.WithCancel(t.Context())
				defer stopChannel()
				ch := &Channel{ctx: channelCtx}
				replies := make(chan *pb.InnerRpcResponse, 1)
				if tc.end != "fallback" {
					go func() {
						select {
						case <-callCtx.Done():
							return
						case <-time.After(2 * defaultCallRPCTimeout):
						}
						switch tc.end {
						case "reply":
							replies <- channelwire.NewPayloadResponse([]byte("settled"))
						case "caller":
							stopCall()
						case "channel":
							ch.recordCloseErr(io.ErrUnexpectedEOF)
							stopChannel()
						}
					}()
				}
				started := time.Now()
				reply, err := ch.waitForRPCResponse(callCtx, tc.method, replies)
				if tc.end == "fallback" {
					require.ErrorIs(t, err, context.DeadlineExceeded)
					assert.Equal(t, defaultCallRPCTimeout, time.Since(started))
					return
				}
				assert.Equal(t, 2*defaultCallRPCTimeout, time.Since(started))
				switch tc.end {
				case "reply":
					require.NoError(t, err)
					assert.Equal(t, "settled", string(reply.GetPayload()))
				case "caller":
					require.ErrorIs(t, err, context.Canceled)
					var lost *setupreply.Lost
					assert.False(t, setupreply.TransportLost(err))
					assert.NotErrorAs(t, err, &lost)
				case "channel":
					require.ErrorIs(t, err, io.ErrUnexpectedEOF)
					var lost *setupreply.Lost
					assert.ErrorAs(t, err, &lost)
				}
			})
		})
	}
}
