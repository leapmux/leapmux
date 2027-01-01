package cmd

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func TestAgentBtw_ValidatesBeforeConnecting(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct{ question, timeout, want string }{
		{"  ", "90s", "cannot be empty"},
		{"Explain the test.", "2s", "between 5s and 5m"},
		{"Explain the test.", "6m", "between 5s and 5m"},
	} {
		cmd := newAgentBtwCommand()
		require.NoError(t, cmd.Flags().Set("timeout", fixture.timeout))
		_, err := runAgentBtw(&cli.Invocation{Command: cmd, Args: []string{"agent", fixture.question}})
		require.ErrorContains(t, err, fixture.want)
		require.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	}
}

func TestAgentBtwOverIPC_UnsupportedProviderExitsRefused(t *testing.T) {
	id := fullTestID("ag-2")
	worker := &sideChatWorker{refusal: "this agent does not support side chats"}
	startAgentWorker(t, id, worker)

	out := runControl(t, "agent", "btw", id, "Explain the test.")
	require.Equal(t, cli.ExitRefused, out.Code, "stdout: %s", out.Stdout)
	failure := out.Failure(t)
	require.Equal(t, cli.CodeConflict, failure.Code)
	require.Equal(t, worker.refusal, failure.Message)
	require.Empty(t, worker.stopped())
}

func TestAgentBtwOverIPC_PrintsOnlyTheAnswerAsTextOrJSON(t *testing.T) {
	id := fullTestID("ag-2")
	worker := &sideChatWorker{end: v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED}
	startAgentWorker(t, id, worker)

	text := runControlText(t, "agent", "btw", id, "  Explain the test.  ", "--timeout", "6s")
	require.Equal(t, cli.ExitOK, text.Code, "stderr: %s", text.Stderr)
	require.Equal(t, "It checks the reply.\n", text.Stdout)
	require.Empty(t, text.Stderr)
	json := runControl(t, "agent", "btw", id, "Explain the test.", "--timeout", "6s")
	require.Equal(t, cli.ExitOK, json.Code, "stderr: %s", json.Stderr)
	require.Empty(t, json.Stderr)

	require.Len(t, worker.asked, 2)
	require.NotEqual(t, worker.asked[0].GetChatId(), worker.asked[1].GetChatId())
	for _, request := range worker.asked {
		require.Equal(t, id, request.GetAgentId())
		require.Equal(t, "Explain the test.", request.GetQuestion())
		require.EqualValues(t, 6, request.GetTimeoutSeconds())
		require.Equal(t, "ws-1", request.GetCreate().GetWorkspaceId())
		source := request.GetCreate().GetSource().GetUnanchored()
		require.Equal(t, v1.SideChatSourceKind_SIDE_CHAT_SOURCE_KIND_BTW, source.GetKind())
		require.Equal(t, "/btw in Retry jitter", source.GetLabel())
	}
	require.JSONEq(t, `{"data":{"text":"It checks the reply.","provider":"claude_code","model":"test-model","effort":"low","duration_ms":12,"side_chat_id":"`+worker.asked[1].GetChatId()+`"}}`, json.Stdout)
	require.Empty(t, worker.stopped())
}

func TestAgentBtwOverIPC_TheWatchOutlivesTheDefaultTimeout(t *testing.T) {
	id := fullTestID("ag-2")
	worker := &sideChatWorker{end: v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED}
	startAgentWorker(t, id, worker)
	out := runControl(t, "agent", "btw", id, "Explain the test.")
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	require.EqualValues(t, 90, worker.asked[0].GetTimeoutSeconds())
	// The other calls of a command have a shorter budget, which would end a long answer.
	require.Greater(t, worker.watchBudget, 90*time.Second)
}

func TestAgentBtwOverIPC_AFailedTurnExitsWithItsSentence(t *testing.T) {
	for state, want := range map[v1.SideChatTurnState]string{
		v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_FAILED:  "The answer took too long and was stopped.",
		v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED: "The answer was stopped.",
	} {
		t.Run(state.String(), func(t *testing.T) {
			id := fullTestID("ag-2")
			worker := &sideChatWorker{end: state}
			startAgentWorker(t, id, worker)
			out := runControl(t, "agent", "btw", id, "Explain the test.")
			require.Equal(t, cli.ExitFailure, out.Code, "stdout: %s", out.Stdout)
			require.Equal(t, want, out.Failure(t).Message)
			require.Empty(t, worker.stopped())
		})
	}
}

func TestAgentBtwOverIPC_StopsTheAnswer(t *testing.T) {
	t.Run("at Ctrl-C", func(t *testing.T) {
		id := fullTestID("ag-2")
		worker := &sideChatWorker{watched: make(chan struct{}, 1)}
		startAgentWorker(t, id, worker)
		run := startControl(t, nil, "agent", "btw", id, "Explain the test.")
		testutil.Receive(t, worker.watched, "the watch")
		run.cancel()
		require.NotEqual(t, cli.ExitOK, run.wait(t).Code)
		worker.requireStop(t)
	})
	// The deadline travels with the stream, so the other end can report it before the context of the command ends.
	t.Run("at a timeout that the stream reports first", func(t *testing.T) {
		id := fullTestID("ag-2")
		worker := &sideChatWorker{watchTimesOut: true}
		startAgentWorker(t, id, worker)
		out := runControl(t, "agent", "btw", id, "Explain the test.")
		require.NotEqual(t, cli.ExitOK, out.Code)
		worker.requireStop(t)
	})
	t.Run("at the timeout of the command", func(t *testing.T) {
		id := fullTestID("ag-2")
		worker := &sideChatWorker{}
		startAgentWorker(t, id, worker)
		out := runControl(t, "agent", "btw", id, "Explain the test.", "--timeout", "5s")
		require.NotEqual(t, cli.ExitOK, out.Code)
		worker.requireStop(t)
	})
}

func TestAgentBtwOverIPC_ChoosesTheProviderTheModelAndTheEffort(t *testing.T) {
	id := fullTestID("ag-2")
	worker := &sideChatWorker{end: v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED}
	startAgentWorker(t, id, worker)
	for _, tc := range []struct {
		flags    []string
		provider v1.AgentProvider
		options  map[string]string
	}{
		{nil, v1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, nil},
		{[]string{"--provider", "codex"}, v1.AgentProvider_AGENT_PROVIDER_CODEX, nil},
		{[]string{"--model", "haiku"}, v1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, map[string]string{"model": "haiku"}},
		{[]string{"--effort", "low"}, v1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, map[string]string{"effort": "low"}},
		{[]string{"--provider", "codex", "--model", "sol", "--effort", "high"}, v1.AgentProvider_AGENT_PROVIDER_CODEX, map[string]string{"model": "sol", "effort": "high"}},
	} {
		out := runControl(t, append([]string{"agent", "btw", id, "Explain the test."}, tc.flags...)...)
		require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
		request := worker.asked[len(worker.asked)-1]
		require.Equal(t, tc.provider, request.GetProvider(), "%v", tc.flags)
		require.Equal(t, tc.options, request.GetOptions(), "%v", tc.flags)
	}
	asked := len(worker.asked)
	for _, flags := range [][]string{{"--provider", "unknown"}, {"--model", ""}, {"--effort", " "}} {
		out := runControl(t, append([]string{"agent", "btw", id, "Explain the test."}, flags...)...)
		require.Equal(t, cli.CodeUsage, out.Failure(t).Code, "%v", flags)
	}
	require.Len(t, worker.asked, asked)
}

func TestBtwActivity(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Running Read", btwActivity(&v1.AgentChatMessage{SpanType: "Read"}))
	require.Equal(t, "Thinking", btwActivity(&v1.AgentChatMessage{AssembledKind: v1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_REASONING}))
	require.Empty(t, btwActivity(&v1.AgentChatMessage{}))
}

// sideChatWorker answers the calls of one side chat. Without an end, the turn runs until its watch ends.
type sideChatWorker struct {
	refusal string
	end     v1.SideChatTurnState
	watched chan struct{}
	// watchTimesOut ends the watch with the code of a deadline.
	watchTimesOut bool

	mu    sync.Mutex
	asked []*v1.AskSideChatRequest
	stops []*v1.StopSideChatRequest
	// watchBudget is the time that the last watch had at its start.
	watchBudget time.Duration
}

func (w *sideChatWorker) stopped() []*v1.StopSideChatRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stops
}

func (w *sideChatWorker) requireStop(t *testing.T) {
	t.Helper()
	stops := w.stopped()
	require.Len(t, stops, 1)
	require.Equal(t, w.asked[0].GetChatId(), stops[0].GetChatId())
	require.Equal(t, w.asked[0].GetTurnId(), stops[0].GetTurnId())
}

func (w *sideChatWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *v1.InnerRpcRequest, rw channel.ResponseWriter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch req.GetMethod() {
	case rpc.WorkerAgentServiceListAgentsProcedure:
		request := &v1.ListAgentsRequest{}
		_ = proto.Unmarshal(req.GetPayload(), request)
		writeProtoResponse(rw, &v1.ListAgentsResponse{Agents: []*v1.AgentInfo{{Id: request.GetTabIds()[0], Title: "Retry jitter"}}})
	case rpc.WorkerAgentServiceAskSideChatProcedure:
		if w.refusal != "" {
			_ = rw.SendError(int32(codes.FailedPrecondition), w.refusal)
			return
		}
		request := &v1.AskSideChatRequest{}
		_ = proto.Unmarshal(req.GetPayload(), request)
		w.asked = append(w.asked, request)
		writeProtoResponse(rw, &v1.AskSideChatResponse{})
	case rpc.WorkerAgentServiceStopSideChatProcedure:
		request := &v1.StopSideChatRequest{}
		_ = proto.Unmarshal(req.GetPayload(), request)
		w.stops = append(w.stops, request)
		writeProtoResponse(rw, &v1.StopSideChatResponse{})
	case rpc.WorkerAgentServiceWatchSideChatProcedure:
		if w.watchTimesOut {
			_ = rw.SendError(int32(codes.DeadlineExceeded), "context deadline exceeded")
			return
		}
		if deadline, ok := ctx.Deadline(); ok {
			w.watchBudget = time.Until(deadline)
		}
		turn := &v1.SideChatTurn{
			Id: w.asked[len(w.asked)-1].GetTurnId(), State: v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING, Answer: "Let me ",
			AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Model: "test-model", Options: map[string]string{"model": "test-model", "effort": "low"},
		}
		send := func(event *v1.SideChatEvent) {
			payload, _ := proto.Marshal(event)
			_ = rw.SendStream(ctx, &v1.InnerStreamMessage{Payload: payload})
		}
		snapshot := func() {
			send(&v1.SideChatEvent{Event: &v1.SideChatEvent_Snapshot{Snapshot: &v1.SideChat{Turns: []*v1.SideChatTurn{turn}}}})
		}
		snapshot()
		send(&v1.SideChatEvent{Event: &v1.SideChatEvent_TextDelta{TextDelta: &v1.SideChatTextDelta{TurnId: turn.GetId(), Text: "check."}}})
		// The remark leaves the answer when the tool call starts.
		turn.Answer = ""
		snapshot()
		send(&v1.SideChatEvent{Event: &v1.SideChatEvent_Step{Step: &v1.SideChatStep{TurnId: turn.GetId(), Message: &v1.AgentChatMessage{Seq: 1, SpanId: "call", SpanType: "Read"}}}})
		send(&v1.SideChatEvent{Event: &v1.SideChatEvent_TextDelta{TextDelta: &v1.SideChatTextDelta{TurnId: turn.GetId(), Text: "It checks"}}})
		if w.end != v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_UNSPECIFIED {
			turn.State, turn.Answer, turn.DurationMs = w.end, "It checks the reply.", 12
			if w.end == v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_FAILED {
				turn.Failure = "The answer took too long and was stopped."
			}
			snapshot()
		} else if w.watched != nil {
			w.watched <- struct{}{}
		}
		// The stream of the Worker stays open. Other calls arrive while it does.
		w.mu.Unlock()
		<-ctx.Done()
		w.mu.Lock()
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}
