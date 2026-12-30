package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// retryWorker is the activityWorker with two parts of the real Worker that a
// retried `agent send --wait` needs: an enqueue that adds nothing for an
// input id that the queue or the transcript already holds, and transcript
// pages of at most the requested limit, with has_more, in each direction.
type retryWorker struct {
	*activityWorker
	transcriptRequests  []*leapmuxv1.ListAgentMessagesRequest
	exactInputID        string
	exactReply          *leapmuxv1.AgentInputTurnReply
	exactRows           []*leapmuxv1.AgentChatMessage
	firstRedirectedPage int
	exactPages          int
}

func (w *retryWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		w.mu.Lock()
		w.methods = append(w.methods, req.GetMethod())
		w.mu.Unlock()
		var in leapmuxv1.EnqueueAgentInputRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		var acceptedSeq int64
		if index := slices.IndexFunc(w.rows, func(row *leapmuxv1.AgentChatMessage) bool { return row.GetId() == in.GetInputId() }); index >= 0 {
			acceptedSeq = w.rows[index].GetSeq()
		}
		held := slices.ContainsFunc(w.queue.GetItems(), func(item *leapmuxv1.QueuedAgentInput) bool { return item.GetId() == in.GetInputId() }) ||
			acceptedSeq > 0
		if in.GetRequireExisting() && !held {
			w.mu.Unlock()
			writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{ExistingInputMissing: true})
			return
		}
		if !held {
			w.queue.Items = append(w.queue.Items, &leapmuxv1.QueuedAgentInput{Id: in.GetInputId(), State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED})
		}
		snapshot := proto.CloneOf(w.queue)
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{Snapshot: snapshot, AcceptedSeq: acceptedSeq})
		if !held {
			w.enqueued <- &in
		}
	case leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure:
		var in leapmuxv1.ListAgentInputQueueRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			w.mu.Lock()
			w.methods = append(w.methods, req.GetMethod())
			w.mu.Unlock()
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		exactReply := w.exactReply
		exactMatch := exactReply != nil && in.GetReplyInputId() == w.exactInputID
		if !exactMatch {
			w.mu.Unlock()
			w.activityWorker.DispatchWith(ctx, caller, req, rw)
			return
		}
		w.methods = append(w.methods, req.GetMethod())
		snapshot := proto.CloneOf(w.queue)
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.ListAgentInputQueueResponse{Snapshot: snapshot, InputReply: exactReply})
		select {
		case w.queueRead <- in.GetAgentId():
		default:
		}
	case leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure:
		var in leapmuxv1.ListAgentMessagesRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.methods = append(w.methods, req.GetMethod())
		w.transcriptRequests = append(w.transcriptRequests, &in)
		rows := w.rows
		if in.GetReplyInputId() != "" && in.GetReplyInputId() == w.exactInputID {
			w.exactPages++
			if w.firstRedirectedPage > 0 && w.exactPages >= w.firstRedirectedPage && !in.GetHistoricalAttempt() {
				w.mu.Unlock()
				writeProtoResponse(rw, &leapmuxv1.ListAgentMessagesResponse{})
				return
			}
			cursor := int(in.GetReplyCursor())
			response := &leapmuxv1.ListAgentMessagesResponse{}
			if cursor >= 0 && cursor < len(w.exactRows) {
				response.Messages = w.exactRows[cursor : cursor+1]
				response.HasMore = cursor+1 < len(w.exactRows)
				if response.HasMore {
					response.NextReplyCursor = int64(cursor + 1)
				}
			}
			w.mu.Unlock()
			writeProtoResponse(rw, response)
			return
		}
		resp := transcriptPage(rows, &in)
		w.mu.Unlock()
		writeProtoResponse(rw, resp)
	default:
		w.activityWorker.DispatchWith(ctx, caller, req, rw)
	}
}

// transcriptPage answers ListAgentMessages from rows, which hold ascending
// seqs, as the Worker pages them: at most the limit, in ascending seq, with
// has_more for more rows in the direction of the anchor.
func transcriptPage(rows []*leapmuxv1.AgentChatMessage, in *leapmuxv1.ListAgentMessagesRequest) *leapmuxv1.ListAgentMessagesResponse {
	limit := int(in.GetLimit())
	if limit <= 0 {
		limit = len(rows)
	}
	var page []*leapmuxv1.AgentChatMessage
	hasMore := false
	switch in.GetAnchor() {
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_BEFORE:
		older := slices.DeleteFunc(slices.Clone(rows), func(row *leapmuxv1.AgentChatMessage) bool { return row.GetSeq() >= in.GetCursorSeq() })
		start := max(0, len(older)-limit)
		page, hasMore = older[start:], start > 0
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER:
		newer := slices.DeleteFunc(slices.Clone(rows), func(row *leapmuxv1.AgentChatMessage) bool { return row.GetSeq() <= in.GetCursorSeq() })
		end := min(len(newer), limit)
		page, hasMore = newer[:end], end < len(newer)
	case leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_OLDEST:
		end := min(len(rows), limit)
		page, hasMore = rows[:end], end < len(rows)
	default:
		start := max(0, len(rows)-limit)
		page, hasMore = rows[start:], start > 0
	}
	var latest int64
	if n := len(rows); n > 0 {
		latest = rows[n-1].GetSeq()
	}
	resp := &leapmuxv1.ListAgentMessagesResponse{HasMore: hasMore, LatestSeq: &latest}
	for _, row := range page {
		out := proto.CloneOf(row)
		if !in.GetIncludeReplyText() {
			out.ReplyText = nil
		}
		resp.Messages = append(resp.Messages, out)
	}
	return resp
}

// A retry of `agent send --wait --request-id` after the first run's message
// reached the agent queues nothing, and it prints the reply to the message
// of the first run. That message lies more than two pages back, behind the
// replies that followed it.
func TestAgentSendWaitOverIPC_ARetryPrintsTheReplyOfTheFirstRun(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("tests-1", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})}
	w.rows = []*leapmuxv1.AgentChatMessage{replyRow(1, "An answer to an earlier message."), userMessageRow(2, inputID)}
	for seq := int64(3); seq <= 122; seq++ {
		w.rows = append(w.rows, replyRow(seq, fmt.Sprintf("Step %d.", seq)))
	}
	last := "All 12 tests pass."
	w.rows[len(w.rows)-1].ReplyText = &last
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "tests-1").Data(t)
	assert.Equal(t, inputID, data["input_id"])
	assert.Equal(t, "delivered", data["message"])
	assert.Equal(t, "idle", data["state"])
	assert.Equal(t, []any{"All 12 tests pass."}, data["replies"])
	assert.Empty(t, w.enqueued, "the retry queued no second message")
	w.mu.Lock()
	defer w.mu.Unlock()
	var firstReplyRead *leapmuxv1.ListAgentMessagesRequest
	for _, request := range w.transcriptRequests {
		assert.NotEqual(t, leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_BEFORE, request.GetAnchor(),
			"the Worker acknowledges the accepted input by its exact sequence")
		if request.GetIncludeReplyText() && firstReplyRead == nil {
			firstReplyRead = request
		}
	}
	require.NotNil(t, firstReplyRead)
	assert.Equal(t, leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER, firstReplyRead.GetAnchor())
	assert.EqualValues(t, 1, firstReplyRead.GetCursorSeq())
}

// A retry while the first run's message still waits in the queue waits for
// that message, as the first run did.
func TestAgentSendWaitOverIPC_ARetryWaitsForTheQueuedMessage(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("tests-1", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})}
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{{Id: inputID, State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED}}}
	startAgentWorker(t, id, w)
	ctx := testutil.DeadlineContext(t)
	bgErr := make(chan error, 1)
	go func() {
		select {
		case <-w.queueRead:
			w.deliver(inputID, false, replyRow(0, "All 12 tests pass."))
			w.setState(id, idle)
			bgErr <- nil
		case <-ctx.Done():
			bgErr <- ctx.Err()
		}
	}()

	data := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "tests-1").Data(t)
	require.NoError(t, receive(t, ctx, bgErr))
	assert.Equal(t, inputID, data["input_id"])
	assert.Equal(t, []any{"All 12 tests pass."}, data["replies"])
	assert.Empty(t, w.enqueued, "the retry queued no second message")
}

func TestAgentSendWaitOverIPC_ARecognizedRetryReportsDeliveryWhileWaiting(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("tests-1", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER})}
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
	w.rows = []*leapmuxv1.AgentChatMessage{userMessageRow(1, inputID)}
	startAgentWorker(t, id, w)

	out := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "tests-1")
	require.Equal(t, cli.ExitWaitEnded, out.Code, out.Stderr)
	data := envelopeData(t, []byte(out.Stdout))
	assert.Equal(t, inputID, data["input_id"])
	assert.Equal(t, "delivered", data["message"])
	assert.Equal(t, "waiting_for_user", data["state"])
	assert.Empty(t, w.enqueued)
}

func TestAgentSendWaitOverIPC_ARetryReturnsItsCompletedTurnDuringALaterPrompt(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("completed-run", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{
		id: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
	})}
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true}
	w.rows = []*leapmuxv1.AgentChatMessage{
		userMessageRow(1, inputID),
		replyRow(2, "The first turn finished."),
		userMessageRow(3, "later-input"),
		replyRow(4, "The later turn needs permission."),
	}
	w.exactInputID = inputID
	w.exactReply = &leapmuxv1.AgentInputTurnReply{
		AcceptedSeq: 1, Outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
	}
	w.exactRows = []*leapmuxv1.AgentChatMessage{replyRow(5, "Canonical first fragment."), w.rows[1]}
	startAgentWorker(t, id, w)

	data := runControl(t, "agent", "send", id, "Run the first turn", "--wait", "--all", "--request-id", "completed-run").Data(t)
	assert.Equal(t, inputID, data["input_id"])
	assert.Equal(t, "delivered", data["message"])
	assert.Equal(t, "waiting_for_user", data["state"], "the tab is waiting on later work")
	assert.Equal(t, "completed", data["turn_outcome"])
	assert.Equal(t, []any{"Canonical first fragment.", "The first turn finished."}, data["replies"])
	assert.Empty(t, w.enqueued)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, cursor := range []int64{0, 1} {
		assert.True(t, slices.ContainsFunc(w.transcriptRequests, func(req *leapmuxv1.ListAgentMessagesRequest) bool {
			return req.GetReplyInputId() == inputID && req.GetReplyCursor() == cursor && req.GetIncludeReplyText()
		}), "the command must advance the exact reply cursor")
	}
	assert.Contains(t, w.methods, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure)
	assert.Contains(t, w.methods, leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure)
	assert.Contains(t, w.methods, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure)
	assert.NotEmpty(t, w.queueRead, "exact-reply ListAgentInputQueue must signal queueRead")
}

func TestAgentSendWaitOverIPC_ReceiptPinsAllReplyPages(t *testing.T) {
	for _, redirectPage := range []int{1, 2} {
		t.Run(fmt.Sprintf("replacement before page %d", redirectPage), func(t *testing.T) {
			id := fullTestID("ag-2")
			inputID := requestScopedID("paged", requestScopeAgentSend, id)
			w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})}
			w.rows = []*leapmuxv1.AgentChatMessage{userMessageRow(1, inputID)}
			w.exactInputID = inputID
			w.exactReply = &leapmuxv1.AgentInputTurnReply{
				AcceptedSeq: 1, Outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
			}
			w.exactRows = []*leapmuxv1.AgentChatMessage{replyRow(2, "First reply."), replyRow(3, "Second reply.")}
			w.firstRedirectedPage = redirectPage
			startAgentWorker(t, id, w)

			out := runControl(t, "agent", "send", id, "Read this.", "--wait", "--all", "--request-id", "paged")
			assert.Equal(t, []any{"First reply.", "Second reply."}, out.Data(t)["replies"])
			w.mu.Lock()
			w.exactPages = 0
			w.mu.Unlock()

			out = runControl(t, "agent", "request-status", id, "paged", "--all")
			assert.Equal(t, []any{"First reply.", "Second reply."}, out.Data(t)["replies"])
		})
	}
}

func TestAgentSendWaitOverIPC_RecoversLostEnqueueReplyAcrossReplacement(t *testing.T) {
	old, next := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{old: working})
	w.includeReplacementReceipts = true
	dispatch := funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
		if req.GetMethod() != leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
			w.DispatchWith(ctx, caller, req, rw)
			return
		}
		var in leapmuxv1.EnqueueAgentInputRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.enqueued <- &in
		w.replaceAttemptWithEvent(old, next, working, nil)
		w.deliver(in.GetInputId(), false, replyRow(0, "The replacement finished."))
		w.setState(next, idle)
		_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue reply was lost",
			leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
	})
	startAgentWorker(t, old, dispatch)

	out := runControl(t, "agent", "send", old, "Continue.", "--wait", "--timeout", "2s")
	data := out.Data(t)
	require.NotEmpty(t, w.enqueued)
	input := <-w.enqueued
	assert.Equal(t, next, data["id"])
	assert.Equal(t, input.GetInputId(), data["input_id"])
	assert.Equal(t, []any{"The replacement finished."}, data["replies"])
	assert.Empty(t, w.enqueued)
}

func TestAgentSendOverIPC_LostConflictDoesNotProveExplicitRequest(t *testing.T) {
	for _, mode := range []string{"send", "wait"} {
		t.Run(mode, func(t *testing.T) {
			id := fullTestID("ag-2")
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})
			w.includeReplacementReceipts = true
			inputID := requestScopedID("reused", requestScopeAgentSend, id)
			w.deliver(inputID, false, replyRow(0, "An answer to the original prompt."))
			requests := make(chan *leapmuxv1.EnqueueAgentInputRequest, 1)
			startAgentWorker(t, id, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
				if req.GetMethod() != leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
					w.DispatchWith(ctx, caller, req, rw)
					return
				}
				var in leapmuxv1.EnqueueAgentInputRequest
				if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
					_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
					return
				}
				requests <- &in
				_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue conflict response was lost",
					leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
			}))
			args := []string{"agent", "send", id, "A different prompt.", "--request-id", "reused"}
			if mode == "wait" {
				args = append(args, "--wait", "--timeout", "2s")
			}
			out := runControl(t, args...)
			request := receive(t, testutil.DeadlineContext(t), requests)
			assert.Equal(t, inputID, request.GetInputId())
			assert.Equal(t, "A different prompt.", request.GetText())
			failure := out.requireFailure(t, cli.CodeUnavailable)
			require.NotNil(t, failure.Receipt)
			assert.Equal(t, "outcome_unknown", failure.Receipt.Disposition)
			assert.Contains(t, failure.Receipt.QueryCommand, " reused")
			assert.NotContains(t, out.Stdout, "An answer to the original prompt.")
		})
	}
}

func TestAgentSendOverIPC_LostEnqueueReplyReportsEarlyDeliveryDidNotRun(t *testing.T) {
	for _, flag := range []string{"--steer", "--preempt"} {
		for _, mode := range []string{"send", "wait"} {
			t.Run(flag+"/"+mode, func(t *testing.T) {
				id := fullTestID("ag-2")
				w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: working})
				startAgentWorker(t, id, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
					if req.GetMethod() != leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
						w.DispatchWith(ctx, caller, req, rw)
						return
					}
					var in leapmuxv1.EnqueueAgentInputRequest
					if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
						_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
						return
					}
					w.publishQueue(id, &leapmuxv1.AgentInputQueueSnapshot{ActiveTurn: true, Items: []*leapmuxv1.QueuedAgentInput{{
						Id: in.GetInputId(), State: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
					}}})
					_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue reply was lost",
						leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
				}))
				args := []string{"agent", "send", id, "Continue.", flag}
				if mode == "wait" {
					args = append(args, "--wait", "--timeout", "1s")
				}
				failure := runControl(t, args...).requireFailure(t, cli.CodeUnavailable)
				assert.Contains(t, failure.Message, "the message is queued")
				assert.Contains(t, failure.Message, flag)
				require.NotNil(t, failure.Receipt)
				assert.Equal(t, "in_progress", failure.Receipt.Disposition)
			})
		}
	}
}

func TestAgentSendWaitOverIPC_LeavesAnUnprovedEnqueueUnknownAfterReplacement(t *testing.T) {
	old, next := fullTestID("ag-2"), fullTestID("ag-3")
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{old: working})
	w.includeReplacementReceipts = true
	startAgentWorker(t, old, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
		if req.GetMethod() == leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
			w.replaceAttemptWithEvent(old, next, idle, nil)
			_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue reply was lost",
				leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
			return
		}
		w.DispatchWith(ctx, caller, req, rw)
	}))

	failure := runControl(t, "agent", "send", old, "Continue.", "--wait", "--timeout", "2s", "--request-id", "lost-reply").Failure(t)
	require.NotNil(t, failure.Receipt)
	assert.Equal(t, cli.CodeUnavailable, failure.Code)
	assert.False(t, failure.Retryable, "the original agent selector can deliver a second input")
	assert.Equal(t, "outcome_unknown", failure.Receipt.Disposition)
	assert.Equal(t, "leapmux agent request-status "+old+" lost-reply", failure.Receipt.QueryCommand)
	assert.Empty(t, failure.Receipt.RetryCommand)
	assert.Empty(t, w.enqueued)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, old, receive(t, ctx, w.queueRead))
	assert.Equal(t, next, receive(t, ctx, w.queueRead))
}

func TestAgentSendOverIPC_AdvertisedRetryDoesNotFollowAReplacement(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		name := "same attempt"
		if replaced {
			name = "replacement after resolution"
		}
		t.Run(name, func(t *testing.T) {
			old, next := fullTestID("ag-2"), fullTestID("ag-3")
			w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{old: idle})
			w.includeReplacementReceipts = true
			var mu sync.Mutex
			attempts := 0
			dispatch := funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
				if req.GetMethod() != leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
					w.DispatchWith(ctx, caller, req, rw)
					return
				}
				var in leapmuxv1.EnqueueAgentInputRequest
				if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
					_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
					return
				}
				mu.Lock()
				attempts++
				first := attempts == 1
				mu.Unlock()
				if first {
					_ = rw.SendErrorWithDetails(int32(codes.Unavailable), "the enqueue reply was lost",
						leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED)
					return
				}
				if replaced {
					w.deliver(in.GetInputId(), false, replyRow(0, "The original attempt answered."))
					w.replaceAttemptWithEvent(old, next, idle, nil)
					if in.GetExactAttempt() {
						_ = rw.SendError(int32(codes.NotFound), "the original attempt has been replaced")
						return
					}
					in.AgentId = next
					req = proto.CloneOf(req)
					payload, err := proto.Marshal(&in)
					if err != nil {
						_ = rw.SendError(int32(codes.Internal), err.Error())
						return
					}
					req.Payload = payload
				}
				w.DispatchWith(ctx, caller, req, rw)
			})
			startAgentWorker(t, old, dispatch)
			failed := runControl(t, "agent", "send", old, "Continue.", "--request-id", "lost-reply").Failure(t)
			require.NotNil(t, failed.Receipt)
			assert.False(t, failed.Retryable, "only the generated retry preserves the original attempt")
			require.NotEmpty(t, failed.Receipt.QueryCommand)
			require.NotEmpty(t, failed.Receipt.RetryCommand)
			command := strings.Fields(failed.Receipt.RetryCommand)
			require.Equal(t, "leapmux", command[0])
			retried := runControl(t, command[1:]...)
			if replaced {
				failure := retried.Failure(t)
				assert.Equal(t, cli.CodeNotFound, failure.Code)
				require.NotNil(t, failure.Receipt)
				query := strings.Fields(failure.Receipt.QueryCommand)
				require.Equal(t, []string{"leapmux", "agent", "request-status", old, "lost-reply"}, query)
				status := runControl(t, query[1:]...).Data(t)
				assert.Equal(t, old, status["agent_id"])
				assert.Equal(t, []any{"The original attempt answered."}, status["replies"])
				assert.Empty(t, w.enqueued)
				return
			}
			assert.Equal(t, old, retried.Data(t)["id"])
			input := receive(t, testutil.DeadlineContext(t), w.enqueued)
			assert.Equal(t, requestScopedID("lost-reply", requestScopeAgentSend, old), input.GetInputId())
		})
	}
}

func TestAgentSendOverIPC_DoesNotRecoverADefinitiveEnqueueConflict(t *testing.T) {
	old := fullTestID("ag-2")
	inputID := requestScopedID("used-key", requestScopeAgentSend, old)
	w := newActivityWorker(map[string]leapmuxv1.AgentActivityState{old: working})
	w.includeReplacementReceipts = true
	w.rows = []*leapmuxv1.AgentChatMessage{userMessageRow(1, inputID)}
	startAgentWorker(t, old, funcDispatcher(func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
		if req.GetMethod() == leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
			_ = rw.SendError(int32(codes.FailedPrecondition), "this request ID holds another message")
			return
		}
		w.DispatchWith(ctx, caller, req, rw)
	}))

	for _, args := range [][]string{nil, {"--wait"}} {
		out := runControl(t, append([]string{"agent", "send", old, "Different message.", "--request-id", "used-key"}, args...)...)
		assert.Equal(t, cli.CodeConflict, out.Failure(t).Code)
		assert.Empty(t, w.queueRead, "a definite conflict requires no receipt lookup")
	}
}

func TestAgentSendWaitOverIPC_AFreshKeyDoesNotQueueBehindAPrompt(t *testing.T) {
	id := fullTestID("ag-2")
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER})}
	startAgentWorker(t, id, w)

	out := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "unused-key")
	out.requireFailure(t, cli.CodeAgentWaiting)
	assert.Empty(t, w.enqueued)
}

// A retry after someone removed the first run's message from the queue queues
// nothing, so no reply can come. The command says so instead of waiting, and
// it ends as the first run ends when the removal happens while it waits: with
// not_found and exit status 6.
func TestAgentSendWaitOverIPC_ARetryOfARemovedMessageFails(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("tests-1", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: idle})}
	w.queue = &leapmuxv1.AgentInputQueueSnapshot{}
	w.rows = []*leapmuxv1.AgentChatMessage{replyRow(1, "An answer to an earlier message.")}
	startAgentWorker(t, id, &removedInputWorker{w})

	o := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "tests-1")
	f := o.Failure(t)
	assert.Equal(t, cli.CodeNotFound, f.Code)
	assert.Contains(t, f.Message, "someone removed the message "+inputID)
	assert.Contains(t, f.Message, "this retry queued nothing")
	require.NotEmpty(t, f.Hints)
	assert.Contains(t, f.Hints[0], "new --request-id")
	assert.Equal(t, cli.ExitWaitEnded, o.Code, "the wait ended without a reply, so the command exits 6")
}

func TestAgentSendWaitOverIPC_ARemovedRetryReportsRemovalWhileWaiting(t *testing.T) {
	id := fullTestID("ag-2")
	inputID := requestScopedID("tests-1", requestScopeAgentSend, id)
	w := &retryWorker{activityWorker: newActivityWorker(map[string]leapmuxv1.AgentActivityState{id: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER})}
	startAgentWorker(t, id, &removedInputWorker{w})

	out := runControl(t, "agent", "send", id, "Run the tests", "--wait", "--request-id", "tests-1")
	failure := out.Failure(t)
	assert.Equal(t, cli.CodeNotFound, failure.Code)
	assert.Contains(t, failure.Message, "someone removed the message "+inputID)
	assert.Equal(t, cli.ExitWaitEnded, out.Code)
	require.NotNil(t, failure.Receipt)
	assert.Equal(t, "leapmux agent request-status "+id+" tests-1", failure.Receipt.QueryCommand)
	assert.Contains(t, failure.Receipt.RetryCommand, "--request-id tests-1")
	assert.Contains(t, failure.Hints, "safe retry: "+failure.Receipt.RetryCommand)
}

// removedInputWorker answers an enqueue as the Worker answers a repeat of an
// input that someone removed from the queue: with the queue, which does not
// hold it. The Worker writes no transcript row of a removed input either.
type removedInputWorker struct {
	*retryWorker
}

func (w *removedInputWorker) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() == leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure {
		writeProtoResponse(rw, &leapmuxv1.EnqueueAgentInputResponse{Snapshot: &leapmuxv1.AgentInputQueueSnapshot{}})
		return
	}
	w.retryWorker.DispatchWith(ctx, caller, req, rw)
}
