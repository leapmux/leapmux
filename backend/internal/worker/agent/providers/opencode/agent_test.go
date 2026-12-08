package opencode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func newOpenCodeAgentForRPC(t *testing.T) (*familyTestAgent, func() []agenttest.RecordedRequest) {
	return acptest.NewAgentForRPC(t,
		func() *familyTestAgent {
			a := &familyTestAgent{}
			a.HooksForTest().ModeChannel = acp.ModeChannelPrimaryAgent
			a.HooksForTest().PrimaryAgentHiddenFilter = IsHiddenPrimaryAgent
			return a
		},
		func(a *familyTestAgent) *acp.Base { return &a.Base },
	)
}

func newOpenCodeAgentForRPCWithResponder(t *testing.T, respond func(method string) agenttest.RPCReply) (*familyTestAgent, func() []agenttest.RecordedRequest) {
	return acptest.NewAgentForRPCWithResponder(t,
		func() *familyTestAgent {
			a := &familyTestAgent{}
			a.HooksForTest().ModeChannel = acp.ModeChannelPrimaryAgent
			a.HooksForTest().PrimaryAgentHiddenFilter = IsHiddenPrimaryAgent
			return a
		},
		func(a *familyTestAgent) *acp.Base { return &a.Base },
		respond,
	)
}

func newOpenCodeAgentForRPCWithRequestResponder(t *testing.T, respond func(req agenttest.RecordedRequest) agenttest.RPCReply) (*familyTestAgent, func() []agenttest.RecordedRequest) {
	return acptest.NewAgentForRPCWithRequestResponder(t,
		func() *familyTestAgent {
			a := &familyTestAgent{}
			a.HooksForTest().ModeChannel = acp.ModeChannelPrimaryAgent
			a.HooksForTest().PrimaryAgentHiddenFilter = IsHiddenPrimaryAgent
			return a
		},
		func(a *familyTestAgent) *acp.Base { return &a.Base },
		respond,
	)
}

func TestBuildSessionRequest_NewSession(t *testing.T) {
	t.Parallel()

	method, params := acp.BuildSessionRequestForTest("", "/workspace", acp.MethodSessionNew, acp.MethodSessionResume)
	assert.Equal(t, acp.MethodSessionNew, method)

	var parsed map[string]interface{}
	require.NoError(t, json.Unmarshal(params, &parsed))
	assert.Equal(t, "/workspace", parsed["cwd"])
	assert.NotContains(t, parsed, "sessionId")
}

func TestBuildSessionRequest_ResumeSession(t *testing.T) {
	t.Parallel()

	method, params := acp.BuildSessionRequestForTest("session-123", "/workspace", acp.MethodSessionNew, acp.MethodSessionResume)
	assert.Equal(t, acp.MethodSessionResume, method)

	var parsed map[string]interface{}
	require.NoError(t, json.Unmarshal(params, &parsed))
	assert.Equal(t, "/workspace", parsed["cwd"])
	assert.Equal(t, "session-123", parsed["sessionId"])
}

func TestOpenCodeConfigurePrimaryAgentsUsesSessionCurrentMode(t *testing.T) {
	t.Parallel()

	agent := &familyTestAgent{}
	agent.HooksForTest().PrimaryAgentHiddenFilter = IsHiddenPrimaryAgent
	err := agent.ConfigurePrimaryAgentsForTest([]acp.ModeInfo{
		{ID: PrimaryAgentBuild, Name: PrimaryAgentBuild},
		{ID: PrimaryAgentPlan, Name: PrimaryAgentPlan},
		{ID: HiddenCompaction, Name: HiddenCompaction},
	}, PrimaryAgentPlan, "", fallbackOpenCodePrimaryAgents(), PrimaryAgentBuild)
	require.NoError(t, err)

	require.Equal(t, PrimaryAgentPlan, agent.CurrentPrimaryAgentForTest())
	require.Len(t, agent.AvailablePrimaryAgentsForTest(), 2)
}

func TestOpenCodeConfigurePrimaryAgentsRestoresSavedPrimaryAgent(t *testing.T) {
	t.Parallel()

	agent, requests := newOpenCodeAgentForRPC(t)
	err := agent.ConfigurePrimaryAgentsForTest([]acp.ModeInfo{
		{ID: PrimaryAgentBuild, Name: PrimaryAgentBuild},
		{ID: PrimaryAgentPlan, Name: PrimaryAgentPlan},
	}, PrimaryAgentBuild, PrimaryAgentPlan, fallbackOpenCodePrimaryAgents(), PrimaryAgentBuild)
	require.NoError(t, err)

	require.Equal(t, PrimaryAgentPlan, agent.CurrentPrimaryAgentForTest())
	recorded := requests()
	require.Len(t, recorded, 1)
	require.Equal(t, acp.MethodSessionSetMode, recorded[0].Method)
	require.Equal(t, PrimaryAgentPlan, recorded[0].Params["modeId"])
}

func TestOpenCodeConfigurePrimaryAgentsIgnoresUnknownSavedPrimaryAgent(t *testing.T) {
	t.Parallel()

	agent, requests := newOpenCodeAgentForRPC(t)
	err := agent.ConfigurePrimaryAgentsForTest([]acp.ModeInfo{
		{ID: PrimaryAgentBuild, Name: PrimaryAgentBuild},
		{ID: PrimaryAgentPlan, Name: PrimaryAgentPlan},
	}, PrimaryAgentBuild, "unknown", fallbackOpenCodePrimaryAgents(), PrimaryAgentBuild)
	require.NoError(t, err)

	require.Equal(t, PrimaryAgentBuild, agent.CurrentPrimaryAgentForTest())
	require.Empty(t, requests())
}

func TestOpenCodeUpdateSettingsSendsSessionSetMode(t *testing.T) {
	t.Parallel()

	a, requests := newOpenCodeAgentForRPC(t)
	a.SetAvailablePrimaryAgentsForTest([]*leapmuxv1.AvailableOption{
		{Id: PrimaryAgentBuild, Name: PrimaryAgentBuild},
		{Id: PrimaryAgentPlan, Name: PrimaryAgentPlan},
	})
	a.SetCurrentPrimaryAgentForTest(PrimaryAgentBuild)

	updated := a.UpdateSettings(map[string]string{agent.OptionIDPrimaryAgent: PrimaryAgentPlan})
	require.True(t, updated.AppliedLive)
	require.Equal(t, PrimaryAgentPlan, a.CurrentPrimaryAgentForTest())
	recorded := requests()
	require.Len(t, recorded, 1)
	require.Equal(t, acp.MethodSessionSetMode, recorded[0].Method)
}

func TestOpenCodeClearContextReappliesModelAndPrimaryAgent(t *testing.T) {
	t.Parallel()

	a, requests := newOpenCodeAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if method == acp.MethodSessionNew {
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-2"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetModelForTest("openai/gpt-5")
	a.SetCurrentPrimaryAgentForTest(PrimaryAgentPlan)
	a.SetAvailablePrimaryAgentsForTest([]*leapmuxv1.AvailableOption{
		{Id: PrimaryAgentBuild, Name: "Build"},
		{Id: PrimaryAgentPlan, Name: "Plan"},
	})
	a.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))
	a.SetReapplySettingsForTest(a.ReapplyModelAndSecondaryForTest)

	sessionID, clearErr := a.ClearContext()
	require.NoError(t, clearErr)
	assert.Equal(t, "session-2", sessionID)
	assert.Equal(t, "session-2", a.SessionIDForTest())

	recorded := requests()
	require.Len(t, recorded, 3)
	assert.Equal(t, acp.MethodSessionNew, recorded[0].Method)
	assert.Equal(t, acp.MethodSessionSetConfigOption, recorded[1].Method)
	assert.Equal(t, acp.ConfigOptionIDModel, recorded[1].Params["configId"])
	assert.Equal(t, "openai/gpt-5", recorded[1].Params["value"])
	assert.Equal(t, acp.MethodSessionSetMode, recorded[2].Method)
	assert.Equal(t, PrimaryAgentPlan, recorded[2].Params["modeId"])
}

func TestOpenCodeCurrentSettingsExposesPrimaryAgent(t *testing.T) {
	t.Parallel()

	a := &familyTestAgent{}
	a.HooksForTest().ModeChannel = acp.ModeChannelPrimaryAgent
	a.SetModelForTest("openai/gpt-5")
	a.SetAvailableModelsForTest([]*agent.ModelInfo{{Id: "openai/gpt-5", DisplayName: "GPT-5"}})
	a.SetCurrentPrimaryAgentForTest(PrimaryAgentPlan)
	groups := a.OptionGroups()
	require.Equal(t, "openai/gpt-5", optionids.CurrentValue(groups, agent.OptionIDModel))
	require.Equal(t, PrimaryAgentPlan, optionids.CurrentValue(groups, agent.OptionIDPrimaryAgent))
}

func TestOpenCodeAvailablePrimaryAgentGroupFallsBack(t *testing.T) {
	t.Parallel()

	// configure sets the channel and acp.Start seeds the static fallback list from the provider's
	// registration; OptionGroups serves that fallback before the session reports a primary-agent
	// catalog. This test wires the Base directly, so it sets secondaryFallback itself.
	ag := &familyTestAgent{}
	ag.HooksForTest().ModeChannel = acp.ModeChannelPrimaryAgent
	ag.SetSecondaryFallbackForTest(fallbackOpenCodePrimaryAgents())
	groups := ag.OptionGroups()
	require.Len(t, groups, 1)
	require.Equal(t, agent.OptionIDPrimaryAgent, groups[0].GetId())
	require.Len(t, groups[0].Options, 2)
	require.Equal(t, PrimaryAgentBuild, groups[0].Options[0].Id)
	require.Equal(t, PrimaryAgentBuild, groups[0].GetDefaultValue())
}

// effortAxisResponse builds a session/set_config_option response whose configOptions carry
// a reasoning-effort (thought_level) axis at the given current value, offering low/medium/high.
func effortAxisResponse(current string) json.RawMessage {
	return json.RawMessage(`{"configOptions":[{"id":"effort","category":"thought_level","name":"Effort","currentValue":"` + current +
		`","options":[{"value":"none","name":"None"},{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]}]}`)
}

func openCodeEffortWrites(requests []agenttest.RecordedRequest) []agenttest.RecordedRequest {
	var out []agenttest.RecordedRequest
	for _, r := range requests {
		if r.Method == acp.MethodSessionSetConfigOption && r.Params["configId"] == agent.OptionIDEffort {
			out = append(out, r)
		}
	}
	return out
}

// TestOpenCodeModelSwitchLeavesANoneEffort verifies that a model switch which surfaces an effort
// axis at "none" writes no level: nobody chose one, so the daemon's level stays, and the group
// reports it as observed. The axis is the effort by its thought_level category, by its well-known
// id "effort" alone, and also when it offers no level above none.
func TestOpenCodeModelSwitchLeavesANoneEffort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		reply func(current string) json.RawMessage
	}{
		{name: "a thought_level axis", reply: effortAxisResponse},
		{name: "an axis known by its id alone", reply: func(current string) json.RawMessage {
			return json.RawMessage(`{"configOptions":[{"id":"effort","name":"Effort","currentValue":"` + current +
				`","options":[{"value":"none","name":"None"},{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]}]}`)
		}},
		{name: "an axis that offers only none and off", reply: func(current string) json.RawMessage {
			return json.RawMessage(`{"configOptions":[{"id":"effort","category":"thought_level","name":"Effort","currentValue":"` + current +
				`","options":[{"value":"none","name":"None"},{"value":"off","name":"Off"}]}]}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ag, requests := newOpenCodeAgentForRPCWithRequestResponder(t, func(req agenttest.RecordedRequest) agenttest.RPCReply {
				if req.Method == acp.MethodSessionSetConfigOption && req.Params["configId"] == acp.ConfigOptionIDModel {
					return agenttest.RPCReply{Result: tc.reply("none")}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			ag.SetModelForTest("anthropic/claude-sonnet-4")
			ag.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))

			// The prior model surfaced no effort axis.
			require.Nil(t, optionids.GroupByID(ag.OptionGroups(), agent.OptionIDEffort))

			require.True(t, ag.UpdateSettings(map[string]string{agent.OptionIDModel: "openai/gpt-5.5"}).AppliedLive)

			assert.Empty(t, openCodeEffortWrites(requests()), "the model switch states no effort")
			assertObservedOpenCodeEffort(t, ag, "none")
		})
	}
}

// assertObservedOpenCodeEffort requires an effort that nobody chose: the group reports level as
// its observed value, and the settings carry no current effort.
func assertObservedOpenCodeEffort(t *testing.T, ag interface {
	OptionGroups() []*leapmuxv1.AvailableOptionGroup
}, level string,
) {
	t.Helper()
	groups := ag.OptionGroups()
	assert.NotContains(t, agent.CurrentOptions(groups), agent.OptionIDEffort, "nobody chose the effort")
	group := optionids.GroupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, group)
	assert.Equal(t, level, group.GetObservedValue())
}

// TestOpenCodeModelSwitchKeepsReportedEffort verifies that a model switch leaves the level that
// the daemon reports for the new model: no effort write follows, and the group reports the level
// as observed.
func TestOpenCodeModelSwitchKeepsReportedEffort(t *testing.T) {
	t.Parallel()

	ag, requests := newOpenCodeAgentForRPCWithRequestResponder(t, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == acp.MethodSessionSetConfigOption && req.Params["configId"] == acp.ConfigOptionIDModel {
			return agenttest.RPCReply{Result: effortAxisResponse("low")}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	ag.SetModelForTest("anthropic/claude-sonnet-4")
	ag.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))

	require.True(t, ag.UpdateSettings(map[string]string{agent.OptionIDModel: "openai/gpt-5.5"}).AppliedLive)

	assert.Empty(t, openCodeEffortWrites(requests()), "the daemon's level stays, so no effort write follows")
	assertObservedOpenCodeEffort(t, ag, "low")
}

// TestOpenCodeExplicitNoneEffortIsHonored verifies that a user who DELIBERATELY selects "none"
// (an explicit effort edit, which routes through setConfigOption) gets exactly that write, and
// "none" stays the choice.
func TestOpenCodeExplicitNoneEffortIsHonored(t *testing.T) {
	t.Parallel()

	ag, requests := newOpenCodeAgentForRPCWithRequestResponder(t, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == acp.MethodSessionSetConfigOption && req.Params["configId"] == agent.OptionIDEffort {
			value, _ := req.Params["value"].(string)
			return agenttest.RPCReply{Result: effortAxisResponse(value)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	ag.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))
	// Seed a surfaced effort axis at "high", as a model switch would.
	ag.Mu.Lock()
	ag.ApplyOptionGroupsLockedForTest([]acp.ConfigOption{{
		ID: agent.OptionIDEffort, Category: "thought_level", Name: "Effort", CurrentValue: "high",
		Options: []acp.ConfigOptionValue{{Value: "none"}, {Value: "low"}, {Value: "medium"}, {Value: "high"}},
	}})
	ag.Mu.Unlock()

	require.True(t, ag.UpdateSettings(map[string]string{agent.OptionIDEffort: "none"}).AppliedLive)

	assert.Equal(t, "none", agent.CurrentOptions(ag.OptionGroups())[agent.OptionIDEffort],
		"a deliberate effort selection must be honored")
	require.Len(t, openCodeEffortWrites(requests()), 1, "exactly the explicit write")
	assert.Equal(t, "none", openCodeEffortWrites(requests())[0].Params["value"])
}

// familyTestAgent exercises the ACP family implementation that Kilo uses.
type familyTestAgent struct{ FamilyBase }
