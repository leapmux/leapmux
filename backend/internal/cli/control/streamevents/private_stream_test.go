package streamevents

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

type privateIPCHandler struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler
	mu      sync.Mutex
	gotReq  *leapmuxv1.StreamInnerRequest
	frames  []*leapmuxv1.InnerStreamMessage
	holdCtx bool
}

func (h *privateIPCHandler) StreamInner(ctx context.Context, req *leapmuxv1.StreamInnerRequest, stream leapmuxv1connect.ControlIPCServiceStreamInnerServerStream) error {
	h.mu.Lock()
	h.gotReq = req
	frames := append([]*leapmuxv1.InnerStreamMessage(nil), h.frames...)
	hold := h.holdCtx
	h.mu.Unlock()
	for _, f := range frames {
		if err := stream.Send(f); err != nil {
			return err
		}
	}
	if hold {
		<-ctx.Done()
	}
	return nil
}

func (h *privateIPCHandler) UpdateStream(context.Context, *leapmuxv1.UpdateStreamRequest) (*leapmuxv1.UpdateStreamResponse, error) {
	return &leapmuxv1.UpdateStreamResponse{}, nil
}

func mustMarshalPrivateEvent(t *testing.T, evt *leapmuxv1.WorkerPrivateEvent) []byte {
	t.Helper()
	b, err := proto.Marshal(evt)
	require.NoError(t, err)
	return b
}

func TestWorkerPrivateStream_ChannelTransport(t *testing.T) {
	t.Parallel()

	ch := &fakeChannel{ctx: context.Background()}
	var updates []*leapmuxv1.WorkerStateUpdate
	var cmds []*leapmuxv1.WorkerLiveCommand
	var bootID string
	var mu sync.Mutex

	stream, err := OpenWorkerPrivateStream(t.Context(), NewChannelTransport(ch, nil), PrivateStreamFilter{
		ClientID: "cli-1",
		Domains:  []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS},
		AgentIDs: []string{"agent-1"},
	}, PrivateStreamHandlers{
		OnStateUpdate: func(_ uint64, _ uint64, u *leapmuxv1.WorkerStateUpdate) {
			mu.Lock()
			updates = append(updates, u)
			mu.Unlock()
		},
		OnCommand: func(_ uint64, _ uint64, c *leapmuxv1.WorkerLiveCommand) {
			mu.Lock()
			cmds = append(cmds, c)
			mu.Unlock()
		},
		OnBootstrapComplete: func(boot *leapmuxv1.WorkerBootstrapComplete) {
			mu.Lock()
			bootID = boot.GetWorkerBootId()
			mu.Unlock()
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { stream.Cancel(); <-stream.Done() })

	assert.Equal(t, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, ch.method)
	var wireReq leapmuxv1.WatchWorkerPrivateEventsRequest
	require.NoError(t, proto.Unmarshal(ch.payload, &wireReq))
	assert.False(t, wireReq.BatchSnapshot)
	assert.Empty(t, wireReq.CheckpointId)
	assert.Equal(t, "cli-1", wireReq.GetClientId())
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS}, wireReq.GetDomains())
	assert.Equal(t, []string{"agent-1"}, wireReq.GetAgentIds())

	ch.cb(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalPrivateEvent(t, &leapmuxv1.WorkerPrivateEvent{
		Rev: 1,
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{
				AgentId: "agent-1", Status: leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
			}},
		}},
	})})
	ch.cb(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalPrivateEvent(t, &leapmuxv1.WorkerPrivateEvent{
		Rev: 1,
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: &leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{
				WorkerBootId: "boot-abc",
			}},
		}},
	})})
	ch.cb(&leapmuxv1.InnerStreamMessage{Payload: mustMarshalPrivateEvent(t, &leapmuxv1.WorkerPrivateEvent{
		Rev: 2,
		Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: &leapmuxv1.WorkerLiveCommand{
			Command: &leapmuxv1.WorkerLiveCommand_AgentTurnEnd{AgentTurnEnd: &leapmuxv1.AgentTurnEndEvent{AgentId: "agent-1"}},
		}},
	})})

	boot, err := stream.WaitBootstrap(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "boot-abc", boot.GetWorkerBootId())

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "boot-abc", bootID)
	require.Len(t, updates, 2)
	assert.Equal(t, "agent-1", updates[0].GetAgentState().GetAgentId())
	require.Len(t, cmds, 1)
	assert.Equal(t, "agent-1", cmds[0].GetAgentTurnEnd().GetAgentId())
}

func TestWorkerPrivateStream_LocalIPCAndPermissionDenied(t *testing.T) {
	t.Parallel()

	t.Run("streams bootstrap and live updates over local IPC", func(t *testing.T) {
		t.Parallel()
		handler := &privateIPCHandler{
			holdCtx: true,
			frames: []*leapmuxv1.InnerStreamMessage{
				{Payload: mustMarshalPrivateEvent(t, &leapmuxv1.WorkerPrivateEvent{
					Rev: 1,
					Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: &leapmuxv1.WorkerStateUpdate{
						Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: &leapmuxv1.TerminalStateLevel{
							TerminalId: "term-1", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY,
						}},
					}},
				})},
				{Payload: mustMarshalPrivateEvent(t, &leapmuxv1.WorkerPrivateEvent{
					Rev: 1,
					Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: &leapmuxv1.WorkerStateUpdate{
						Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{
							WorkerBootId: "boot-ipc",
						}},
					}},
				})},
			},
		}
		connectServer := connect.NewServer()
		leapmuxv1connect.RegisterControlIPCServiceHandler(connectServer, handler)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		client := leapmuxv1connect.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL, connecthttp.WithReadMaxBytes(0))))

		var gotTerm string
		var mu sync.Mutex
		stream, err := OpenWorkerPrivateStream(t.Context(), NewLocalIPCTransport(client, "worker-2", nil), PrivateStreamFilter{
			Domains:     []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS},
			TerminalIDs: []string{"term-1"},
		}, PrivateStreamHandlers{
			OnStateUpdate: func(_ uint64, _ uint64, u *leapmuxv1.WorkerStateUpdate) {
				if ts := u.GetTerminalState(); ts != nil {
					mu.Lock()
					gotTerm = ts.GetTerminalId()
					mu.Unlock()
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { stream.Cancel(); <-stream.Done() })

		boot, err := stream.WaitBootstrap(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "boot-ipc", boot.GetWorkerBootId())

		mu.Lock()
		assert.Equal(t, "term-1", gotTerm)
		mu.Unlock()

		handler.mu.Lock()
		require.NotNil(t, handler.gotReq)
		assert.Equal(t, "worker."+leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, handler.gotReq.GetMethod())
		assert.Equal(t, "worker-2", handler.gotReq.GetTargetWorkerId())
		handler.mu.Unlock()
	})

	t.Run("surfaces upfront PermissionDenied before bootstrap", func(t *testing.T) {
		t.Parallel()
		ch := &fakeChannel{
			ctx: context.Background(),
			streamOnSend: &leapmuxv1.InnerStreamMessage{
				End:   true,
				Error: &leapmuxv1.RpcError{Code: int32(codes.PermissionDenied), Message: "missing scope"},
			},
		}
		stream, err := OpenWorkerPrivateStream(t.Context(), NewChannelTransport(ch, nil), PrivateStreamFilter{
			Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS},
		}, PrivateStreamHandlers{})
		require.NoError(t, err)
		t.Cleanup(func() { stream.Cancel(); <-stream.Done() })

		_, err = stream.WaitBootstrap(t.Context())
		require.Error(t, err)
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(codes.PermissionDenied), rpcErr.Code)
	})
}
