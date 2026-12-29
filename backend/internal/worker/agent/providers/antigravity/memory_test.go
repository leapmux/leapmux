package antigravity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestAntigravityMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, deliver func(*Agent) error) []byte {
		a, _, requests := rpcTestAgent(t)
		require.NoError(t, deliver(a))
		messages := requests("SendUserCascadeMessage")
		require.Len(t, messages, 1)
		raw, err := json.Marshal(messages[0])
		require.NoError(t, err)
		return raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, func(a *Agent) error {
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
				_, err := a.SteerInput(request)
				return err
			})
		},
	})
}

// The language server stores no section, so every message of a session has the same one.
func TestAntigravityEveryMessageHasTheStartText(t *testing.T) {
	t.Parallel()
	a, _, requests := rpcTestAgent(t)
	sections := func() any {
		messages := requests("SendUserCascadeMessage")
		planner := messages[len(messages)-1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
		return planner["promptSectionCustomizationConfig"]
	}
	require.NoError(t, agenttest.SendInput(a, "first", nil))
	assert.Nil(t, sections())
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	a.memoryStartText = "The port is 4327."
	want := map[string]any{"appendPromptSections": []any{map[string]any{"title": "leapmux-memory", "content": "The port is 4327."}}}
	for range 2 {
		require.NoError(t, agenttest.SendInput(a, "next", nil))
		assert.Equal(t, want, sections())
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	}
}

// The language server ignores a field that it does not know, without an error. So only its own
// record of the system prompt shows whether the agent has the shared memory. The test captures the
// global logger, so it cannot run in parallel.
func TestAntigravityWarnsWhenTheStartTextIsMissing(t *testing.T) {
	const warning = "antigravity did not take the shared memory into its system prompt"
	const text = "The port is 4327."
	for name, tc := range map[string]struct {
		answer    string
		startText string
		warns     bool
		asks      int32
	}{
		"the prompt has the text":         {`{"generatorMetadata":[{"chatModel":{"systemPrompt":"x"}},{"chatModel":{"systemPrompt":"You help. The port is 4327. Go."}}]}`, text, false, 1},
		"the prompt lacks the text":       {`{"generatorMetadata":[{"chatModel":{"systemPrompt":"You help."}}]}`, text, true, 1},
		"the server has no record yet":    {`{"generatorMetadata":[{"chatModel":{}}]}`, text, false, 1},
		"the server gives another answer": {`not JSON`, text, false, 1},
		"the session has no start text":   {`{}`, "", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == languageServerService+"GetCascadeTrajectoryGeneratorMetadata" {
					asked.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.answer))
			}))
			t.Cleanup(server.Close)
			endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
			require.NoError(t, err)
			t.Cleanup(endpoint.Close)
			a, _ := testAgent(t)
			a.rpc = antigravityRPC{endpoint: endpoint, timeout: 10 * time.Second}
			a.memoryStartText, a.memoryUnchecked = tc.startText, tc.startText != ""

			logs := testutil.CaptureDefaultLogger(t)
			for range 2 {
				a.checkMemorySection("cascade")
			}
			assert.Equal(t, tc.asks, asked.Load(), "one look for each session")
			if tc.warns {
				assert.Contains(t, logs.String(), warning)
			} else {
				assert.NotContains(t, logs.String(), warning)
			}
			assert.NotContains(t, logs.String(), text, "no log has a text of the memory")
		})
	}
}
