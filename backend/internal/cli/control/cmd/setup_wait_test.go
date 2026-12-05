package cmd

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/setupreply"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type waitingSetupIPC struct {
	rpc.UnimplementedControlIPCServiceHandler
	peerDeadline bool
}

const setupFixturePeerDeadline = defaultInnerRPCTimeout - time.Second

func (s waitingSetupIPC) CallInner(ctx context.Context, _ *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
	delay := 75 * time.Second
	if s.peerDeadline {
		delay = setupFixturePeerDeadline
	}
	select {
	case <-time.After(delay):
		if s.peerDeadline {
			return nil, connect.NewError(connect.CodeDeadlineExceeded, "the Worker could not read the receipt in time")
		}
		return channelwire.NewPayloadResponse(nil), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSetupMutationsWaitWhileWorkerIPCIsConnected(t *testing.T) {
	for _, tc := range []struct {
		name         string
		method       string
		cancel       bool
		peerDeadline bool
	}{
		{name: "waits for Apply", method: rpc.WorkerSystemServiceApplySetupProcedure},
		{name: "waits for Resume", method: rpc.WorkerSystemServiceResumeSetupProcedure},
		{name: "limits a receipt read", method: rpc.WorkerSystemServiceGetSetupResultProcedure},
		{name: "reports a receipt deadline from the peer", method: rpc.WorkerSystemServiceGetSetupResultProcedure, peerDeadline: true},
		{name: "stops waiting when the caller cancels", method: rpc.WorkerSystemServiceApplySetupProcedure, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, err := control.NewLocalClient("unix:///unused-fixture.sock", "test-token")
				require.NoError(t, err)
				server := connect.NewServer()
				rpc.RegisterControlIPCServiceHandler(server, waitingSetupIPC{peerDeadline: tc.peerDeadline})
				handler := http.NewServeMux()
				connecthttp.Mount(handler, server)
				roundTrip := setupRoundTripper(func(req *http.Request) (*http.Response, error) {
					if err := req.Context().Err(); err != nil {
						return nil, err
					}
					reply := httptest.NewRecorder()
					handler.ServeHTTP(reply, req)
					return reply.Result(), nil
				})
				client.HTTPClient.Transport = roundTrip
				client.StreamHTTPClient.Transport = roundTrip
				dest := setupDestination{session: &session{c: client}, worker: "fixture-worker"}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancel {
					go func() {
						select {
						case <-time.After(time.Minute):
							cancel()
						case <-ctx.Done():
						}
					}()
				}
				started := time.Now()
				_, err = setupWorkerCall(ctx, dest, tc.method, &pb.ApplySetupRequest{}, &pb.ApplySetupResponse{})
				switch {
				case tc.cancel:
					require.ErrorIs(t, err, context.Canceled)
					assert.Equal(t, time.Minute, time.Since(started))
				case tc.method == rpc.WorkerSystemServiceGetSetupResultProcedure:
					// The peer's deadline can arrive without the local context error.
					require.Equal(t, connect.CodeDeadlineExceeded, connect.CodeOf(err))
					limit := defaultInnerRPCTimeout
					if tc.peerDeadline {
						var verdict *connect.Error
						require.ErrorAs(t, err, &verdict)
						assert.True(t, verdict.IsRemote())
						limit = setupFixturePeerDeadline
					}
					assert.Equal(t, limit, time.Since(started))
				default:
					require.NoError(t, err)
					assert.Equal(t, 75*time.Second, time.Since(started))
				}
			})
		})
	}
}

func TestSetupIPCRejectsADialFailureBeforeSending(t *testing.T) {
	client, err := control.NewLocalClient("unix:///unused-fixture.sock", "test-token")
	require.NoError(t, err)
	client.StreamHTTPClient.Transport = setupRoundTripper(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: io.ErrUnexpectedEOF}
	})
	dest := setupDestination{session: &session{c: client}, worker: "fixture-worker"}
	_, err = setupWorkerCall(t.Context(), dest, rpc.WorkerSystemServiceApplySetupProcedure, &pb.ApplySetupRequest{}, &pb.ApplySetupResponse{})
	var failure *codedRPCError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, stageChannelOpenFailed, failure.Code)
	assert.False(t, setupreply.IsLost(failure.Cause))
}
