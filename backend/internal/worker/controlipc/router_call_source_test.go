package controlipc_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/service"
)

const enqueueMethod = "worker." + leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure

// openerAgents are the agents that a tab acts for: agent-1 of this Worker, which
// the agent on-B of a sibling Worker opened.
func openerAgents() []channel.CallingAgent {
	return []channel.CallingAgent{
		{ID: "agent-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		{ID: "agent-on-B", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
	}
}

func statedAgents() []*leapmuxv1.CallingAgent {
	return []*leapmuxv1.CallingAgent{
		{AgentId: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		{AgentId: "agent-on-B", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
	}
}

// A relayed call states the tab of its token and every agent that the tab acts
// for, so a sibling Worker refuses the same calls that this Worker would.
func TestRouter_RelaysTheSourceOfTheCall(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		info controlipc.TokenInfo
		want *leapmuxv1.CallSource
	}{
		"an agent tab": {
			info: controlipc.TokenInfo{TabID: "agent-1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Agents: openerAgents()},
			want: &leapmuxv1.CallSource{TabId: "agent-1", Agents: statedAgents()},
		},
		"a terminal tab that an agent opened": {
			info: controlipc.TokenInfo{TabID: "term-1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, Agents: openerAgents()},
			want: &leapmuxv1.CallSource{TabId: "term-1", Agents: statedAgents()},
		},
		"a terminal tab that the user opened": {
			info: controlipc.TokenInfo{TabID: "term-1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			want: &leapmuxv1.CallSource{TabId: "term-1"},
		},
		// A quake terminal has no tab, but the agent that opened it still counts.
		"a quake terminal that an agent opened": {
			info: controlipc.TokenInfo{Agents: openerAgents()},
			want: &leapmuxv1.CallSource{Agents: statedAgents()},
		},
		"a quake terminal that the user opened": {info: controlipc.TokenInfo{}, want: nil},
		// A run of a sibling Worker opened it. No row has the run, so only the token does.
		"a quake terminal of a run of another Worker": {
			info: controlipc.TokenInfo{Agents: openerAgents(), Run: &leapmuxv1.CallingRun{AgentIds: []string{"author"}}},
			want: &leapmuxv1.CallSource{Agents: statedAgents(), Run: &leapmuxv1.CallingRun{AgentIds: []string{"author"}}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.info.UserID, tc.info.WorkerID = userid.MustNew("user-1"), "worker-A"
			unary := &fakeCrossWorker{resp: []byte("from-B")}
			r := &controlipc.Router{WorkerID: "worker-A", UserID: userid.MustNew("user-1"), CallSource: controlipctest.SourceOfToken, CrossWorker: unary}
			_, err := r.CallInner(context.Background(), tc.info, enqueueMethod, []byte("hi"), "worker-B")
			require.NoError(t, err)
			assert.True(t, proto.Equal(tc.want, unary.callSource), "unary source: %v", unary.callSource)
			assert.Equal(t, []byte("hi"), unary.callPayload)

			stream := &fakeCrossWorker{resp: []byte("frame")}
			r = &controlipc.Router{WorkerID: "worker-A", UserID: userid.MustNew("user-1"), CallSource: controlipctest.SourceOfToken, CrossWorker: stream}
			require.NoError(t, r.StreamInner(context.Background(), tc.info,
				"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "worker-B", "",
				func(*leapmuxv1.InnerStreamMessage) error { return nil }))
			assert.True(t, proto.Equal(tc.want, stream.callSource), "stream source: %v", stream.callSource)
		})
	}
}

// The Worker states the source of a relayed call from its rows. The router gives it the caller of the token, and
// sends the answer as it is. So the run reaches the sibling, and the bytes of the process cannot add one.
func TestRouter_RelaysTheSourceThatTheWorkerStates(t *testing.T) {
	t.Parallel()
	token := controlipc.TokenInfo{UserID: userid.MustNew("user-1"), WorkerID: "worker-A", TabID: "agent-1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, Agents: openerAgents()}
	stated := &leapmuxv1.CallSource{TabId: "agent-1", Agents: statedAgents(), Run: &leapmuxv1.CallingRun{CausedBy: []string{"automation"}}}
	// A process can put whatever it likes into the payload. These bytes are a whole request with a run of its own.
	forged, err := proto.Marshal(&leapmuxv1.InnerRpcRequest{Method: "forged", Source: &leapmuxv1.CallSource{TabId: "forged", Run: &leapmuxv1.CallingRun{}}})
	require.NoError(t, err)
	call := func(r *controlipc.Router, stream bool) error {
		if stream {
			return r.StreamInner(t.Context(), token, "worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, forged, "worker-B", "", func(*leapmuxv1.InnerStreamMessage) error { return nil })
		}
		_, err := r.CallInner(t.Context(), token, enqueueMethod, forged, "worker-B")
		return err
	}
	for name, stream := range map[string]bool{"unary": false, "stream": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var asked channel.Caller
			source := func(_ context.Context, caller channel.Caller) (*leapmuxv1.CallSource, error) {
				asked = caller
				return stated, nil
			}
			sibling := &fakeCrossWorker{resp: []byte("from-B")}
			require.NoError(t, call(&controlipc.Router{WorkerID: "worker-A", UserID: token.UserID, CallSource: source, CrossWorker: sibling}, stream))
			assert.True(t, proto.Equal(stated, sibling.callSource), "%v", sibling.callSource)
			assert.Equal(t, forged, sibling.callPayload)
			assert.Equal(t, "agent-1", asked.SourceTabID)
			assert.Equal(t, openerAgents(), asked.Agents)
			assert.Nil(t, asked.Run, "the token knows no run")

			// Without the run, the sibling could let a call pass that it must refuse. So the call fails here.
			failing := func(context.Context, channel.Caller) (*leapmuxv1.CallSource, error) {
				return nil, errors.New("the disk is full")
			}
			unreached := &fakeCrossWorker{}
			err := call(&controlipc.Router{WorkerID: "worker-A", UserID: token.UserID, CallSource: failing, CrossWorker: unreached}, stream)
			assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
			assert.ErrorContains(t, err, "the disk is full")
			err = call(&controlipc.Router{WorkerID: "worker-A", UserID: token.UserID, CrossWorker: unreached}, stream)
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
			assert.Zero(t, unreached.calls)
		})
	}
}

// A call that stays on this Worker reaches the handler with the same agents.
func TestRouter_CallInner_StatesTheAgentsOfALocalCall(t *testing.T) {
	t.Parallel()
	dispatcher := channel.NewDispatcher()
	var got channel.Caller
	dispatcher.Handle(leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, channel.Registration{},
		func(_ context.Context, caller channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {
			got = caller
		})
	r := &controlipc.Router{WorkerID: "worker-A", UserID: userid.MustNew("user-1"), LocalDispatcher: dispatcher}
	_, err := r.CallInner(context.Background(), controlipc.TokenInfo{
		UserID: userid.MustNew("user-1"), WorkerID: "worker-A", TabID: "term-1", Agents: openerAgents(),
	}, enqueueMethod, []byte("hi"), "")
	require.NoError(t, err)
	assert.Equal(t, "term-1", got.SourceTabID)
	assert.Equal(t, openerAgents(), got.Agents)
	assert.Nil(t, got.Run, "the handler finds the run of a local call in the rows")
}

// The token of a shell keeps what the Worker knows about the shell: the agents that it acts for, and the run of an Automation
// on another Worker.
func TestFactory_AShellCallsForItsRun(t *testing.T) {
	t.Parallel()
	callers := make(chan channel.Caller, 1)
	local := channel.NewDispatcher()
	local.Handle(leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, channel.Registration{},
		func(_ context.Context, caller channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {
			callers <- caller
		})
	f := &controlipc.Factory{SocketDir: socketDirectory(t), WorkerID: "worker-A", Dispatcher: local}
	t.Cleanup(func() { _ = f.Close() })
	run := &leapmuxv1.CallingRun{CausedBy: []string{"automation"}, AgentIds: []string{"author"}}
	envs, cleanup, err := f.TerminalSpawning(service.TerminalSpawnInfo{UserID: userid.MustNew("user-1"), WorkerID: "worker-A", TabID: "quake-1", IsQuake: true, Agents: openerAgents(), Run: run})
	require.NoError(t, err)
	t.Cleanup(cleanup)
	client := ipcServiceClient(t, envValue(t, envs, "LEAPMUX_CONTROL_SOCK"), envValue(t, envs, "LEAPMUX_CONTROL_TOKEN"), unaryTestClient)
	_, err = client.CallInner(t.Context(), &leapmuxv1.CallInnerRequest{Method: enqueueMethod})
	require.NoError(t, err)
	caller := testutil.Receive(t, callers, "the call arrives")
	assert.Empty(t, caller.SourceTabID)
	assert.Equal(t, openerAgents(), caller.Agents)
	assert.True(t, proto.Equal(run, caller.Run), "%v", caller.Run)
}
