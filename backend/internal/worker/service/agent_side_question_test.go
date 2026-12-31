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

func (a *sideQuestionTestAgent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	return agent.InputStartedTurn.WithReceipt(agent.NativeInputReceipt{}, a.send(input))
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

func seedSideQuestionCreation(t *testing.T, svc *Service, id, owner, worker string, kind v1.TabType) {
	t.Helper()
	_, err := svc.DB.ExecContext(t.Context(), `INSERT INTO tab_creations
		(user_id, worker_id, tab_id, tab_type, request_hash, request_payload, publication_payload, runtime_payload, state)
		VALUES (?, ?, ?, ?, zeroblob(32), X'', X'', X'', ?)`, owner, worker, id, kind, creationCommitted)
	require.NoError(t, err)
}

func seedSideQuestionSource(t *testing.T, svc *Service) {
	t.Helper()
	seedAgent(t, svc, "source")
	seedSideQuestionCreation(t, svc, "source", svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
}

func TestAskSideQuestionRefusesUnownedAttempts(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name   string
		owner  string
		worker string
		kind   v1.TabType
		follow bool
	}{
		{name: "missing creation"},
		{name: "previous owner", owner: "previous-owner", worker: "worker-1", kind: v1.TabType_TAB_TYPE_AGENT},
		{name: "previous registration", owner: "user-1", worker: "previous-worker", kind: v1.TabType_TAB_TYPE_AGENT},
		{name: "wrong tab type", owner: "user-1", worker: "worker-1", kind: v1.TabType_TAB_TYPE_TERMINAL},
		{name: "foreign successor", owner: "previous-owner", worker: "worker-1", kind: v1.TabType_TAB_TYPE_AGENT, follow: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			var starts atomic.Int32
			registry := sideQuestionTestRegistry(t, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				starts.Add(1)
				return nil, errors.New("unexpected process launch")
			})
			svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
			seedAgent(t, svc, "retained")
			if scenario.owner != "" {
				seedSideQuestionCreation(t, svc, "retained", scenario.owner, scenario.worker, scenario.kind)
			}
			id := "retained"
			if scenario.follow {
				seedSideQuestionSource(t, svc)
				_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET replaced_by_agent_id = 'retained' WHERE id = 'source'")
				require.NoError(t, err)
				id = "source"
			}
			dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
				&v1.AskSideQuestionRequest{AgentId: id, Question: "Question"}, writer)
			frames := writer.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.True(t, frames[0].GetEnd())
			assert.EqualValues(t, codes.NotFound, frames[0].GetError().GetCode())
			assert.Zero(t, starts.Load())
		})
	}
}

func TestAskSideQuestionUsesOwnedReplacementAndNativeContext(t *testing.T) {
	t.Parallel()
	for _, nativeView := range []bool{false, true} {
		name := "owned replacement"
		if nativeView {
			name = "native view"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var launchedFrom string
			process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
			registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				launchedFrom = opts.WorkingDir
				process.send = func(agent.Input) error {
					opts.SideQuestionText("fixture answer")
					return sink.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete}, agent.SpanInfo{})
				}
				return process, nil
			})
			svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
			seedSideQuestionSource(t, svc)
			seedAgent(t, svc, "selected")
			id := "source"
			if nativeView {
				_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET parent_agent_id = 'source' WHERE id = 'selected'")
				require.NoError(t, err)
				id = "selected"
			} else {
				seedSideQuestionCreation(t, svc, "selected", svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
				_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET replaced_by_agent_id = 'selected' WHERE id = 'source'")
				require.NoError(t, err)
			}
			selected, err := svc.Queries.GetAgentByID(t.Context(), "selected")
			require.NoError(t, err)

			dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
				&v1.AskSideQuestionRequest{AgentId: id, Question: "Question"}, writer)

			assert.Equal(t, selected.WorkingDir, launchedFrom)
			frames := writer.streamsSnapshot()
			require.Len(t, frames, 2)
			require.Nil(t, frames[1].GetError())
			assert.True(t, frames[1].GetEnd())
			assert.True(t, process.IsStopped())
		})
	}
}

func TestAskSideQuestionSendsNoInputAfterRegistrationChanges(t *testing.T) {
	t.Parallel()
	entered, returnProcess := make(chan struct{}), make(chan struct{})
	var inputs atomic.Int32
	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
	process.send = func(agent.Input) error {
		inputs.Add(1)
		return nil
	}
	registry := sideQuestionTestRegistry(t, func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		close(entered)
		<-returnProcess
		assert.ErrorIs(t, ctx.Err(), context.Canceled)
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedSideQuestionSource(t, svc)
	caller := directOwnerCaller(t, "agent:write file:read")
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchWithCaller(dispatcher, caller, rpc.WorkerAgentServiceAskSideQuestionProcedure,
			&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question"}, writer)
	}()
	ctx := testutil.WallClockContext(t)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the side question did not start")
	}
	svc.SetRegisteredBy(userid.MustNew("new-owner"))
	close(returnProcess)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the old owner's side question did not end")
	}

	assert.Zero(t, inputs.Load())
	assert.True(t, process.IsStopped())
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 1)
	assert.True(t, frames[0].GetEnd())
	assert.EqualValues(t, codes.Canceled, frames[0].GetError().GetCode())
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
	seedSideQuestionSource(t, svc)
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET agent_session_id = 'live-session' WHERE id = 'source'")
	require.NoError(t, err)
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
	assert.Equal(t, "live-session", row.AgentSessionID)
	for _, table := range []string{"messages", "agent_todos", "agent_input_queue_items", "semantic_event_entries"} {
		var count int64
		require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&count))
		assert.Zero(t, count, table)
	}
}

func TestAskSideQuestionRefusesBeforeLaunch(t *testing.T) {
	t.Parallel()
	var starts atomic.Int32
	providers := map[string]v1.AgentProvider{
		"hermes": v1.AgentProvider_AGENT_PROVIDER_HERMES,
	}
	var registrations []agent.Registration
	for _, provider := range []v1.AgentProvider{
		v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		providers["hermes"],
	} {
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.Start = func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			starts.Add(1)
			return nil, errors.New("unexpected process launch")
		}
		registrations = append(registrations, reg)
	}
	registry, err := agent.NewRegistry(registrations...)
	require.NoError(t, err)
	svc, dispatcher, _ := setupTestService(t, withRegistry(registry))
	seedSideQuestionSource(t, svc)
	providers["unregistered"] = v1.AgentProvider_AGENT_PROVIDER_CODEX
	for id, provider := range providers {
		_, err := svc.DB.ExecContext(t.Context(), "INSERT INTO agents(id, working_dir, agent_provider) VALUES (?, '/workspace', ?)", id, provider)
		require.NoError(t, err)
		seedSideQuestionCreation(t, svc, id, svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
	}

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
		{"unregistered provider", "unregistered", "question", owner, codes.FailedPrecondition},
		{"unsupported Hermes", "hermes", "question", owner, codes.FailedPrecondition},
		{"missing launch grant", "source", "question", directOwnerCaller(t, "file:read"), codes.PermissionDenied},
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

func TestAskSideQuestionSupportsExpandedProviders(t *testing.T) {
	t.Parallel()
	for _, provider := range []v1.AgentProvider{
		v1.AgentProvider_AGENT_PROVIDER_CODEX,
		v1.AgentProvider_AGENT_PROVIDER_PI,
		v1.AgentProvider_AGENT_PROVIDER_MUSE_CODE,
	} {
		t.Run(provider.String(), func(t *testing.T) {
			t.Parallel()
			reg, ok := testRegistry.Registration(provider)
			require.True(t, ok)
			process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
			var seenOpts agent.Options
			reg.Start = func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				seenOpts = opts
				process.send = func(agent.Input) error {
					opts.SideQuestionText("provider answer")
					return sink.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete}, agent.SpanInfo{})
				}
				return process, nil
			}
			registry, err := agent.NewRegistry(reg)
			require.NoError(t, err)
			svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
			_, err = svc.DB.ExecContext(t.Context(), `INSERT INTO agents(id, working_dir, agent_provider, options) VALUES ('agent-1', '/workspace', ?, '{"model":"m1","permissionMode":"bypass"}')`, provider)
			require.NoError(t, err)
			seedSideQuestionCreation(t, svc, "agent-1", svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)

			dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
				&v1.AskSideQuestionRequest{AgentId: "agent-1", Question: "Status?"}, writer)

			assert.True(t, seenOpts.SideQuestion)
			assert.Equal(t, "m1", seenOpts.Model())
			assert.NotEqual(t, "bypass", seenOpts.PermissionMode())
			frames := writer.streamsSnapshot()
			require.Len(t, frames, 2)
			end := &v1.AskSideQuestionChunk{}
			require.NoError(t, proto.Unmarshal(frames[1].GetPayload(), end))
			assert.Equal(t, "provider answer", end.GetDone().GetFullText())
			assert.Equal(t, provider, end.GetDone().GetProvider())
			assert.True(t, process.IsStopped())
		})
	}
}

func TestAskSideQuestionStopsAndJoinsOnStreamCancel(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"stream cancel", "channel disconnect"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSideQuestionCancellation(t, name == "channel disconnect")
		})
	}
}

func checkSideQuestionCancellation(t *testing.T, disconnect bool) {
	t.Helper()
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
	seedSideQuestionSource(t, svc)
	finished := make(chan struct{})
	caller := directOwnerCaller(t, "agent:write file:read")
	channelCtx, closeChannel := context.WithCancel(t.Context())
	defer closeChannel()
	caller.ChannelLifetime = channel.NewChannelLifetime(channelCtx)
	go func() {
		defer close(finished)
		dispatchWithCaller(dispatcher, caller, rpc.WorkerAgentServiceAskSideQuestionProcedure,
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

	if disconnect {
		closeChannel()
	} else {
		writer.deliverStreamRequest(nil, true)
	}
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
			seedSideQuestionSource(t, svc)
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
	seedSideQuestionSource(t, svc)
	dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:write file:read"), rpc.WorkerAgentServiceAskSideQuestionProcedure,
		&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question"}, writer)
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 2)
	assert.False(t, frames[0].GetEnd())
	assert.True(t, frames[1].GetEnd())
	assert.EqualValues(t, codes.Unavailable, frames[1].GetError().GetCode())
}

type heldSideQuestionWriter struct {
	*testResponseWriter
	reading chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *heldSideQuestionWriter) SendStream(ctx context.Context, frame *v1.InnerStreamMessage) error {
	w.once.Do(func() {
		close(w.reading)
		select {
		case <-w.release:
		case <-ctx.Done():
		}
	})
	return w.testResponseWriter.SendStream(ctx, frame)
}

func TestAskSideQuestionDrainsOutputBufferedDuringSendOnExit(t *testing.T) {
	t.Parallel()
	process := &sideQuestionTestAgent{RunningAgent: agenttest.NewRunningAgent("isolated")}
	var appendOutput func(string)
	registry := sideQuestionTestRegistry(t, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		appendOutput = opts.SideQuestionText
		process.send = func(agent.Input) error {
			appendOutput("first delta")
			return nil
		}
		return process, nil
	})
	svc, dispatcher, writer := setupTestService(t, withRegistry(registry))
	seedSideQuestionSource(t, svc)
	held := &heldSideQuestionWriter{testResponseWriter: writer, reading: make(chan struct{}), release: make(chan struct{})}
	finished := make(chan struct{})
	caller := directOwnerCaller(t, "agent:write file:read")
	payload, err := proto.Marshal(&v1.AskSideQuestionRequest{AgentId: "source", Question: "Question"})
	require.NoError(t, err)
	ctx := testutil.WallClockContext(t)
	go func() {
		defer close(finished)
		dispatchTestRequest(dispatcher, ctx, caller, &v1.InnerRpcRequest{
			Method: rpc.WorkerAgentServiceAskSideQuestionProcedure, Payload: payload,
		}, held)
	}()
	select {
	case <-held.reading:
	case <-ctx.Done():
		t.Fatal("the stream never sent the first delta")
	}
	appendOutput("second delta")
	process.Stop()
	close(held.release)
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("the stream did not finish after the process exited")
	}
	frames := writer.streamsSnapshot()
	require.Len(t, frames, 3, "both deltas must reach the client before the exit error")
	for i, want := range []string{"first delta", "second delta"} {
		chunk := &v1.AskSideQuestionChunk{}
		require.NoError(t, proto.Unmarshal(frames[i].GetPayload(), chunk))
		assert.False(t, frames[i].GetEnd())
		assert.Equal(t, want, chunk.GetTextDelta())
	}
	assert.True(t, frames[2].GetEnd())
	assert.EqualValues(t, codes.Unavailable, frames[2].GetError().GetCode())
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
	seedSideQuestionSource(t, svc)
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

func TestSideQuerySinkOriginalFallbackAndTranscriptScope(t *testing.T) {
	t.Parallel()
	_, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	sink := &sideQuerySink{changed: make(chan struct{}, 1), cancel: cancel}

	// Non-streamed result text in content.Original populates answer; is_error fails turn.
	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result","result":"fallback answer"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))
	text, settled, failed := sink.snapshot()
	assert.Equal(t, "fallback answer", text)
	assert.True(t, settled)
	assert.False(t, failed)

	errSink := &sideQuerySink{changed: make(chan struct{}, 1), cancel: cancel}
	require.NoError(t, errSink.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result","is_error":true,"result":"boom"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))
	_, settled, failed = errSink.snapshot()
	assert.True(t, settled)
	assert.True(t, failed)

	// TranscriptScopeFor preserves captured writer and WriteReceipt, and supports Historical/Goal facets.
	outer := agent.NewProbeProviderServices()
	receipt := agent.NewTranscriptWriteReceipt()
	captured := agent.CaptureTranscript(outer, agent.MessageContent{Original: []byte("orig")}, agent.SpanInfo{})
	scope, err := sink.TranscriptScopeFor(captured)
	require.NoError(t, err)
	nested, err := scope.CaptureTranscript(agent.MessageContent{Original: []byte("child"), WriteReceipt: receipt}, agent.SpanInfo{})
	require.NoError(t, err)
	assert.Equal(t, outer, nested.TranscriptWriter())
	assert.Same(t, receipt, nested.FrozenContent().WriteReceipt)

	histScope, err := sink.HistoricalTranscriptScopeFor(captured)
	require.NoError(t, err)
	require.NotNil(t, histScope)
	goalWriter, err := sink.GoalWriterFor(captured)
	require.NoError(t, err)
	require.NoError(t, goalWriter.ClearGoal())
}
