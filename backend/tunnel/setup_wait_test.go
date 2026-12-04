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
	"github.com/leapmux/leapmux/internal/util/testutil"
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

func TestSetupCallDistinguishesPeerCloseFromCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		cancel bool
		lost   bool
	}{
		{name: "reports the missing setup reply", method: rpc.WorkerSystemServiceApplySetupProcedure, lost: true},
		{name: "preserves the ordinary read error", method: rpc.WorkerSystemServiceGetSetupResultProcedure},
		{name: "preserves caller cancellation", method: rpc.WorkerSystemServiceResumeSetupProcedure, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, peer, peerWS, _ := pairedRekeyChannel(t)
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := ch.CallRPC(ctx, tc.method, nil)
				result <- err
			}()
			_, _ = readPeerRequest(t, peer, peerWS)
			if tc.cancel {
				cancel()
			}
			require.NoError(t, channelwire.WriteChannelMessage(testutil.DeadlineContext(t), peerWS, channelwire.CloseNotification(ch.channelID)))
			err := testutil.Receive(t, result, "the RPC to stop waiting")
			if tc.lost {
				require.ErrorContains(t, err, "the peer closed the channel")
				assert.True(t, setupreply.IsLost(err))
			} else {
				require.ErrorIs(t, err, context.Canceled)
				assert.False(t, setupreply.IsLost(err))
			}
		})
	}
}

func TestSetupCloseUsesTheReplyAlreadyDeliveredByTheWorker(t *testing.T) {
	const denied = "the Worker refused to resume the operation"
	for _, tc := range []struct {
		name     string
		method   string
		response *pb.InnerRpcResponse
		cancel   bool
	}{
		{name: "keeps the Worker refusal", method: rpc.WorkerSystemServiceResumeSetupProcedure, response: channelwire.NewErrorResponse(7, denied)},
		{name: "keeps the successful reply", method: rpc.WorkerSystemServiceApplySetupProcedure, response: channelwire.NewPayloadResponse([]byte("settled"))},
		{name: "honors caller cancellation first", method: rpc.WorkerSystemServiceResumeSetupProcedure, response: channelwire.NewErrorResponse(7, denied), cancel: true},
		{name: "keeps the ordinary channel-close behavior", method: rpc.WorkerSystemServiceGetSetupResultProcedure, response: channelwire.NewErrorResponse(7, denied)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, peer, peerWS, _ := pairedRekeyChannel(t)
			ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
			defer cancel()
			replies := make(chan *pb.InnerRpcResponse, 1)
			sentID, err := ch.SendRPCNoWait(ctx, tc.method, nil, RPCHandlers{Response: replies})
			require.NoError(t, err)
			peerID, request := readPeerRequest(t, peer, peerWS)
			require.Equal(t, sentID, peerID)
			require.Equal(t, tc.method, request.GetMethod())
			writePeerMessage(t, peer, peerWS, peerID, &pb.InnerMessage{
				Kind: &pb.InnerMessage_Response{Response: tc.response},
			})
			require.NoError(t, channelwire.WriteChannelMessage(ctx, peerWS, channelwire.CloseNotification(ch.channelID)))
			testutil.Receive(t, ch.ctx.Done(), "the receiver to close after delivering the reply")
			require.Len(t, replies, 1, "the real receiver queued the reply before it closed the channel")
			if tc.cancel {
				cancel()
			}

			// Enter the close branch directly. Both select cases are ready,
			// and the random order of select must not decide this outcome.
			reply, err := ch.rpcResponseOnClose(ctx, tc.method, replies)
			switch {
			case tc.cancel || tc.method == rpc.WorkerSystemServiceGetSetupResultProcedure:
				require.ErrorIs(t, err, context.Canceled)
				assert.Len(t, replies, 1)
			case tc.response.GetError() != nil:
				var refusal *channelwire.RPCError
				require.ErrorAs(t, err, &refusal)
				assert.Equal(t, tc.response.GetError().GetCode(), refusal.Code)
				assert.Equal(t, denied, refusal.Message)
			default:
				require.NoError(t, err)
				assert.Equal(t, "settled", string(reply.GetPayload()))
			}
			assert.False(t, setupreply.IsLost(err))
		})
	}
}
