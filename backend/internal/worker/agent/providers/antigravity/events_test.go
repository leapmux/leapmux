package antigravity

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityReducerTurnTimeline(t *testing.T) {
	a, sink := testAgent(t)
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	assert.Empty(t, sink.TurnActiveCalls)
	for range 2 {
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	}
	assert.Equal(t, []bool{true, false, true, false}, sink.TurnActiveCalls)
}

func TestAntigravityReducerReplaysDoneStepOnce(t *testing.T) {
	a, sink := testAgent(t)
	update := updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "once")})
	feedUpdate(t, a, update)
	feedUpdate(t, a, update)
	require.Len(t, transcriptMessages(sink), 1)
}

func TestAntigravityReducerTurnInStreamGap(t *testing.T) {
	a, sink := testAgent(t)
	feedUpdate(t, a, updateWithSteps(cascadeStatusIdle, []int{0}, []json.RawMessage{plannerStep(contracts.AntigravityStepStatusDone, "complete in gap")}))
	assert.Equal(t, []bool{true, false}, sink.TurnActiveCalls)
	require.Len(t, transcriptMessages(sink), 1)
}

func TestAntigravityResumeIgnoresSeededSteps(t *testing.T) {
	a, sink := testAgent(t)
	a.root.seededCount = 4
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0, 4}, []json.RawMessage{
		plannerStep(contracts.AntigravityStepStatusDone, "old"), plannerStep(contracts.AntigravityStepStatusDone, "new"),
	}))
	require.Len(t, transcriptMessages(sink), 1)
	assert.Contains(t, string(transcriptMessages(sink)[0].Content), "new")
}

func TestAntigravityFirstOpenIndexSkipsBackgroundSteps(t *testing.T) {
	a, _ := testAgent(t)
	a.root.seededCount = 2
	for index := 2; index <= 5; index++ {
		a.root.steps[index] = &stepState{status: "CORTEX_STEP_STATUS_DONE", consumed: true}
	}
	a.root.steps[2].status = "CORTEX_STEP_STATUS_RUNNING"
	a.root.steps[2].consumed = false
	a.root.steps[2].liveOutputAccepted = true
	a.root.background["task"] = backgroundTask{rowKey: "task", stepIndex: 2}
	assert.Equal(t, 6, a.firstOpenIndexLocked(a.root))
	a.root.steps[3].status = "CORTEX_STEP_STATUS_RUNNING"
	a.root.steps[3].consumed = false
	assert.Equal(t, 3, a.firstOpenIndexLocked(a.root))
}

func TestAntigravityModelUsageUnmarshal(t *testing.T) {
	t.Run("parses string and numeric counters and structured metadata", func(t *testing.T) {
		var usage antigravityModelUsage
		raw := []byte(`{
			"inputTokens": "2118",
			"outputTokens": 194,
			"thinkingOutputTokens": "120",
			"responseOutputTokens": 74,
			"zeroTokens": "0",
			"zeroNumber": 0,
			"maxTokens": "9223372036854775807",
			"overflow": "99999999999999999999999999",
			"fractional": 12.5,
			"flag": true,
			"list": [1, 2],
			"empty": null,
			"model": "MODEL_PLACEHOLDER_M532",
			"apiProvider": "API_PROVIDER_GOOGLE_GEMINI",
			"responseId": "resp-abc-123",
			"responseHeader": {"sessionID": "-4651990807555912056"}
		}`)
		require.NoError(t, json.Unmarshal(raw, &usage))
		assert.Equal(t, map[string]int64{
			"inputTokens":          2118,
			"outputTokens":         194,
			"thinkingOutputTokens": 120,
			"responseOutputTokens": 74,
			"zeroTokens":           0,
			"zeroNumber":           0,
			"maxTokens":            9223372036854775807,
		}, usage.Counts)
		assert.Equal(t, "MODEL_PLACEHOLDER_M532", usage.Model)
		assert.Equal(t, "API_PROVIDER_GOOGLE_GEMINI", usage.APIProvider)
		assert.Equal(t, "resp-abc-123", usage.ResponseID)
		assert.Equal(t, int64(120), usage.ThinkingOutputTokens)
		assert.True(t, usage.HasThinkingOutputTokens)
		assert.Equal(t, int64(74), usage.ResponseOutputTokens)
		assert.True(t, usage.HasResponseOutputTokens)
	})

	t.Run("resets counts to nil on null, empty object, or metadata-only object", func(t *testing.T) {
		for _, payload := range []string{
			`null`,
			`{}`,
			`{"model":"M532","responseHeader":{"sessionID":"1"}}`,
		} {
			usage := antigravityModelUsage{Counts: map[string]int64{"stale": 1}, Model: "stale"}
			require.NoError(t, json.Unmarshal([]byte(payload), &usage), payload)
			assert.Nil(t, usage.Counts, payload)
		}
	})

	t.Run("rejects non-object json", func(t *testing.T) {
		for _, payload := range []string{`[]`, `"2118"`, `42`} {
			var usage antigravityModelUsage
			assert.Error(t, json.Unmarshal([]byte(payload), &usage), payload)
		}
	})
}

func TestAntigravityConsumedStepRefreshesStructuredModelUsage(t *testing.T) {
	a, sink := testAgent(t)
	initial := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"toolCalls":[{"name":"read_file"}]}}`)
	updated := json.RawMessage(`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"toolCalls":[{"name":"read_file"}]},"metadata":{"modelUsage":{"inputTokens":"100","outputTokens":"25","responseHeader":{"sessionID":"-1"}}}}`)
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{initial}))
	feedUpdate(t, a, updateWithSteps(cascadeStatusRunning, []int{0}, []json.RawMessage{updated}))
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	assert.Empty(t, transcriptMessages(sink))
	rows := sink.Messages()
	require.Len(t, rows, 1)
	require.True(t, rows[0].TurnEnd)
	assert.JSONEq(t, `{"name":"antigravity_turn_end","num_tool_uses":0,"metadata":{"modelUsage":{"inputTokens":100,"outputTokens":25}}}`, string(rows[0].Content))
}

func TestAntigravityInteractionKind(t *testing.T) {
	kind, err := interactionKind(json.RawMessage(`{"permission":{}}`))
	require.NoError(t, err)
	assert.Equal(t, antigravityControlPermission, kind)

	kind, err = interactionKind(json.RawMessage(`{"askQuestion":{}}`))
	require.NoError(t, err)
	assert.Equal(t, antigravityControlQuestion, kind)

	for _, tc := range []struct {
		name        string
		raw         json.RawMessage
		errContains string
	}{
		{name: "empty", raw: nil, errContains: "no requested interaction"},
		{name: "null", raw: json.RawMessage(`null`), errContains: "no requested interaction"},
		{name: "empty object", raw: json.RawMessage(`{}`), errContains: "no requested interaction"},
		{name: "whitespace-padded empty object", raw: json.RawMessage(`{ }`), errContains: "holds 0 kinds"},
		{name: "multiple keys", raw: json.RawMessage(`{"permission":{},"askQuestion":{}}`), errContains: "holds 2 kinds"},
		{name: "malformed json", raw: json.RawMessage(`{"permission":`), errContains: "unexpected end"},
		{name: "non-object array", raw: json.RawMessage(`[]`), errContains: "cannot unmarshal"},
		{name: "non-object string", raw: json.RawMessage(`"permission"`), errContains: "cannot unmarshal"},
		{name: "non-object number", raw: json.RawMessage(`42`), errContains: "cannot unmarshal"},
		{name: "unknown kind", raw: json.RawMessage(`{"browserAction":{}}`), errContains: `unknown Antigravity interaction "browserAction"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := interactionKind(tc.raw)
			assert.Zero(t, got)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.errContains)
		})
	}
}

// antigravityAgentCardsFixture mirrors
// testdata/antigravity_agent_cards_conformance.json.
type antigravityAgentCardsFixture struct {
	Cases []struct {
		Why          string          `json:"why"`
		Generic      json.RawMessage `json:"generic"`
		OwnCascadeID string          `json:"ownCascadeId"`
		Agents       []agentCard     `json:"agents"`
	} `json:"cases"`
}

// The Worker half of testdata/antigravity_agent_cards_conformance.json. The
// browser suite replays the same file against antigravityAgentCards, so the
// Worker opens a child for exactly the agents that the transcript draws. Each
// case is replayed in a step of each tool that states cards, through the
// reader that the Worker's own consumer calls: workflowRun for a run_workflow
// step, and agentCards for a swarm step, whose add and kill paths both read
// it.
func TestAntigravityAgentCardsConformance(t *testing.T) {
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "antigravity_agent_cards_conformance.json"))
	require.NoError(t, err)
	var fixture antigravityAgentCardsFixture
	require.NoError(t, json.Unmarshal(raw, &fixture))
	// A fixture that loads no case would pass while it asserts nothing.
	require.NotEmpty(t, fixture.Cases)
	tools := []struct {
		name, arguments string
		read            func(antigravityStep) []agentCard
	}{
		{contracts.AntigravityToolRunWorkflow, `{}`, func(step antigravityStep) []agentCard { return step.workflowRun().Agents }},
		{contracts.AntigravityToolSwarm, `{"action":"add"}`, antigravityStep.agentCards},
	}
	for _, tc := range fixture.Cases {
		for _, tool := range tools {
			metadata := map[string]any{"toolCall": map[string]any{"id": "card-call", "name": tool.name, "argumentsJson": tool.arguments}}
			if tc.OwnCascadeID != "" {
				metadata["sourceTrajectoryStepInfo"] = map[string]any{"cascadeId": tc.OwnCascadeID}
			}
			step := map[string]any{
				"type": contracts.AntigravityStepTypeGeneric, "status": contracts.AntigravityStepStatusDone, "metadata": metadata,
			}
			if tc.Generic != nil {
				step["generic"] = tc.Generic
			}
			encoded, err := json.Marshal(step)
			require.NoError(t, err, tc.Why)
			decoded, err := decodeStep(encoded)
			require.NoError(t, err, tc.Why)
			agents := tool.read(decoded)
			if agents == nil {
				agents = []agentCard{}
			}
			assert.Equal(t, tc.Agents, agents, "%s (%s)", tc.Why, tool.name)
		}
	}
}

// readSwarmCall reads what a swarm step asks for, trimmed as the browser
// trims it. Any other step, and arguments that are not a JSON object, ask for
// nothing, and a field that is not a string reads as empty.
func TestAntigravityReadSwarmCall(t *testing.T) {
	for _, scenario := range []struct {
		name, tool, arguments string
		want                  swarmCall
	}{
		{name: "add", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"add","name":"prober"}`, want: swarmCall{Action: contracts.AntigravitySwarmActionAdd}},
		{name: "title", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"title","title":"  the parser rewrite "}`, want: swarmCall{Action: contracts.AntigravitySwarmActionTitle, Title: "the parser rewrite"}},
		{name: "a title of another action", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"kill","title":"ignored"}`, want: swarmCall{Action: contracts.AntigravitySwarmActionKill}},
		{name: "U+FEFF trimmed as JavaScript trims it", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"add\ufeff"}`, want: swarmCall{Action: contracts.AntigravitySwarmActionAdd}},
		{name: "U+0085 kept as JavaScript keeps it", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"\u0085add"}`, want: swarmCall{Action: "\u0085add"}},
		{name: "an action that is not a string", tool: contracts.AntigravityToolSwarm, arguments: `{"action":7}`, want: swarmCall{}},
		{name: "a title that is not a string", tool: contracts.AntigravityToolSwarm, arguments: `{"action":"title","title":7}`, want: swarmCall{Action: contracts.AntigravitySwarmActionTitle}},
		{name: "arguments that are not an object", tool: contracts.AntigravityToolSwarm, arguments: `["add"]`, want: swarmCall{}},
		{name: "unreadable arguments", tool: contracts.AntigravityToolSwarm, arguments: `{`, want: swarmCall{}},
		{name: "another tool", tool: contracts.AntigravityToolRunWorkflow, arguments: `{"action":"add"}`, want: swarmCall{}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var step antigravityStep
			step.Metadata.ToolCall.Name = scenario.tool
			step.Metadata.ToolCall.ArgumentsJSON = scenario.arguments
			assert.Equal(t, scenario.want, step.readSwarmCall())
		})
	}
}
