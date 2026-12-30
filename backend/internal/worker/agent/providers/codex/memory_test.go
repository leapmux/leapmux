package codex

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestCodexMemoryConformance(t *testing.T) {
	t.Parallel()
	request := func(t *testing.T, requests []codexRecordedRequest, method string) []byte {
		t.Helper()
		for _, r := range requests {
			if r.Method == method {
				raw, err := json.Marshal(r.Params)
				require.NoError(t, err)
				return raw
			}
		}
		require.Fail(t, "no request", method)
		return nil
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)}
			})
			a.threadID = "main-thread"
			_, err := a.SendInput(input)
			require.NoError(t, err)
			return request(t, requests(), "turn/start")
		},
		Steer: func(t *testing.T, steer agent.SteerRequest) []byte {
			a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return agenttest.RPCReply{Result: json.RawMessage(`{}`)} })
			a.threadID, a.mainTurn.id = "main-thread", "turn-1"
			_, err := a.SteerInput(steer)
			require.NoError(t, err)
			return request(t, requests(), "turn/steer")
		},
	})
}

// Codex writes the tag from the key, so the value has none.
func TestCodexMemoryStandsInTheAdditionalContext(t *testing.T) {
	t.Parallel()
	params := map[string]any{}
	addCodexMemoryParams(params, "")
	assert.Empty(t, params, "an absent field keeps the present value")
	addCodexMemoryParams(params, "<leapmux-memory>\nThe port is 4327.\n</leapmux-memory>")
	assert.Equal(t, map[string]any{"additionalContext": map[string]any{
		"leapmux-memory": map[string]string{"kind": "application", "value": "\nThe port is 4327.\n"},
	}}, params)
}

func TestCodexThreadParams_TheMemory(t *testing.T) {
	t.Parallel()
	assert.NotContains(t, codexThreadParams("m", "/work", codexPermissionSettings{}, "", ""), "developerInstructions")
	assert.Equal(t, "The port is 4327.", codexThreadParams("m", "/work", codexPermissionSettings{}, "", "The port is 4327.")["developerInstructions"])
}

// The revert of a turn removes its memory from the history of the thread, so the retry sends it again.
func TestCodexTurnKeepsItsMemoryForARetry(t *testing.T) {
	t.Parallel()
	a, _, requests := newCodexAgentForRPC(t, func(method string) agenttest.RPCReply {
		if method == "turn/start" {
			return agenttest.RPCReply{Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.threadID = "main-thread"
	_, err := a.SendInput(agent.Input{Text: "one", Memory: "<leapmux-memory>first</leapmux-memory>"})
	require.NoError(t, err)
	feedCodexLines(a, `{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`)
	retained := func() string {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return a.mainTurn.memory
	}
	assert.Equal(t, "<leapmux-memory>first</leapmux-memory>", retained())
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "two"}))
	assert.Equal(t, "<leapmux-memory>first</leapmux-memory>", retained(), "a steer without a block keeps the last one")
	_, err = a.SteerInput(agent.SteerRequest{Content: "three", Memory: "<leapmux-memory>second</leapmux-memory>"})
	require.NoError(t, err)
	assert.Equal(t, "<leapmux-memory>second</leapmux-memory>", retained())

	before := len(requests())
	a.Mu.Lock()
	a.mainTurn.finish()
	a.retry = &codexTurnRetry{a: a, threadID: "main-thread", memory: "<leapmux-memory>second</leapmux-memory>"}
	retry, settings := a.retry, a.turnSettingsLocked()
	a.Mu.Unlock()
	a.turnDispatchMu.Lock()
	_, err = a.beginCodexTurnStart("main-thread", []map[string]any{{"type": "text", "text": "one"}}, settings, retry)
	a.turnDispatchMu.Unlock()
	require.NoError(t, err)
	testutil.RequireEventually(t, func() bool { return len(requests()) > before })
	context := requests()[before].Params["additionalContext"].(map[string]any)
	assert.Equal(t, "second", context["leapmux-memory"].(map[string]any)["value"])
}

// A value in the request replaces the one of the configuration. The user wrote that one, and nothing
// would say that it is gone.
func TestCodexDeveloperInstructions_KeepTheOnesOfTheUser(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		memory string
		reply  agenttest.RPCReply
		want   string
		reads  int
	}{
		"both":              {"The port is 4327.", agenttest.RPCReply{Result: json.RawMessage(`{"config":{"developer_instructions":" Answer in English.\n"}}`)}, "Answer in English.\n\nThe port is 4327.", 1},
		"none of the user":  {"The port is 4327.", agenttest.RPCReply{Result: json.RawMessage(`{"config":{"developer_instructions":null}}`)}, "The port is 4327.", 1},
		"no memory":         {"", agenttest.RPCReply{}, "", 0},
		"an error of Codex": {"The port is 4327.", agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"boom"}`)}, "The port is 4327.", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newCodexAgentForRPC(t, func(string) agenttest.RPCReply { return tc.reply })
			assert.Equal(t, tc.want, a.developerInstructions("/work", tc.memory, a.APITimeout()))
			require.Len(t, requests(), tc.reads)
			if tc.reads > 0 {
				assert.Equal(t, "config/read", requests()[0].Method)
				assert.Equal(t, "/work", requests()[0].Params["cwd"], "a project can have instructions of its own")
			}
		})
	}
}

// The revert removes the memory of the turn from the conversation. The retry can end before it sends
// the memory again, so the Worker must hear of the loss.
func TestCodexRetry_TheConversationLostTheMemory(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]string{"with a block": "<leapmux-memory>\nThe port is 4327.\n</leapmux-memory>", "without one": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var a *Agent
			a, sink, _ := newCodexAgentForRPC(t, retryResponder(&a, func(method string) (agenttest.RPCReply, bool) {
				return agenttest.RPCReply{Result: json.RawMessage(`{"turn":{"id":"turn-1"}}`)}, method == "turn/start"
			}))
			a.Mu.Lock()
			a.threadID, a.turnRetrySupported = "main-thread", true
			a.Mu.Unlock()
			sink.UpdateSessionID("main-thread")
			_, err := a.SendInput(agent.Input{Text: "Hello.", Memory: block})
			require.NoError(t, err)
			feedCodexLines(a,
				`{"method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`,
				`{"method":"model/safetyBuffering/updated","params":{"threadId":"main-thread","turnId":"turn-1","model":"gpt-5.4","showBufferingUi":true,"fasterModel":"gpt-5.5"}}`)
			retry, err := a.BeginTurnRetry("turn-1", "gpt-5.5")
			require.NoError(t, err)
			require.NoError(t, retry.Replace())
			want := 0
			if block != "" {
				want = 1
			}
			assert.Equal(t, want, sink.MemoryBlocksLost())
			require.NoError(t, a.Interrupt(agent.StopContext{}))
			require.Error(t, retry.Start())
		})
	}
}
