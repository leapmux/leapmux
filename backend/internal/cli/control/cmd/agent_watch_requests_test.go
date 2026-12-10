package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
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

type requestWatchTestWorker struct {
	*eventsWorker
	reads      chan requestWatchRead
	sends      chan requestWatchEnqueue
	probes     chan requestWatchProbe
	steers     chan string
	enqueueAck *leapmuxv1.EnqueueAgentInputResponse
	steerState leapmuxv1.AgentInputState
}

func newRequestWatchTestWorker(rows ...*leapmuxv1.AgentInfo) *requestWatchTestWorker {
	return &requestWatchTestWorker{
		eventsWorker: newEventsWorker(rows...),
		reads:        make(chan requestWatchRead, 8),
		sends:        make(chan requestWatchEnqueue, 8),
		probes:       make(chan requestWatchProbe, 8),
		steers:       make(chan string, 8),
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

func (w *requestWatchTestWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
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
		w.eventsWorker.DispatchWith(ctx, caller, req, rw)
	}
}

type requestWatchTestSiblings struct {
	siblingWorkers
	remote *requestWatchTestWorker
}

func (s requestWatchTestSiblings) CallInner(ctx context.Context, workerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	if req.GetMethod() != leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure {
		return s.siblingWorkers.CallInner(ctx, workerID, userID, req)
	}
	if workerID != "worker-B" {
		return nil, fmt.Errorf("unexpected requests read on %s", workerID)
	}
	response, err := s.remote.readRequests(ctx, req.GetPayload())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(response)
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
	localChild := agentLevelRow("child-local", statusActive, waiting)
	localChild.SpawnedByAgentId = coordinatorID
	remoteChild := agentLevelRow("child-remote", statusActive, waiting)
	remoteChild.SpawnedByAgentId = coordinatorID
	sibling := agentLevelRow("unrelated", statusActive, waiting)
	sibling.SpawnedByAgentId = "different-agent"
	nativeChild := agentLevelRow("native-child", statusActive, waiting)
	nativeChild.SpawnedByAgentId = coordinatorID
	nativeChild.ParentAgentId = coordinatorID
	local, remote := newRequestWatchTestWorker(localChild, nativeChild), newRequestWatchTestWorker(remoteChild, sibling)
	userEvents := newFakeUserEvents()
	startSpawnIPC(t, &recordingHub{}, local, func(r *controlipc.Router) {
		r.HubStreams = userEvents
		r.CrossWorker = requestWatchTestSiblings{
			siblingWorkers: siblingWorkers{workers: map[string]*eventsWorker{"worker-B": remote.eventsWorker}},
			remote:         remote,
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

	hub.send(materializedTab(agentTabRecord(remoteChild.GetId(), "ws-1", "worker-B")))
	hub.send(batchEndEvent())
	remoteWatch := receive(t, ctx, remote.watches)
	assert.Equal(t, []string{remoteChild.GetId()}, watchedAgents(t, receive(t, ctx, remoteWatch.seen)))
	read := receive(t, ctx, remote.reads)
	assert.Equal(t, remoteChild.GetId(), read.agentID)
	read.reply <- []*leapmuxv1.AgentControlRequest{readyWatchRequest("remote-first")}
	assert.Equal(t, "remote-first", run.next(t, ctx).Request)
	firstSend := receive(t, ctx, local.sends)
	require.Equal(t, coordinatorID, firstSend.request.GetAgentId())
	require.Contains(t, firstSend.request.GetText(), remoteChild.GetId())
	require.Contains(t, firstSend.request.GetText(), "remote-first")

	// A second child can open and surface a pending prompt while the first
	// alert's enqueue has yet to return.
	hub.send(materializedTab(agentTabRecord(localChild.GetId(), "ws-1", "worker-A")))
	hub.send(batchEndEvent())
	localWatch := receive(t, ctx, local.watches)
	assert.Equal(t, []string{localChild.GetId()}, watchedAgents(t, receive(t, ctx, localWatch.seen)))
	receive(t, ctx, local.reads).reply <- []*leapmuxv1.AgentControlRequest{readyWatchRequest("local-first")}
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

	// A replacement has a new handle even if the provider reused its ID.
	replacement := readyWatchRequest("remote-replacement")
	remoteWatch.frames <- requestWatchFrame(remoteChild.GetId(), replacement)
	receive(t, ctx, remote.reads).reply <- []*leapmuxv1.AgentControlRequest{replacement}
	assert.Equal(t, replacement.GetClaimToken(), run.next(t, ctx).Request)
	receive(t, ctx, local.sends).reply <- codes.OK

	// Reconnection must report a new pending request and suppress the one
	// already reported, even though both appear in the same read.
	remoteWatch.fail <- &leapmuxv1.RpcError{Code: int32(codes.Unavailable), Message: "test disconnect"}
	reconnected := receive(t, ctx, remote.watches)
	assert.Equal(t, []string{remoteChild.GetId()}, watchedAgents(t, receive(t, ctx, reconnected.seen)))
	receive(t, ctx, remote.reads).reply <- []*leapmuxv1.AgentControlRequest{replacement, readyWatchRequest("during-gap")}
	assert.Equal(t, "during-gap", run.next(t, ctx).Request)
	gapSend := receive(t, ctx, local.sends)
	assert.Contains(t, gapSend.request.GetText(), "during-gap")
	gapSend.reply <- codes.OK

	hub.send(removedTab(leapmuxv1.TabType_TAB_TYPE_AGENT, coordinatorID))
	hub.send(batchEndEvent())
	require.Equal(t, cli.ExitOK, receive(t, ctx, run.code))
}

func requestWatchFrame(childID string, request *leapmuxv1.AgentControlRequest) *leapmuxv1.WatchEventsResponse {
	return &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_AgentEvent{
		AgentEvent: &leapmuxv1.AgentEvent{AgentId: childID, Event: &leapmuxv1.AgentEvent_ControlRequest{ControlRequest: request}},
	}}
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
	child := &requestWatchChild{id: "child", acknowledged: true}
	worker := &requestWatchWorker{id: "worker-A", children: map[string]*requestWatchChild{child.id: child}, feed: &workerFeed{workerID: "worker-A"}}
	watch.workers[worker.id] = worker
	watch.tabs = map[string]scopedTab{child.id: {ID: child.id, WorkerID: worker.id, Type: leapmuxv1.TabType_TAB_TYPE_AGENT}}

	watch.refreshRequests(worker, child)
	firstRead := receive(t, ctx, local.reads)
	newRequest := readyWatchRequest("new-handle")
	watch.feeds <- feedOutput{feed: worker.feed, kind: feedAgentEvent, agent: requestWatchFrame(child.id, newRequest).GetAgentEvent()}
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

func TestRequestWatcherRefreshesOnlyNewlyAcknowledgedChildren(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	watch := newRequestWatcher(nil, resolve.SelfInfo{}, &cli.Printer{Out: io.Discard, Err: io.Discard}, quartz.NewReal(), false)
	watch.ctx = ctx
	watch.rpcSlots = make(chan struct{})
	defer func() {
		cancel()
		watch.wg.Wait()
	}()
	first := &requestWatchChild{id: "first"}
	second := &requestWatchChild{id: "second"}
	feed := &workerFeed{workerID: "worker"}
	worker := &requestWatchWorker{id: "worker", children: map[string]*requestWatchChild{first.id: first}, feed: feed}
	watch.workers[worker.id] = worker
	require.NoError(t, watch.onFeed(feedOutput{feed: feed, kind: feedAcknowledged, ackGeneration: 1, ack: &leapmuxv1.WatchUpdateAck{
		AgentStates: []*leapmuxv1.WatchAgentState{{AgentId: first.id}},
	}}))
	require.Equal(t, uint64(1), first.revision)
	worker.children[second.id] = second
	ack := &leapmuxv1.WatchUpdateAck{
		AgentStates: []*leapmuxv1.WatchAgentState{{AgentId: first.id}, {AgentId: second.id}},
	}
	require.NoError(t, watch.onFeed(feedOutput{feed: feed, kind: feedAcknowledged, ackGeneration: 1, ack: ack}))
	assert.Equal(t, uint64(1), first.revision)
	assert.Equal(t, uint64(1), second.revision)
	require.NoError(t, watch.onFeed(feedOutput{feed: feed, kind: feedAcknowledged, ackGeneration: 2, ack: ack}))
	assert.Equal(t, uint64(2), first.revision, "a reopened subscription rereads requests even without feedDown")
	assert.Equal(t, uint64(2), second.revision)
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
