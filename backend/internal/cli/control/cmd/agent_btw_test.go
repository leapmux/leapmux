package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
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
	for _, refusalFrame := range []bool{false, true} {
		name := "RPC refusal"
		if refusalFrame {
			name = "stream error frame"
		}
		t.Run(name, func(t *testing.T) {
			id := fullTestID("ag-2")
			worker := &sideQuestionWorker{refusal: "this provider does not support isolated side questions", refusalFrame: refusalFrame}
			startAgentWorker(t, id, worker)

			out := runControl(t, "agent", "btw", id, "Explain the test.")
			require.Equal(t, cli.ExitRefused, out.Code, "stdout: %s", out.Stdout)
			failure := out.Failure(t)
			require.Equal(t, cli.CodeConflict, failure.Code)
			require.Equal(t, worker.refusal, failure.Message)
		})
	}
}

func TestAgentBtwOverIPC_StreamsTextOrOneJSONResult(t *testing.T) {
	id := fullTestID("ag-2")
	requests := make(chan *v1.AskSideQuestionRequest, 2)
	startAgentWorker(t, id, &sideQuestionWorker{requests: requests})

	text := runControlText(t, "agent", "btw", id, "  Explain the test.  ", "--timeout", "6s")
	require.Equal(t, cli.ExitOK, text.Code, "stderr: %s", text.Stderr)
	require.Equal(t, "It checks the reply.\n", text.Stdout)
	require.Empty(t, text.Stderr)
	json := runControl(t, "agent", "btw", id, "Explain the test.", "--timeout", "6s")
	require.JSONEq(t, `{"data":{"text":"It checks the reply.","provider":"claude_code","model":"test-model","duration_ms":12}}`, json.Stdout)
	require.Equal(t, cli.ExitOK, json.Code, "stderr: %s", json.Stderr)
	require.Empty(t, json.Stderr)

	require.Len(t, requests, 2)
	for range 2 {
		request := <-requests
		require.Equal(t, id, request.GetAgentId())
		require.Equal(t, "Explain the test.", request.GetQuestion())
		require.EqualValues(t, 6, request.GetTimeoutSeconds())
	}
}

func TestAgentBtwOverIPC_DefaultTimeoutReachesTheStream(t *testing.T) {
	id := fullTestID("ag-2")
	requests := make(chan *v1.AskSideQuestionRequest, 1)
	budgets := make(chan time.Duration, 1)
	startAgentWorker(t, id, &sideQuestionWorker{requests: requests, budgets: budgets})

	out := runControl(t, "agent", "btw", id, "Explain the test.")
	require.Equal(t, cli.ExitOK, out.Code, "stderr: %s", out.Stderr)
	require.NotEmpty(t, budgets)
	require.Greater(t, <-budgets, 90*time.Second)
	require.EqualValues(t, 90, (<-requests).GetTimeoutSeconds())
}

type sideQuestionWorker struct {
	requests     chan<- *v1.AskSideQuestionRequest
	budgets      chan<- time.Duration
	refusal      string
	refusalFrame bool
}

func (w *sideQuestionWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *v1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() != rpc.WorkerAgentServiceAskSideQuestionProcedure {
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	if w.refusal == "" {
		request := &v1.AskSideQuestionRequest{}
		if err := proto.Unmarshal(req.GetPayload(), request); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.requests <- request
		if w.budgets != nil {
			deadline, _ := ctx.Deadline()
			w.budgets <- time.Until(deadline)
		}
		for _, delta := range []string{"It checks ", "the reply."} {
			payload, err := proto.Marshal(&v1.AskSideQuestionChunk{Payload: &v1.AskSideQuestionChunk_TextDelta{TextDelta: delta}})
			if err != nil {
				_ = rw.SendError(int32(codes.Internal), err.Error())
				return
			}
			if err := rw.SendStream(ctx, &v1.InnerStreamMessage{Payload: payload}); err != nil {
				return
			}
		}
		writeProtoResponse(rw, &v1.AskSideQuestionChunk{Payload: &v1.AskSideQuestionChunk_Done{Done: &v1.AskSideQuestionDone{
			FullText: "It checks the reply.", Provider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Model: "test-model", DurationMs: 12,
		}}})
		return
	}
	if !w.refusalFrame {
		_ = rw.SendError(int32(codes.FailedPrecondition), w.refusal)
		return
	}
	_ = rw.SendStream(ctx, &v1.InnerStreamMessage{End: true, Error: &v1.RpcError{
		Code: int32(codes.FailedPrecondition), Message: w.refusal,
	}})
}
