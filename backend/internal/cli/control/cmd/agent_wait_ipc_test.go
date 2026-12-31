package cmd

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// activityWorker is a fake Worker for `agent wait` and `agent send --wait`
// over the local IPC socket. It serves filtered WatchWorkerPrivateEvents
// streams by replaying AgentStateLevel frames followed by BootstrapComplete
// and keeping each stream open so a test can push state or queue updates.
// mu guards every field.
//
// The handler sends every frame itself so a send cannot race stream closure.
// To finish a stream, the handler sends an end frame before returning. The
// IPC router waits for the stream collector to finish after the return.
type activityWorker struct {
	mu                         sync.Mutex
	agents                     map[string]leapmuxv1.AgentActivityState
	controls                   map[string][]*leapmuxv1.AgentControlRequest
	settleSeq                  uint64
	queue                      *leapmuxv1.AgentInputQueueSnapshot
	rows                       []*leapmuxv1.AgentChatMessage
	retiredRows                map[string][]*leapmuxv1.AgentChatMessage
	replacements               map[string]string
	includeReplacementReceipts bool
	// streams holds the frames that each open private stream still has to send.
	streams []chan *leapmuxv1.WorkerPrivateEvent
	methods []string
	// watched receives one value for each private stream that completed bootstrap.
	watched chan struct{}
	// privateOpenCode, when set, refuses WatchWorkerPrivateEvents upfront with this code.
	privateOpenCode codes.Code
	// enqueued receives each message that reached the queue.
	enqueued chan *leapmuxv1.EnqueueAgentInputRequest
	// queueRead receives one value for each read of the queue, while a test
	// waits for one.
	queueRead chan string
	// queueReadCode, when set, refuses each read of the queue with this code.
	queueReadCode codes.Code
	// deliveryRefusal, when set, refuses each steer and each preemption.
	// Without it, the Worker accepts them.
	deliveryRefusal    *deliveryRefusal
	deliverySnapshot   func(inputID string) *leapmuxv1.AgentInputQueueSnapshot
	interruptRequested bool
}

// deliveryRefusal states how the fake Worker refuses a steer or a
// preemption. The real Worker queues the message first and delivers the
// queue in the background, so its own delivery can move the message before it
// refuses the steer. queue, when set, gives the queue after that move, for the
// input that the request identifies.
type deliveryRefusal struct {
	code            codes.Code
	message         string
	queue           func(inputID string) *leapmuxv1.AgentInputQueueSnapshot
	acceptedInputID string
	beforeAnswer    func()
}

func newActivityWorker(agents map[string]leapmuxv1.AgentActivityState) *activityWorker {
	return &activityWorker{
		agents:    agents,
		queue:     &leapmuxv1.AgentInputQueueSnapshot{},
		watched:   make(chan struct{}, 8),
		enqueued:  make(chan *leapmuxv1.EnqueueAgentInputRequest, 8),
		queueRead: make(chan string, 8),
	}
}

func (w *activityWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	w.methods = append(w.methods, req.GetMethod())
	w.mu.Unlock()
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure:
		var in leapmuxv1.WatchWorkerPrivateEventsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		frames := make(chan *leapmuxv1.WorkerPrivateEvent, 16)
		w.mu.Lock()
		if w.privateOpenCode != codes.OK {
			code := w.privateOpenCode
			w.mu.Unlock()
			_ = rw.SendError(int32(code), "the worker refused the private event stream")
			return
		}
		type bootAgent struct {
			id    string
			state leapmuxv1.AgentActivityState
		}
		var snapshot []bootAgent
		if len(in.GetAgentIds()) == 0 {
			for id, state := range w.agents {
				snapshot = append(snapshot, bootAgent{id: id, state: state})
			}
		} else {
			for _, id := range in.GetAgentIds() {
				if state, open := w.agents[id]; open {
					snapshot = append(snapshot, bootAgent{id: id, state: state})
				}
			}
		}
		w.streams = append(w.streams, frames)
		bootSeq := w.settleSeq
		controls := w.controls
		w.mu.Unlock()
		for _, a := range snapshot {
			sendPrivateFrame(rw, activityAgentStateEvent(a.id, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, a.state, bootSeq))
		}
		if slices.Contains(in.GetDomains(), leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS) {
			for _, a := range snapshot {
				sendPrivateFrame(rw, controlsStateEvent(a.id, controls[a.id]...))
			}
		}
		sendPrivateFrame(rw, activityBootstrapCompleteEvent())
		w.watched <- struct{}{}
		for {
			select {
			case frame := <-frames:
				if frame == nil {
					_ = rw.SendStream(ctx, &leapmuxv1.InnerStreamMessage{End: true})
					return
				}
				sendPrivateFrame(rw, frame)
			case <-ctx.Done():
				return
			}
		}
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		var in leapmuxv1.ListControlRequestsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		requests := w.controls[in.GetAgentId()]
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.ListControlRequestsResponse{Requests: requests})
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var in leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		resp := &leapmuxv1.ListAgentsResponse{}
		w.mu.Lock()
		for _, id := range in.GetTabIds() {
			if state, open := w.agents[id]; open {
				// The exact state differs, as it does while a settle waits
				// out its debounce. A wait must read the published state,
				// because the changes that it receives are published states.
				resp.Agents = append(resp.Agents, &leapmuxv1.AgentInfo{
					Id: id, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED, PublishedActivityState: state,
				})
			}
		}
		w.mu.Unlock()
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		var in leapmuxv1.EnqueueAgentInputRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.queue = &leapmuxv1.AgentInputQueueSnapshot{
			ActiveTurn: w.queue.GetActiveTurn(),
			Items:      []*leapmuxv1.QueuedAgentInput{{Id: in.GetInputId(), State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}},
		}
		snapshot := proto.Clone(w.queue).(*leapmuxv1.AgentInputQueueSnapshot)
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{Snapshot: snapshot})
		w.enqueued <- &in
	case leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure:
		var in leapmuxv1.SteerQueuedAgentInputRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if w.refuseDelivery(rw, in.GetInputId()) {
			return
		}
		writeProtoResponse(rw, &leapmuxv1.SteerQueuedAgentInputResponse{Snapshot: w.snapshotAfterDelivery(in.GetInputId())})
	case leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure:
		var in leapmuxv1.PreemptQueuedAgentInputRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if w.refuseDelivery(rw, in.GetInputId()) {
			return
		}
		writeProtoResponse(rw, &leapmuxv1.PreemptQueuedAgentInputResponse{
			Snapshot: w.snapshotAfterDelivery(in.GetInputId()), InterruptRequested: w.interruptRequested,
		})
	case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
		var in leapmuxv1.ListAgentInputQueueRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		snapshot := proto.Clone(w.queue).(*leapmuxv1.AgentInputQueueSnapshot)
		readCode := w.queueReadCode
		replacement := ""
		if w.includeReplacementReceipts && in.GetReplyInputId() != "" {
			replacement = w.replacements[in.GetAgentId()]
		}
		var acceptedSeq int64
		rows, retired := w.retiredRows[in.GetAgentId()]
		switch {
		case retired:
			snapshot = &leapmuxv1.AgentInputQueueSnapshot{}
		case w.includeReplacementReceipts:
			rows = w.rows
		}
		if in.GetReplyInputId() != "" {
			for _, row := range rows {
				if row.GetId() == in.GetReplyInputId() {
					acceptedSeq = row.GetSeq()
					break
				}
			}
		}
		if w.deliveryRefusal != nil && w.deliveryRefusal.acceptedInputID != "" && in.GetReplyInputId() == w.deliveryRefusal.acceptedInputID {
			acceptedSeq = 1
		}
		w.mu.Unlock()
		if readCode != codes.OK {
			_ = rw.SendError(int32(readCode), "the queue cannot be read")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListAgentInputQueueResponse{Snapshot: snapshot, AcceptedSeq: acceptedSeq, ReplacedByAgentId: replacement})
		select {
		case w.queueRead <- in.GetAgentId():
		default:
		}
	case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
		var in leapmuxv1.ListAgentMessagesRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		writeProtoResponse(rw, w.listMessages(&in))
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func (w *activityWorker) snapshotAfterDelivery(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.deliverySnapshot == nil {
		return proto.CloneOf(w.queue)
	}
	return w.deliverySnapshot(inputID)
}

// refuseDelivery answers a steer or a preemption of inputID with the refusal
// that the test set, after it moves the queue. It reports whether it refused.
func (w *activityWorker) refuseDelivery(rw channel.ResponseWriter, inputID string) bool {
	w.mu.Lock()
	refusal := w.deliveryRefusal
	if refusal != nil && refusal.queue != nil {
		w.queue = refusal.queue(inputID)
	}
	w.mu.Unlock()
	if refusal == nil {
		return false
	}
	if refusal.beforeAnswer != nil {
		refusal.beforeAnswer()
	}
	_ = rw.SendError(int32(refusal.code), refusal.message)
	return true
}

// listMessages answers ListAgentMessages from the rows, with the reply text
// only when the request asks for it, as the Worker does.
func (w *activityWorker) listMessages(in *leapmuxv1.ListAgentMessagesRequest) *leapmuxv1.ListAgentMessagesResponse {
	w.mu.Lock()
	defer w.mu.Unlock()
	rows := w.rows
	if in.GetHistoricalAttempt() {
		if history, retired := w.retiredRows[in.GetAgentId()]; retired {
			rows = history
		}
	}
	var latest int64
	if n := len(rows); n > 0 {
		latest = rows[n-1].GetSeq()
	}
	resp := &leapmuxv1.ListAgentMessagesResponse{LatestSeq: &latest}
	for _, r := range rows {
		switch in.GetAnchor() {
		case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_LATEST:
			if r.GetSeq() != latest {
				continue
			}
		case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER:
			if r.GetSeq() <= in.GetCursorSeq() {
				continue
			}
		case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_BEFORE:
			if r.GetSeq() >= in.GetCursorSeq() {
				continue
			}
		case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST,
			leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_UNSPECIFIED:
			// Every row, as one page.
		}
		if in.GetLimit() > 0 && len(resp.Messages) == int(in.GetLimit()) {
			resp.HasMore = true
			break
		}
		out := proto.Clone(r).(*leapmuxv1.AgentChatMessage)
		if !in.GetIncludeReplyText() {
			out.ReplyText = nil
		}
		resp.Messages = append(resp.Messages, out)
	}
	return resp
}

func sendWatchFrame(rw channel.ResponseWriter, resp *leapmuxv1.WatchEventsResponse) {
	payload, err := proto.Marshal(resp)
	if err != nil {
		panic(err)
	}
	_ = rw.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: payload})
}

func sendPrivateFrame(rw channel.ResponseWriter, evt *leapmuxv1.WorkerPrivateEvent) {
	payload, err := proto.Marshal(evt)
	if err != nil {
		panic(err)
	}
	_ = rw.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: payload})
}

// setState changes the published state of agentID and pushes the change on
// every open private stream.
func (w *activityWorker) setState(agentID string, state leapmuxv1.AgentActivityState) {
	w.mu.Lock()
	w.agents[agentID] = state
	if state != working {
		w.settleSeq++
	}
	seq := w.settleSeq
	streams := slices.Clone(w.streams)
	w.mu.Unlock()
	for _, frames := range streams {
		frames <- activityAgentStateEvent(agentID, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, state, seq)
	}
}

func (w *activityWorker) replaceAttempt(previousID, replacementID string, state leapmuxv1.AgentActivityState) {
	w.replaceAttemptWithEvent(previousID, replacementID, state, activityAgentRemovedEvent(previousID))
}

func (w *activityWorker) replaceAttemptWithEvent(previousID, replacementID string, state leapmuxv1.AgentActivityState, event *leapmuxv1.WorkerPrivateEvent) {
	w.mu.Lock()
	delete(w.agents, previousID)
	w.agents[replacementID] = state
	if w.retiredRows == nil {
		w.retiredRows = make(map[string][]*leapmuxv1.AgentChatMessage)
		w.replacements = make(map[string]string)
	}
	w.retiredRows[previousID], w.rows = w.rows, nil
	w.replacements[previousID] = replacementID
	streams := slices.Clone(w.streams)
	w.mu.Unlock()
	if event != nil {
		for _, frames := range streams {
			frames <- event
		}
	}
}

func (w *activityWorker) disconnectActivityStreams() {
	w.mu.Lock()
	streams := slices.Clone(w.streams)
	w.streams = nil
	w.mu.Unlock()
	for _, frames := range streams {
		frames <- nil
	}
}

func (w *activityWorker) publishQueue(agentID string, snapshot *leapmuxv1.AgentInputQueueSnapshot) {
	w.mu.Lock()
	w.queue = snapshot
	streams := slices.Clone(w.streams)
	w.mu.Unlock()
	for _, frames := range streams {
		frames <- activityQueueRevisionEvent(agentID, snapshot.GetRevision())
	}
}

// deliver accepts the queued message as the Worker does, in one step: it
// leaves the queue, its row joins the transcript followed by rows, and
// activeTurn states whether its turn still runs.
func (w *activityWorker) deliver(inputID string, activeTurn bool, rows ...*leapmuxv1.AgentChatMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: activeTurn}
	next := int64(1)
	if n := len(w.rows); n > 0 {
		next = w.rows[n-1].GetSeq() + 1
	}
	w.rows = append(w.rows, userMessageRow(next, inputID))
	for _, r := range rows {
		next++
		r.Seq = next
		w.rows = append(w.rows, r)
	}
}

func (w *activityWorker) called() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.methods)
}

func TestAgentWaitOverIPC_AsyncQuestionsWakeAWorkingAgentWait(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--json")
	receive(t, ctx, w.watched)
	first := pendingRequest("first-handle", questionPrompt(databaseQuestion()))
	second := pendingRequest("second-handle", questionPrompt(extrasQuestion()))
	first.NonBlocking, second.NonBlocking = true, true
	w.mu.Lock()
	frames := w.streams[0]
	w.mu.Unlock()
	frames <- controlsStateEvent(id, first, second)
	// A later idle event lets an implementation that missed the questions
	// finish with the wrong state instead of waiting for the test deadline.
	w.setState(id, idle)
	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, []any{map[string]any{
		"id": id, "state": "working", "reached": true, "reason": "request",
		"requests": []any{
			map[string]any{"id": first.ClaimToken, "kind": "question", "blocking": false},
			map[string]any{"id": second.ClaimToken, "kind": "question", "blocking": false},
		},
	}}, out.Data(t)["agents"])
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
}

func TestAgentWaitOverIPC_RequestOnlyWaitsForAReadyReplacement(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	answered := pendingRequest("old-handle", questionPrompt(databaseQuestion()))
	answered.NonBlocking = true
	answered.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
	w.controls = map[string][]*leapmuxv1.AgentControlRequest{id: {answered}}
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--until", "request", "--json")
	receive(t, ctx, w.watched)

	// The provider reuses its request ID. Only the new claim takes an answer.
	replacement := pendingRequest(strings.Repeat("a", 64), questionPrompt(extrasQuestion()))
	replacement.RequestId = answered.RequestId
	replacement.NonBlocking = true
	w.mu.Lock()
	frames := w.streams[0]
	w.mu.Unlock()
	frames <- controlsStateEvent(id)
	frames <- controlsStateEvent(id, replacement)
	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, []any{map[string]any{
		"id": id, "state": "idle", "reached": true, "reason": "request",
		"requests": []any{map[string]any{"id": replacement.ClaimToken, "kind": "question", "blocking": false}},
	}}, out.Data(t)["agents"])
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
}

func TestAgentWaitOverIPC_RequestTakesPrecedenceOnBootstrap(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	question := pendingRequest("question-handle", questionPrompt(databaseQuestion()))
	question.NonBlocking = true
	question.PayloadTruncated = true
	w.controls = map[string][]*leapmuxv1.AgentControlRequest{id: {question}}
	startAgentWorker(t, id, w)

	for _, flags := range [][]string{nil, {"--until", "request"}, {"--until", "idle", "--until", "request"}} {
		args := append([]string{"agent", "wait", id, "--timeout", "5s"}, flags...)
		out := runControl(t, args...)
		require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
		assert.Equal(t, []any{map[string]any{
			"id": id, "state": "idle", "reached": true, "reason": "request",
			"requests": []any{map[string]any{"id": question.ClaimToken, "kind": "question", "blocking": false}},
		}}, out.Data(t)["agents"])
	}
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure)
	out := runControl(t, "agent", "wait", id, "--until", "settled")
	assert.Equal(t, []any{map[string]any{
		"id": id, "state": "idle", "reached": true, "reason": "idle", "requests": []any{},
	}}, out.Data(t)["agents"])
	assert.Contains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
}

func TestAgentWaitOverIPC_LiveBlockingPromptPrecedesItsControlsUpdate(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--json")
	receive(t, ctx, w.watched)
	approval := pendingRequest("approval-handle", permissionPrompt())
	w.mu.Lock()
	w.controls = map[string][]*leapmuxv1.AgentControlRequest{id: {approval}}
	w.mu.Unlock()
	// The Worker stores the prompt, publishes waiting_for_user and then
	// publishes controls. The CLI can observe the state before the handles.
	w.setState(id, waiting)
	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, []any{map[string]any{
		"id": id, "state": "waiting_for_user", "reached": true, "reason": "request",
		"requests": []any{map[string]any{"id": approval.ClaimToken, "kind": "permission", "blocking": true}},
	}}, out.Data(t)["agents"])
}

func TestAgentWaitOverIPC_PrintsHandlesInText(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: waiting})
	w.controls = map[string][]*leapmuxv1.AgentControlRequest{id: {
		pendingRequest("approval-handle", permissionPrompt()),
		pendingRequest("question-handle", questionPrompt(databaseQuestion())),
	}}
	startAgentWorker(t, id, w)
	out := runControlText(t, "agent", "wait", id)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, "AGENT STATE REACHED REASON REQUESTS "+cli.ShortID(id)+" waiting_for_user true request approval, question",
		strings.Join(strings.Fields(out.Stdout), " "))
}

func TestAgentWaitOverIPC_AnIdleAgentEndsTheWaitAtOnce(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "wait", id).Data(t)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "idle", "reached": true, "reason": "idle", "requests": []any{}}}, data["agents"])
}

func TestAgentWaitOverIPC_AcceptsAnEarlierUntilAlternative(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "wait", id,
		"--until", "working", "--until", "waiting_for_user", "--timeout", "5s").Data(t)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "working", "reached": true, "reason": "working", "requests": []any{}}}, data["agents"])
}

func TestAgentWaitOverIPC_RejectsAnInvalidEarlierUntilValue(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)

	out := runControl(t, "agent", "wait", id, "--until", "invalid", "--until", "working")
	failure := out.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "invalid")
	assert.Empty(t, w.called())
}

func TestAgentWaitOverIPC_WakesWhenOnlyTheQueueChanges(t *testing.T) {
	for _, tc := range []struct {
		name     string
		snapshot *leapmuxv1.AgentInputQueueSnapshot
	}{
		{name: "due input removed", snapshot: &leapmuxv1.AgentInputQueueSnapshot{
			Revision: 1, PauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL,
			Items: []*leapmuxv1.QueuedAgentInput{{Id: "in-1", State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}},
		}},
		{name: "active turn ended", snapshot: &leapmuxv1.AgentInputQueueSnapshot{Revision: 1, ActiveTurn: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := fullTestID("ag-2")
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
			w.queue = tc.snapshot
			startAgentWorker(t, id, w)
			ctx := testutil.DeadlineContext(t)
			run := runControlLive(t, "agent", "wait", id, "--until", "idle", "--json")
			receive(t, ctx, w.queueRead)
			w.publishQueue(id, &leapmuxv1.AgentInputQueueSnapshot{Revision: 2})
			receive(t, ctx, w.queueRead)
			o := cliOutcome{Code: receive(t, ctx, run.code), Stdout: receive(t, ctx, run.out.lines)}
			assert.Equal(t, []any{map[string]any{"id": id, "state": "idle", "reached": true, "reason": "idle", "requests": []any{}}}, o.Data(t)["agents"])
		})
	}
}

// The input behind an ended run waits for the user, so the agent has nothing left to do for this wait.
func TestAgentWaitOverIPC_EndsWhenTheRunOfTheAgentEnds(t *testing.T) {
	queued := []*leapmuxv1.QueuedAgentInput{{Id: "in-1", State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}}
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{Revision: 1, ActiveTurn: true, Items: queued}
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--until", "idle", "--json")
	receive(t, ctx, w.queueRead)
	w.publishQueue(id, &leapmuxv1.AgentInputQueueSnapshot{Revision: 2, PauseReason: pausedByRunEnd, Items: queued})
	o := cliOutcome{Code: receive(t, ctx, run.code), Stdout: receive(t, ctx, run.out.lines)}
	assert.Equal(t, cli.ExitOK, o.Code)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "idle", "reached": true, "reason": "idle", "requests": []any{}}}, o.Data(t)["agents"])
}

func drainLineSink(s *lineSink) string {
	var b strings.Builder
	for {
		select {
		case line := <-s.lines:
			b.WriteString(line)
			b.WriteByte('\n')
		default:
			return b.String()
		}
	}
}

func finishLiveRun(t *testing.T, ctx context.Context, run *liveRun) cliOutcome {
	t.Helper()
	code := receive(t, ctx, run.code)
	return cliOutcome{
		Code:   code,
		Stdout: drainLineSink(run.out),
		Stderr: drainLineSink(run.errOut),
	}
}

func TestAgentWaitOverIPC_WaitsForTheChange(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--until", "waiting_for_user", "--json")
	receive(t, ctx, w.watched)
	// Bootstrap already completed before w.watched fired, so setState arrives as
	// a live AgentStateLevel update.
	w.setState(id, waiting)

	o := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "waiting_for_user", "reached": true, "reason": "waiting_for_user", "requests": []any{}}}, o.Data(t)["agents"])
}

func startAgentReplacementWorker(t *testing.T, previousID, replacementID string, w *activityWorker) {
	t.Helper()
	located := func(id string) *leapmuxv1.WorkspaceTab {
		return &leapmuxv1.WorkspaceTab{
			Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id},
			TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
		}
	}
	startSpawnIPC(t, &recordingHub{
		workers: workerRows("worker-A"), locateTab: located(previousID), relocatedTab: located(replacementID),
	}, w)
}

func TestAgentWaitOverIPC_WatchesCanonicalAliasesOnce(t *testing.T) {
	old, successor := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{successor: idle})
	firstWatch := make(chan []string, 1)
	startAgentWorker(t, successor, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
		if req.GetMethod() == leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure {
			var watch leapmuxv1.WatchWorkerPrivateEventsRequest
			if err := proto.Unmarshal(req.GetPayload(), &watch); err != nil {
				_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			select {
			case firstWatch <- watch.GetAgentIds():
			default:
			}
		}
		w.DispatchWith(ctx, caller, req, rw)
	}))

	out := runControl(t, "agent", "wait", old, successor, "--until", "idle", "--timeout", "1s")
	require.Equal(t, cli.ExitOK, out.Code, "stdout: %s, stderr: %s", out.Stdout, out.Stderr)
	assert.Equal(t, []any{map[string]any{
		"id": successor, "state": "idle", "reached": true, "reason": "idle", "requests": []any{},
	}}, out.Data(t)["agents"])
	assert.Equal(t, []string{successor}, receive(t, testutil.DeadlineContext(t), firstWatch))
}

func TestAgentWaitOverIPC_FollowsReplacementAndChecksItsQueue(t *testing.T) {
	previousID, replacementID := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{previousID: working})
	startAgentReplacementWorker(t, previousID, replacementID, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", previousID, "--until", "idle", "--timeout", "2s", "--json")
	receive(t, ctx, w.watched)
	w.replaceAttempt(previousID, replacementID, idle)

	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, []any{map[string]any{
		"id": replacementID, "state": "idle", "reached": true, "reason": "idle", "requests": []any{},
	}}, out.Data(t)["agents"])
	assert.Contains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
}

// `agent open --message` enqueues the first message, and the starting agent
// reports idle until it reads it. The wait goes on until that turn ends: here
// the agent then stops at a prompt, so a wait that ended at the first idle
// would report "idle" instead.
func TestAgentWaitOverIPC_WaitsForTheFirstMessageOfAStartingAgent(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{{Id: "first", State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}}}
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "wait", id, "--json")
	receive(t, ctx, w.queueRead)
	w.setState(id, working)
	w.deliver("first", true, replyRow(0, "May I run the migration?"))
	w.setState(id, waiting)

	o := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "waiting_for_user", "reached": true, "reason": "waiting_for_user", "requests": []any{}}}, o.Data(t)["agents"])
}

func TestAgentWaitOverIPC_SettledWaitingForUserIgnoresQueuedInput(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: waiting})
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{Items: []*leapmuxv1.QueuedAgentInput{{Id: "queued-1", State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}}}
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "wait", id).Data(t)
	assert.Equal(t, []any{map[string]any{"id": id, "state": "waiting_for_user", "reached": true, "reason": "waiting_for_user", "requests": []any{}}}, data["agents"])
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
}

func TestAgentWaitOverIPC_TimesOutWithExitSix(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)

	clock := testutil.NewQuartzMock(t)
	newTimer := clock.Trap().AfterFunc(agentWaitTimerTag)
	defer newTimer.Close()
	observed := make(chan activityEvent, 4)
	prevHooks := agentWaitHooks
	agentWaitHooks.clock = clock
	agentWaitHooks.onActivity = func(ev activityEvent) { observed <- ev }
	t.Cleanup(func() { agentWaitHooks = prevHooks })

	run := runControlLive(t, "agent", "wait", id, "--timeout", "100ms")
	assert.Equal(t, 100*time.Millisecond, testutil.WaitForTimer(t, ctx, newTimer))
	ev := receive(t, ctx, observed)
	assert.Equal(t, working, ev.state)

	clock.Advance(100 * time.Millisecond).MustWait(ctx)
	o := finishLiveRun(t, ctx, run)
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	assert.Contains(t, o.Stdout, "working", "the result prints whether the condition held or not")
	assert.Contains(t, o.Stderr, "the wait ended after 100ms")
}

func TestAgentWaitOverIPC_RefusesTheCallingAgent(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	startAgentWorker(t, id, w)
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", id)

	o := runControl(t, "agent", "wait", id)
	o.requireFailure(t, "usage")
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, "a refused wait watches nothing")
}

func TestAgentSendWaitOverIPC_PrintsTheReplyAfterTheAgentSettles(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	w.rows = []*leapmuxv1.AgentChatMessage{replyRow(1, "An answer to an earlier message.")}
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", id, "Run the tests", "--wait", "--json")
	in := receive(t, ctx, w.enqueued)
	w.setState(id, working)
	w.deliver(in.GetInputId(), false, replyRow(0, "Let me check."), replyRow(0, "All 12 tests pass."))
	w.setState(id, idle)

	o := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	data := o.Data(t)
	assert.Equal(t, id, data["id"])
	assert.NotEmpty(t, data["input_id"])
	assert.Equal(t, "delivered", data["message"])
	assert.Equal(t, "idle", data["state"])
	assert.Equal(t, []any{"All 12 tests pass."}, data["replies"])
}

func TestAgentSendWaitOverIPC_ReceivesAReplyToMigratedInput(t *testing.T) {
	previousID, replacementID := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{previousID: working})
	startAgentReplacementWorker(t, previousID, replacementID, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", previousID, "Run the tests", "--wait", "--timeout", "3s", "--json")
	input := receive(t, ctx, w.enqueued)
	w.replaceAttempt(previousID, replacementID, working)
	select {
	case <-w.watched:
	case <-ctx.Done():
		t.Fatal("the Worker did not open the first activity stream")
	}
	select {
	case <-w.watched:
	case <-ctx.Done():
		t.Fatal("the CLI did not watch the replacement")
	}
	for receive(t, ctx, w.queueRead) != replacementID {
		// The original attempt may also have a receipt lookup.
	}
	w.deliver(input.GetInputId(), false, replyRow(0, "The replacement finished the tests."))
	w.setState(replacementID, idle)

	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	assert.Equal(t, replacementID, out.Data(t)["id"])
	assert.Equal(t, []any{"The replacement finished the tests."}, out.Data(t)["replies"])
	assert.Empty(t, w.enqueued, "the CLI must wait for the migrated input without sending it again")
}

func TestAgentSendWaitOverIPC_FollowsEachExplicitReplacement(t *testing.T) {
	initial, second, last := fullTestID("ag-2"), fullTestID("ag-3"), fullTestID("ag-4")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{initial: working})
	// The Hub continues to report the initial attempt. Both live events
	// carry the successor, so the CLI can follow them without another lookup.
	tab := testAgentTabRow()
	tab.Tab.TabId = initial
	hub := &recordingHub{workers: workerRows("worker-A"), locateTab: tab}
	startSpawnIPC(t, hub, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", initial, "Run the tests", "--wait", "--timeout", "3s", "--request-id", "migrated", "--json")
	input := receive(t, ctx, w.enqueued)
	receive(t, ctx, w.watched)
	// Wait for the initial attempt's first evaluation to read the queued item
	// before retiring it so evaluate enters the live event select instead of
	// observing a retired empty queue ahead of the in-flight replacement event.
	for receive(t, ctx, w.queueRead) != initial {
	}
	level := activityAgentStateEvent(initial, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, working, 0)
	level.GetStateUpdate().GetAgentState().ReplacedByAgentId = second
	removed := activityAgentRemovedEvent(second)
	removed.GetStateUpdate().GetAgentRemoved().ReplacedByAgentId = last
	for _, step := range []struct {
		previous, next string
		event          *leapmuxv1.WorkerPrivateEvent
	}{{initial, second, level}, {second, last, removed}} {
		w.replaceAttemptWithEvent(step.previous, step.next, working, step.event)
		receive(t, ctx, w.watched)
		// Wait for the replacement's receipt read and first evaluation before
		// the next event retires this attempt.
		for reads := 0; reads < 2; {
			if receive(t, ctx, w.queueRead) == step.next {
				reads++
			}
		}
	}
	w.deliver(input.GetInputId(), false, replyRow(0, "The last attempt finished the tests."))
	w.setState(last, idle)

	out := finishLiveRun(t, ctx, run)
	data := out.Data(t)
	assert.Equal(t, last, data["id"])
	assert.Equal(t, input.GetInputId(), data["input_id"])
	assert.Equal(t, "migrated", data["request_id"])
	assert.Equal(t, []any{"The last attempt finished the tests."}, data["replies"])
	assert.Empty(t, w.enqueued, "the CLI must wait for the migrated input without sending it again")
	hub.mu.Lock()
	defer hub.mu.Unlock()
	assert.Equal(t, 1, hub.locates, "only initial target resolution needs LocateTab")
}

func TestAgentSendWaitOverIPC_RecoversWhenFailoverRefusesDelivery(t *testing.T) {
	for _, mode := range []string{"--steer", "--preempt"} {
		t.Run(mode, func(t *testing.T) {
			initial, successor := fullTestID("ag-2"), fullTestID("ag-3")
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{initial: working})
			w.includeReplacementReceipts = true
			startAgentReplacementWorker(t, initial, successor, w)
			ctx := testutil.DeadlineContext(t)
			started, canRefuse := make(chan struct{}), make(chan struct{})
			w.deliveryRefusal = &deliveryRefusal{
				code: codes.FailedPrecondition, message: "the previous attempt cannot receive the input",
				beforeAnswer: func() {
					close(started)
					select {
					case <-ctx.Done():
					case <-canRefuse:
					}
				},
			}
			run := runControlLive(t, "agent", "send", initial, "Run the tests", mode, "--wait", "--timeout", "3s", "--json")
			input := receive(t, ctx, w.enqueued)
			receive(t, ctx, started)
			w.replaceAttemptWithEvent(initial, successor, working, nil)
			close(canRefuse)
			require.Equal(t, initial, receive(t, ctx, w.queueRead))
			w.deliver(input.GetInputId(), false, replyRow(0, "The replacement ran the tests."))
			w.setState(successor, idle)

			data := finishLiveRun(t, ctx, run).Data(t)
			assert.Equal(t, successor, data["id"])
			assert.Equal(t, input.GetInputId(), data["input_id"])
			assert.Equal(t, []any{"The replacement ran the tests."}, data["replies"])
			assert.Empty(t, w.enqueued)
		})
	}
}

func TestAgentSendWaitOverIPC_KeepsTheOriginalReceiptWhenTheReplacementNeedsAnAnswer(t *testing.T) {
	initial, successor := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{initial: working})
	w.includeReplacementReceipts = true
	startAgentReplacementWorker(t, initial, successor, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", initial, "Run the tests", "--wait", "--timeout", "3s", "--request-id", "migrated", "--json")
	input := receive(t, ctx, w.enqueued)
	receive(t, ctx, w.queueRead)
	w.replaceAttempt(initial, successor, working)
	for receive(t, ctx, w.queueRead) != successor {
	}
	w.setState(successor, waiting)

	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitWaitEnded, out.Code, "stdout: %s", out.Stdout)
	rows := out.Events(t)
	require.Len(t, rows, 1)
	assert.Equal(t, successor, rows[0]["id"])
	assert.Equal(t, input.GetInputId(), rows[0]["input_id"])
	assert.Equal(t, map[string]any{
		"request_id": "migrated", "disposition": "in_progress",
		"query_command": "leapmux agent request-status " + initial + " migrated",
	}, rows[0]["receipt"])
	status := runControl(t, "agent", "request-status", initial, "migrated").Data(t)
	assert.Equal(t, successor, status["agent_id"])
	assert.Equal(t, input.GetInputId(), status["input_id"])
	assert.Equal(t, "queued", status["status"])
	assert.Empty(t, w.enqueued)
}

func TestAgentSendWaitOverIPC_RecoversAReplyFromAnIntermediateAttemptAfterReconnect(t *testing.T) {
	initial, middle, final := fullTestID("ag-2"), fullTestID("ag-3"), fullTestID("ag-4")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{initial: working})
	w.includeReplacementReceipts = true
	// LocateTab returns the final live attempt after both replacements.
	startAgentReplacementWorker(t, initial, final, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", initial, "Run the tests", "--wait", "--timeout", "3s", "--request-id", "reconnect-turn", "--json")
	input := receive(t, ctx, w.enqueued)
	receive(t, ctx, w.queueRead)
	w.replaceAttemptWithEvent(initial, middle, working, nil)
	w.deliver(input.GetInputId(), false, replyRow(0, "The middle attempt finished the tests."))
	w.replaceAttemptWithEvent(middle, final, working, nil)
	w.disconnectActivityStreams()

	data := finishLiveRun(t, ctx, run).Data(t)
	assert.Equal(t, middle, data["id"])
	assert.Equal(t, input.GetInputId(), data["input_id"])
	assert.Equal(t, "closed", data["state"])
	assert.Equal(t, []any{"The middle attempt finished the tests."}, data["replies"])
	status := runControl(t, "agent", "request-status", initial, "reconnect-turn").Data(t)
	assert.Equal(t, middle, status["agent_id"])
	assert.Equal(t, input.GetInputId(), status["input_id"])
	assert.Equal(t, "completed", status["status"])
	assert.Equal(t, []any{"The middle attempt finished the tests."}, status["replies"])
	assert.Empty(t, w.enqueued)
}

func TestAgentSendWaitOverIPC_RejectsTheNextTurnReplyOfARetiredAttempt(t *testing.T) {
	initial, successor := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{initial: working})
	startAgentReplacementWorker(t, initial, successor, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", initial, "Run the tests", "--wait", "--all", "--timeout", "3s", "--request-id", "retired-input", "--json")
	input := receive(t, ctx, w.enqueued)
	receive(t, ctx, w.queueRead)

	w.deliver(input.GetInputId(), false)
	// The later turn starts beyond the first historical page.
	w.mu.Lock()
	for seq := int64(2); seq <= int64(contracts.MessagePageLimit)+1; seq++ {
		w.rows = append(w.rows, &leapmuxv1.AgentChatMessage{Seq: seq})
	}
	w.mu.Unlock()
	w.deliver("later-input", false, replyRow(0, "This answers the later input."))
	w.replaceAttempt(initial, successor, working)

	out := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitWaitEnded, out.Code, "stdout: %s", out.Stdout)
	failure := out.Failure(t)
	assert.Contains(t, failure.Message, "ended its attempt without a reply")
	require.NotNil(t, failure.Receipt)
	assert.Equal(t, "retired-input", failure.Receipt.RequestID)
	assert.Equal(t, "leapmux agent request-status "+initial+" retired-input", failure.Receipt.QueryCommand)
	assert.Empty(t, failure.Receipt.RetryCommand)
	for _, hint := range failure.Hints {
		assert.NotContains(t, hint, "safe retry:")
	}
	assert.Empty(t, w.enqueued)
}

func TestAgentSendWaitOverIPC_PrintsEveryReplyWithAll(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", id, "Run the tests", "--wait", "--all")
	in := receive(t, ctx, w.enqueued)
	w.setState(id, working)
	w.deliver(in.GetInputId(), false, replyRow(0, "Let me check."), replyRow(0, "All 12 tests pass."))
	w.setState(id, idle)

	o := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "Let me check.\n\nAll 12 tests pass.\n", o.Stdout, "the text form prints the replies alone")
}

// With --wait, the command prints the reply itself, so it does not say why the message waits.
func TestAgentSendWaitOverIPC_PrintsNoHintWhileTheMessageWaits(t *testing.T) {
	id := fullTestID("ag-2")
	start := func() *activityWorker {
		w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
		w.queue.ActiveTurn = true
		startAgentWorker(t, id, w)
		return w
	}
	start()
	assert.Contains(t, runControlText(t, "agent", "send", id, "Run the tests").Stderr, "Queued. The agent is working and reads this after its turn.",
		"without --wait, the message of this test has a hint")

	w := start()
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", id, "Run the tests", "--wait")
	in := receive(t, ctx, w.enqueued)
	receive(t, ctx, w.queueRead)
	w.deliver(in.GetInputId(), false, replyRow(0, "All 12 tests pass."))
	w.setState(id, idle)

	o := finishLiveRun(t, ctx, run)
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "All 12 tests pass.\n", o.Stdout)
	assert.NotContains(t, o.Stderr, "Queued")
}

func TestAgentSendWaitOverIPC_RefusesAnAgentThatWaitsForTheUser(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: waiting})
	startAgentWorker(t, id, w)

	o := runControl(t, "agent", "send", id, "Run the tests", "--wait")
	f := o.requireFailure(t, "agent_waiting")
	assert.Contains(t, f.Message, id)
	assert.Equal(t, cli.ExitRefused, o.Code)
	assert.NotContains(t, w.called(), leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, "the message never reached the queue")
}

func TestAgentSendWaitOverIPC_ExitsSixWhenTheAgentStopsAtAPrompt(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	run := runControlLive(t, "agent", "send", id, "Clean up", "--wait", "--json")
	in := receive(t, ctx, w.enqueued)
	w.setState(id, working)
	w.deliver(in.GetInputId(), true, replyRow(0, "May I delete the build directory?"))
	w.setState(id, waiting)

	o := finishLiveRun(t, ctx, run)
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	lines := o.lines()
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], `"state":"waiting_for_user"`)
	assert.Contains(t, lines[0], `"replies":["May I delete the build directory?"]`)
	assert.Contains(t, o.Stderr, "waits for an answer to a permission prompt")
}

func TestAgentSendWaitOverIPC_WakesWhenItsQueuedInputEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		// left is the queue after the end. It gets the ID of the message.
		left    func(inputID string) *leapmuxv1.AgentInputQueueSnapshot
		code    int
		failure cli.Code
		message string
	}{
		{name: "input removed", left: func(string) *leapmuxv1.AgentInputQueueSnapshot {
			return &leapmuxv1.AgentInputQueueSnapshot{Revision: 2}
		}, code: cli.ExitWaitEnded, failure: cli.CodeNotFound},
		{name: "dispatch failed", left: func(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
			return &leapmuxv1.AgentInputQueueSnapshot{Revision: 2, Items: []*leapmuxv1.QueuedAgentInput{{
				Id: inputID, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, Error: "provider closed its input",
			}}}
		}, code: cli.ExitFailure, failure: cli.CodeInternal, message: "provider closed its input"},
		{name: "run ended", left: func(inputID string) *leapmuxv1.AgentInputQueueSnapshot {
			return &leapmuxv1.AgentInputQueueSnapshot{Revision: 2, PauseReason: pausedByRunEnd, Items: []*leapmuxv1.QueuedAgentInput{{
				Id: inputID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
			}}}
		}, code: cli.ExitWaitEnded, failure: cli.CodeConflict, message: "This run has ended, and its agent reads this only when the user continues the run."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := fullTestID("ag-2")
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
			startAgentWorker(t, id, w)
			ctx := testutil.DeadlineContext(t)
			run := runControlLive(t, "agent", "send", id, "Run the tests", "--wait", "--json")
			input := receive(t, ctx, w.enqueued)
			assert.True(t, input.GetMustReachAgent(), "a wait needs the agent, so the Worker refuses the message of an ended run")
			receive(t, ctx, w.queueRead)
			w.publishQueue(id, tc.left(input.GetInputId()))
			o := cliOutcome{Code: receive(t, ctx, run.code), Stdout: receive(t, ctx, run.out.lines)}
			assert.Equal(t, tc.code, o.Code)
			failure := o.Failure(t)
			assert.Equal(t, tc.failure, failure.Code)
			assert.Contains(t, failure.Message, cmp.Or(tc.message, input.GetInputId()))
		})
	}
}

func TestAgentSend_WaitFlagsNeedWait(t *testing.T) {
	clearRemoteEnv(t)
	for _, flag := range [][]string{{"--all"}, {"--timeout", "1m"}} {
		o := runControl(t, append([]string{"agent", "send", fullTestID("ag-1"), "hi", "--hub", "https://stub.invalid"}, flag...)...)
		f := o.requireFailure(t, "usage")
		assert.Contains(t, f.Message, "needs --wait")
	}
	o := runControl(t, "agent", "send", fullTestID("ag-1"), "hi", "--wait", "--timeout", "-1s", "--hub", "https://stub.invalid")
	f := o.requireFailure(t, "usage")
	assert.Contains(t, f.Message, "--timeout")
}

func TestAgentWait_RejectsAnUnknownState(t *testing.T) {
	clearRemoteEnv(t)
	o := runControl(t, "agent", "wait", fullTestID("ag-1"), "--until", "waiting", "--hub", "https://stub.invalid")
	f := o.requireFailure(t, "usage")
	assert.Contains(t, f.Message, `"waiting"`)
}

func TestAgentWaitOverIPC_ReportsClosedWhenAbsentBeforeBootstrapComplete(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{})
	startAgentWorker(t, id, w)

	o := runControl(t, "agent", "wait", id)
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "stderr: %s", o.Stderr)
	lines := o.lines()
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], `"state":"closed"`)
	assert.Contains(t, lines[0], `"reached":false`)
	assert.Contains(t, o.Stderr, "closed before reaching")
}

func TestAgentWaitOverIPC_FailsOnUpfrontPermissionDenied(t *testing.T) {
	id := fullTestID("ag-2")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
	w.privateOpenCode = codes.PermissionDenied
	startAgentWorker(t, id, w)

	o := runControl(t, "agent", "wait", id)
	o.requireFailure(t, cli.CodePermissionDenied)
}
