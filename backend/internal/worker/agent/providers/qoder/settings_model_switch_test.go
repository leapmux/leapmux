package qoder

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// controlLogStdin records every control request in order and answers each one on the same fake
// process channel. The real Qoder process answers on stdout instead. A subtype answers with its
// entry in replies, or with an empty object, and a subtype in refusals answers with that error.
type controlLogStdin struct {
	agent    *Agent
	mu       sync.Mutex
	requests []map[string]any
	replies  map[string]string
	refusals map[string]string
}

func (s *controlLogStdin) Write(data []byte) (int, error) {
	var frame struct {
		RequestID string         `json:"request_id"`
		Request   map[string]any `json:"request"`
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		return 0, err
	}
	subtype, _ := frame.Request["subtype"].(string)
	s.mu.Lock()
	s.requests = append(s.requests, frame.Request)
	refusal, refused := s.refusals[subtype]
	reply, ok := s.replies[subtype]
	s.mu.Unlock()
	if !ok {
		reply = `{}`
	}
	if refused {
		s.agent.HandleOutput([]byte(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":%q}}`, frame.RequestID, refusal)))
	} else {
		s.agent.HandleOutput([]byte(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":%s}}`, frame.RequestID, reply)))
	}
	return len(data), nil
}

func (*controlLogStdin) Close() error { return nil }

func (s *controlLogStdin) logged(subtype string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var matching []map[string]any
	for _, request := range s.requests {
		if request["subtype"] == subtype {
			matching = append(matching, request)
		}
	}
	return matching
}

// newModelSwitchAgent returns an agent that runs model-a, with both models in its catalog, and
// the stdin that records its control requests.
func newModelSwitchAgent(t *testing.T) (*Agent, *agenttest.Sink, *controlLogStdin) {
	t.Helper()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	a.HandleOutput([]byte(`{"type":"system","subtype":"available_models_update","models":[{"value":"model-a","displayName":"Model A","isEnabled":true},{"value":"model-b","displayName":"Model B","isEnabled":true}],"currentModel":"model-a"}`))
	stdin := &controlLogStdin{agent: a}
	a.SetStdinForTest(stdin)
	return a, sink, stdin
}

// Qoder keeps an effort for each model, and a set_model without an effort leaves the new model on
// its own effort: the user's Qoder preference for it, or its default. The Worker sends the merged
// options of a model-only edit, so the switch states the effort that the agent holds: a level as
// it is, and Auto as null, which runs the model's default. An agent that holds no effort states
// none, so the Qoder configuration decides for the new model. A switch with thinking Off restarts
// (TestQoderModelSwitchWithAnExplicitThinkingChoiceRestarts).
func TestQoderModelSwitchStatesTheEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		effort   string
		thinking string
		stated   any // The reasoning_effort of the set_model request; absent when nil and !present.
		present  bool
	}{
		{name: "a level", effort: contracts.QoderEffortLevelLow, stated: contracts.QoderEffortLevelLow, present: true},
		{name: "Auto", effort: agent.EffortAuto, stated: nil, present: true},
		{name: "no effort", effort: "", present: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newModelSwitchAgent(t)
			a.effort, a.thinking = tc.effort, tc.thinking
			options := map[string]string{
				agent.OptionIDModel:          "model-b",
				agent.OptionIDPermissionMode: contracts.QoderModeDefault,
			}
			if tc.effort != "" {
				options[agent.OptionIDEffort] = tc.effort
			}
			if tc.thinking != "" {
				options[OptionThinking] = tc.thinking
			}

			result := a.UpdateSettings(options)

			setModel := stdin.logged(contracts.QoderControlRequestSubtypeSetModel)
			require.Len(t, setModel, 1, "the model choice reaches the control channel once")
			assert.Equal(t, "model-b", setModel[0]["model"])
			stated, present := setModel[0]["reasoning_effort"]
			assert.Equal(t, tc.present, present)
			assert.Equal(t, tc.stated, stated)
			assert.NotContains(t, setModel[0], "reasoningEffort", "Qoder 1.1.111 reads a null camelCase effort as an absent one")
			require.True(t, result.AppliedLive, "a model switch needs no restart")
			assert.Equal(t, "model-b", result.SurfacedOptions[agent.OptionIDModel])
			if tc.effort != "" {
				assert.Equal(t, tc.effort, result.SurfacedOptions[agent.OptionIDEffort])
				assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
			}
		})
	}
}

// An agent with no effort reads the effort that the Qoder configuration gives the new model after
// the switch, and reports it as the observed value. It stores nothing (D7).
func TestQoderModelSwitchWithoutAnEffortReadsTheConfiguredEffort(t *testing.T) {
	t.Parallel()
	a, sink, stdin := newModelSwitchAgent(t)
	stdin.replies = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: `{"applied":{"effort":"high","ultracode":false}}`}
	refreshes := sink.SettingsRefreshCount()

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b"})

	require.Len(t, stdin.logged(contracts.QoderControlRequestSubtypeGetSettings), 1)
	assert.True(t, result.AppliedLive)
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
	assert.Equal(t, refreshes, sink.SettingsRefreshCount(), "nothing persists the configured level")
	group := qoderOptionGroup(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	assert.Empty(t, group.CurrentValue)
	assert.Equal(t, contracts.QoderEffortLevelHigh, group.ObservedValue)
}

// Extended Thinking On and Off take a launch flag that applies to the launch model only, and
// set_model carries no thinking state: Qoder 1.1.101 has no control that sets adaptive thinking.
// A model switch with an explicit thinking choice therefore restarts, so the launch states the
// thinking flag for the new model. Thinking Auto lets Qoder decide, so its switch stays live.
func TestQoderModelSwitchWithAnExplicitThinkingChoiceRestarts(t *testing.T) {
	t.Parallel()
	for _, thinking := range []string{qoderThinkingOn, qoderThinkingOff} {
		t.Run(thinking, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newModelSwitchAgent(t)
			a.thinking = thinking
			options := map[string]string{agent.OptionIDModel: "model-b", OptionThinking: thinking}

			assert.Equal(t, agent.RestartRequiredSettings(options), a.UpdateSettings(options))
			assert.Empty(t, stdin.logged(contracts.QoderControlRequestSubtypeSetModel), "a restart request changes nothing live first")
			assert.Equal(t, "model-a", a.model)
		})
	}
	a, _, stdin := newModelSwitchAgent(t)
	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b", OptionThinking: qoderThinkingAuto})
	assert.True(t, result.AppliedLive, "thinking Auto switches live")
	assert.Len(t, stdin.logged(contracts.QoderControlRequestSubtypeSetModel), 1)
}

// A level that the new model does not list fails set_model after Qoder switched the model. The
// agent keeps the model that it knows, and the Worker restarts it, so the launch drops the level.
func TestQoderRefusedModelSwitchRestarts(t *testing.T) {
	t.Parallel()
	a, _, stdin := newModelSwitchAgent(t)
	a.effort = contracts.QoderEffortLevelMax
	stdin.refusals = map[string]string{contracts.QoderControlRequestSubtypeSetModel: "Model 'model-b' does not support reasoning effort 'max'."}

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b", agent.OptionIDEffort: contracts.QoderEffortLevelMax})

	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, "model-a", a.model)
}
