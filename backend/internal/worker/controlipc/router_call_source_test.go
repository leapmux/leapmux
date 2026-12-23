package controlipc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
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
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.info.UserID, tc.info.WorkerID = userid.MustNew("user-1"), "worker-A"
			unary := &fakeCrossWorker{resp: []byte("from-B")}
			r := &controlipc.Router{WorkerID: "worker-A", UserID: userid.MustNew("user-1"), CrossWorker: unary}
			_, err := r.CallInner(context.Background(), tc.info, enqueueMethod, []byte("hi"), "worker-B")
			require.NoError(t, err)
			assert.True(t, proto.Equal(tc.want, unary.callSource), "unary source: %v", unary.callSource)
			assert.Equal(t, []byte("hi"), unary.callPayload)

			stream := &fakeCrossWorker{resp: []byte("frame")}
			r = &controlipc.Router{WorkerID: "worker-A", UserID: userid.MustNew("user-1"), CrossWorker: stream}
			require.NoError(t, r.StreamInner(context.Background(), tc.info,
				"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "worker-B", "",
				func(*leapmuxv1.InnerStreamMessage) error { return nil }))
			assert.True(t, proto.Equal(tc.want, stream.callSource), "stream source: %v", stream.callSource)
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
}
