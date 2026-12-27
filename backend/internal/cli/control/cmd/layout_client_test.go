package cmd

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestLayoutCall_SubmitCloseCommandRetriesSameIdempotencyKeyAfterRPCFailure(t *testing.T) {
	var attempts atomic.Int32
	client, requests := newLayoutSubmitTestClientWithResponder(t, func(req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
		if attempts.Add(1) == 1 {
			return nil, connect.NewError(connect.CodeUnavailable, "hub temporarily unavailable")
		}
		env := req.GetCommands()[0]
		return &leapmuxv1.ExecuteLayoutCommandsResponse{
			Rev: 8,
			Results: []*leapmuxv1.LayoutCommandResult{{
				ClientSeq:      env.GetClientSeq(),
				IdempotencyKey: env.GetIdempotencyKey(),
				Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 8}},
			}},
		}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lc := &layoutCall{ctx: ctx, c: client, bs: &LayoutBootstrap{Rev: 7, ClientID: "cli-test:layout"}}
	closeCmd := cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ag-1"}},
	})
	err := lc.submitCloseCommand(closeCmd, []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "ag-1"}})
	require.NoError(t, err)
	require.EqualValues(t, 2, attempts.Load())
	first := <-requests
	second := <-requests
	assert.True(t, proto.Equal(first, second), "an uncertain retry must preserve the submitted envelope identity and body")
}

func TestLayoutCall_ExecuteEnvelopesRefusesNilBootstrap(t *testing.T) {
	t.Parallel()
	lc := &layoutCall{ctx: context.Background()}
	_, err := lc.executeEnvelopes([]*leapmuxv1.LayoutCommandEnvelope{{ClientSeq: 1, Command: cmdCloseTabs(&leapmuxv1.CloseTabsCommand{})}})
	require.ErrorContains(t, err, "bootstrap is nil")
}

func TestLayoutCall_ExecuteEnvelopesRefusesInvalidResultCount(t *testing.T) {
	for _, count := range []int{0, 2} {
		results := make([]*leapmuxv1.LayoutCommandResult, count)
		for i := range results {
			results[i] = &leapmuxv1.LayoutCommandResult{ClientSeq: uint64(i + 1)}
		}
		client, _ := newLayoutSubmitTestClient(t, &leapmuxv1.ExecuteLayoutCommandsResponse{Results: results})
		lc := &layoutCall{ctx: context.Background(), c: client, bs: &LayoutBootstrap{Rev: 1, ClientID: "cli-test:layout"}}
		_, err := lc.executeEnvelopes(lc.wrapCommands([]*leapmuxv1.LayoutCommand{cmdCloseTabs(&leapmuxv1.CloseTabsCommand{})}))
		assert.ErrorContains(t, err, "expected 1 results")
	}
}

func TestLayoutCall_TrySubmitCommandsAndSubmitCommands(t *testing.T) {
	t.Run("rejection wraps as CodeConflict and reports reason", func(t *testing.T) {
		client, _ := newLayoutSubmitTestClient(t, &leapmuxv1.ExecuteLayoutCommandsResponse{
			Rev: 1,
			Results: []*leapmuxv1.LayoutCommandResult{{
				ClientSeq: 1,
				Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
					Reason:  leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID,
					Message: "tile missing",
				}},
			}},
		})
		lc := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{Rev: 1, ClientID: "cli-test:layout"}}
		ok, reason, err := lc.trySubmitCommands(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{}))
		assert.False(t, ok)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, reason)
		require.Error(t, err)
		assert.Equal(t, cli.CodeConflict, cli.FromError(err).Code)
		assert.Contains(t, err.Error(), "tile missing")
	})

	t.Run("transport error stays unwrapped with UNSPECIFIED reason", func(t *testing.T) {
		client, _ := newLayoutSubmitTestClientWithResponder(t, func(*leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "hub down")
		})
		lc := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{Rev: 1, ClientID: "cli-test:layout"}}
		ok, reason, err := lc.trySubmitCommands(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{}))
		assert.False(t, ok)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED, reason)
		require.Error(t, err)
		assert.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code)
		assert.Equal(t, cli.CodeUnavailable, cli.FromError(lc.submitCommands(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{}))).Code)
	})
}

type layoutSubmitTestHub struct {
	leapmuxv1connect.UnimplementedLayoutServiceHandler
	requests chan *leapmuxv1.ExecuteLayoutCommandsRequest
	respond  func(*leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error)
}

func (s *layoutSubmitTestHub) ExecuteLayoutCommands(ctx context.Context, request *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	cloned := proto.Clone(request).(*leapmuxv1.ExecuteLayoutCommandsRequest)
	select {
	case s.requests <- cloned:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.respond(cloned)
}

func newLayoutSubmitTestClient(t *testing.T, response *leapmuxv1.ExecuteLayoutCommandsResponse) (*control.HubClient, <-chan *leapmuxv1.ExecuteLayoutCommandsRequest) {
	t.Helper()
	return newLayoutSubmitTestClientWithResponder(t, func(*leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
		return response, nil
	})
}

func newLayoutSubmitTestClientWithResponder(t *testing.T, respond func(*leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error)) (*control.HubClient, <-chan *leapmuxv1.ExecuteLayoutCommandsRequest) {
	t.Helper()
	isolateCLIEnv(t)
	hub := &layoutSubmitTestHub{requests: make(chan *leapmuxv1.ExecuteLayoutCommandsRequest, 4), respond: respond}
	server := connect.NewServer()
	leapmuxv1connect.RegisterLayoutServiceHandler(server, hub)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	transport := hubtransporttest.NewServer(t, mux)
	client, err := control.NewClientOrAnonymous(transport.URL)
	require.NoError(t, err)
	return client, hub.requests
}

// scriptedIPC is a ControlIPCService that answers each call with what a test
// scripts, and records the requests it received. It stands in for the worker's
// IPC server where the real router cannot produce the answer under test, such
// as an in-band error on a hub call.
type scriptedIPC struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler
	// callInner answers CallInner.
	callInner func(*leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error)
	// streamFrames are the frames StreamInner sends before it waits for the
	// caller to end the stream.
	streamFrames []*leapmuxv1.InnerStreamMessage

	mu      sync.Mutex
	unaries []*leapmuxv1.CallInnerRequest
	streams []*leapmuxv1.StreamInnerRequest
}

func (s *scriptedIPC) CallInner(_ context.Context, req *leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
	s.mu.Lock()
	s.unaries = append(s.unaries, proto.Clone(req).(*leapmuxv1.CallInnerRequest))
	s.mu.Unlock()
	return s.callInner(req)
}

func (s *scriptedIPC) StreamInner(ctx context.Context, req *leapmuxv1.StreamInnerRequest, stream leapmuxv1connect.ControlIPCServiceStreamInnerServerStream) error {
	s.mu.Lock()
	s.streams = append(s.streams, proto.Clone(req).(*leapmuxv1.StreamInnerRequest))
	s.mu.Unlock()
	for _, frame := range s.streamFrames {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *scriptedIPC) unaryRequests() []*leapmuxv1.CallInnerRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*leapmuxv1.CallInnerRequest(nil), s.unaries...)
}

func (s *scriptedIPC) streamRequests() []*leapmuxv1.StreamInnerRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*leapmuxv1.StreamInnerRequest(nil), s.streams...)
}

// startScriptedIPC serves ipc on a local socket and returns a worker-IPC
// client for it, the client a worker-spawned agent holds.
func startScriptedIPC(t *testing.T, ipc *scriptedIPC) *control.WorkerIPCClient {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses unix sockets; npipe variant exercised elsewhere")
	}
	isolateCLIEnv(t)
	server := connect.NewServer()
	leapmuxv1connect.RegisterControlIPCServiceHandler(server, ipc)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	socketURL := hubtransporttest.NewSocketServer(t, "layout-ipc", mux)
	c, err := control.NewLocalClient(socketURL, "ipc-token")
	require.NoError(t, err)
	return c
}

// marshalReply answers a CallInner with msg as its payload.
func marshalReply(t *testing.T, msg proto.Message) *leapmuxv1.InnerRpcResponse {
	t.Helper()
	payload, err := proto.Marshal(msg)
	require.NoError(t, err)
	return channelwire.NewPayloadResponse(payload)
}

// The bootstrap of a worker-spawned client asks the hub's GetLayoutSnapshot
// through the worker's IPC and indexes the returned snapshot.
func TestLayoutBootstrap_LocalIPCFetchesTheSnapshot(t *testing.T) {
	snapshot := &leapmuxv1.LayoutStateSnapshot{
		UserId: "u-1",
		Rev:    4,
		Workspaces: []*leapmuxv1.WorkspaceLayoutSummary{
			{WorkspaceId: "ws-1", RootNodeId: "root-1"},
		},
	}
	ipc := &scriptedIPC{callInner: func(*leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
		return marshalReply(t, &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: snapshot}), nil
	}}
	c := startScriptedIPC(t, ipc)

	bs, err := layoutBootstrap(t.Context(), c, []string{"ws-1"})

	require.NoError(t, err)
	assert.True(t, proto.Equal(snapshot, bs.State.Raw), "the snapshot is the one the Hub answered")
	assert.EqualValues(t, 4, bs.Rev)
	assert.Equal(t, layoutClientID(), bs.ClientID)
	requests := ipc.unaryRequests()
	require.Len(t, requests, 1, "the bootstrap is one unary call")
	assert.Equal(t, "hub."+leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure, requests[0].GetMethod())
	assert.Empty(t, requests[0].GetTargetWorkerId(), "a hub call specifies no worker")
	var sent leapmuxv1.GetLayoutSnapshotRequest
	require.NoError(t, proto.Unmarshal(requests[0].GetPayload(), &sent))
	assert.Equal(t, []string{"ws-1"}, sent.GetWorkspaceIds())
}

// An in-band error keeps its code on the local-IPC transport, as it does on
// the hub transport.
func TestLayoutBootstrap_LocalIPCKeepsTheCodeOfAnInBandError(t *testing.T) {
	ipc := &scriptedIPC{callInner: func(*leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
		return channelwire.NewErrorResponse(int32(codes.NotFound), "no such workspace"), nil
	}}
	c := startScriptedIPC(t, ipc)

	bs, err := layoutBootstrap(t.Context(), c, []string{"ws-1"})

	require.Error(t, err)
	assert.Nil(t, bs)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "no such workspace")
}

// A failure that the worker relays as a transport error keeps its code too.
func TestLayoutBootstrap_LocalIPCKeepsTheCodeOfARelayedFailure(t *testing.T) {
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)

	bs, err := layoutBootstrap(t.Context(), c, []string{"ws-1"})

	require.Error(t, err)
	assert.Nil(t, bs)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Equal(t, []string{leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure}, hub.called())
}

// A reply that carries no snapshot is refused.
func TestLayoutBootstrap_RefusesAReplyWithNoSnapshot(t *testing.T) {
	for name, reply := range map[string]*leapmuxv1.InnerRpcResponse{
		"empty payload":     {},
		"no snapshot field": marshalReply(t, &leapmuxv1.GetLayoutSnapshotResponse{}),
	} {
		t.Run(name, func(t *testing.T) {
			ipc := &scriptedIPC{callInner: func(*leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
				return reply, nil
			}}
			c := startScriptedIPC(t, ipc)

			bs, err := layoutBootstrap(t.Context(), c, []string{"ws-1"})

			require.Error(t, err)
			assert.Nil(t, bs)
			assert.Contains(t, err.Error(), "the Hub returned no snapshot")
		})
	}
}

// watchUserEventFrame wraps evt as one frame of a WatchUser stream.
func watchUserEventFrame(t *testing.T, evt *leapmuxv1.WatchUserEvent) *leapmuxv1.InnerStreamMessage {
	t.Helper()
	payload, err := proto.Marshal(evt)
	require.NoError(t, err)
	return &leapmuxv1.InnerStreamMessage{Payload: payload}
}

// The local WatchUser stream hands each decoded event to onEvent, forwards
// ClientID and WorkspaceIds, and ends when onEvent asks it to stop.
func TestStreamWatchUserLocal_DeliversEventsUntilOnEventStops(t *testing.T) {
	bootstrap := &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Bootstrap{
		Bootstrap: &leapmuxv1.UserSyncBootstrap{Rev: 2},
	}}
	ipc := &scriptedIPC{streamFrames: []*leapmuxv1.InnerStreamMessage{
		// A frame with no payload carries no event and is skipped.
		{},
		watchUserEventFrame(t, bootstrap),
	}}
	c := startScriptedIPC(t, ipc)

	var got []*leapmuxv1.WatchUserEvent
	err := streamWatchUserLocal(testutil.DeadlineContext(t), c, channelwire.UserEventsOptions{
		WorkspaceIDs: []string{"ws-1"},
		ClientID:     "cli-watch",
	}, func(evt *leapmuxv1.WatchUserEvent) (bool, error) {
		got = append(got, evt)
		return true, nil
	})

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, proto.Equal(bootstrap, got[0]))
	requests := ipc.streamRequests()
	require.Len(t, requests, 1)
	assert.Equal(t, "hub."+hubrpc.WatchUserStream, requests[0].GetMethod())
	assert.NotEmpty(t, requests[0].GetClientRequestId(), "the router keys the stream by its client request id")
	var sent leapmuxv1.WatchUserRequest
	require.NoError(t, proto.Unmarshal(requests[0].GetPayload(), &sent))
	assert.Equal(t, []string{"ws-1"}, sent.GetWorkspaceIds())
	assert.Equal(t, "cli-watch", sent.GetClientId())
}

// An in-band error frame ends the stream with its code, as an in-band error
// does on every other local-IPC call.
func TestStreamWatchUserLocal_KeepsTheCodeOfAnInBandError(t *testing.T) {
	ipc := &scriptedIPC{streamFrames: []*leapmuxv1.InnerStreamMessage{
		{Error: &leapmuxv1.RpcError{Code: int32(codes.PermissionDenied), Message: "this bearer cannot watch the user"}},
	}}
	c := startScriptedIPC(t, ipc)

	delivered := 0
	err := streamWatchUserLocal(testutil.DeadlineContext(t), c, channelwire.UserEventsOptions{}, func(*leapmuxv1.WatchUserEvent) (bool, error) {
		delivered++
		return false, nil
	})

	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "this bearer cannot watch the user")
	assert.Zero(t, delivered, "an error frame carries no event")
}

func TestLayoutCall_SubmitCloseCommandRejectsEmptyIdempotencyKey(t *testing.T) {
	client, _ := newLayoutSubmitTestClient(t, &leapmuxv1.ExecuteLayoutCommandsResponse{
		Rev: 2,
		Results: []*leapmuxv1.LayoutCommandResult{{
			ClientSeq:      1,
			IdempotencyKey: "",
			Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 2}},
		}},
	})
	lc := &layoutCall{ctx: context.Background(), c: client, bs: &LayoutBootstrap{Rev: 1, ClientID: "cli-test:layout"}}
	err := lc.submitCloseCommand(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ag-1"}},
	}), []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "ag-1"}})
	require.Error(t, err, "empty idempotency_key from Hub must not be accepted as a confirmed close")
}

func TestLayoutCall_TabPinnedRejectionFormatting(t *testing.T) {
	rejResult := &leapmuxv1.LayoutCommandResult{
		ClientSeq: 1,
		Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
			Reason:  leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED,
			Message: "pinned tab ag-1 cannot be closed; unpin it first",
		}},
	}
	cmdErr := layoutCommandError(rejResult)
	require.Error(t, cmdErr)
	assert.Equal(t, "pinned tab ag-1 cannot be closed; unpin it first", cmdErr.Error())

	client, _ := newLayoutSubmitTestClientWithResponder(t, func(req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
		env := req.GetCommands()[0]
		return &leapmuxv1.ExecuteLayoutCommandsResponse{
			Rev: 3,
			Results: []*leapmuxv1.LayoutCommandResult{{
				ClientSeq:      env.GetClientSeq(),
				IdempotencyKey: env.GetIdempotencyKey(),
				Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
					Reason:  leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED,
					Message: "pinned tab ag-1 cannot be closed; unpin it first",
				}},
			}},
		}, nil
	})
	lc := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{Rev: 2, ClientID: "cli-test:layout"}}

	ok, reason, err := lc.trySubmitCommands(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{}))
	assert.False(t, ok)
	assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED, reason)
	require.Error(t, err)
	assert.Equal(t, cli.CodeConflict, cli.FromError(err).Code)
	assert.NotContains(t, err.Error(), "conflict: conflict:")

	closeErr := lc.submitCloseCommand(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ag-1"}},
	}), []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "ag-1"}})
	require.Error(t, closeErr)
	assert.Equal(t, cli.CodeConflict, cli.FromError(closeErr).Code)
	assert.Contains(t, closeErr.Error(), "unpin it first")
	assert.NotContains(t, closeErr.Error(), "the tabs changed before the close committed")
}

// Only a rejection that a change caused may say so. Every other one keeps its own
// cause, so that the user does not review tabs that did not change.
func TestLayoutCall_CloseRejectionStatesItsCause(t *testing.T) {
	const changed = "the tabs changed before the close committed"
	const reasonPrefix = "LAYOUT_COMMAND_REJECTION_REASON_"
	for _, tc := range []struct {
		reason  leapmuxv1.LayoutCommandRejectionReason
		message string
		want    []string
		changed bool
	}{
		{leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "duplicate tab", []string{"duplicate tab"}, true},
		{leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab not found", []string{"tab not found"}, true},
		{leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, "workspace ws is archived; unarchive it first", []string{"unarchive it first"}, false},
		{leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, "", []string{reasonPrefix + "ROOT_NODE_PROTECTED"}, false},
		{leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED, "pinned tab ag-1 cannot be closed; unpin it first", []string{"unpin it first"}, false},
	} {
		t.Run(tc.reason.String(), func(t *testing.T) {
			client, _ := newLayoutSubmitTestClientWithResponder(t, func(req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
				env := req.GetCommands()[0]
				return &leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{{
					ClientSeq: env.GetClientSeq(), IdempotencyKey: env.GetIdempotencyKey(),
					Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{Reason: tc.reason, Message: tc.message}},
				}}}, nil
			})
			lc := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{Rev: 2, ClientID: "cli-test:layout"}}

			err := lc.submitCloseCommand(cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
				Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ag-1"}},
			}), []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "ag-1"}})

			require.Error(t, err)
			assert.Equal(t, cli.CodeConflict, cli.FromError(err).Code)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
			}
			assert.Equal(t, tc.changed, strings.Contains(err.Error(), changed), err.Error())
		})
	}
}

// The cells of a grid follow their row and then their column, as numbers. A cell
// without a valid position comes after every other cell.
func TestIndexLayoutSnapshot_OrdersGridCells(t *testing.T) {
	t.Parallel()
	nodes := []*leapmuxv1.LayoutNodeRecord{{NodeId: "grid", Kind: leapmuxv1.NodeKind_NODE_KIND_GRID}}
	for nodeID, position := range map[string]string{
		"r0c10": "0,10", "r0c2": "0,2", "r10c0": "10,0", "r2c0": "2,0",
		"tie-b": "0,3", "tie-a": "0,3", "malformed": "b", "empty": "",
	} {
		nodes = append(nodes, &leapmuxv1.LayoutNodeRecord{
			NodeId: nodeID, ParentId: "grid", Position: position, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		})
	}

	snap := indexLayoutSnapshot(&leapmuxv1.LayoutStateSnapshot{Nodes: nodes})

	assert.Equal(t, []string{"r0c2", "tie-a", "tie-b", "r0c10", "r2c0", "r10c0", "empty", "malformed"}, snap.Children["grid"])
}
