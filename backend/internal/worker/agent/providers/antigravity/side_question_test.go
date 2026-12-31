package antigravity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type refusingAntigravitySink struct {
	agent.ProviderServices
	queue agent.OutputQueue
}

func (s *refusingAntigravitySink) OutputQueue() *agent.OutputQueue { return &s.queue }
func (*refusingAntigravitySink) PublishControlRequest(agent.ControlRequest) error {
	return agent.ErrCatalogProbeControlRefused
}

func TestAntigravitySideQuestionIsolationControlAndStreaming(t *testing.T) {
	t.Parallel()

	for _, bad := range []agent.Options{
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitResume, SessionID: "sess-1"}},
		{SideQuestion: true, Session: agent.SessionInit{Kind: agent.SessionInitFork, SessionID: "sess-1"}},
		{SideQuestion: true, AdditionalDirs: []string{"/extra"}},
		{SideQuestion: true, LoginShell: true},
	} {
		_, err := Start(t.Context(), bad, agent.NewProbeProviderServices())
		require.Error(t, err)
	}

	var (
		mu      sync.Mutex
		bodies  []map[string]any
		replied = make(chan struct{}, 1)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			select {
			case replied <- struct{}{}:
			default:
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	defer endpoint.Close()

	var streamed []string
	sink := &refusingAntigravitySink{ProviderServices: agent.NewProbeProviderServices()}
	a := newAgentState(sink, antigravityRPC{endpoint: endpoint}, "/workspace", quartz.NewReal())
	a.sideQuestion = true
	a.sideQuestionText = func(delta string) { streamed = append(streamed, delta) }
	a.streamCtx, a.streamCancel = context.WithCancel(t.Context())
	defer a.streamCancel()

	root := a.installRoot("cascade-1", false)
	root.trajectoryID = "traj-1"
	root.steps[0] = &stepState{}
	child := &cascadeState{id: "child-1", parent: root, sink: sink, generation: a.generation, steps: map[int]*stepState{0: {}}}
	a.cascades["child-1"] = child

	a.applyPlannerResponse(root, 0, antigravityStep{PlannerResponse: antigravityPlannerResponse{Response: "Hello", Thinking: "secret"}})
	a.applyPlannerResponse(root, 0, antigravityStep{PlannerResponse: antigravityPlannerResponse{Response: "Hello world", Thinking: "secret 2"}})
	a.applyPlannerResponse(child, 0, antigravityStep{PlannerResponse: antigravityPlannerResponse{Response: "Child text"}})
	assert.Equal(t, []string{"Hello", " world"}, streamed)

	control := &antigravityControl{
		requestID:    "antigravity:cascade-1:traj-1:0",
		instanceID:   "inst-1",
		cascadeID:    "cascade-1",
		trajectoryID: "traj-1",
		stepIndex:    0,
		kind:         antigravityControlPermission,
		payload:      []byte(`{}`),
	}
	root.controls[0] = control
	a.publishControl(root, control)

	ctx := testutil.WallClockContext(t)
	select {
	case <-replied:
	case <-ctx.Done():
		t.Fatal("Antigravity side question did not send native permission denial")
	}
	mu.Lock()
	require.Len(t, bodies, 1)
	assert.Equal(t, "cascade-1", bodies[0]["cascadeId"])
	interaction, _ := bodies[0]["interaction"].(map[string]any)
	assert.Equal(t, map[string]any{"allow": false, "scope": antigravityPermissionScopeOnce}, interaction["permission"])
	mu.Unlock()
}
