package cline

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// updates returns the `updates` of every session.update_connection.
func updates(t *testing.T, hub *fakeHub) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, command := range hub.commandsNamed(commandUpdateConnection) {
		var u map[string]any
		require.True(t, command.field("updates", &u), "the fields travel inside `updates`")
		out = append(out, u)
	}
	return out
}

func TestOptionGroupsStateEveryAxis(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	current := agent.CurrentOptions(r.agent.OptionGroups())
	assert.Equal(t, testModel, current[agent.OptionIDModel])
	assert.NotContains(t, current, agent.OptionIDEffort, "a new agent states no effort, and Cline reports none")
	assert.Equal(t, contracts.ClinePermissionModeAct, current[agent.OptionIDPermissionMode])
	assert.Equal(t, "true", current["agentTeams"])
	snapshot := r.agent.SettingsSnapshot()
	assert.True(t, snapshot.AppliedLive)
	assert.Equal(t, current, map[string]string(snapshot.SurfacedOptions))
}

func TestTheConfiguredModelLeadsTheCatalog(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.selection = providerSelection{Provider: "openrouter", Model: "vendor/private-model"}
	})
	models := r.agent.sessionModels()
	require.Len(t, models, 1, "a provider the table lacks offers the configured model alone")
	assert.Equal(t, "vendor/private-model", models[0].Id)
	assert.True(t, models[0].IsDefault)
	assert.Equal(t, "vendor/private-model", agent.CurrentOptions(r.agent.OptionGroups())[agent.OptionIDModel])
}

func TestLaunchSettingsFallBack(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDModel, "not-a-model", agent.OptionIDEffort, "not-an-effort", agent.OptionIDPermissionMode, "yolo")
	})
	settings := r.agent.settings
	assert.Equal(t, testModel, settings.model, "an unknown model runs the configured one")
	assert.Empty(t, settings.effort, "an unknown effort leaves the level to the Cline settings")
	assert.Equal(t, contracts.ClinePermissionModeAct, settings.permissionMode)

	r = newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDModel, agent.DefaultModelSentinel)
	})
	assert.Equal(t, testModel, r.agent.settings.model, "the account default runs the configured model")

	r = newRig(t, func(c *rigConfig) { c.selection = providerSelection{Provider: "anthropic"} })
	assert.Equal(t, "claude-opus-5-5", r.agent.settings.model, "no configured model runs the provider's first")
}

func TestTheSessionStartsWithTheLaunchSettings(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDModel, "gpt-5.5", agent.OptionIDEffort, "high", agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan)
	})
	create := r.hub.commandsNamed(commandSessionCreate)[0]
	var config map[string]any
	require.True(t, create.field("sessionConfig", &config))
	assert.Equal(t, map[string]any{
		"providerId":      testProvider,
		"modelId":         "gpt-5.5",
		"compaction":      map[string]any{"enabled": true, "strategy": "basic"},
		"thinking":        true,
		"reasoningEffort": "high",
	}, config)
	var runtime map[string]any
	require.True(t, create.field("runtimeOptions", &runtime))
	assert.Equal(t, sessionModePlan, runtime["mode"])
	assert.NotContains(t, runtime, "reasoningEffort")
	assert.NotContains(t, runtime, "thinking")
	assert.Equal(t, true, runtime["enableSpawn"])
	assert.Equal(t, true, runtime["enableTeams"])
	contributions := runtime["clientContributions"].([]any)
	require.Len(t, contributions, 2, "Plan adds the plan tool beside the question executor")
	assert.Equal(t, contracts.ClineToolSwitchToActMode, contributions[1].(map[string]any)["name"])
	var policies map[string]any
	require.True(t, create.field("toolPolicies", &policies))
	assert.Equal(t, map[string]any{"*": map[string]any{"autoApprove": false}}, policies, "every tool asks the worker")
}

func TestAModelChangeAppliesAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	result := r.agent.UpdateSettings(options(agent.OptionIDModel, "gpt-5.5"))
	assert.Equal(t, []map[string]any{{"modelId": "gpt-5.5"}}, updates(t, r.hub))
	settlement := result.Settlements[agent.OptionIDModel]
	assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	assert.Equal(t, "gpt-5.5", *settlement.Value)
	assert.Equal(t, "gpt-5.5", r.sink.LastSettingsRefresh().Model)
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "no rebuild")
}

func TestAnEffortChangeAppliesAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.UpdateSettings(options(agent.OptionIDEffort, "high"))
	r.agent.UpdateSettings(options(agent.OptionIDEffort, "low"))
	assert.Equal(t, []map[string]any{
		{"reasoningEffort": "high", "thinking": true},
		{"reasoningEffort": "low", "thinking": true},
	}, updates(t, r.hub))
}

// A new agent states no effort, so the level of the user's Cline settings runs. Cline's hub
// reports no level, so the agent reports no effort, and never Auto.
func TestANewAgentStatesNoEffort(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var config map[string]any
	require.True(t, r.hub.commandsNamed(commandSessionCreate)[0].field("sessionConfig", &config))
	assert.NotContains(t, config, "reasoningEffort")
	assert.NotContains(t, config, "thinking")
	assert.Empty(t, updates(t, r.hub), "nothing clears the configured level")
	assert.NotContains(t, r.agent.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort)
}

// An effort that nobody chose stays unset through a mode rebuild, a model switch and a
// context clear. Cline's hub reports no effective level, so the agent has no observed level
// either, and no settings report carries an effort.
func TestAnUnsetEffortHasNoCurrentAndNoObservedValue(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requireUnset := func(step string) {
		t.Helper()
		group := optionids.GroupByID(r.agent.OptionGroups(), agent.OptionIDEffort)
		require.NotNil(t, group, step)
		assert.Empty(t, group.GetCurrentValue(), step)
		assert.Empty(t, group.GetObservedValue(), step)
		assert.NotContains(t, r.agent.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort, step)
		r.agent.Mu.Lock()
		effort := r.agent.settings.effort
		r.agent.Mu.Unlock()
		assert.Empty(t, effort, step)
	}
	requireUnset("a new agent")
	r.hub.store(r.sessionID(), []any{})
	r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan))
	require.Len(t, r.hub.commandsNamed(commandSessionCreate), 2, "the mode rebuilds the session")
	requireUnset("a mode rebuild")
	r.agent.UpdateSettings(options(agent.OptionIDModel, "gpt-5.5"))
	requireUnset("a model switch")
	assert.Empty(t, r.sink.LastSettingsRefresh().Effort, "no settings refresh stores an effort")
	sessionID, err := r.agent.ClearContext()
	require.NoError(t, err)
	t.Cleanup(func() { releaseSession(sessionID, r.agent.AgentID()) })
	requireUnset("a context clear")
	for _, create := range r.hub.commandsNamed(commandSessionCreate) {
		var config map[string]any
		require.True(t, create.field("sessionConfig", &config))
		assert.NotContains(t, config, "reasoningEffort", "no create states an effort")
	}
	for _, u := range updates(t, r.hub) {
		assert.NotContains(t, u, "reasoningEffort", "no update states an effort")
	}
}

// Auto runs the model's default reasoning. A null effort clears the level of the user's
// Cline settings, live, in the session that runs.
func TestAutoEffortAppliesLive(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, "high") })
	result := r.agent.UpdateSettings(options(agent.OptionIDEffort, agent.EffortAuto))
	settlement := result.Settlements[agent.OptionIDEffort]
	require.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	assert.Equal(t, agent.EffortAuto, *settlement.Value)
	assert.Equal(t, []map[string]any{{"thinking": true, "reasoningEffort": nil}}, updates(t, r.hub))
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "no rebuild")
	assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 1)
	assert.Equal(t, agent.EffortAuto, r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
}

// lastNullUpdate returns the session of the last session.update_connection, and whether
// that update cleared the effort and nothing else.
func lastNullUpdate(t *testing.T, hub *fakeHub) (string, bool) {
	t.Helper()
	commands := hub.commandsNamed(commandUpdateConnection)
	if len(commands) == 0 {
		return "", false
	}
	last := commands[len(commands)-1]
	var u map[string]any
	require.True(t, last.field("updates", &u))
	value, present := u["reasoningEffort"]
	return last.str("sessionId"), len(u) == 1 && present && value == nil
}

// session.create cannot carry the null that clears the configured level: Cline reads
// `reasoningEffort ?? <configured level>` when it builds a session. So a session that opens
// on Auto receives the null right after the create, new or resumed.
func TestAStartupOnAutoClearsTheConfiguredEffort(t *testing.T) {
	t.Parallel()
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume=%v", resume), func(t *testing.T) {
			t.Parallel()
			r := newRig(t, func(c *rigConfig) {
				c.opts.Options = options(agent.OptionIDEffort, agent.EffortAuto)
				c.noSession = true
			})
			resumeID := ""
			if resume {
				resumeID = "stored-auto-" + strconv.FormatInt(fakeSessionSeq.Add(1), 10)
				r.hub.store(resumeID, []any{})
			}
			sessionID, err := r.agent.openSession(context.Background(), r.agent.settings, resumeID)
			require.NoError(t, err)
			t.Cleanup(func() { releaseSession(sessionID, r.agent.AgentID()) })
			var config map[string]any
			require.True(t, r.hub.commandsNamed(commandSessionCreate)[0].field("sessionConfig", &config))
			assert.Equal(t, true, config["thinking"])
			assert.NotContains(t, config, "reasoningEffort", "session.create cannot carry the null")
			target, cleared := lastNullUpdate(t, r.hub)
			assert.True(t, cleared, "the null follows the create")
			assert.Equal(t, sessionID, target)
			assert.Equal(t, agent.EffortAuto, r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
		})
	}
}

// A rebuild creates the session again, so it states the null again.
func TestARebuildOnAutoClearsTheConfiguredEffortAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, agent.EffortAuto) })
	r.hub.store(r.sessionID(), []any{})
	result := r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan))
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
	require.Len(t, r.hub.commandsNamed(commandSessionCreate), 2)
	assert.Len(t, r.hub.commandsNamed(commandUpdateConnection), 2, "the startup and the rebuild each state the null")
	target, cleared := lastNullUpdate(t, r.hub)
	assert.True(t, cleared)
	assert.Equal(t, r.sessionID(), target)
	assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
}

// A context clear creates a new session, so it states the null on that session.
func TestAContextClearOnAutoClearsTheConfiguredEffort(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, agent.EffortAuto) })
	sessionID, err := r.agent.ClearContext()
	require.NoError(t, err)
	t.Cleanup(func() { releaseSession(sessionID, r.agent.AgentID()) })
	target, cleared := lastNullUpdate(t, r.hub)
	assert.True(t, cleared)
	assert.Equal(t, sessionID, target)
	assert.Equal(t, agent.EffortAuto, r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
}

// Cline merges each field of an update alone, so a model switch keeps the cleared level,
// and Auto follows the new model with no second field.
func TestAModelSwitchKeepsAuto(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, agent.EffortAuto) })
	before := len(r.hub.commandsNamed(commandUpdateConnection))
	result := r.agent.UpdateSettings(options(agent.OptionIDModel, "gpt-5.5", agent.OptionIDEffort, agent.EffortAuto))
	assert.Equal(t, []map[string]any{{"modelId": "gpt-5.5"}}, updates(t, r.hub)[before:])
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach))
	for key, want := range map[string]string{agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: agent.EffortAuto} {
		settlement := result.Settlements[key]
		assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, want, *settlement.Value, key)
	}
}

// A level after Auto states that level.
func TestALevelAfterAutoIsStated(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, agent.EffortAuto) })
	before := len(r.hub.commandsNamed(commandUpdateConnection))
	result := r.agent.UpdateSettings(options(agent.OptionIDEffort, "high"))
	assert.Equal(t, []map[string]any{{"thinking": true, "reasoningEffort": "high"}}, updates(t, r.hub)[before:])
	assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
}

// A refused Auto leaves the settlement unresolved, and the agent reports the level that the
// session still runs.
func TestARefusedAutoStaysUnresolved(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) { c.opts.Options = options(agent.OptionIDEffort, "high") })
	r.hub.handle(commandUpdateConnection, func(fakeCommand) fakeReply {
		return fakeReply{Code: "invalid_config", Message: "The update was refused."}
	})
	result := r.agent.UpdateSettings(options(agent.OptionIDEffort, agent.EffortAuto))
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
}

func TestAModeChangeRebuildsTheSessionWithItsConversation(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	sessionID := r.sessionID()
	r.hub.store(sessionID, []any{map[string]any{"role": "user", "content": "Hi."}})
	r.hub.storeCompaction(sessionID, map[string]any{"summary": "before"})
	result := r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan))
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)

	creates := r.hub.commandsNamed(commandSessionCreate)
	require.Len(t, creates, 2)
	rebuilt := creates[1]
	var config map[string]any
	require.True(t, rebuilt.field("sessionConfig", &config))
	assert.Equal(t, sessionID, config["sessionId"], "the session keeps its id")
	var messages []any
	require.True(t, rebuilt.field("initialMessages", &messages))
	assert.Len(t, messages, 1)
	var compaction map[string]any
	require.True(t, rebuilt.field("initialCompactionState", &compaction))
	assert.Equal(t, "before", compaction["summary"])
	var runtime map[string]any
	require.True(t, rebuilt.field("runtimeOptions", &runtime))
	assert.Equal(t, sessionModePlan, runtime["mode"])
	assert.Equal(t, sessionID, r.sessionID())
}

// configExtensionsOf reads runtimeOptions.configExtensions of one
// session.create, and reports whether the command states the field.
func configExtensionsOf(t *testing.T, create fakeCommand) ([]string, bool) {
	t.Helper()
	var runtime map[string]json.RawMessage
	require.True(t, create.field("runtimeOptions", &runtime))
	raw, present := runtime["configExtensions"]
	if !present {
		return nil, false
	}
	var extensions []string
	require.NoError(t, json.Unmarshal(raw, &extensions))
	return extensions, true
}

// In Plan and Act the session loads no code of the workspace or of the user:
// Cline runs hooks and plugins with no approval, so a mode that asks before a
// command must not load them. Auto-approve keeps Cline's own default.
func TestEachModeStatesTheExtensionsItLoads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode       string
		extensions []string
	}{
		{contracts.ClinePermissionModePlan, []string{"rules", "skills", "workflows"}},
		{contracts.ClinePermissionModeAct, []string{"rules", "skills", "workflows"}},
		{contracts.ClinePermissionModeAutoApprove, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, func(c *rigConfig) {
				c.opts.Options = options(agent.OptionIDPermissionMode, tc.mode)
			})
			extensions, present := configExtensionsOf(t, r.hub.commandsNamed(commandSessionCreate)[0])
			assert.Equal(t, tc.extensions != nil, present, "only a mode that asks narrows the extensions")
			assert.Equal(t, tc.extensions, extensions)
			assert.NotContains(t, extensions, "plugins")
			assert.NotContains(t, extensions, "hooks")
		})
	}
}

// Act and Auto-approve load different extensions, and Cline fixes them at
// session.create, so a move between them builds the session again.
func TestAMoveBetweenActAndAutoApproveRebuildsWithTheOtherExtensions(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	sessionID := r.sessionID()
	r.hub.store(sessionID, []any{map[string]any{"role": "user", "content": "Hi."}})
	result := r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAutoApprove))
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
	require.Len(t, r.hub.commandsNamed(commandSessionDetach), 1)
	creates := r.hub.commandsNamed(commandSessionCreate)
	require.Len(t, creates, 2)
	_, present := configExtensionsOf(t, creates[1])
	assert.False(t, present, "Auto-approve takes Cline's default extensions")
	assert.Equal(t, contracts.ClinePermissionModeAutoApprove, r.agent.settings.permissionMode)

	r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAct))
	creates = r.hub.commandsNamed(commandSessionCreate)
	require.Len(t, creates, 3)
	extensions, present := configExtensionsOf(t, creates[2])
	assert.True(t, present)
	assert.Equal(t, []string{"rules", "skills", "workflows"}, extensions, "the return to Act drops the hooks and the plugins again")
	assert.Equal(t, sessionID, r.sessionID())
}

// The mode descriptions state what each mode runs without asking, and that the
// modes that ask run no hook or plugin.
func TestTheModeDescriptionsStateWhatRunsWithoutAsking(t *testing.T) {
	t.Parallel()
	describe := func(mode string) string {
		for _, def := range permissionModes {
			if def.Id == mode {
				return def.Description
			}
		}
		t.Fatalf("no mode %s", mode)
		return ""
	}
	for _, mode := range []string{contracts.ClinePermissionModePlan, contracts.ClinePermissionModeAct} {
		description := describe(mode)
		assert.Contains(t, description, "web fetch", "%s asks before a web fetch", mode)
		assert.Contains(t, description, "hooks and plugins do not run", mode)
	}
	assert.Contains(t, describe(contracts.ClinePermissionModeAutoApprove), "hooks and plugins")
}

func TestAModeChangeDuringATurnWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requestID := r.startTurn(t, "Hello.")
	r.hub.store(r.sessionID(), []any{})
	result := r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan, agent.OptionIDModel, "gpt-5.5"))
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State, "the mode waits for the turn")
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State, "the model applies at once")
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "no rebuild inside a turn")
	refresh := r.sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.5", refresh.Model)
	assert.Empty(t, refresh.PermissionMode, "the waiting mode keeps the value the user asked for")

	r.emit(contracts.ClineEventRunCompleted, map[string]any{"reason": "completed"})
	r.hub.reply(requestID, fakeReply{})
	waitFor(t, func() bool { return len(r.hub.commandsNamed(commandSessionCreate)) == 2 }, "the turn's end rebuilds the session")
	waitFor(t, func() bool { return !r.turnActive() }, "the rebuild releases the input queue")
	assert.Equal(t, contracts.ClinePermissionModePlan, r.agent.settings.permissionMode)
	assert.Contains(t, r.sink.PermissionModes(), contracts.ClinePermissionModePlan, "the applied mode is reported")
}

func TestAnInvalidValueChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	result := r.agent.UpdateSettings(options(agent.OptionIDModel, "not-a-model", agent.OptionIDPermissionMode, "yolo"))
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State)
	assert.Empty(t, r.hub.commandsNamed(commandUpdateConnection))
	assert.Equal(t, testModel, r.agent.settings.model)
	assert.Equal(t, testModel, r.sink.LastSettingsRefresh().Model, "the stored value is corrected to the one that runs")
}

// The Worker clears a held level that the new model does not offer, so the update states
// the model with no effort. The session then stops stating the level: an update can only
// state or clear a field, so the session is built again, which reloads the level of the
// user's Cline settings. Cline reports no level, so the agent reports no effort.
func TestAnEffortTheNewModelLacksIsCleared(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, provider, configured, held, model string
	}{
		{name: "a model without levels", provider: "anthropic", configured: "claude-opus-5", held: "xhigh", model: "claude-haiku-4-5"},
		{name: "a model whose levels lack the held one", provider: "openai-native", configured: "gpt-5.6", held: "max", model: "gpt-5.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, func(c *rigConfig) {
				c.selection = providerSelection{Provider: tc.provider, Model: tc.configured}
				c.opts.Options = options(agent.OptionIDEffort, tc.held)
			})
			r.hub.store(r.sessionID(), []any{})
			result := r.agent.UpdateSettings(options(agent.OptionIDModel, tc.model))
			assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
			assert.Empty(t, r.agent.settings.effort)
			assert.Equal(t, tc.model, r.agent.settings.model)
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			creates := r.hub.commandsNamed(commandSessionCreate)
			require.Len(t, creates, 2, "the session is built again with the configured level")
			var config map[string]any
			require.True(t, creates[1].field("sessionConfig", &config))
			assert.Equal(t, tc.model, config["modelId"])
			assert.NotContains(t, config, "reasoningEffort")
			assert.NotContains(t, config, "thinking")
		})
	}
}

// A model switch that keeps the effort sends the model alone. The worker sends the model and the
// kept effort together, because the new model offers the effort. Cline's runtime merges
// session.update_connection field by field, so the reasoning that the session holds stays on the
// new model, and the switch needs neither a second field nor a rebuild.
func TestAModelSwitchThatKeepsTheEffortSendsTheModelAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.selection = providerSelection{Provider: "anthropic", Model: "claude-opus-5"}
		c.opts.Options = options(agent.OptionIDEffort, "high")
	})
	result := r.agent.UpdateSettings(options(agent.OptionIDModel, "claude-sonnet-5", agent.OptionIDEffort, "high"))
	assert.Equal(t, []map[string]any{{"modelId": "claude-sonnet-5"}}, updates(t, r.hub))
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "keeping the effort needs no rebuild")
	assert.Equal(t, "claude-sonnet-5", r.agent.settings.model)
	assert.Equal(t, "high", r.agent.settings.effort)
	for key, want := range map[string]string{agent.OptionIDModel: "claude-sonnet-5", agent.OptionIDEffort: "high"} {
		settlement := result.Settlements[key]
		assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, want, *settlement.Value, key)
	}
}

func TestNeedsRebuild(t *testing.T) {
	t.Parallel()
	act := clineSettings{model: "m", effort: agent.EffortAuto, permissionMode: contracts.ClinePermissionModeAct}
	plan := act
	plan.permissionMode = contracts.ClinePermissionModePlan
	auto := act
	auto.permissionMode = contracts.ClinePermissionModeAutoApprove
	high := act
	high.effort = "high"
	withoutTeams := act
	withoutTeams.agentTeams = agentTeamsOff
	assert.True(t, act.needsRebuild(withoutTeams, act.configExtensions()))
	assert.True(t, withoutTeams.needsRebuild(act, act.configExtensions()))
	assert.True(t, act.needsRebuild(plan, act.configExtensions()))
	assert.True(t, plan.needsRebuild(auto, plan.configExtensions()))
	assert.True(t, act.needsRebuild(auto, act.configExtensions()), "Auto-approve loads other extensions")
	assert.True(t, auto.needsRebuild(act, auto.configExtensions()))
	assert.False(t, act.needsRebuild(high, act.configExtensions()))
	assert.False(t, high.needsRebuild(act, high.configExtensions()), "Auto applies live")
	// Only a build reloads the level of the Cline settings, so a move to no effort rebuilds.
	unset := act
	unset.effort = ""
	assert.True(t, high.needsRebuild(unset, high.configExtensions()))
	assert.True(t, act.needsRebuild(unset, act.configExtensions()))
	assert.False(t, unset.needsRebuild(high, unset.configExtensions()))
	assert.False(t, unset.needsRebuild(act, unset.configExtensions()))

	// A move between Act and Auto-approve during a turn applies the policy at
	// once, and the runtime keeps the extensions of the mode that built it.
	assert.True(t, act.needsRebuild(act, auto.configExtensions()), "the runtime still loads Auto-approve's extensions")
	assert.False(t, act.needsRebuild(auto, auto.configExtensions()), "the runtime already loads Auto-approve's extensions")
}

// A move from Auto-approve to Act during a turn asks before the next call at
// once, and builds the session without hooks and plugins when the turn ends:
// Cline cannot change a running session's extensions.
func TestAMoveToActDuringATurnAsksAtOnceAndDropsTheExtensionsAtItsEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAutoApprove)
	})
	requestID := r.startTurn(t, "Hello.")
	r.hub.store(r.sessionID(), []any{})
	r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAct))
	r.feed(t, contracts.ClineEventApprovalRequested, approval("act-now", "editor"))
	assert.Equal(t, 1, r.sink.PublishedControlCount(), "Act asks before the next call of the running turn")
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "no rebuild inside a turn")

	r.endRun(t, requestID, "completed")
	waitFor(t, func() bool { return len(r.hub.commandsNamed(commandSessionCreate)) == 2 }, "the turn's end builds the session again")
	extensions, present := configExtensionsOf(t, r.hub.commandsNamed(commandSessionCreate)[1])
	assert.True(t, present)
	assert.Equal(t, []string{"rules", "skills", "workflows"}, extensions, "the new runtime loads no hook and no plugin")
	waitFor(t, func() bool { return !r.turnActive() }, "the rebuild releases the input queue")
}

// A rebuild between two turns holds the input queue: a message sent while the
// session is detached and built again waits as for a running turn.
func TestASendDuringARebuildIsRefusedAsBusy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.hub.store(r.sessionID(), []any{})
	detached := make(chan string, 1)
	r.hub.handle(commandSessionDetach, func(c fakeCommand) fakeReply {
		detached <- c.RequestID
		return fakeReply{Hold: true}
	})
	updated := make(chan struct{})
	go func() {
		defer close(updated)
		r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan))
	}()
	detachID := <-detached
	_, err := r.agent.SendInput("Hi.", nil)
	require.ErrorIs(t, err, agent.ErrAgentBusy, "the message waits for the rebuild")
	var busy *agent.AgentBusyError
	require.ErrorAs(t, err, &busy)
	assert.False(t, busy.ActiveTurnSteerable, "no run takes a steer during the rebuild")
	require.ErrorIs(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "Hi."}), agent.ErrAgentBusy)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	assert.Empty(t, r.hub.commandsNamed(commandRunAbort), "the detached session has no run to abort")
	assert.Empty(t, r.hub.commandsNamed(commandSessionSendInput), "nothing reaches the detached runtime")
	r.hub.reply(detachID, fakeReply{})
	<-updated
	assert.False(t, r.turnActive(), "the rebuild releases the input queue")
	require.NoError(t, agenttest.SendInput(r.agent, "Hi.", nil), "the next message runs on the new runtime")
}

// A move from Auto-approve to Act and back during one turn leaves the runtime
// as it was built: the user's last choice needs no new runtime, so the turn's
// end builds none.
func TestAMoveToActAndBackDuringATurnBuildsNoNewRuntime(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAutoApprove)
	})
	requestID := r.startTurn(t, "Hello.")
	r.hub.store(r.sessionID(), []any{})
	r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAct))
	r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAutoApprove))
	r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
	waitFor(t, func() bool { return !r.turnActive() }, "the turn ends")
	assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 1, "the runtime already loads Auto-approve's extensions")
	assert.Empty(t, r.hub.commandsNamed(commandSessionDetach))
	r.agent.Mu.Lock()
	mode, pending := r.agent.settings.permissionMode, r.agent.modeRebuild
	r.agent.Mu.Unlock()
	assert.Equal(t, contracts.ClinePermissionModeAutoApprove, mode)
	assert.Nil(t, pending)
}

// A change during a turn joins the change that waits for the turn's end, so the
// rebuild at the end keeps it: a model picked after the plan's approval runs in
// Act mode.
func TestAChangeDuringATurnJoinsTheChangeThatWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan)
	})
	requestID := r.startTurn(t, "Plan it.")
	r.hub.store(r.sessionID(), []any{})
	r.agent.setPlanExitMode(contracts.ClinePermissionModeAct)
	r.agent.UpdateSettings(options(agent.OptionIDModel, "gpt-5.5"))
	r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
	waitFor(t, func() bool { return len(r.hub.commandsNamed(commandSessionCreate)) == 2 }, "the turn's end builds the session in Act mode")
	create := r.hub.commandsNamed(commandSessionCreate)[1]
	var config struct {
		ModelID string `json:"modelId"`
	}
	require.True(t, create.field("sessionConfig", &config))
	assert.Equal(t, "gpt-5.5", config.ModelID, "the rebuild keeps the model picked during the turn")
	var runtime struct {
		Mode string `json:"mode"`
	}
	require.True(t, create.field("runtimeOptions", &runtime))
	assert.Equal(t, sessionModeAct, runtime.Mode)
}

// A change that Cline refuses does not apply: the settings keep the value that
// runs, the settlement stays unresolved, and the stored value is corrected to
// the one that runs.
func TestAChangeThatClineRefusesKeepsTheValueThatRuns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.hub.handle(commandUpdateConnection, func(fakeCommand) fakeReply {
		return fakeReply{Code: "model_unavailable", Message: "no"}
	})
	result := r.agent.UpdateSettings(options(agent.OptionIDModel, "gpt-5.5", agent.OptionIDEffort, "high"))
	require.Len(t, r.hub.commandsNamed(commandUpdateConnection), 1, "one update carries both axes")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, testModel, r.agent.settings.model)
	assert.Empty(t, r.agent.settings.effort, "the effort that nobody chose stays unset")
	assert.Equal(t, testModel, r.sink.LastSettingsRefresh().Model)
}

// A rebuild between two turns that Cline refuses builds the session again with
// the settings it had, and releases the input queue: the agent keeps a session
// in its old mode.
func TestARefusedRebuildBetweenTurnsKeepsTheOldMode(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	sessionID := r.sessionID()
	r.hub.store(sessionID, []any{})
	creates := 0
	r.hub.handle(commandSessionCreate, func(command fakeCommand) fakeReply {
		creates++
		if creates == 1 {
			return fakeReply{Code: "invalid_config", Message: "no"}
		}
		return fakeReply{Payload: map[string]any{"session": map[string]any{"sessionId": command.SessionID}}}
	})
	result := r.agent.UpdateSettings(options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan))
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State)
	assert.Equal(t, 2, creates, "the old settings build the session again")
	// The rig's first session, the refused rebuild, and the restore.
	all := r.hub.commandsNamed(commandSessionCreate)
	require.Len(t, all, 3)
	var refused, restored map[string]any
	require.True(t, all[1].field("runtimeOptions", &refused))
	assert.Equal(t, sessionModePlan, refused["mode"], "the rebuild asked for the new mode")
	require.True(t, all[2].field("runtimeOptions", &restored))
	assert.Equal(t, sessionModeAct, restored["mode"], "the restore takes the old mode")
	assert.Equal(t, contracts.ClinePermissionModeAct, r.agent.settings.permissionMode)
	assert.Equal(t, sessionID, r.sessionID())
	assert.False(t, r.turnActive(), "the failed rebuild releases the input queue")
	assert.Equal(t, contracts.ClinePermissionModeAct, r.sink.LastSettingsRefresh().PermissionMode, "the stored value is the one that runs")
	require.NoError(t, agenttest.SendInput(r.agent, "Hi.", nil), "the session in its old mode takes the next message")
}

// A request that states nothing changes nothing, and confirms every value.
func TestAnEmptyRequestConfirmsEveryValue(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	result := r.agent.UpdateSettings(options())
	for key, settlement := range result.Settlements {
		assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
	}
	assert.Empty(t, r.hub.commandsNamed(commandUpdateConnection))
	assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 1)
}

// Each step of a rebuild can fail. A failure before the detach leaves the
// runtime as it was; a failure after it restores the runtime with the settings
// that it had; a compaction state that cannot be read leaves the conversation
// alone to carry the session.
func TestRebuildSessionFailsSafely(t *testing.T) {
	t.Parallel()
	plan := clineSettings{model: testModel, effort: agent.EffortAuto, permissionMode: contracts.ClinePermissionModePlan}
	refuse := func(fakeCommand) fakeReply { return fakeReply{Code: "internal_error", Message: "no"} }
	t.Run("the conversation cannot be read", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		err := r.agent.rebuildSession(plan)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read the conversation to rebuild")
		assert.Empty(t, r.hub.commandsNamed(commandSessionDetach), "nothing detaches")
		assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 1)
	})
	t.Run("the detach fails", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.hub.store(r.sessionID(), []any{})
		r.hub.handle(commandSessionDetach, refuse)
		err := r.agent.rebuildSession(plan)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "detach the session to rebuild")
		assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 1, "no second runtime of the session starts")
		assert.Equal(t, contracts.ClinePermissionModeAct, r.agent.settings.permissionMode)
	})
	t.Run("the compaction state cannot be read", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.hub.store(r.sessionID(), []any{map[string]any{"role": "user", "content": "Hi."}})
		r.hub.handle(commandSessionCompactionGet, refuse)
		require.NoError(t, r.agent.rebuildSession(plan))
		creates := r.hub.commandsNamed(commandSessionCreate)
		require.Len(t, creates, 2)
		var messages []any
		assert.True(t, creates[1].field("initialMessages", &messages), "the conversation carries the session")
		var compaction any
		assert.False(t, creates[1].field("initialCompactionState", &compaction))
		assert.Equal(t, contracts.ClinePermissionModePlan, r.agent.settings.permissionMode)
	})
	t.Run("the rebuild and the restore fail", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.hub.store(r.sessionID(), []any{})
		r.hub.handle(commandSessionCreate, refuse)
		err := r.agent.rebuildSession(plan)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rebuild the session")
		assert.Contains(t, err.Error(), "restore it")
		assert.Len(t, r.hub.commandsNamed(commandSessionCreate), 3, "the first session, the rebuild and the restore")
		assert.Equal(t, contracts.ClinePermissionModeAct, r.agent.settings.permissionMode)
	})
	t.Run("the rebuild fails and the restore holds", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, func(c *rigConfig) {
			c.opts.Options = options(agent.OptionIDPermissionMode, contracts.ClinePermissionModeAutoApprove)
		})
		r.hub.store(r.sessionID(), []any{})
		creates := 0
		r.hub.handle(commandSessionCreate, func(command fakeCommand) fakeReply {
			creates++
			if creates == 1 {
				return fakeReply{Code: "invalid_config", Message: "no"}
			}
			return fakeReply{Payload: map[string]any{"session": map[string]any{"sessionId": command.SessionID}}}
		})
		require.Error(t, r.agent.rebuildSession(plan))
		r.agent.Mu.Lock()
		loaded := r.agent.loadedExtensions
		r.agent.Mu.Unlock()
		assert.Nil(t, loaded, "the restored runtime loads the extensions of Auto-approve again")
		_, present := configExtensionsOf(t, r.hub.commandsNamed(commandSessionCreate)[2])
		assert.False(t, present)
	})
}
