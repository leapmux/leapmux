package channel

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/protobuf/proto"
)

// errorWriter records the code and the message of each error that a dispatch
// answers with. mu guards both slices, because DispatchAsync answers from its
// own goroutine.
type errorWriter struct {
	recordingWriter
	mu       sync.Mutex
	codes    []int32
	messages []string
}

func (w *errorWriter) SendError(code int32, message string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.codes = append(w.codes, code)
	w.messages = append(w.messages, message)
	return nil
}

func (w *errorWriter) refusals() ([]int32, []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]int32(nil), w.codes...), append([]string(nil), w.messages...)
}

// relayCaller is the caller of a channel that the sibling Worker worker-A
// opened to relay the calls of its tabs.
func relayCaller() Caller {
	caller := NewCaller(userid.MustNew("user-1"), authscope.UnscopedGrant())
	caller.RelayWorkerID = "worker-A"
	return caller
}

// statedRun is the Automation run that worker-A states for a call.
func statedRun() *leapmuxv1.CallingRun {
	return &leapmuxv1.CallingRun{
		Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "earlier", Name: "One"}, {AutomationId: "automation", Name: "Two"}},
		CausedBy: []string{"cause", "automation"},
		AgentIds: []string{"author"},
	}
}

// sourceRequest is a request that states source.
func sourceRequest(source *leapmuxv1.CallSource) *leapmuxv1.InnerRpcRequest {
	return &leapmuxv1.InnerRpcRequest{Method: "inspect", Source: source}
}

// dispatchCapturing dispatches req as caller through DispatchWith and returns
// the caller that the handler received, or false when the handler never ran.
func dispatchCapturing(t *testing.T, caller Caller, req *leapmuxv1.InnerRpcRequest, w ResponseWriter) (Caller, bool) {
	t.Helper()
	d := NewDispatcher()
	var got Caller
	ran := false
	d.Handle("inspect", Registration{}, func(_ context.Context, c Caller, _ *leapmuxv1.InnerRpcRequest, _ ResponseWriter) {
		got, ran = c, true
	})
	d.DispatchWith(context.Background(), caller, req, w)
	return got, ran
}

// A call source states which tab of a sibling Worker made a relayed call. Only
// a channel that a sibling Worker opened may state one: a browser or a CLI that
// could state it would claim to be an agent of its choosing.
func TestDispatcher_RefusesACallSourceOnAChannelThatNoSiblingOpened(t *testing.T) {
	t.Parallel()
	source := &leapmuxv1.CallSource{
		TabId:  "agent-on-A",
		Agents: []*leapmuxv1.CallingAgent{{AgentId: "agent-on-A", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}},
		Run:    statedRun(),
	}
	callers := map[string]Caller{
		"the browser":       NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant()),
		"a local IPC token": LocalAgentCaller(userid.MustNew("user-1")),
	}
	for name, caller := range callers {
		t.Run(name+" through DispatchWith", func(t *testing.T) {
			t.Parallel()
			w := &errorWriter{}
			_, ran := dispatchCapturing(t, caller, sourceRequest(source), w)
			assert.False(t, ran, "a refused source never reaches the handler")
			got, messages := w.refusals()
			assert.Equal(t, []int32{int32(codes.InvalidArgument)}, got)
			require.Len(t, messages, 1)
			assert.Contains(t, messages[0], "only a sibling Worker")
		})
		t.Run(name+" through DispatchAsync", func(t *testing.T) {
			t.Parallel()
			d := NewDispatcher()
			ran := make(chan struct{}, 1)
			d.Handle("inspect", Registration{}, func(context.Context, Caller, *leapmuxv1.InnerRpcRequest, ResponseWriter) {
				ran <- struct{}{}
			})
			w := &errorWriter{}
			d.DispatchAsync(context.Background(), caller, sourceRequest(source), w)
			require.True(t, d.WaitHandlers(30*time.Second), "the dispatch must finish")
			select {
			case <-ran:
				t.Fatal("a refused source never reaches the handler")
			default:
			}
			got, _ := w.refusals()
			assert.Equal(t, []int32{int32(codes.InvalidArgument)}, got)
		})
	}
}

// On a relay channel the source becomes the caller's: the tab of the sibling
// Worker, and the agents that the sibling stated, in their order.
func TestDispatcher_ReadsTheCallSourceOfARelayedCall(t *testing.T) {
	t.Parallel()
	const claude, codex = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	cases := []struct {
		name       string
		source     *leapmuxv1.CallSource
		wantTabID  string
		wantAgents []CallingAgent
	}{
		{
			name: "an agent tab that another agent opened",
			source: &leapmuxv1.CallSource{TabId: "agent-on-A", Agents: []*leapmuxv1.CallingAgent{
				{AgentId: "agent-on-A", AgentProvider: claude}, {AgentId: "opener", AgentProvider: codex},
			}},
			wantTabID:  "agent-on-A",
			wantAgents: []CallingAgent{{ID: "agent-on-A", Provider: claude}, {ID: "opener", Provider: codex}},
		},
		{
			name: "a quake terminal that an agent opened",
			source: &leapmuxv1.CallSource{Agents: []*leapmuxv1.CallingAgent{
				{AgentId: "opener", AgentProvider: codex},
			}},
			wantAgents: []CallingAgent{{ID: "opener", Provider: codex}},
		},
		{name: "a terminal tab that the user opened", source: &leapmuxv1.CallSource{TabId: "term-on-A"}, wantTabID: "term-on-A"},
		{name: "a quake terminal that the user opened", source: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &errorWriter{}
			got, ran := dispatchCapturing(t, relayCaller(), sourceRequest(tc.source), w)
			require.True(t, ran)
			codes, _ := w.refusals()
			assert.Empty(t, codes)
			assert.Equal(t, tc.wantTabID, got.SourceTabID)
			assert.ElementsMatch(t, tc.wantAgents, got.Agents)
			for i, want := range tc.wantAgents {
				assert.Equal(t, want, got.Agents[i])
				assert.True(t, got.ActsFor(want.ID))
			}
			assert.False(t, got.ActsFor("another-agent"))
			assert.Equal(t, "worker-A", got.RelayWorkerID, "the caller keeps the relay")
			assert.Equal(t, "user-1", got.UserID.String())
		})
	}
}

// The relaying Worker writes the source with CallSourceOf, and the receiving one reads the same caller from it.
func TestCallSourceOf_ReachesTheSiblingWorkerInFull(t *testing.T) {
	t.Parallel()
	const claude = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	for name, tc := range map[string]struct {
		tabID  string
		agents []CallingAgent
		run    *leapmuxv1.CallingRun
	}{
		"an agent of a run": {"agent-on-A", []CallingAgent{
			{ID: "agent-on-A", Provider: claude, Title: "Fix the flake", WorkspaceID: "workspace-1"}, {ID: "agent-on-C", Provider: claude},
		}, statedRun()},
		"an agent without a run":       {"agent-on-A", []CallingAgent{{ID: "agent-on-A", Provider: claude}}, nil},
		"a terminal of the user":       {"term-on-A", nil, nil},
		"a quake terminal of an agent": {"", []CallingAgent{{ID: "agent-on-A", Provider: claude}}, statedRun()},
		"a quake terminal of the user": {"", nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			source := CallSourceOf(Caller{SourceTabID: tc.tabID, Agents: tc.agents, Run: tc.run})
			assert.Equal(t, tc.tabID == "" && tc.agents == nil, source == nil)
			// The source crosses the wire.
			request := sourceRequest(source)
			wire, err := proto.Marshal(request)
			require.NoError(t, err)
			request = &leapmuxv1.InnerRpcRequest{}
			require.NoError(t, proto.Unmarshal(wire, request))

			got, ran := dispatchCapturing(t, relayCaller(), request, &errorWriter{})
			require.True(t, ran)
			assert.Equal(t, tc.tabID, got.SourceTabID)
			assert.ElementsMatch(t, tc.agents, got.Agents)
			assert.True(t, proto.Equal(tc.run, got.Run), "%v", got.Run)
		})
	}
}

// The title and the workspace belong to one call. No column keeps them.
func TestCallingAgents_TheColumnKeepsItsForm(t *testing.T) {
	t.Parallel()
	text, err := CallingAgents{{ID: "a", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Title: "Title", WorkspaceID: "workspace-1"}}.Value()
	require.NoError(t, err)
	assert.JSONEq(t, `[{"id":"a","provider":1}]`, text.(string))
}

// A source that the Worker cannot read in full would run with half a
// provenance, and a guard that needs the missing part would not refuse. So the
// call fails.
func TestDispatcher_RefusesAMalformedCallSource(t *testing.T) {
	t.Parallel()
	const claude = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	cases := map[string]*leapmuxv1.CallSource{
		"nothing stated":      {},
		"an unknown provider": {TabId: "tab", Agents: []*leapmuxv1.CallingAgent{{AgentId: "agent-on-A", AgentProvider: 9999}}},
		"no provider":         {TabId: "tab", Agents: []*leapmuxv1.CallingAgent{{AgentId: "agent-on-A"}}},
		"no agent ID": {TabId: "tab", Agents: []*leapmuxv1.CallingAgent{
			{AgentId: "agent-on-A", AgentProvider: claude}, {AgentProvider: claude},
		}},
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := &errorWriter{}
			_, ran := dispatchCapturing(t, relayCaller(), sourceRequest(source), w)
			assert.False(t, ran)
			got, _ := w.refusals()
			assert.Equal(t, []int32{int32(codes.InvalidArgument)}, got)
		})
	}
}
