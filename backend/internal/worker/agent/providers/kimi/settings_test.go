package kimi

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestKimiReadsStatusFromNativeSubscription(t *testing.T) {
	t.Parallel()
	fake, server := newFakeKap(t)
	sendInitialUsage := make(chan struct{})
	releaseInitialUsage := sync.OnceFunc(func() { close(sendInitialUsage) })
	defer releaseInitialUsage()
	fake.mu.Lock()
	fake.beforeInitialUsage = func() { <-sendInitialUsage }
	fake.mu.Unlock()
	fake.store("session_1", fakeKapSession{Model: "kimi-k2", Thinking: "high", Permission: "auto", PlanMode: true, Busy: true})
	fake.reply("GET "+kimiSessionPath("session_1", "/status"), fakeKapReply{HTTPStatus: 404, Msg: "the status route does not exist"})
	a, err := connectOffline(t, server.URL, fakeKapToken)
	require.NoError(t, err)
	ctx := testutil.DeadlineContext(t)
	status, err := a.readStatus(ctx, "session_1")
	require.NoError(t, err)
	assert.True(t, status.Busy)
	assert.Equal(t, "kimi-k2", status.Model)
	assert.Equal(t, "high", status.ThinkingLevel)
	assert.Equal(t, "auto", status.Permission)
	assert.True(t, status.PlanMode)
	require.False(t, status.HasContextUsage, "agent state can arrive before usage")
	releaseInitialUsage()
	_, err = a.stream.waitSessionStatus(ctx, "session_1", func(value kimiStatus) bool {
		return value.HasContextUsage
	})
	require.NoError(t, err, "the initial usage snapshot must reach the client")

	fake.push(t, map[string]any{
		"type": "usage", "session_id": "session_1", "agent_id": "main",
		"context_tokens": 0, "max_context_tokens": 4096,
	})
	_, err = a.stream.waitSessionStatus(ctx, "session_1", func(value kimiStatus) bool {
		return value.HasContextUsage && value.ContextTokens == 0 && value.MaxContextTokens == 4096
	})
	require.NoError(t, err)
	status, err = a.readStatus(ctx, "session_1")
	require.NoError(t, err)
	assert.Equal(t, kimiStatus{
		HasContextUsage: true,
		Busy:            true, Model: "kimi-k2", ThinkingLevel: "high", Permission: "auto", PlanMode: true,
		ContextTokens: 0, MaxContextTokens: 4096,
	}, status)
	fake.mu.Lock()
	subscriptions := len(fake.subscribes)
	fake.mu.Unlock()
	assert.Equal(t, 1, subscriptions)

	assert.Empty(t, fake.requestsTo("GET "+kimiSessionPath("session_1", "/status")))
}

func TestKimiReportedZeroContextClearsPreviousUsage(t *testing.T) {
	t.Parallel()
	a := newOfflineKimiAgent(t, &agenttest.Sink{})
	a.applyStatus(kimiStatus{ContextTokens: 9, MaxContextTokens: 100})
	a.applyStatus(kimiStatus{HasContextUsage: true})
	assert.EqualValues(t, 0, a.contextUsage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 0, a.contextUsage[contracts.ContextUsageFieldContextWindow])
}

func TestKimiNativeAgentStateUpdatesLiveOptions(t *testing.T) {
	t.Parallel()
	rig := newKimiOutputRig(t)
	rig.agent.catalog = buildKimiCatalog([]kimiModelItem{{Model: "kimi-k2"}, {Model: "kimi-text"}}, "kimi-k2")
	rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","model":"kimi-text","thinking":"off","permission_mode":"auto","plan_mode":true,"swarm_mode":true,"tower_mode":false}`))
	current := agent.CurrentOptions(rig.agent.OptionGroups())
	assert.Equal(t, "kimi-text", current[agent.OptionIDModel])
	assert.Equal(t, contracts.KimiModePlan, current[agent.OptionIDPermissionMode])
	assert.Equal(t, kimiSwarmOn, current[kimiOptionSwarmMode])
	rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","model":"kimi-k2","thinking":"high","permission_mode":"yolo","plan_mode":false,"swarm_mode":false,"tower_mode":false}`))
	current = agent.CurrentOptions(rig.agent.OptionGroups())
	assert.Equal(t, "kimi-k2", current[agent.OptionIDModel])
	assert.Equal(t, contracts.KimiModeYolo, current[agent.OptionIDPermissionMode])
	assert.Equal(t, kimiSwarmOff, current[kimiOptionSwarmMode])
}

func TestKimiNativeUsageUpdatesContextWithoutChangingModes(t *testing.T) {
	t.Parallel()
	rig := newKimiOutputRig(t)
	rig.agent.applyStatus(kimiStatus{PlanMode: true, SwarmMode: true, ContextTokens: 9, MaxContextTokens: 100})
	raw := []byte(`{"type":"usage","session_id":"session_1","agent_id":"main","context_tokens":0,"max_context_tokens":4096}`)
	rig.agent.HandleOutput(raw)
	value, exists := rig.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, exists)
	usage, ok := value.(map[string]any)
	require.True(t, ok)
	assert.EqualValues(t, 0, usage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 4096, usage[contracts.ContextUsageFieldContextWindow])
	current := agent.CurrentOptions(rig.agent.OptionGroups())
	assert.Equal(t, contracts.KimiModePlan, current[agent.OptionIDPermissionMode])
	assert.Equal(t, kimiSwarmOn, current[kimiOptionSwarmMode])
	before := rig.sink.SessionInfoCount()
	rig.agent.HandleOutput(raw)
	assert.Equal(t, before, rig.sink.SessionInfoCount(), "an unchanged native usage snapshot adds no broadcast")
}

// lastProfile returns the agent_config of the newest profile write.
func lastProfile(t *testing.T, rig *kimiTestRig) map[string]any {
	t.Helper()
	posts := rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/profile"))
	require.NotEmpty(t, posts)
	var body struct {
		Config map[string]any `json:"agent_config"`
	}
	require.NoError(t, json.Unmarshal(posts[len(posts)-1].Body, &body))
	return body.Config
}

func profileCount(rig *kimiTestRig) int {
	return len(rig.fake.requestsTo("POST " + kimiSessionPath(rig.sessionID(), "/profile")))
}

// kimiExtraLadderModels are two more models that think. kimi-k3 takes the ladder
// of kimi-k2 but defaults to Medium, where kimi-k2 defaults to High. kimi-k4
// lacks Low and defaults to High.
func kimiExtraLadderModels() []map[string]any {
	return []map[string]any{
		{
			"model": "kimi-k3", "display_name": "Kimi K3", "max_context_size": 262144,
			"capabilities": []string{"thinking"}, "support_efforts": []string{"low", "medium", "high"}, "default_effort": "medium",
		},
		{
			"model": "kimi-k4", "display_name": "Kimi K4", "max_context_size": 262144,
			"capabilities": []string{"thinking"}, "support_efforts": []string{"medium", "high"}, "default_effort": "high",
		},
	}
}

// assertNoStoredEffort fails when the newest settings refresh carries an effort. The
// sink keeps every refresh, but reads back only the newest one.
func assertNoStoredEffort(t *testing.T, sink *agenttest.ControlSink) {
	t.Helper()
	if sink.SettingsRefreshCount() > 0 {
		assert.Empty(t, sink.LastSettingsRefresh().Effort, "no settings refresh stores a level that nobody chose")
	}
}

// observedEffort returns the observed value of the effort group: the level that runs
// while nobody chose one.
func observedEffort(a *Agent) string {
	for _, group := range a.OptionGroups() {
		if group.GetId() == agent.OptionIDEffort {
			return group.GetObservedValue()
		}
	}
	return ""
}

func TestKimiOptionGroups(t *testing.T) {
	t.Parallel()
	rig := newKimiTestRig(t, agent.Options{})
	current := agent.CurrentOptions(rig.agent.OptionGroups())
	assert.Equal(t, "kimi-k2", current[agent.OptionIDModel], "the configured default model runs")
	assert.NotContains(t, current, agent.OptionIDEffort, "nobody chose an effort, so none is reported or stored")
	assert.Equal(t, "medium", observedEffort(rig.agent), "the level that the configuration gives is observed")
	assert.Equal(t, contracts.KimiModeManual, current[agent.OptionIDPermissionMode])
	assert.Equal(t, kimiSwarmOff, current[kimiOptionSwarmMode])

	var modelGroup []string
	for _, group := range rig.agent.OptionGroups() {
		if group.GetId() == agent.OptionIDModel {
			modelGroup = agenttest.OptionIDs(group.GetOptions())
		}
	}
	assert.Equal(t, []string{"kimi-k2", "kimi-text"}, modelGroup)

	snapshot := rig.agent.SettingsSnapshot()
	assert.True(t, snapshot.AppliedLive)
	assert.Equal(t, current, map[string]string(snapshot.SurfacedOptions))
}

func TestKimiStaticOptionGroups(t *testing.T) {
	t.Parallel()

	require.Len(t, kimiStaticOptionGroups, 2)
	permission := kimiStaticOptionGroups[0]
	assert.Equal(t, agent.OptionIDPermissionMode, permission.GetId())
	assert.Equal(t, []string{"manual", "yolo", "auto", "plan"}, agenttest.OptionIDs(permission.GetOptions()))
	assert.Equal(t, contracts.KimiDefaultMode, permission.GetDefaultValue())
	swarm := kimiStaticOptionGroups[1]
	assert.Equal(t, kimiOptionSwarmMode, swarm.GetId())
	assert.Equal(t, []string{"off", "on"}, agenttest.OptionIDs(swarm.GetOptions()))
}

func TestKimiLaunchSettings(t *testing.T) {
	t.Parallel()

	t.Run("a new session gets its whole profile", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(
			agent.OptionIDModel, "kimi-text", agent.OptionIDPermissionMode, contracts.KimiModeYolo, kimiOptionSwarmMode, kimiSwarmOn,
		)})
		config := lastProfile(t, rig)
		assert.Equal(t, map[string]any{"model": "kimi-text", "permission_mode": "yolo", "plan_mode": false, "swarm_mode": true}, config,
			"the server binds no model to a new session by itself; an effort that nobody chose sends no thinking level")
	})

	t.Run("a new session with no effort observes the configured level", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		assert.NotContains(t, lastProfile(t, rig), "thinking", "the configuration decides the level")
		session, ok := rig.fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "medium", session.Thinking, "the bind took the level of the configuration")
		assert.NotContains(t, rig.agent.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort, "the readback stores no level that nobody chose")
		assert.Equal(t, "medium", observedEffort(rig.agent))
		assertNoStoredEffort(t, rig.sink)
	})

	t.Run("a new session on Auto states on", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
		assert.Equal(t, "on", lastProfile(t, rig)["thinking"], "on asks for the model's own default and ignores the configuration")
		session, ok := rig.fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "high", session.Thinking, "the server runs the model's default, not the configured Medium")
		assert.Equal(t, agent.EffortAuto, rig.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort],
			"the readback keeps Auto although the server reports the level that Auto resolved to")
	})

	t.Run("a stated effort and plan mode", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, "high", agent.OptionIDPermissionMode, contracts.KimiModePlan)})
		config := lastProfile(t, rig)
		assert.Equal(t, "high", config["thinking"])
		assert.Equal(t, true, config["plan_mode"])
		assert.Equal(t, contracts.KimiDefaultMode, config["permission_mode"], "plan mode keeps the default permission mode under it")
		assert.Equal(t, contracts.KimiModePlan, agent.CurrentOptions(rig.agent.OptionGroups())[agent.OptionIDPermissionMode])
	})

	t.Run("an unlisted model falls back to the default", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDModel, "gone-model")})
		assert.Equal(t, "kimi-k2", lastProfile(t, rig)["model"])
	})
}

func TestKimiUpdateSettings(t *testing.T) {
	t.Parallel()

	t.Run("switches the model and the effort in one write", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDModel, "kimi-text")})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k2", agent.OptionIDEffort: "low"})
		assert.True(t, result.AppliedLive)
		require.Equal(t, before+1, profileCount(rig))
		assert.Equal(t, map[string]any{"model": "kimi-k2", "thinking": "low"}, lastProfile(t, rig))
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k2", agent.OptionIDEffort: "low"}, result.ConfirmedOptions())
		assert.Equal(t, "kimi-k2", rig.sink.LastSettingsRefresh().Model)
	})

	t.Run("refuses what the catalog does not offer", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{
			agent.OptionIDModel: "gone-model", agent.OptionIDEffort: "ultra", agent.OptionIDPermissionMode: "reckless",
			kimiOptionSwarmMode: "maybe", "primaryAgent": "build",
		})
		assert.Equal(t, before, profileCount(rig), "nothing valid, nothing sent")
		assert.Empty(t, result.ConfirmedOptions())
		for _, key := range []string{agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode, kimiOptionSwarmMode, "primaryAgent"} {
			assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[key].State, key)
		}
	})

	t.Run("an effort the target model lacks is refused", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text", agent.OptionIDEffort: "high"})
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-text"}, result.ConfirmedOptions())
		assert.Equal(t, map[string]any{"model": "kimi-text", "thinking": "off"}, lastProfile(t, rig),
			"the refused level is not sent; the model switch clears the level the old model ran")
	})

	t.Run("plan mode on and off keeps the permission mode under it", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDPermissionMode, contracts.KimiModeYolo)})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.KimiModePlan})
		assert.Equal(t, map[string]any{"plan_mode": true}, lastProfile(t, rig))
		assert.Equal(t, contracts.KimiModePlan, result.ConfirmedOptions()[agent.OptionIDPermissionMode])

		result = rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.KimiModeAuto})
		assert.Equal(t, map[string]any{"plan_mode": false, "permission_mode": "auto"}, lastProfile(t, rig))
		assert.Equal(t, contracts.KimiModeAuto, result.ConfirmedOptions()[agent.OptionIDPermissionMode])
	})

	t.Run("a model switch to a model that cannot think states off", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text"})
		assert.Equal(t, map[string]any{"model": "kimi-text", "thinking": "off"}, lastProfile(t, rig),
			"the server keeps the previous model's level unless the switch restates it")
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-text"}, result.ConfirmedOptions())
	})

	t.Run("a model switch from a model that cannot think states the configured level", func(t *testing.T) {
		t.Parallel()
		// The old model took no level, so its `off` is no choice: the configuration
		// decides the level of the new model, as it does for a new session.
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDModel, "kimi-text")})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k2"})
		assert.Equal(t, map[string]any{"model": "kimi-k2", "thinking": "medium"}, lastProfile(t, rig),
			"the configuration states Medium; without the statement the server would keep off")
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k2"}, result.ConfirmedOptions())
		assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort, "the configured level is no choice")
		assert.Equal(t, "medium", observedEffort(rig.agent), "the level that runs is observed")
		assertNoStoredEffort(t, rig.sink)
	})

	// An empty selection states no level of its own, so the observed level follows the
	// level that the configuration gives each model.
	t.Run("a model switch with no effort observes the level of the new model", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.models = append(fake.models, map[string]any{
			"model": "kimi-k5", "display_name": "Kimi K5", "max_context_size": 262144,
			"capabilities": []string{"thinking"}, "support_efforts": []string{"high"}, "default_effort": "high",
		})
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{})
		require.Equal(t, "medium", observedEffort(rig.agent))
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k5"})
		assert.Equal(t, map[string]any{"model": "kimi-k5", "thinking": "on"}, lastProfile(t, rig),
			"the new model lacks the configured Medium, so the configuration gives its default")
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k5"}, result.ConfirmedOptions())
		assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
		assert.Equal(t, "high", observedEffort(rig.agent), "the observed level follows the new model")
		assertNoStoredEffort(t, rig.sink)
	})

	t.Run("a model switch with no effort drops a level that the new model lacks", func(t *testing.T) {
		t.Parallel()
		// The Worker clears a held level that the new model does not offer, so the
		// request carries the model alone.
		fake, server := newFakeKap(t)
		fake.models = append(fake.models, kimiExtraLadderModels()...)
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{Options: options(agent.OptionIDEffort, "low")})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k4"})
		assert.Equal(t, map[string]any{"model": "kimi-k4", "thinking": "medium"}, lastProfile(t, rig),
			"the new model lacks Low, so the level that the configuration gives replaces it")
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k4"}, result.ConfirmedOptions())
		assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort, "the dropped level leaves no selection")
		assert.Equal(t, "medium", observedEffort(rig.agent), "the level that runs is observed")
		assertNoStoredEffort(t, rig.sink)
		session, ok := fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "medium", session.Thinking)
	})

	t.Run("a model switch on Auto states on again", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			requested optionmap.Map
			confirmed optionmap.Map
		}{
			{
				name:      "with Auto in the request",
				requested: optionmap.Map{agent.OptionIDModel: "kimi-k3", agent.OptionIDEffort: agent.EffortAuto},
				confirmed: optionmap.Map{agent.OptionIDModel: "kimi-k3", agent.OptionIDEffort: agent.EffortAuto},
			},
			{
				// A plan passes only its own axes, so a held Auto stays held.
				name:      "with the model alone",
				requested: optionmap.Map{agent.OptionIDModel: "kimi-k3"},
				confirmed: optionmap.Map{agent.OptionIDModel: "kimi-k3"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				fake, server := newFakeKap(t)
				fake.models = append(fake.models, kimiExtraLadderModels()...)
				rig := connectKimiTestRig(t, fake, server.URL, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
				result := rig.agent.UpdateSettings(tc.requested)
				assert.Equal(t, map[string]any{"model": "kimi-k3", "thinking": "on"}, lastProfile(t, rig),
					"the server keeps the level that Auto resolved to on the old model, so Auto asks for the new model's default again")
				assert.Equal(t, tc.confirmed, result.ConfirmedOptions())
				assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort], "Auto stays selected after the switch")
				session, ok := fake.session(rig.sessionID())
				require.True(t, ok)
				assert.Equal(t, "medium", session.Thinking, "the new model runs its own default, not the High of the old one")
			})
		}
	})

	t.Run("a model switch that keeps an explicit level restates nothing", func(t *testing.T) {
		t.Parallel()
		// The worker sends the model and the kept level together, because the new model
		// offers the level. The server keeps the level across the switch, so the write
		// states the model alone: the clearing of Auto must not touch a level that the
		// user chose.
		fake, server := newFakeKap(t)
		fake.models = append(fake.models, kimiExtraLadderModels()...)
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{Options: options(agent.OptionIDEffort, "high")})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k3", agent.OptionIDEffort: "high"})
		require.Equal(t, before+1, profileCount(rig))
		assert.Equal(t, map[string]any{"model": "kimi-k3"}, lastProfile(t, rig),
			"the server keeps the level across the switch, and the new model takes it")
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k3", agent.OptionIDEffort: "high"}, result.ConfirmedOptions())
		session, ok := fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "high", session.Thinking, "the server still runs the level that the user kept")
	})

	t.Run("switching to Auto sends on", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, "low")})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
		require.Equal(t, before+1, profileCount(rig), "Auto applies live with one profile write")
		assert.Equal(t, map[string]any{"thinking": "on"}, lastProfile(t, rig), "on asks for the model's own default")
		assert.True(t, result.AppliedLive)
		assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort], "the axis reads Auto, not the level that Auto resolved to")
		session, ok := rig.fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "high", session.Thinking, "the model's default runs, not the configured Medium")
		assert.Equal(t, agent.EffortAuto, rig.sink.LastSettingsRefresh().Effort)
		assert.Empty(t, observedEffort(rig.agent), "a chosen Auto is the current value, not an observed one")
	})

	t.Run("a level after Auto is stated and reported", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
		assert.Equal(t, map[string]any{"thinking": "low"}, lastProfile(t, rig))
		assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
		assert.Empty(t, observedEffort(rig.agent), "a chosen level is the current value, not an observed one")
		session, ok := rig.fake.session(rig.sessionID())
		require.True(t, ok)
		assert.Equal(t, "low", session.Thinking)
	})

	t.Run("a refused Auto write confirms nothing", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, "low")})
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/profile"), fakeKapReply{Code: 50000, Msg: "no"})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
		assert.Equal(t, map[string]any{"thinking": "on"}, lastProfile(t, rig))
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
		assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
		assert.Equal(t, "low", agent.CurrentOptions(rig.agent.OptionGroups())[agent.OptionIDEffort], "the agent never reports an Auto that the server refused")
	})

	t.Run("an unchanged value writes nothing and still confirms", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k2", kimiOptionSwarmMode: kimiSwarmOff})
		assert.Equal(t, before, profileCount(rig))
		assert.Equal(t, optionmap.Map{agent.OptionIDModel: "kimi-k2", kimiOptionSwarmMode: kimiSwarmOff}, result.ConfirmedOptions())
	})

	t.Run("a refused write confirms nothing", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/profile"), fakeKapReply{Code: 50000, Msg: "no"})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text"})
		assert.Empty(t, result.ConfirmedOptions())
		assert.Equal(t, "kimi-k2", agent.CurrentOptions(rig.agent.OptionGroups())[agent.OptionIDModel])
	})

	t.Run("a closed state stream confirms nothing", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		refreshes := rig.sink.SettingsRefreshCount()
		rig.agent.stream.close()
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text"})
		assert.True(t, result.AppliedLive)
		assert.Equal(t, map[string]any{"model": "kimi-text", "thinking": "off"}, lastProfile(t, rig), "the write went out")
		assert.Empty(t, result.ConfirmedOptions(), "nothing proves what the server runs now")
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
		assert.Equal(t, refreshes, rig.sink.SettingsRefreshCount(), "nothing unconfirmed is persisted")
	})

	t.Run("an empty value is no request", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		before := profileCount(rig)
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "", agent.OptionIDPermissionMode: contracts.KimiModeYolo})
		assert.NotContains(t, result.Settlements, agent.OptionIDModel)
		assert.Equal(t, optionmap.Map{agent.OptionIDPermissionMode: contracts.KimiModeYolo}, result.ConfirmedOptions())
		assert.Equal(t, before+1, profileCount(rig))
		assert.Equal(t, map[string]any{"permission_mode": "yolo"}, lastProfile(t, rig), "the empty model changes nothing")
	})

	t.Run("switching to Auto on a model that cannot think clears the level", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, "high")})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text", agent.OptionIDEffort: agent.EffortAuto})
		assert.Equal(t, map[string]any{"model": "kimi-text", "thinking": "off"}, lastProfile(t, rig),
			"a model that cannot think takes no level, and the previous model's level must not leak")
		assert.Equal(t, "kimi-text", result.ConfirmedOptions()[agent.OptionIDModel])
		assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort, "the model has no effort axis")
	})

	t.Run("a value the server did not take stays unresolved", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{})
		// The server takes the write and keeps its old model.
		rig.fake.reply("POST "+kimiSessionPath(rig.sessionID(), "/profile"), fakeKapReply{Data: map[string]any{}})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-text"})
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
		assert.Equal(t, "kimi-k2", result.SurfacedOptions[agent.OptionIDModel])
	})
}

// kimiThinkingTestCatalog lists a model with a ladder and an off effort, one with
// a ladder and none, one that always thinks, and one that cannot think.
func kimiThinkingTestCatalog() kimiCatalog {
	return buildKimiCatalog([]kimiModelItem{
		{Model: "ladder", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}, OffEffort: "none"},
		{Model: "noOff", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}},
		{Model: "always", Capabilities: []string{"always_thinking"}},
		{Model: "plain"},
	}, "")
}

func TestKimiConfiguredThinking(t *testing.T) {
	t.Parallel()

	enabled, disabled := true, false
	for _, tc := range []struct {
		name     string
		defaults kimiThinkingDefaults
		model    string
		want     string
	}{
		{"the configured level", kimiThinkingDefaults{Enabled: &enabled, Effort: "low"}, "ladder", "low"},
		{"a configured level the model lacks", kimiThinkingDefaults{Effort: "ultra"}, "ladder", kimiThinkingOn},
		{"thinking switched off", kimiThinkingDefaults{Enabled: &disabled, Effort: "low"}, "ladder", kimiThinkingOff},
		// Kimi falls back the same way for a model that always thinks.
		{"thinking off on a model that refuses off takes the configured level", kimiThinkingDefaults{Enabled: &disabled, Effort: "low"}, "noOff", "low"},
		{"thinking off on a model that refuses off and no level", kimiThinkingDefaults{Enabled: &disabled}, "noOff", kimiThinkingOn},
		{"thinking off on a model that always thinks", kimiThinkingDefaults{Enabled: &disabled}, "always", kimiThinkingOn},
		{"no configuration", kimiThinkingDefaults{}, "ladder", kimiThinkingOn},
		{"a model that cannot think", kimiThinkingDefaults{Effort: "low"}, "plain", kimiThinkingOff},
		{"a model the catalog lacks", kimiThinkingDefaults{Effort: "low"}, "unknown", kimiThinkingOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newOfflineKimiAgent(t, &agenttest.Sink{})
			a.catalog = kimiThinkingTestCatalog()
			a.catalog.thinking = tc.defaults
			assert.Equal(t, tc.want, a.configuredThinking(tc.model))
		})
	}
}

func TestKimiAutoThinking(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		model string
		want  string
	}{
		{"a model with a ladder", "ladder", kimiThinkingOn},
		{"a model that always thinks", "always", kimiThinkingOn},
		{"a model that cannot think", "plain", kimiThinkingOff},
		{"a model the catalog lacks", "unknown", kimiThinkingOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newOfflineKimiAgent(t, &agenttest.Sink{})
			a.catalog = kimiThinkingTestCatalog()
			// Auto ignores the configuration, whatever level it states.
			a.catalog.thinking = kimiThinkingDefaults{Effort: "low"}
			assert.Equal(t, tc.want, a.autoThinking(tc.model))
		})
	}
}

// effortOf returns the current effort of the agent.
func effortOf(a *Agent) string {
	return agent.CurrentOptions(a.OptionGroups())[agent.OptionIDEffort]
}

// Kimi Code reports the level that Auto resolved to, so a status alone cannot tell
// Auto from a chosen level. Another client of the session can change the level: a
// profile write or a prompt with a `thinking` override, or the `/effort` command of
// a Kimi terminal UI on the session. LeapMux records the level of its own Auto
// request from the reply, and a later status of that model with another level
// comes from outside.
func TestKimiAutoKeepsTrackOfTheResolvedLevel(t *testing.T) {
	t.Parallel()

	t.Run("a level change from outside LeapMux clears Auto", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
		require.Equal(t, agent.EffortAuto, effortOf(rig.agent))
		// Another client writes the level to the session.
		rig.fake.update(rig.sessionID(), func(session *fakeKapSession) { session.Thinking = "low" })
		waitFor(t, func() bool { return effortOf(rig.agent) == "low" }, "the level from outside replaces Auto")
		assert.Equal(t, "low", rig.sink.LastSettingsRefresh().Effort, "the new level is stored")
	})

	t.Run("the level that Auto resolved to keeps Auto", func(t *testing.T) {
		t.Parallel()
		rig := newKimiTestRig(t, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
		// The same level again, then a change of another axis as a marker.
		rig.fake.update(rig.sessionID(), func(session *fakeKapSession) { session.SwarmMode = true })
		waitFor(t, func() bool {
			return agent.CurrentOptions(rig.agent.OptionGroups())[kimiOptionSwarmMode] == kimiSwarmOn
		}, "the status with the resolved level is folded")
		assert.Equal(t, agent.EffortAuto, effortOf(rig.agent))
	})

	t.Run("a model switch on Auto records the level of the new model", func(t *testing.T) {
		t.Parallel()
		fake, server := newFakeKap(t)
		fake.models = append(fake.models, kimiExtraLadderModels()...)
		rig := connectKimiTestRig(t, fake, server.URL, agent.Options{Options: options(agent.OptionIDEffort, agent.EffortAuto)})
		result := rig.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "kimi-k3", agent.OptionIDEffort: agent.EffortAuto})
		require.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
		// The new model runs Medium, its default. A status of the new model with High,
		// the level that Auto resolved to on the old model, comes from outside.
		fake.update(rig.sessionID(), func(session *fakeKapSession) { session.Thinking = "high" })
		waitFor(t, func() bool { return effortOf(rig.agent) == "high" }, "the level from outside replaces Auto")
	})
}

// The stream queues frames for its dispatcher, so a status of LeapMux's own Auto
// request can arrive after the reply, with the level that the old model carried over.
func TestKimiFoldThinkingOnAuto(t *testing.T) {
	t.Parallel()
	effort := func(a *Agent) string {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return a.settings.effort
	}

	// foldStatus folds a frame of the stream's dispatcher, in stream order.
	frame := func(a *Agent, model, level string) {
		a.foldStatus(kimiStatus{Model: model, ThinkingLevel: level, Permission: "manual"})
	}

	t.Run("a status of the request keeps Auto until the status of the reply", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.autoResolution = kimiAutoResolution{resolved: kimiModelLevel{model: "kimi-k3", level: "medium"}, settling: true}
		frame(a, "kimi-k3", "high")
		assert.Equal(t, agent.EffortAuto, effort(a), "the level that the old model carried over belongs to the request")
		frame(a, "kimi-k3", "medium")
		assert.Equal(t, agent.EffortAuto, effort(a))
		frame(a, "kimi-k3", "low")
		assert.Equal(t, "low", effort(a), "after the status of the reply, another level came from outside")
		assert.Equal(t, kimiAutoResolution{}, a.autoResolution, "the record ends with Auto")
	})

	// UpdateSettings and the startup read the newest status of the stream, which is
	// ahead of the frames that the dispatcher still holds. A frame of the request
	// that the dispatcher folds after such a read is no change from outside.
	t.Run("a status read keeps the request settling", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.autoResolution = kimiAutoResolution{resolved: kimiModelLevel{model: "kimi-k3", level: "medium"}, settling: true}
		a.applyStatus(kimiStatus{Model: "kimi-k3", ThinkingLevel: "medium"})
		frame(a, "kimi-k3", "high")
		assert.Equal(t, agent.EffortAuto, effort(a), "the dispatcher still held the frame with the carried level")
		frame(a, "kimi-k3", "medium")
		assert.Equal(t, agent.EffortAuto, effort(a))
		frame(a, "kimi-k3", "low")
		assert.Equal(t, "low", effort(a), "after the frame of the reply, another level came from outside")
	})

	t.Run("a status read never clears Auto", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.autoResolution = kimiAutoResolution{resolved: kimiModelLevel{model: "kimi-k2", level: "high"}}
		a.applyStatus(kimiStatus{Model: "kimi-k2", ThinkingLevel: "low"})
		assert.Equal(t, agent.EffortAuto, effort(a), "the frame of that status still comes, in order")
	})

	t.Run("another model keeps Auto", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		a.autoResolution = kimiAutoResolution{resolved: kimiModelLevel{model: "kimi-k2", level: "high"}}
		frame(a, "kimi-text", "off")
		assert.Equal(t, agent.EffortAuto, effort(a), "a level on another model is not the level that Auto resolved for")
	})

	t.Run("an unknown resolution keeps Auto", func(t *testing.T) {
		t.Parallel()
		a := newOfflineKimiAgent(t, &agenttest.Sink{})
		frame(a, "kimi-k2", "low")
		assert.Equal(t, agent.EffortAuto, effort(a), "with no reply, the worker cannot tell the level that Auto resolved to")
	})
}

func TestKimiStatusUpdated(t *testing.T) {
	t.Parallel()
	t.Run("native plan mode moves the permission axis", func(t *testing.T) {
		t.Parallel()
		rig := newKimiOutputRig(t)
		rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","permission_mode":"manual","plan_mode":true,"swarm_mode":false,"tower_mode":false}`))
		assert.Equal(t, contracts.KimiModePlan, rig.sink.PermissionMode())
		rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","permission_mode":"manual","plan_mode":false,"swarm_mode":false,"tower_mode":false}`))
		assert.Equal(t, contracts.KimiModeManual, rig.sink.PermissionMode())
		assert.Equal(t, []string{contracts.KimiModePlan, contracts.KimiModeManual}, rig.sink.PermissionModes())
	})
	t.Run("native model effort and swarm changes refresh their axes", func(t *testing.T) {
		t.Parallel()
		rig := newKimiOutputRig(t)
		rig.agent.settings.effort = "low"
		rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","model":"kimi-text","thinking":"high","permission_mode":"manual","plan_mode":false,"swarm_mode":true,"tower_mode":false}`))
		refresh := rig.sink.LastSettingsRefresh()
		assert.Equal(t, "kimi-text", refresh.Model)
		assert.Equal(t, "high", refresh.Effort)
		assert.Equal(t, kimiSwarmOn, refresh.Options[kimiOptionSwarmMode])
		assert.Empty(t, rig.sink.PermissionModes())
	})
	t.Run("Auto remains Auto when the native thinking level changes", func(t *testing.T) {
		t.Parallel()
		rig := newKimiOutputRig(t)
		rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"main","status":"idle","thinking":"high","permission_mode":"manual","plan_mode":false,"swarm_mode":false,"tower_mode":false}`))
		assert.Zero(t, rig.sink.SettingsRefreshCount())
		rig.agent.Mu.Lock()
		effort := rig.agent.settings.effort
		rig.agent.Mu.Unlock()
		assert.Equal(t, agent.EffortAuto, effort)
	})
	t.Run("a linked child's native state does not change the session", func(t *testing.T) {
		t.Parallel()
		rig := newKimiOutputRig(t)
		adoptNativeKimiChild(t, rig.agent, "agent-0")
		rig.agent.HandleOutput([]byte(`{"type":"agent","compacting":false,"session_id":"session_1","agent_id":"agent-0","status":"running","model":"kimi-text","thinking":"high","permission_mode":"auto","plan_mode":true,"swarm_mode":true,"tower_mode":false}`))
		assert.Empty(t, rig.sink.PermissionModes())
		assert.Zero(t, rig.sink.SettingsRefreshCount())
	})
}

func TestKimiApplyStatus(t *testing.T) {
	t.Parallel()
	a := newOfflineKimiAgent(t, &agenttest.Sink{})

	a.applyStatus(kimiStatus{ThinkingLevel: "high", PlanMode: true, SwarmMode: true})
	assert.Equal(t, kimiSettings{model: "kimi-k2", effort: agent.EffortAuto, permission: "manual", planMode: true, swarmMode: true}, a.settings,
		"an empty model and permission keep theirs, and Auto stays Auto")
	assert.Nil(t, a.contextUsage, "a status with no context states no readout")

	a.settings.effort = "low"
	a.applyStatus(kimiStatus{Model: "kimi-text", ThinkingLevel: "high", Permission: "yolo", ContextTokens: 5, MaxContextTokens: 10})
	assert.Equal(t, kimiSettings{model: "kimi-text", effort: "high", permission: "yolo"}, a.settings,
		"the plan and swarm switches always take the status's value")
	assert.EqualValues(t, 5, a.contextUsage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 10, a.contextUsage[contracts.ContextUsageFieldContextWindow])

	a.settings.effort = ""
	a.applyStatus(kimiStatus{ThinkingLevel: "medium"})
	assert.Empty(t, a.settings.effort, "no reported level becomes the selection")
	assert.Equal(t, kimiModelLevel{model: "kimi-text", level: "medium"}, a.lastThinking, "the level that runs is kept apart")
	a.applyStatus(kimiStatus{})
	assert.Equal(t, kimiModelLevel{model: "kimi-text", level: "medium"}, a.lastThinking, "a status with no level keeps the level")
}

func TestKimiFoldStatus(t *testing.T) {
	t.Parallel()

	t.Run("reports only the axes that moved", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newOfflineKimiAgent(t, sink)
		a.foldStatus(kimiStatus{Model: "kimi-k2", Permission: "manual"})
		assert.Zero(t, sink.SettingsRefreshCount())
		assert.Empty(t, sink.PermissionModes())
		assert.Zero(t, sink.SessionInfoCount(), "a status with no context broadcasts nothing")

		a.foldStatus(kimiStatus{Model: "kimi-text", Permission: "manual", PlanMode: true, ContextTokens: 7})
		assert.Equal(t, []string{contracts.KimiModePlan}, sink.PermissionModes())
		require.Equal(t, 1, sink.SettingsRefreshCount())
		refresh := sink.LastSettingsRefresh()
		assert.Equal(t, "kimi-text", refresh.Model)
		assert.Empty(t, refresh.Effort, "Auto stays Auto")
		assert.Empty(t, refresh.Options, "the swarm switch did not move")
		usage, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
		require.True(t, ok)
		fields, ok := usage.(map[string]any)
		require.True(t, ok)
		assert.EqualValues(t, 7, fields[contracts.ContextUsageFieldContextTokens])
	})

	// The Worker merges a stored effort into the next model switch, so a stored level
	// that nobody chose would return as a choice with the next model.
	t.Run("an empty selection stores no level and observes the one that runs", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newOfflineKimiAgent(t, sink)
		a.catalog = buildKimiCatalog([]kimiModelItem{
			{Model: "kimi-k2", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}},
			{Model: "kimi-text"},
		}, "kimi-k2")
		a.settings.effort = ""
		a.foldStatus(kimiStatus{Model: "kimi-text", ThinkingLevel: "off", Permission: "manual"})
		require.Equal(t, 1, sink.SettingsRefreshCount())
		assert.Equal(t, "kimi-text", sink.LastSettingsRefresh().Model)
		assert.Empty(t, sink.LastSettingsRefresh().Effort)
		assert.Empty(t, observedEffort(a), "a model that cannot think has no effort axis")

		a.foldStatus(kimiStatus{Model: "kimi-k2", ThinkingLevel: "low", Permission: "manual"})
		require.Equal(t, 2, sink.SettingsRefreshCount())
		assert.Empty(t, sink.LastSettingsRefresh().Effort, "the level that runs is no choice")
		assert.Equal(t, "low", observedEffort(a))

		a.foldStatus(kimiStatus{Model: "kimi-k2", ThinkingLevel: "high", Permission: "manual"})
		require.Equal(t, 3, sink.SettingsRefreshCount(), "a new observed level refreshes the catalog")
		assert.Empty(t, sink.LastSettingsRefresh().Effort)
		assert.Equal(t, "high", observedEffort(a))
	})

	// A chosen level adopts the level that the server settles on, but the `off` of a
	// model that cannot think is no value to store.
	t.Run("a model that takes no level reports no effort", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newOfflineKimiAgent(t, sink)
		a.catalog = buildKimiCatalog([]kimiModelItem{
			{Model: "kimi-k2", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}},
			{Model: "kimi-text"},
		}, "kimi-k2")
		a.settings.effort = "low"
		a.foldStatus(kimiStatus{Model: "kimi-text", ThinkingLevel: "off", Permission: "manual"})
		require.Equal(t, 1, sink.SettingsRefreshCount())
		assert.Equal(t, "kimi-text", sink.LastSettingsRefresh().Model)
		assert.Empty(t, sink.LastSettingsRefresh().Effort, "the model has no effort axis, so its off is no value to store")
	})
}

func TestKimiSettingsFromOptions(t *testing.T) {
	t.Parallel()

	base := kimiSettings{model: "a", effort: "low", permission: "yolo", planMode: true, swarmMode: true}
	assert.Equal(t, base, kimiSettingsFromOptions(base, nil), "an empty option set keeps every axis")
	assert.Equal(t, kimiSettings{model: "b", effort: "high", permission: "auto", swarmMode: false},
		kimiSettingsFromOptions(base, options(agent.OptionIDModel, "b", agent.OptionIDEffort, "high",
			agent.OptionIDPermissionMode, "auto", kimiOptionSwarmMode, "off")))
	plan := kimiSettingsFromOptions(kimiSettings{permission: "yolo"}, options(agent.OptionIDPermissionMode, "plan"))
	assert.Equal(t, kimiSettings{permission: "yolo", planMode: true}, plan)
	assert.True(t, kimiSettingsFromOptions(kimiSettings{}, options(kimiOptionSwarmMode, "on")).swarmMode)
	assert.True(t, kimiSettingsFromOptions(kimiSettings{swarmMode: true}, options(kimiOptionSwarmMode, "bogus")).swarmMode,
		"an unknown swarm value keeps the axis")
}

func TestKimiProfileConfig(t *testing.T) {
	t.Parallel()
	a := newOfflineKimiAgent(t, &agenttest.Sink{})

	want := kimiSettings{model: "a", effort: "high", permission: "yolo", planMode: true}
	assert.Equal(t, map[string]any{"model": "a", "thinking": "high", "permission_mode": "yolo", "plan_mode": true, "swarm_mode": false},
		a.profileConfig(want, nil), "a first profile states every axis")
	assert.Empty(t, a.profileConfig(want, &want), "no difference, no write")

	a.catalog = buildKimiCatalog([]kimiModelItem{
		{Model: "thinks", Capabilities: []string{"thinking"}, SupportEfforts: []string{"low", "high"}},
		{Model: "plain"},
	}, "")
	auto := kimiSettings{model: "thinks", effort: agent.EffortAuto}
	assert.Equal(t, "on", a.profileConfig(auto, nil)["thinking"], "Auto asks for the model's own default")
	assert.Equal(t, "on", a.profileConfig(auto, &kimiSettings{model: "thinks", effort: "low"})["thinking"], "a move to Auto states on")
	assert.NotContains(t, a.profileConfig(auto, &auto), "thinking", "a held Auto on the same model states nothing")
	assert.Equal(t, "off", a.profileConfig(kimiSettings{model: "plain", effort: agent.EffortAuto}, nil)["thinking"],
		"a model that cannot think takes off, because the server refuses on for it")
	assert.NotContains(t, a.profileConfig(kimiSettings{model: "thinks"}, nil), "thinking", "an effort that nobody chose states nothing")
}

func TestKimiPublicStepUsageUsesTheNewestOwnedMainRequest(t *testing.T) {
	t.Parallel()
	rig := newKimiConversationRig(t)
	rig.agent.HandleOutput([]byte(`{"type":"usage","session_id":"session_1","agent_id":"main","context_tokens":120,"max_context_tokens":262144}`))
	rig.conversationFrame(t, `{"type":"turn.started","turn":{"turn_id":"t0","ordinal":0,"kind":"agent","status":"running","started_at":"2026-11-18T00:00:00Z","steps":[]}}`)
	readout := func() map[string]any {
		t.Helper()
		value, found := rig.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
		require.True(t, found)
		fields, valid := value.(map[string]any)
		require.True(t, valid)
		return fields
	}
	usageUpdateCount := func() int {
		return len(rig.sink.SessionInfoValues(contracts.SessionInfoKeyContextUsage))
	}
	usage := func(turn string, index int, input, output string) string {
		return fmt.Sprintf(`{"type":"turn.updated","turn_id":%q,"step":{"index":%d,"outcome":"completed","started_at":"2026-11-18T00:00:00Z","usage":{"input_other":%s,"output":%s,"input_cache_read":90,"input_cache_creation":0}}}`, turn, index, input, output)
	}
	facts := usage("t0", 2, "7", "3")
	rig.conversationFrame(t, facts)
	fields := readout()
	assert.EqualValues(t, 7, fields[contracts.ContextUsageFieldInputTokens])
	assert.EqualValues(t, 3, fields[contracts.ContextUsageFieldOutputTokens])
	assert.EqualValues(t, 90, fields[contracts.ContextUsageFieldCacheReadInputTokens])
	assert.EqualValues(t, 0, fields[contracts.ContextUsageFieldCacheCreationInputTokens])
	assert.EqualValues(t, 120, fields[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 262144, fields[contracts.ContextUsageFieldContextWindow])

	before := usageUpdateCount()
	rig.conversationFrame(t, facts)
	rig.conversationFrame(t, usage("t0", 1, "37", "8"))
	rig.conversationFrame(t, usage("t0", 3, "5.5", "1"))
	rig.conversationFrame(t, usage("t0", 4, "9007199254740992", "1"))
	rig.conversationFrame(t, `{"type":"turn.updated","turn_id":"t0","step":{"index":5,"outcome":"completed","started_at":"2026-11-18T00:00:00Z"}}`)
	adoptNativeKimiChild(t, rig.agent, "agent-0")
	rig.conversationAgentFrame(t, "agent-0", `{"type":"turn.started","turn":{"turn_id":"child-turn","ordinal":0,"kind":"agent","status":"running","started_at":"2026-11-18T00:00:00Z","steps":[]}}`)
	rig.conversationAgentFrame(t, "agent-0", usage("child-turn", 6, "63", "9"))
	assert.Equal(t, before, usageUpdateCount())
	assert.Equal(t, fields, readout())

	// Native end headers carry the request summaries even when their live updates
	// were absent. Their aggregate describes the whole turn.
	rig.conversationFrame(t, `{"type":"turn.ended","turn":{"turn_id":"t0","ordinal":0,"kind":"agent","status":"ended","outcome":"completed","started_at":"2026-11-18T00:00:00Z","usage":{"input_other":31,"output":8,"input_cache_read":90,"input_cache_creation":2},"steps":[{"index":2,"outcome":"completed","started_at":"2026-11-18T00:00:00Z","usage":{"input_other":7,"output":3,"input_cache_read":90,"input_cache_creation":0}},{"index":6,"outcome":"completed","started_at":"2026-11-18T00:00:01Z","usage":{"input_other":24,"output":5,"input_cache_read":0,"input_cache_creation":2}}]}}`)
	// The main turn's end asks for a read of the plan usage, which runs on its
	// own goroutine and publishes the rate limits. Wait for it, so that its
	// publication cannot land inside the count below.
	waitFor(t, rig.agent.usageWork.Idle, "the plan usage read after the turn end finishes")
	fields = readout()
	assert.EqualValues(t, 24, fields[contracts.ContextUsageFieldInputTokens])
	assert.EqualValues(t, 5, fields[contracts.ContextUsageFieldOutputTokens])
	assert.EqualValues(t, 2, fields[contracts.ContextUsageFieldCacheCreationInputTokens])
	rows := rig.sink.Messages()
	require.Len(t, rows, 1)
	stored, present := metadataField(t, rows[0], contracts.SessionInfoKeyContextUsage)
	require.True(t, present)
	assert.JSONEq(t, `{"context_tokens":120,"context_window":262144,"input_tokens":24,"output_tokens":5,"cache_creation_input_tokens":2,"cache_read_input_tokens":0}`, string(stored))

	rig.conversationFrame(t, `{"type":"turn.started","turn":{"turn_id":"t1","ordinal":1,"kind":"agent","status":"running","started_at":"2026-11-18T00:00:02Z","steps":[]}}`)
	rig.conversationFrame(t, usage("t1", 1, "51", "7"))
	before = usageUpdateCount()
	// A background quota update can arrive between these observations.
	used := 0.5
	rig.agent.publishRateLimits(kimiRateLimitValues(kimiPlanUsages{Limit5h: &kimiQuotaWindow{UsedRatio: &used}}))
	rig.conversationFrame(t, usage("t0", 7, "99", "8"))
	assert.Equal(t, before, usageUpdateCount())
	assert.EqualValues(t, 51, readout()[contracts.ContextUsageFieldInputTokens])
}
