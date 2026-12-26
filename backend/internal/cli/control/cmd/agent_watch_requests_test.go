package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

type requestWatchRead struct {
	agentID string
	reply   chan []*leapmuxv1.AgentControlRequest
}

type requestWatchEnqueue struct {
	request *leapmuxv1.EnqueueAgentInputRequest
	reply   chan codes.Code
}

type requestWatchProbe struct {
	inputID string
	reply   chan *leapmuxv1.ListAgentInputQueueResponse
}

// fakeControlsPrivateStream is one WatchWorkerPrivateEvents stream served by
// requestWatchTestWorker for WORKER_STATE_DOMAIN_CONTROLS.
type fakeControlsPrivateStream struct {
	req    *leapmuxv1.WatchWorkerPrivateEventsRequest
	frames chan *leapmuxv1.WorkerPrivateEvent
	fail   chan *leapmuxv1.RpcError
}

func (s *fakeControlsPrivateStream) send(evt *leapmuxv1.WorkerPrivateEvent) {
	s.frames <- evt
}

func (s *fakeControlsPrivateStream) sendControls(agentID string, requests ...*leapmuxv1.AgentControlRequest) {
	s.send(controlsStateEvent(agentID, requests...))
}

func (s *fakeControlsPrivateStream) sendBootstrap() {
	s.send(activityBootstrapCompleteEvent())
}

func controlsStateEvent(agentID string, requests ...*leapmuxv1.AgentControlRequest) *leapmuxv1.WorkerPrivateEvent {
	return activityStateUpdateEvent(&leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_AgentControls{
			AgentControls: &leapmuxv1.AgentControlsState{
				AgentId:  agentID,
				Requests: requests,
			},
		},
	})
}

type requestWatchTestWorker struct {
	mu         sync.Mutex
	agents     map[string]*leapmuxv1.AgentInfo
	streams    chan *fakeControlsPrivateStream
	reads      chan requestWatchRead
	sends      chan requestWatchEnqueue
	probes     chan requestWatchProbe
	steers     chan string
	enqueueAck *leapmuxv1.EnqueueAgentInputResponse
	steerState leapmuxv1.AgentInputState
}

func newRequestWatchTestWorker(rows ...*leapmuxv1.AgentInfo) *requestWatchTestWorker {
	w := &requestWatchTestWorker{
		agents:  make(map[string]*leapmuxv1.AgentInfo, len(rows)),
		streams: make(chan *fakeControlsPrivateStream, 8),
		reads:   make(chan requestWatchRead, 8),
		sends:   make(chan requestWatchEnqueue, 8),
		probes:  make(chan requestWatchProbe, 8),
		steers:  make(chan string, 8),
	}
	for _, row := range rows {
		w.agents[row.GetId()] = row
	}
	return w
}

func (w *requestWatchTestWorker) listAgents(payload []byte) *leapmuxv1.ListAgentsResponse {
	var in leapmuxv1.ListAgentsRequest
	_ = proto.Unmarshal(payload, &in)
	resp := &leapmuxv1.ListAgentsResponse{}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, id := range in.GetTabIds() {
		if row, ok := w.agents[id]; ok {
			resp.Agents = append(resp.Agents, proto.CloneOf(row))
		}
	}
	for id, row := range w.agents {
		if !slices.Contains(in.GetTabIds(), id) && slices.Contains(in.GetSpawnedByAgentIds(), row.GetSpawnedByAgentId()) {
			resp.Agents = append(resp.Agents, proto.CloneOf(row))
		}
	}
	return resp
}

func (w *requestWatchTestWorker) servePrivate(ctx context.Context, payload []byte, send func(*leapmuxv1.InnerStreamMessage) error) {
	var in leapmuxv1.WatchWorkerPrivateEventsRequest
	if err := proto.Unmarshal(payload, &in); err != nil {
		_ = send(channelwire.NewStreamError(int32(codes.InvalidArgument), err.Error()))
		return
	}
	stream := &fakeControlsPrivateStream{
		req:    &in,
		frames: make(chan *leapmuxv1.WorkerPrivateEvent, 32),
		fail:   make(chan *leapmuxv1.RpcError, 1),
	}
	select {
	case w.streams <- stream:
	case <-ctx.Done():
		return
	}
	for {
		select {
		case evt := <-stream.frames:
			raw, err := proto.Marshal(evt)
			if err != nil {
				return
			}
			if send(&leapmuxv1.InnerStreamMessage{Payload: raw}) != nil {
				return
			}
		case rpcErr := <-stream.fail:
			_ = send(channelwire.NewStreamError(rpcErr.GetCode(), rpcErr.GetMessage()))
			return
		case <-ctx.Done():
			return
		}
	}
}

func (w *requestWatchTestWorker) readRequests(ctx context.Context, payload []byte) (*leapmuxv1.ListControlRequestsResponse, error) {
	req := new(leapmuxv1.ListControlRequestsRequest)
	if err := proto.Unmarshal(payload, req); err != nil {
		return nil, err
	}
	reply := make(chan []*leapmuxv1.AgentControlRequest, 1)
	select {
	case w.reads <- requestWatchRead{agentID: req.GetAgentId(), reply: reply}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case requests := <-reply:
		return &leapmuxv1.ListControlRequestsResponse{Requests: requests}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *requestWatchTestWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure:
		w.servePrivate(ctx, req.GetPayload(), func(msg *leapmuxv1.InnerStreamMessage) error { return rw.SendStream(ctx, msg) })
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(rw, w.listAgents(req.GetPayload()))
	case leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure:
		input := new(leapmuxv1.SteerQueuedAgentInputRequest)
		if err := proto.Unmarshal(req.GetPayload(), input); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.steers <- input.GetInputId()
		response := &leapmuxv1.SteerQueuedAgentInputResponse{}
		if w.steerState != leapmuxv1.AgentInputState_AGENT_INPUT_STATE_UNSPECIFIED {
			response.Snapshot = &leapmuxv1.AgentInputQueueSnapshot{
				ActiveTurn: true,
				Items: []*leapmuxv1.QueuedAgentInput{{
					Id: input.GetInputId(), State: w.steerState, Error: "native steer failed",
				}},
			}
		}
		writeProtoResponse(rw, response)
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		response, err := w.readRequests(ctx, req.GetPayload())
		if err == nil {
			writeProtoResponse(rw, response)
		}
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		input := new(leapmuxv1.EnqueueAgentInputRequest)
		if err := proto.Unmarshal(req.GetPayload(), input); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		reply := make(chan codes.Code, 1)
		select {
		case w.sends <- requestWatchEnqueue{request: input, reply: reply}:
		case <-ctx.Done():
			return
		}
		select {
		case code := <-reply:
			if code != codes.OK {
				_ = rw.SendError(int32(code), "the enqueue result did not reach the caller")
				return
			}
			ack := w.enqueueAck
			if ack == nil {
				ack = &leapmuxv1.EnqueueAgentInputResponse{AcceptedSeq: 1}
			}
			writeProtoResponse(rw, ack)
		case <-ctx.Done():
		}
	case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
		input := new(leapmuxv1.ListAgentInputQueueRequest)
		if err := proto.Unmarshal(req.GetPayload(), input); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		reply := make(chan *leapmuxv1.ListAgentInputQueueResponse, 1)
		select {
		case w.probes <- requestWatchProbe{inputID: input.GetReplyInputId(), reply: reply}:
		case <-ctx.Done():
			return
		}
		select {
		case result := <-reply:
			writeProtoResponse(rw, result)
		case <-ctx.Done():
		}
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

type requestWatchTestSiblings struct {
	workers map[string]*requestWatchTestWorker
}

func (s requestWatchTestSiblings) CallInner(ctx context.Context, workerID string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	w := s.workers[workerID]
	if w == nil {
		return nil, fmt.Errorf("unexpected call %s on %s", req.GetMethod(), workerID)
	}
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		return proto.Marshal(w.listAgents(req.GetPayload()))
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		response, err := w.readRequests(ctx, req.GetPayload())
		if err != nil {
			return nil, err
		}
		return proto.Marshal(response)
	default:
		return nil, fmt.Errorf("unexpected call %s on %s", req.GetMethod(), workerID)
	}
}

func (s requestWatchTestSiblings) StreamInner(ctx context.Context, workerID string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest,
	onMsg func(*leapmuxv1.InnerStreamMessage) error, _ func(channel.StreamController),
) error {
	w := s.workers[workerID]
	if w == nil || req.GetMethod() != leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure {
		return fmt.Errorf("unexpected stream %s on %s", req.GetMethod(), workerID)
	}
	w.servePrivate(ctx, req.GetPayload(), onMsg)
	return nil
}

func readyWatchRequest(handle string) *leapmuxv1.AgentControlRequest {
	return &leapmuxv1.AgentControlRequest{
		ClaimToken: handle, RequestId: "native-request",
		ResponseState: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
	}
}

func TestWatchRequestsOverIPC_FollowsChildrenAndRecoversPendingAlerts(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	coordinatorID := "agent-1"
	localChild := &leapmuxv1.AgentInfo{
		Id:                     "child-local",
		Status:                 leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
		PublishedActivityState: waiting,
		SpawnedByAgentId:       coordinatorID,
	}
	remoteChild := &leapmuxv1.AgentInfo{
		Id:                     "child-remote",
		Status:                 leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
		PublishedActivityState: waiting,
		SpawnedByAgentId:       coordinatorID,
	}
	sibling := &leapmuxv1.AgentInfo{
		Id:                     "unrelated",
		Status:                 leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
		PublishedActivityState: waiting,
		SpawnedByAgentId:       "different-agent",
	}
	nativeChild := &leapmuxv1.AgentInfo{
		Id:                     "native-child",
		Status:                 leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE,
		PublishedActivityState: waiting,
		SpawnedByAgentId:       coordinatorID,
		ParentAgentId:          coordinatorID,
	}
	local, remote := newRequestWatchTestWorker(localChild, nativeChild), newRequestWatchTestWorker(remoteChild, sibling)
	userEvents := newFakeUserEvents()
	startSpawnIPC(t, &recordingHub{}, local, func(r *controlipc.Router) {
		r.HubStreams = userEvents
		r.CrossWorker = requestWatchTestSiblings{
			workers: map[string]*requestWatchTestWorker{"worker-B": remote},
		}
	})
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "unrelated")

	run := runControlLive(t, "agent", "watch-requests", "--notify", "self", "--json")
	hub := receive(t, ctx, userEvents.sessions)
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord(coordinatorID, "ws-1", "worker-A"),
		agentTabRecord(sibling.GetId(), "ws-1", "worker-B"), agentTabRecord(nativeChild.GetId(), "ws-1", "worker-A")))
	ready := run.next(t, ctx)
	require.Equal(t, kindStreamReady, ready.Kind)
	require.Equal(t, coordinatorID, ready.TabID, "the socket identity overrides the environment")

	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	duplicate := runControlLive(t, "agent", "watch-requests", "--notify", "self", "--json")
	select {
	case <-userEvents.sessions:
		t.Fatal("a different CLI config must not open a second watcher on the same socket")
	case code := <-duplicate.code:
		require.Equal(t, cli.ExitOK, code)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord(coordinatorID, "ws-1", "worker-A"),
		agentTabRecord(sibling.GetId(), "ws-1", "worker-B"),
		agentTabRecord(nativeChild.GetId(), "ws-1", "worker-A"),
		agentTabRecord(remoteChild.GetId(), "ws-1", "worker-B"),
	))
	remoteStream := receive(t, ctx, remote.streams)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS}, remoteStream.req.GetDomains())
	assert.Equal(t, []string{remoteChild.GetId()}, remoteStream.req.GetAgentIds())
	remoteStream.sendControls(remoteChild.GetId(), readyWatchRequest("remote-first"))
	remoteStream.sendBootstrap()
	assert.Equal(t, "remote-first", run.next(t, ctx).Request)
	firstSend := receive(t, ctx, local.sends)
	require.Equal(t, coordinatorID, firstSend.request.GetAgentId())
	require.Contains(t, firstSend.request.GetText(), remoteChild.GetId())
	require.Contains(t, firstSend.request.GetText(), "remote-first")

	// A second child can open and surface a pending prompt while the first
	// alert's enqueue has yet to return.
	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord(coordinatorID, "ws-1", "worker-A"),
		agentTabRecord(sibling.GetId(), "ws-1", "worker-B"),
		agentTabRecord(nativeChild.GetId(), "ws-1", "worker-A"),
		agentTabRecord(remoteChild.GetId(), "ws-1", "worker-B"),
		agentTabRecord(localChild.GetId(), "ws-1", "worker-A"),
	))
	localStream := receive(t, ctx, local.streams)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS}, localStream.req.GetDomains())
	assert.Equal(t, []string{localChild.GetId()}, localStream.req.GetAgentIds())
	localStream.sendControls(localChild.GetId(), readyWatchRequest("local-first"))
	localStream.sendBootstrap()
	assert.Equal(t, "local-first", run.next(t, ctx).Request)

	// The queue may have accepted an alert whose response the CLI lost.
	firstSend.reply <- codes.Unavailable
	check := receive(t, ctx, local.probes)
	assert.Equal(t, firstSend.request.GetInputId(), check.inputID)
	check.reply <- &leapmuxv1.ListAgentInputQueueResponse{AcceptedSeq: 1}
	localSend := receive(t, ctx, local.sends)
	assert.Contains(t, localSend.request.GetText(), "local-first")
	assert.NotEqual(t, firstSend.request.GetInputId(), localSend.request.GetInputId())
	localSend.reply <- codes.OK

	// A replacement with PayloadTruncated falls back to unary ListControlRequests.
	truncatedReplacement := readyWatchRequest("remote-replacement")
	truncatedReplacement.PayloadTruncated = true
	remoteStream.sendControls(remoteChild.GetId(), truncatedReplacement)
	read := receive(t, ctx, remote.reads)
	assert.Equal(t, remoteChild.GetId(), read.agentID)
	replacement := readyWatchRequest("remote-replacement")
	read.reply <- []*leapmuxv1.AgentControlRequest{replacement}
	assert.Equal(t, replacement.GetClaimToken(), run.next(t, ctx).Request)
	receive(t, ctx, local.sends).reply <- codes.OK

	// Reconnection must report a new pending request and suppress the one
	// already reported, even though both appear in the same AgentControlsState.
	remoteStream.fail <- &leapmuxv1.RpcError{Code: int32(codes.Unavailable), Message: "test disconnect"}
	reconnected := receive(t, ctx, remote.streams)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS}, reconnected.req.GetDomains())
	assert.Equal(t, []string{remoteChild.GetId()}, reconnected.req.GetAgentIds())
	reconnected.sendControls(remoteChild.GetId(), replacement, readyWatchRequest("during-gap"))
	reconnected.sendBootstrap()
	assert.Equal(t, "during-gap", run.next(t, ctx).Request)
	gapSend := receive(t, ctx, local.sends)
	assert.Contains(t, gapSend.request.GetText(), "during-gap")
	gapSend.reply <- codes.OK

	assert.Empty(t, local.reads, "non-truncated inline controls state must not fall back to ListControlRequests")

	hub.send(layoutDeltaEvent([]string{"ws-1"},
		agentTabRecord(sibling.GetId(), "ws-1", "worker-B"),
		agentTabRecord(nativeChild.GetId(), "ws-1", "worker-A"),
		agentTabRecord(remoteChild.GetId(), "ws-1", "worker-B"),
		agentTabRecord(localChild.GetId(), "ws-1", "worker-A"),
	))
	require.Equal(t, cli.ExitOK, receive(t, ctx, run.code))
}

func TestWatchRequests_DiscardsAReadOvertakenByARequestChange(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	local := newRequestWatchTestWorker()
	startSpawnIPC(t, &recordingHub{}, local)
	peer := requestWatchTestPeer(t)
	var out bytes.Buffer
	watch := newRequestWatcher(peer, resolve.SelfInfo{TabID: "agent-1", WorkerID: "worker-A"},
		&cli.Printer{Out: &out, Err: io.Discard, Format: cli.FormatJSON}, quartz.NewReal(), false)
	watch.ctx = ctx
	defer func() {
		cancel()
		watch.wg.Wait()
	}()
	stream := &controlsStream{workerID: "worker-A"}
	child := &requestWatchChild{id: "child"}
	worker := &requestWatchWorker{id: "worker-A", children: map[string]*requestWatchChild{child.id: child}, stream: stream}
	watch.workers[worker.id] = worker
	watch.tabs = map[string]scopedTab{child.id: {ID: child.id, WorkerID: worker.id, Type: leapmuxv1.TabType_TAB_TYPE_AGENT}}

	truncatedFirst := readyWatchRequest("superseded-handle")
	truncatedFirst.PayloadTruncated = true
	require.NoError(t, watch.onControls(controlsStreamOutput{
		workerID: worker.id,
		stream:   stream,
		kind:     controlsStreamState,
		state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{truncatedFirst}},
	}))
	firstRead := receive(t, ctx, local.reads)

	newRequest := readyWatchRequest("new-handle")
	truncatedNext := proto.CloneOf(newRequest)
	truncatedNext.PayloadTruncated = true
	watch.controls <- controlsStreamOutput{
		workerID: worker.id,
		stream:   stream,
		kind:     controlsStreamState,
		state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{truncatedNext}},
	}
	firstRead.reply <- []*leapmuxv1.AgentControlRequest{readyWatchRequest("superseded-handle")}
	require.NoError(t, watch.applyResult(nil, receive(t, ctx, watch.results)))
	assert.Empty(t, out.String(), "the buffered change supersedes the older read")

	nextRead := receive(t, ctx, local.reads)
	unready := readyWatchRequest("delivery-pending")
	unready.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
	nextRead.reply <- []*leapmuxv1.AgentControlRequest{newRequest, unready, readyWatchRequest("")}
	require.NoError(t, watch.applyResult(nil, receive(t, ctx, watch.results)))
	event := decodeEventLine(t, out.String())
	assert.Equal(t, "new-handle", event.Request)
	assert.NotContains(t, out.String(), "delivery-pending")
	assert.Len(t, watch.seen[child.id], 1)

	// A non-truncated inline AgentControlsState cancels an in-flight hydration
	// read and reports the inline request immediately.
	out.Reset()
	truncatedLater := readyWatchRequest("inflight-handle")
	truncatedLater.PayloadTruncated = true
	require.NoError(t, watch.onControls(controlsStreamOutput{
		workerID: worker.id,
		stream:   stream,
		kind:     controlsStreamState,
		state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{truncatedLater}},
	}))
	receive(t, ctx, local.reads)
	require.NoError(t, watch.onControls(controlsStreamOutput{
		workerID: worker.id,
		stream:   stream,
		kind:     controlsStreamState,
		state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{readyWatchRequest("inline-superseding")}},
	}))
	assert.Nil(t, child.read, "an inline state update must cancel any in-flight hydration read")
	assert.Equal(t, "inline-superseding", decodeEventLine(t, out.String()).Request)
}

func TestRequestWatcher_InlineDeliveryAndPayloadTruncatedFallback(t *testing.T) {
	t.Run("needsControlHydration classifies inline vs truncated requests", func(t *testing.T) {
		t.Parallel()
		seen := map[string]bool{"already-seen": true}

		nonTruncated := readyWatchRequest("inline")
		assert.False(t, needsControlHydration([]*leapmuxv1.AgentControlRequest{nonTruncated}, seen))

		truncatedPending := readyWatchRequest("pending")
		truncatedPending.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
		truncatedPending.PayloadTruncated = true
		assert.False(t, needsControlHydration([]*leapmuxv1.AgentControlRequest{truncatedPending}, seen))

		truncatedSeen := readyWatchRequest("already-seen")
		truncatedSeen.PayloadTruncated = true
		assert.False(t, needsControlHydration([]*leapmuxv1.AgentControlRequest{truncatedSeen}, seen))

		truncatedReady := readyWatchRequest("unseen")
		truncatedReady.PayloadTruncated = true
		assert.True(t, needsControlHydration([]*leapmuxv1.AgentControlRequest{truncatedReady}, seen))

		truncatedEmptyToken := readyWatchRequest("")
		truncatedEmptyToken.PayloadTruncated = true
		assert.True(t, needsControlHydration([]*leapmuxv1.AgentControlRequest{truncatedEmptyToken}, seen))
	})

	t.Run("reports inline without RPC and ignores stale streams", func(t *testing.T) {
		var out, errOut bytes.Buffer
		watch := newRequestWatcher(nil, resolve.SelfInfo{}, &cli.Printer{Out: &out, Err: &errOut, Format: cli.FormatJSON}, quartz.NewReal(), false)
		active := &controlsStream{workerID: "worker-A"}
		stale := &controlsStream{workerID: "worker-A"}
		child := &requestWatchChild{id: "child"}
		watch.workers["worker-A"] = &requestWatchWorker{
			id:       "worker-A",
			children: map[string]*requestWatchChild{child.id: child},
			stream:   active,
		}
		watch.tabs = map[string]scopedTab{child.id: {ID: child.id, WorkerID: "worker-A", Type: leapmuxv1.TabType_TAB_TYPE_AGENT}}

		// Stale stream output is ignored.
		require.NoError(t, watch.onControls(controlsStreamOutput{
			workerID: "worker-A",
			stream:   stale,
			kind:     controlsStreamState,
			state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{readyWatchRequest("stale-req")}},
		}))
		assert.Empty(t, out.String())

		// Active stream non-truncated request reports inline with nil peer.
		require.NoError(t, watch.onControls(controlsStreamOutput{
			workerID: "worker-A",
			stream:   active,
			kind:     controlsStreamState,
			state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{readyWatchRequest("inline-req")}},
		}))
		assert.Equal(t, "inline-req", decodeEventLine(t, out.String()).Request)

		// Already-seen truncated request does not trigger hydration (peer is nil).
		out.Reset()
		seenTruncated := readyWatchRequest("inline-req")
		seenTruncated.PayloadTruncated = true
		require.NoError(t, watch.onControls(controlsStreamOutput{
			workerID: "worker-A",
			stream:   active,
			kind:     controlsStreamState,
			state:    &leapmuxv1.AgentControlsState{AgentId: child.id, Requests: []*leapmuxv1.AgentControlRequest{seenTruncated}},
		}))
		assert.Empty(t, out.String())

		// Permanent stream refusal writes a notice.
		require.NoError(t, watch.onControls(controlsStreamOutput{
			workerID: "worker-A",
			stream:   active,
			kind:     controlsStreamRefused,
			err:      connect.NewError(connect.CodePermissionDenied, "scope controls required"),
		}))
		assert.Contains(t, errOut.String(), "scope controls required")
	})
}

func TestRequestWatcher_UpdatesStreamOnlyWhenChildSetChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	tr := newFakeActivityPrivateTransport()
	watch := newRequestWatcher(nil, resolve.SelfInfo{TabID: "coord"}, &cli.Printer{Out: io.Discard, Err: io.Discard}, testutil.NewQuartzMock(t), false)
	watch.ctx = ctx
	watch.openTransport = func(context.Context, string) (streamevents.PrivateTransport, func(), error) {
		return tr, func() {}, nil
	}
	defer func() {
		cancel()
		watch.wg.Wait()
	}()

	worker := &requestWatchWorker{
		id:         "worker-A",
		candidates: []string{"child-1", "child-2"},
		children:   make(map[string]*requestWatchChild),
	}
	watch.workers[worker.id] = worker

	watch.applyChildren(worker, []*leapmuxv1.AgentInfo{{Id: "child-1", SpawnedByAgentId: "coord"}})
	req1 := receive(t, ctx, tr.opened)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS}, req1.GetDomains())
	assert.Equal(t, []string{"child-1"}, req1.GetAgentIds())
	firstStream := worker.stream
	firstDone := tr.currentDone()

	// Unchanged child set keeps the existing stream.
	watch.applyChildren(worker, []*leapmuxv1.AgentInfo{{Id: "child-1", SpawnedByAgentId: "coord"}})
	assert.Same(t, firstStream, worker.stream)
	select {
	case <-tr.opened:
		t.Fatal("unchanged child set must not reopen the controls stream")
	default:
	}

	// Adding a child replaces the stream with the sorted agent IDs.
	watch.applyChildren(worker, []*leapmuxv1.AgentInfo{
		{Id: "child-2", SpawnedByAgentId: "coord"},
		{Id: "child-1", SpawnedByAgentId: "coord"},
	})
	receive(t, ctx, firstDone)
	req2 := receive(t, ctx, tr.opened)
	assert.Equal(t, []string{"child-1", "child-2"}, req2.GetAgentIds())
	secondDone := tr.currentDone()

	// Removing all children stops the stream cleanly.
	watch.applyChildren(worker, nil)
	receive(t, ctx, secondDone)
	assert.Nil(t, worker.stream)
}

func TestControlsStream_HandlesUpfrontPermissionDeniedAndBootstrapTimeout(t *testing.T) {
	t.Run("upfront PermissionDenied ends without reconnecting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		clock := testutil.NewQuartzMock(t)
		tr := newFakeActivityPrivateTransport()
		tr.openErrs = []error{connect.NewError(connect.CodePermissionDenied, "scope controls required")}
		out := make(chan controlsStreamOutput, 4)
		s := &controlsStream{
			workerID:      "worker-A",
			agentIDs:      []string{"child-1"},
			openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
			clock:         clock,
			out:           out,
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.run(ctx)
		}()

		ev := receive(t, ctx, out)
		assert.Equal(t, controlsStreamRefused, ev.kind)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(ev.err).Code)
		receive(t, ctx, done)
		_, running := clock.Peek()
		assert.False(t, running, "upfront PermissionDenied must not arm a reconnect timer")
	})

	t.Run("in-band PermissionDenied ends without reconnecting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		clock := testutil.NewQuartzMock(t)
		tr := newFakeActivityPrivateTransport()
		out := make(chan controlsStreamOutput, 4)
		s := &controlsStream{
			workerID:      "worker-A",
			agentIDs:      []string{"child-1"},
			openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
			clock:         clock,
			out:           out,
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.run(ctx)
		}()

		receive(t, ctx, tr.opened)
		tr.endStreamWithErr(&channelwire.RPCError{Code: int32(codes.PermissionDenied), Message: "only the worker owner can watch controls"})

		ev := receive(t, ctx, out)
		assert.Equal(t, controlsStreamRefused, ev.kind)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(ev.err).Code)
		receive(t, ctx, done)
		_, running := clock.Peek()
		assert.False(t, running, "in-band PermissionDenied must not arm a reconnect timer")
	})

	t.Run("bootstrap timeout reports down and reconnects cleanly", func(t *testing.T) {
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		clock := testutil.NewQuartzMock(t)
		bootTimer := clock.Trap().NewTimer(controlsBootstrapTimerTag)
		defer bootTimer.Close()
		reconnectTimer := clock.Trap().NewTimer(controlsReconnectTimerTag)
		defer reconnectTimer.Close()
		tr := newFakeActivityPrivateTransport()
		out := make(chan controlsStreamOutput, 8)
		s := &controlsStream{
			workerID:      "worker-A",
			agentIDs:      []string{"child-1"},
			openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) { return tr, func() {}, nil },
			clock:         clock,
			out:           out,
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		receive(t, ctx, tr.opened)
		assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))
		clock.Advance(activityBootstrapTimeout).MustWait(ctx)

		down := receive(t, ctx, out)
		assert.Equal(t, controlsStreamDown, down.kind)
		assert.ErrorIs(t, down.err, errControlsBootstrapTimeout)

		backoff := testutil.WaitForTimer(t, ctx, reconnectTimer)
		assert.Equal(t, activityReconnectInitial, backoff)
		clock.Advance(backoff).MustWait(ctx)

		receive(t, ctx, tr.opened)
		assert.Equal(t, activityBootstrapTimeout, testutil.WaitForTimer(t, ctx, bootTimer))
		tr.push(controlsStateEvent("child-1", readyWatchRequest("after-reconnect")))
		tr.push(activityBootstrapCompleteEvent())

		got := receive(t, ctx, out)
		assert.Equal(t, controlsStreamState, got.kind)
		require.Len(t, got.state.GetRequests(), 1)
		assert.Equal(t, "after-reconnect", got.state.GetRequests()[0].GetClaimToken())
	})
}

func TestRequestAlert_RetriesAnUnconfirmedEnqueueWithTheSameInput(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	local := newRequestWatchTestWorker()
	startSpawnIPC(t, &recordingHub{}, local)
	peer := requestWatchTestPeer(t)
	coordinator := resolve.SelfInfo{TabID: "agent-1", WorkerID: "worker-A"}
	results := make(chan error, 1)
	send := func() { results <- enqueueRequestAlert(ctx, peer, coordinator, "child", "handle") }

	go send()
	first := receive(t, ctx, local.sends)
	first.reply <- codes.Unavailable
	probe := receive(t, ctx, local.probes)
	assert.Equal(t, first.request.GetInputId(), probe.inputID)
	probe.reply <- &leapmuxv1.ListAgentInputQueueResponse{}
	require.Error(t, receive(t, ctx, results), "absence from the queue cannot confirm enqueueing")

	go send()
	second := receive(t, ctx, local.sends)
	assert.True(t, proto.Equal(first.request, second.request), "a retry sends the same ID and payload")
	second.reply <- codes.OK
	require.NoError(t, receive(t, ctx, results))
}

func TestRequestAlertRejectsMissingAndFailedQueueObservations(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state leapmuxv1.AgentInputState
		want  string
	}{
		{"successful replay after removal", 0, "removed"},
		{"recorded failure", leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, "did not receive"},
		{"uncertain delivery", leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, "could not confirm delivery"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.DeadlineContext(t)
			local := newRequestWatchTestWorker()
			if tc.state == 0 {
				local.enqueueAck = &leapmuxv1.EnqueueAgentInputResponse{Snapshot: &leapmuxv1.AgentInputQueueSnapshot{
					Items: []*leapmuxv1.QueuedAgentInput{{Id: "another-input", State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}},
				}}
			}
			startSpawnIPC(t, &recordingHub{}, local)
			peer := requestWatchTestPeer(t)
			results := make(chan error, 1)
			go func() {
				coordinator := resolve.SelfInfo{TabID: "agent-1", WorkerID: "worker-A"}
				results <- enqueueRequestAlert(ctx, peer, coordinator, "child", "handle")
			}()
			attempt := receive(t, ctx, local.sends)
			if tc.state == 0 {
				attempt.reply <- codes.OK
			} else {
				attempt.reply <- codes.Unavailable
				probe := receive(t, ctx, local.probes)
				assert.Equal(t, attempt.request.GetInputId(), probe.inputID)
				probe.reply <- &leapmuxv1.ListAgentInputQueueResponse{Snapshot: &leapmuxv1.AgentInputQueueSnapshot{
					Items: []*leapmuxv1.QueuedAgentInput{{Id: probe.inputID, State: tc.state, Error: "native call failed"}},
				}}
			}
			require.ErrorContains(t, receive(t, ctx, results), tc.want)
		})
	}
}

func TestRequestWatcherTextIncludesTheExactHandle(t *testing.T) {
	var out bytes.Buffer
	watch := newRequestWatcher(nil, resolve.SelfInfo{}, &cli.Printer{Out: &out, Format: cli.FormatText}, quartz.NewReal(), false)
	const handle = "request-handle-from-the-worker"
	require.NoError(t, watch.reportRequests("child", []*leapmuxv1.AgentControlRequest{readyWatchRequest(handle)}))
	assert.Contains(t, out.String(), handle)
}

func TestRequestAlertRecoversTheExactInputAfterLostEnqueueReply(t *testing.T) {
	for _, tc := range []struct {
		name        string
		probeState  leapmuxv1.AgentInputState
		acceptedSeq int64
		steerState  leapmuxv1.AgentInputState
		wantSteer   bool
		wantFailure string
	}{
		{
			name:       "steers retained input",
			probeState: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
			wantSteer:  true,
		},
		{
			name:        "acceptance supersedes an earlier failed snapshot",
			probeState:  leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
			acceptedSeq: 17,
		},
		{
			name:        "a recorded steer failure ends recovery",
			probeState:  leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
			steerState:  leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
			wantSteer:   true,
			wantFailure: "native steer failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.DeadlineContext(t)
			local := newRequestWatchTestWorker()
			local.steerState = tc.steerState
			startSpawnIPC(t, &recordingHub{}, local)
			peer := requestWatchTestPeer(t)
			results := make(chan error, 1)
			go func() {
				coordinator := resolve.SelfInfo{TabID: "agent-1", WorkerID: "worker-A"}
				results <- enqueueRequestAlert(ctx, peer, coordinator, "child", "handle")
			}()
			attempt := receive(t, ctx, local.sends)
			attempt.reply <- codes.Unavailable
			probe := receive(t, ctx, local.probes)
			require.Equal(t, attempt.request.GetInputId(), probe.inputID)
			probe.reply <- &leapmuxv1.ListAgentInputQueueResponse{
				AcceptedSeq: tc.acceptedSeq,
				Snapshot: &leapmuxv1.AgentInputQueueSnapshot{
					ActiveTurn: true,
					Items:      []*leapmuxv1.QueuedAgentInput{{Id: probe.inputID, State: tc.probeState}},
				},
			}
			var err error
			select {
			case err = <-results:
			case <-local.probes:
				t.Fatal("the exact receipt or steer result already settles delivery")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if tc.wantFailure == "" {
				require.NoError(t, err)
			} else {
				var recorded *recordedQueuedInputFailure
				require.ErrorAs(t, err, &recorded)
				assert.ErrorContains(t, err, tc.wantFailure)
			}
			if tc.wantSteer {
				select {
				case steered := <-local.steers:
					assert.Equal(t, probe.inputID, steered)
				default:
					t.Fatal("the recovered queued input was not steered")
				}
			}
			assert.Empty(t, local.steers, "an accepted input must not be steered again")
		})
	}
}

func TestRequestWatcherLockBelongsToCurrentCredential(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	coordinator := resolve.SelfInfo{TabID: "coordinator", WorkerID: "worker"}
	first, err := lockRequestWatcher(root, coordinator, "old-credential")
	require.NoError(t, err)
	require.NotNil(t, first)
	t.Cleanup(func() { assert.NoError(t, first.Close()) })
	same, err := lockRequestWatcher(root, coordinator, "old-credential")
	require.NoError(t, err)
	require.Nil(t, same)
	replacement, err := lockRequestWatcher(root, coordinator, "new-credential")
	require.NoError(t, err)
	require.NotNil(t, replacement)
	t.Cleanup(func() { assert.NoError(t, replacement.Close()) })
	same, err = lockRequestWatcher(root, coordinator, "new-credential")
	require.NoError(t, err)
	require.Nil(t, same)
}

type timedOutWatchProbe struct{}

func (timedOutWatchProbe) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

func TestWatchRequestsHubLossWithTransientIdentityErrorCanRetry(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	userEvents := newFakeUserEvents()
	startSpawnIPC(t, &recordingHub{}, newRequestWatchTestWorker(), func(r *controlipc.Router) {
		r.HubStreams = userEvents
	})
	peer := requestWatchTestPeer(t)
	peer.HTTPClient.Transport = timedOutWatchProbe{}
	watch := newRequestWatcher(peer, resolve.SelfInfo{}, &cli.Printer{Out: io.Discard, Err: io.Discard}, quartz.NewReal(), false)
	results := make(chan error, 1)
	go func() {
		results <- watch.watchLayout()(ctx, func(*leapmuxv1.WatchUserEvent) error { return nil })
	}()
	hub := receive(t, ctx, userEvents.sessions)
	hub.end(fmt.Errorf("test Hub disconnect"))
	err := receive(t, ctx, results)
	assert.ErrorContains(t, err, "test Hub disconnect")
	assert.False(t, refusedForGood(err), "a timeout checking the local identity does not prove the socket retired")
}

func TestWatchRequestsOverIPC_StopsWhenTheCoordinatorSocketRetires(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	userEvents := newFakeUserEvents()
	ipc := startSpawnIPC(t, &recordingHub{}, newRequestWatchTestWorker(), func(r *controlipc.Router) {
		r.HubStreams = userEvents
	})
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	run := runControlLive(t, "agent", "watch-requests", "--json")
	hub := receive(t, ctx, userEvents.sessions)
	hub.send(snapshotEvent([]string{"ws-1"}, agentTabRecord("agent-1", "ws-1", "worker-A")))
	assert.Equal(t, kindStreamReady, run.next(t, ctx).Kind)
	require.NoError(t, ipc.Server.Close())
	assert.NotEqual(t, cli.ExitOK, receive(t, ctx, run.code))
}

func requestWatchTestPeer(t *testing.T) *control.WorkerIPCClient {
	t.Helper()
	peer, err := control.NewLocalClient(os.Getenv("LEAPMUX_CONTROL_SOCK"), os.Getenv("LEAPMUX_CONTROL_TOKEN"))
	require.NoError(t, err)
	return peer
}
