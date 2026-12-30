package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type sideQuestionTestAgent struct {
	*agenttest.RunningAgent
	send func(agent.Input) error
}

func (a *sideQuestionTestAgent) SendInput(input agent.Input) (agent.NativeInputReceipt, error) {
	return agent.NativeInputReceipt{}, a.send(input)
}

func sideQuestionTestRegistry(t *testing.T, start agent.StartFunc) *agent.Registry {
	t.Helper()
	reg, ok := testRegistry.Registration(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.True(t, ok)
	reg.Start = start
	registry, err := agent.NewRegistry(reg)
	require.NoError(t, err)
	return registry
}

func TestAskSideQuestionStreamsWithoutWriting(t *testing.T) {
	t.Parallel()

	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
	registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		assert.True(t, opts.SideQuestion)
		assert.True(t, opts.SkipGitExclude)
		assert.NotEqual(t, "source", opts.AgentID)
		assert.Empty(t, opts.ExtraEnv)
		assert.Empty(t, opts.Session.ResumeID())
		sink.UpdateSessionID("side-session")
		process.send = func(input agent.Input) error {
			assert.Contains(t, input.Text, "What is the current task?")
			assert.ErrorIs(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "fixture-control"}), agent.ErrCatalogProbeControlRefused)
			opts.SideQuestionText("Read-only ")
			opts.SideQuestionText("answer")
			return sink.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete}, agent.SpanInfo{})
		}
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedAgent(t, svc, "source")
	dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
		&v1.AskSideQuestionRequest{AgentId: "source", Question: "What is the current task?"}, writer)
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 2)
	require.Nil(t, frames[0].GetError())
	assert.False(t, frames[0].GetEnd())
	assert.True(t, frames[1].GetEnd())
	delta, end := &v1.AskSideQuestionChunk{}, &v1.AskSideQuestionChunk{}
	require.NoError(t, proto.Unmarshal(frames[0].GetPayload(), delta))
	require.NoError(t, proto.Unmarshal(frames[1].GetPayload(), end))
	assert.Equal(t, "Read-only answer", delta.GetTextDelta())
	assert.Equal(t, delta.GetTextDelta(), end.GetDone().GetFullText())
	assert.Equal(t, v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, end.GetDone().GetProvider())
	assert.True(t, process.IsStopped())
	row, err := svc.Queries.GetAgentByID(t.Context(), "source")
	require.NoError(t, err)
	assert.Empty(t, row.AgentSessionID)
	for _, table := range []string{"messages", "agent_todos", "agent_input_queue_items", "semantic_event_entries"} {
		var count int64
		require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&count))
		assert.Zero(t, count, table)
	}
}

func TestAskSideQuestionRefusesBeforeLaunch(t *testing.T) {
	t.Parallel()
	var starts atomic.Int32
	registry := sideQuestionTestRegistry(t, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		starts.Add(1)
		return nil, errors.New("unexpected process launch")
	})
	svc, dispatcher, _ := setupTestService(t, withRegistry(registry))
	seedAgent(t, svc, "source")
	_, err := svc.DB.ExecContext(t.Context(), "INSERT INTO agents(id, working_dir, agent_provider) VALUES ('pi', '/workspace', ?)",
		v1.AgentProvider_AGENT_PROVIDER_PI)
	require.NoError(t, err)

	owner := directOwnerCaller(t, "agent:write file:read")
	local := channel.LocalAgentCaller(userid.MustNew("user-1"))
	for _, tc := range []struct {
		name     string
		id       string
		question string
		caller   channel.Caller
		code     codes.Code
	}{
		{"empty ID", "", "question", owner, codes.InvalidArgument},
		{"invalid ID", "\ninvalid", "question", owner, codes.InvalidArgument},
		{"empty question", "source", "\t", owner, codes.InvalidArgument},
		{"oversize question", "source", strings.Repeat("x", maxSideQuestionBytes+1), owner, codes.InvalidArgument},
		{"unknown agent", "missing", "question", owner, codes.NotFound},
		{"unsupported provider", "pi", "question", owner, codes.FailedPrecondition},
		{"missing file grant", "source", "question", directOwnerCaller(t, "agent:write"), codes.PermissionDenied},
		{"local agent caller", "source", "question", local, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := newTestWriter()
			dispatchWithCaller(dispatcher, tc.caller, rpc.WorkerAgentServiceAskSideQuestionProcedure,
				&v1.AskSideQuestionRequest{AgentId: tc.id, Question: tc.question}, writer)
			frames := writer.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.True(t, frames[0].GetEnd())
			assert.EqualValues(t, tc.code, frames[0].GetError().GetCode())
		})
	}
	assert.Zero(t, starts.Load())
}

func TestAskSideQuestionStopsAndJoinsOnStreamCancel(t *testing.T) {
	t.Parallel()
	inputSent := make(chan struct{})
	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("side")}
	process.send = func(agent.Input) error {
		close(inputSent)
		return nil
	}
	registry := sideQuestionTestRegistry(t, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedAgent(t, svc, "source")
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
			&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question"}, writer)
	}()
	ctx := testutil.WallClockContext(t)
	select {
	case <-inputSent:
	case <-ctx.Done():
		t.Fatal("the side question did not send input")
	}
	duplicate := newTestWriter()
	dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
		&v1.AskSideQuestionRequest{AgentId: "source", Question: "Another question"}, duplicate)
	require.Len(t, duplicate.streamsSnapshot(), 1)
	assert.EqualValues(t, codes.ResourceExhausted, duplicate.streamsSnapshot()[0].GetError().GetCode())

	writer.deliverStreamRequest(nil, true)
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("canceling the stream did not join the process")
	}
	assert.True(t, process.IsStopped())
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 1)
	assert.True(t, frames[0].GetEnd())
	assert.EqualValues(t, codes.Canceled, frames[0].GetError().GetCode())
}

func TestAskSideQuestionStopsAtDeadlineOrOutputLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		output string
		code   codes.Code
	}{
		{"timeout", "", codes.DeadlineExceeded},
		{"overflow", strings.Repeat("x", maxSideQuestionAnswer+1), codes.ResourceExhausted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			admitted := make(chan struct{})
			process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("side")}
			registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
				process.send = func(agent.Input) error {
					opts.SideQuestionText(tc.output)
					close(admitted)
					return nil
				}
				return process, nil
			})
			svc, dispatcher, writer := setupTestService(t, withRegistry(registry), withClock(clock))
			seedAgent(t, svc, "source")
			caller := directOwnerCaller(t, "agent:write file:read")
			done := make(chan struct{})
			go func() {
				defer close(done)
				dispatchWithCaller(dispatcher, caller, rpc.WorkerAgentServiceAskSideQuestionProcedure,
					&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question", TimeoutSeconds: 1}, writer)
			}()
			ctx := testutil.WallClockContext(t)
			select {
			case <-admitted:
			case <-ctx.Done():
				t.Fatal("the side question did not start")
			}
			if tc.code == codes.DeadlineExceeded {
				clock.Advance(5 * time.Second).MustWait(ctx)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("the side question did not stop")
			}
			assert.True(t, process.IsStopped())
			frames := writer.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.True(t, frames[0].GetEnd())
			assert.EqualValues(t, tc.code, frames[0].GetError().GetCode())
		})
	}
}

func TestAskSideQuestionReportsProcessExitAfterPartialOutput(t *testing.T) {
	t.Parallel()
	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("side")}
	registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		process.send = func(agent.Input) error {
			opts.SideQuestionText("partial answer")
			process.Stop()
			return nil
		}
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedAgent(t, svc, "source")
	dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
		&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question"}, writer)
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 2)
	assert.False(t, frames[0].GetEnd())
	assert.True(t, frames[1].GetEnd())
	assert.EqualValues(t, codes.Unavailable, frames[1].GetError().GetCode())
}

type slowSideQuestionWriter struct {
	*testResponseWriter
	reading chan struct{}
	once    sync.Once
}

func (w *slowSideQuestionWriter) SendStream(ctx context.Context, frame *v1.InnerStreamMessage) error {
	if frame.GetError() != nil {
		return w.testResponseWriter.SendStream(ctx, frame)
	}
	w.once.Do(func() { close(w.reading) })
	<-ctx.Done()
	return ctx.Err()
}

func TestAskSideQuestionJoinsSlowReaderOnWorkerShutdown(t *testing.T) {
	t.Parallel()

	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
	registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		process.send = func(agent.Input) error {
			opts.SideQuestionText("The answer is ready.")
			return nil
		}
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedAgent(t, svc, "source")
	slow := &slowSideQuestionWriter{testResponseWriter: writer, reading: make(chan struct{})}
	finished := make(chan struct{})
	caller := directOwnerCaller(t, "agent:write file:read")
	payload, err := proto.Marshal(&v1.AskSideQuestionRequest{AgentId: "source", Question: "What changed?"})
	require.NoError(t, err)
	go func() {
		defer close(finished)
		dispatchTestRequest(dispatcher, t.Context(), caller, &v1.InnerRpcRequest{
			Method:  rpc.WorkerAgentServiceAskSideQuestionProcedure,
			Payload: payload,
		}, slow)
	}()

	ctx := testutil.WallClockContext(t)
	select {
	case <-slow.reading:
	case <-ctx.Done():
		t.Fatal("the stream never reached the slow reader")
	}
	svc.Shutdown()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("Worker shutdown did not release the side question stream")
	}
	assert.True(t, process.IsStopped())
}
