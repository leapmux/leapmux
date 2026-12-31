package deepseekharness

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type refusingControlSink struct {
	agent.ProviderServices
}

func (refusingControlSink) PublishControlRequest(agent.ControlRequest) error {
	return agent.ErrCatalogProbeControlRefused
}

func TestDeepSeekHarnessSideQuestionIsolationControlAndStreaming(t *testing.T) {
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
		mu       sync.Mutex
		outcomes []map[string]any
		replied  = make(chan struct{}, 1)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			mu.Lock()
			outcomes = append(outcomes, body)
			mu.Unlock()
			select {
			case replied <- struct{}{}:
			default:
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": body["rpcId"], "ok": true})
	}))
	defer server.Close()

	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	defer endpoint.Close()

	var streamed []string
	sink := refusingControlSink{ProviderServices: agent.NewProbeProviderServices()}
	a := newAgent(sink, "/workspace")
	a.Process = providerkit.NewProcess(agent.Options{}, providerkit.ProcessLaunch{ProviderName: "dsh"}, nil, t.Context(), func() {})
	a.sideQuestion = true
	a.sideQuestionText = func(delta string) { streamed = append(streamed, delta) }
	a.clientID = "client-1"
	a.rpc = remoteRPC{endpoint: endpoint}

	rootStream := &sessionStream{sessionID: "root"}
	childStream := &sessionStream{sessionID: "child", childAgentID: "child-1"}
	require.NoError(t, a.handleAssistantStream(rootStream, []byte(`{"type":"chunk","attemptId":"a1","chunk":{"type":"text","text":"root answer"}}`)))
	require.NoError(t, a.handleAssistantStream(rootStream, []byte(`{"type":"chunk","attemptId":"a1","chunk":{"type":"reasoning","text":"hidden"}}`)))
	require.NoError(t, a.handleAssistantStream(childStream, []byte(`{"type":"chunk","attemptId":"a2","chunk":{"type":"text","text":"child answer"}}`)))
	assert.Equal(t, []string{"root answer"}, streamed)

	control := &nativeControl{
		event:           contracts.DeepseekHarnessControlEventApproval,
		agentID:         "root",
		instanceID:      "inst-1",
		sink:            sink,
		publicationDone: make(chan struct{}),
	}
	a.controls["req-1"] = control
	require.NoError(t, a.publishRegisteredControl("req-1", control))

	ctx := testutil.WallClockContext(t)
	select {
	case <-replied:
	case <-ctx.Done():
		t.Fatal("DeepSeek Harness side question did not send native denial")
	}
	mu.Lock()
	require.Len(t, outcomes, 1)
	assert.Equal(t, "$events/result", outcomes[0]["method"])
	payload, ok := outcomes[0]["payload"].(map[string]any)
	require.True(t, ok)
	args, ok := payload["args"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "req-1", args["eventId"])
	assert.Equal(t, map[string]any{"kind": "result", "value": "rejected"}, args["outcome"])
	mu.Unlock()
}
