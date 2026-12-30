package ohmypi

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// availableModels is omp 18.2.11's get_available_models response from probe s7,
// reduced to the fields the worker reads.
const availableModels = `{"models":[` +
	`{"id":"mock-model-2","name":"Mock Model Two","provider":"mock","reasoning":false,"thinking":null,"contextWindow":32000},` +
	`{"id":"mock-model","name":"Mock Model","provider":"mock","reasoning":true,"thinking":{"mode":"effort","efforts":["minimal","low","medium","high","xhigh"]},"contextWindow":128000}]}`

// withCatalog gives the rig's agent the probe's catalog.
func withCatalog(r *rig) *rig {
	if err := r.agent.applyAvailableModels(json.RawMessage(availableModels)); err != nil {
		panic(err)
	}
	return r
}

// groupByID returns the option group with the given id, or nil.
func groupByID(groups []*leapmuxv1.AvailableOptionGroup, id string) *leapmuxv1.AvailableOptionGroup {
	for _, group := range groups {
		if group.GetId() == id {
			return group
		}
	}
	return nil
}

func optionIDs(group *leapmuxv1.AvailableOptionGroup) []string {
	ids := make([]string, 0, len(group.GetOptions()))
	for _, option := range group.GetOptions() {
		ids = append(ids, option.GetId())
	}
	return ids
}

func TestOutputStyleGroup(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	group := groupByID(r.agent.OptionGroups(), "outputStyle")
	require.NotNil(t, group)
	assert.Equal(t, "auto", group.CurrentValue)
	assert.Equal(t, []string{"auto", "default", "friendly", "pragmatic", "none"}, optionIDs(group))
	assert.True(t, group.Mutable)
}

func TestFastModeNativeSettings(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	group := groupByID(r.agent.OptionGroups(), "fastMode")
	require.NotNil(t, group)
	assert.Equal(t, "false", group.CurrentValue)
	r.respond(func(command recordedCommand) *rigReply {
		assert.Equal(t, "set_fast_mode", command.Type)
		unlocked := r.agent.sessionMu.TryLock()
		if unlocked {
			r.agent.sessionMu.Unlock()
		}
		assert.False(t, unlocked, "settings changes cannot overlap a state refresh")
		if command.Payload["enabled"] == true {
			return &rigReply{Data: json.RawMessage(`{"enabled":true,"active":true}`)}
		}
		return &rigReply{Data: json.RawMessage(`{"enabled":false,"active":false}`)}
	})
	for _, value := range []string{"true", "false"} {
		result := r.agent.UpdateSettings(optionmap.Map{"fastMode": value})
		assert.True(t, result.AppliedLive)
		assert.Equal(t, value, result.ConfirmedOptions()["fastMode"])
		assert.Equal(t, value, r.sink.LastSettingsRefresh().Options["fastMode"])
		assert.Equal(t, "mock/mock-model", result.ConfirmedOptions()[agent.OptionIDModel])
		assert.Equal(t, "high", result.ConfirmedOptions()[agent.OptionIDEffort])
	}
	commands := r.commandsOfType("set_fast_mode")
	require.Len(t, commands, 2)
	assert.Equal(t, true, commands[0].Payload["enabled"])
	assert.Equal(t, false, commands[1].Payload["enabled"])
	r.agent.UpdateSettings(optionmap.Map{"fastMode": "false"})
	assert.Len(t, r.commandsOfType("set_fast_mode"), 2, "unchanged values write nothing")
}

func TestFastModeRefusalsKeepTheRunningProcessAndChoice(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]*rigReply{
		"native refusal": {Error: "Fast mode is unavailable for the current model."},
		"absent state":   {Data: json.RawMessage(`{}`)},
		"wrong type":     {Data: json.RawMessage(`{"enabled":"true","active":true}`)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.respond(func(recordedCommand) *rigReply { return reply })
			result := r.agent.UpdateSettings(optionmap.Map{"fastMode": "true"})
			assert.True(t, result.AppliedLive, "a native refusal must not restart with the same rejected value")
			assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements["fastMode"].State)
			assert.Equal(t, "false", result.SurfacedOptions["fastMode"])
			assert.Equal(t, "false", r.agent.SettingsSnapshot().ConfirmedOptions()["fastMode"])
		})
	}
}

func TestFastModeStateRefreshAndNativeSettledValue(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.applyRefreshedState(json.RawMessage(`{"fastModeEnabled":true}`))
	require.Equal(t, "true", r.agent.SettingsSnapshot().ConfirmedOptions()["fastMode"])
	assert.Equal(t, "true", r.sink.LastSettingsRefresh().Options["fastMode"])
	r.agent.applyRefreshedState(json.RawMessage(`{"thinkingLevel":"medium"}`))
	assert.Equal(t, "true", r.agent.SettingsSnapshot().ConfirmedOptions()["fastMode"], "an absent field does not clear native state")
	r.agent.applyRefreshedState(json.RawMessage(`{"fastModeEnabled":false}`))
	assert.Equal(t, "false", r.sink.LastSettingsRefresh().Options["fastMode"])
	r.respond(func(recordedCommand) *rigReply {
		return &rigReply{Data: json.RawMessage(`{"enabled":false,"active":false}`)}
	})
	result := r.agent.UpdateSettings(optionmap.Map{"fastMode": "true"})
	assert.Equal(t, "false", result.SurfacedOptions["fastMode"], "the reply supplies the settled value, not the request")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements["fastMode"].State)
}

func TestFastModeLocalCommandRefreshesState(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandPrompt {
			return &rigReply{Data: json.RawMessage(`{"agentInvoked":false}`)}
		}
		return &rigReply{Data: json.RawMessage(`{"fastModeEnabled":true}`)}
	})
	_, err := r.agent.SendInput(agent.Input{Text: "/fast on"})
	require.NoError(t, err)
	r.waitForCommand(CommandGetState, 1)
	waitFor(t, func() bool { return r.agent.SettingsSnapshot().ConfirmedOptions()["fastMode"] == "true" })
}

func TestFastModeStateReadSerializesWithSettings(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		assert.Equal(t, CommandGetState, command.Type)
		unlocked := r.agent.sessionMu.TryLock()
		if unlocked {
			r.agent.sessionMu.Unlock()
		}
		assert.False(t, unlocked, "a state read cannot overtake a settings write")
		return &rigReply{Data: json.RawMessage(`{"fastModeEnabled":true}`)}
	})
	r.agent.stateRefresh.schedule(r.agent)
	waitFor(t, func() bool { return r.agent.SettingsSnapshot().ConfirmedOptions()[OptionFastMode] == "true" })
}

func TestFastModeIsReappliedAfterAModelChange(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.applyState(json.RawMessage(`{"fastModeEnabled":true}`))
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandSetFastMode {
			return &rigReply{Data: json.RawMessage(`{"enabled":true,"active":true}`)}
		}
		return &rigReply{Data: json.RawMessage(`{"id":"mock-model-2","provider":"mock"}`)}
	})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-2", OptionFastMode: "true"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "true", result.ConfirmedOptions()[OptionFastMode])
	assert.Len(t, r.commandsOfType(CommandSetFastMode), 1, "the same choice must reach the new model's service-tier family")
}

func TestFastModeRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"1", "True", "on", "invalid"} {
		r := newRig(t)
		result := r.agent.UpdateSettings(optionmap.Map{OptionFastMode: value})
		assert.True(t, result.AppliedLive)
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[OptionFastMode].State)
		assert.Empty(t, r.commandsOfType(CommandSetFastMode))
	}
}

func TestOutputStyleChangeRequiresRestart(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	result := r.agent.UpdateSettings(optionmap.Map{"outputStyle": "friendly", agent.OptionIDModel: "mock/mock-model-2"})
	assert.False(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetModel), "restart-required settings are checked before any live change")
	assert.Equal(t, "auto", r.agent.SettingsSnapshot().ConfirmedOptions()["outputStyle"])
}

func TestOutputStyleSurvivesNativeSettingsChanges(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.outputStyle = "friendly"
	r.emit(`{"type":"thinking_level_changed","thinkingLevel":"low"}`)
	assert.Equal(t, "friendly", r.sink.LastSettingsRefresh().Options[OptionOutputStyle])
	result := r.agent.UpdateSettings(optionmap.Map{OptionOutputStyle: "friendly", agent.OptionIDModel: "mock/mock-model-2"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "friendly", result.ConfirmedOptions()[OptionOutputStyle])
	assert.Equal(t, "friendly", r.sink.LastSettingsRefresh().Options[OptionOutputStyle])
	result = r.agent.UpdateSettings(optionmap.Map{OptionOutputStyle: "auto"})
	assert.False(t, result.AppliedLive)
	assert.Equal(t, "friendly", r.agent.SettingsSnapshot().ConfirmedOptions()[OptionOutputStyle])
}

func TestOptionGroupsWithACatalog(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	groups := r.agent.OptionGroups()

	model := groupByID(groups, agent.OptionIDModel)
	require.NotNil(t, model)
	assert.Equal(t, "mock/mock-model", model.GetCurrentValue())
	assert.Equal(t, []string{"mock/mock-model-2", "mock/mock-model"}, optionIDs(model), "a model is `<provider>/<id>`")

	effort := groupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, effort)
	assert.Equal(t, ThinkingLevelLabel, effort.GetLabel())
	assert.Equal(t, "high", effort.GetCurrentValue())
	assert.Equal(t, []string{"auto", "xhigh", "high", "medium", "low", "minimal", "off"}, optionIDs(effort))

	approval := groupByID(groups, agent.OptionIDPermissionMode)
	require.NotNil(t, approval)
	assert.Equal(t, "write", approval.GetCurrentValue())
	assert.Equal(t, []string{"always-ask", "write", "yolo"}, optionIDs(approval))
}

func TestOptionGroupsWithoutACatalogReadBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	groups := r.agent.OptionGroups()
	model := groupByID(groups, agent.OptionIDModel)
	require.NotNil(t, model)
	assert.Equal(t, "mock/mock-model", model.GetCurrentValue())
	assert.NotNil(t, groupByID(groups, agent.OptionIDPermissionMode), "the approval mode is static")
}

// A held Auto stays in the snapshot while no catalog has arrived. The Worker drops each axis
// that a snapshot does not surface, so a snapshot without it would delete the stored Auto.
func TestSettingsSnapshotWithoutACatalogKeepsAHeldAuto(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = agent.EffortAuto
	r.agent.Mu.Unlock()
	effort := groupByID(r.agent.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, effort, "the held Auto is surfaced read-only")
	assert.False(t, effort.GetMutable())
	assert.Equal(t, agent.EffortAuto, r.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
}

func TestSettingsSnapshotConfirmsTheRunningValues(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	result := r.agent.SettingsSnapshot()
	assert.True(t, result.AppliedLive)
	assert.Equal(t, optionmap.Map{
		agent.OptionIDModel: "mock/mock-model", agent.OptionIDEffort: "high",
		contracts.OhMyPiOptionMode: contracts.OhMyPiModeDefault, agent.OptionIDPermissionMode: "write",
		OptionOutputStyle: "auto",
		OptionFastMode:    "false",
	}, result.ConfirmedOptions())
}

func TestUpdateSettingsSwitchesTheModelLive(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		// omp's own order (probe s7): model_changed, then the clamped level, then the
		// response with the model it settled on.
		return &rigReply{
			Before: []string{`{"type":"model_changed"}`, `{"type":"thinking_level_changed"}`},
			Data:   json.RawMessage(`{"id":"mock-model-2","name":"Mock Model Two","provider":"mock","reasoning":false}`),
		}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-2", agent.OptionIDEffort: "high"})
	assert.True(t, result.AppliedLive)
	commands := r.commandsOfType(CommandSetModel)
	require.Len(t, commands, 1)
	assert.Equal(t, "mock", commands[0].Payload["provider"])
	assert.Equal(t, "mock-model-2", commands[0].Payload["modelId"])
	assert.Equal(t, "mock/mock-model-2", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "off", result.ConfirmedOptions()[agent.OptionIDEffort], "a model that does not reason runs off")
	assert.Equal(t, "mock/mock-model-2", r.sink.LastSettingsRefresh().Model)
}

// reasoningModels is a catalog of two models that both reason, so a switch between them moves no
// level that the model forces.
const reasoningModels = `{"models":[` +
	`{"id":"mock-model","name":"Mock Model","provider":"mock","reasoning":true,"thinking":{"mode":"effort","efforts":["minimal","low","medium","high","xhigh"]},"contextWindow":128000},` +
	`{"id":"mock-model-3","name":"Mock Model Three","provider":"mock","reasoning":true,"thinking":{"mode":"effort","efforts":["minimal","low","medium","high"]},"contextWindow":128000}]}`

// omp keeps the session's thinking level across a switch between models that reason, and it
// announces nothing, because the level did not move (omp 18.6.0, verified with an isolated-agent-dir
// probe, also with `defaultThinkingLevel` set in the configuration). The worker has no rule that
// resets the level of an omp agent, so the level that the request carries stays, with no command.
func TestUpdateSettingsKeepsTheHeldLevelAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.applyAvailableModels(json.RawMessage(reasoningModels)))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = "low"
	r.agent.effectiveThinking = "low"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		return &rigReply{
			Before: []string{`{"type":"model_changed"}`},
			Data:   json.RawMessage(`{"id":"mock-model-3","provider":"mock","reasoning":true}`),
		}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-3", agent.OptionIDEffort: "low"})
	require.True(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel), "omp kept the level, so none is sent")
	assert.Equal(t, "mock/mock-model-3", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, "low", r.sink.LastSettingsRefresh().Effort)
}

// omp clamps a level that the new model lacks and announces the level that it settled on, in a
// frame that arrives before the set_model response. The agent holds omp's answer, not the request.
func TestUpdateSettingsTakesOmpsClampOfTheHeldLevelOnAModelSwitch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.applyAvailableModels(json.RawMessage(reasoningModels)))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = "xhigh"
	r.agent.effectiveThinking = "xhigh"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		return &rigReply{
			Before: []string{`{"type":"model_changed"}`, `{"type":"thinking_level_changed","thinkingLevel":"high"}`},
			Data:   json.RawMessage(`{"id":"mock-model-3","provider":"mock","reasoning":true}`),
		}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-3", agent.OptionIDEffort: "xhigh"})
	require.True(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel), "a model switch needs no level command: omp already settled")
	assert.Equal(t, "high", result.ConfirmedOptions()[agent.OptionIDEffort], "omp's settled level, not the request")
	assert.Equal(t, "high", r.sink.LastSettingsRefresh().Effort)
}

func TestUpdateSettingsRecordsTheClampedLevel(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.effectiveThinking = "high"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetThinkingLevel {
			return nil
		}
		return &rigReply{Before: []string{`{"type":"thinking_level_changed","thinkingLevel":"xhigh"}`}}
	})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "max"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "max", r.waitForCommand(CommandSetThinkingLevel, 1)[0].Payload["level"])
	assert.Equal(t, "xhigh", result.ConfirmedOptions()[agent.OptionIDEffort], "omp's settled level, not the request")
}

func TestUpdateSettingsKeepsALevelOmpDidNotMove(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = "low"
	r.agent.effectiveThinking = "off"
	r.agent.Mu.Unlock()
	// A model that does not reason clamps every level to "off", which is the level
	// it already runs, so omp announces nothing.
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "off", result.ConfirmedOptions()[agent.OptionIDEffort])
}

// Auto is omp's own `auto` level, which set_thinking_level selects live. omp enters it and
// announces the level that it runs for the model, with `configured: "auto"`, before it answers.
func TestUpdateSettingsAppliesAutoLive(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.effectiveThinking = "high"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetThinkingLevel {
			return nil
		}
		return &rigReply{Before: []string{`{"type":"thinking_level_changed","thinkingLevel":"high","configured":"auto"}`}}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive, "Auto needs no restart")
	assert.Equal(t, agent.EffortAuto, r.waitForCommand(CommandSetThinkingLevel, 1)[0].Payload["level"])
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, r.sink.LastSettingsRefresh().Effort)
	r.agent.Mu.Lock()
	defer r.agent.Mu.Unlock()
	assert.Equal(t, "high", r.agent.effectiveThinking)
}

// omp answers a level that did not move with no frame. Auto stays Auto then too.
func TestUpdateSettingsAppliesAutoThatOmpAnnouncesNoLevelFor(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.effectiveThinking = "high"
	r.agent.Mu.Unlock()

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
}

// omp keeps its own auto across a model switch (setModel re-enters it), so a held Auto needs no
// command, and the frame that omp sends for the new model keeps it.
func TestUpdateSettingsKeepsAutoAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.applyAvailableModels(json.RawMessage(reasoningModels)))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = agent.EffortAuto
	r.agent.effectiveThinking = "xhigh"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		return &rigReply{
			Before: []string{`{"type":"model_changed"}`, `{"type":"thinking_level_changed","thinkingLevel":"high","configured":"auto"}`},
			Data:   json.RawMessage(`{"id":"mock-model-3","provider":"mock","reasoning":true}`),
		}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-3", agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel), "omp keeps its auto, so none is sent")
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, r.sink.LastSettingsRefresh().Effort)
}

// A refused Auto takes the existing failure path: a restart, with the prior level in place
// until it runs. Auto is never reported for a level that omp did not take.
func TestUpdateSettingsRestartsForARefusedAuto(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandSetThinkingLevel {
			return &rigReply{Error: "busy"}
		}
		return nil
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, r.waitForCommand(CommandSetThinkingLevel, 1)[0].Payload["level"])
	assert.Equal(t, "high", r.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
	assert.Zero(t, r.sink.SettingsRefreshCount())
}

// A model switch that states no effort leaves the level to omp, which keeps its level and
// clamps it to the new model. The level that omp reports is the selection.
func TestUpdateSettingsLetsOmpKeepItsLevelOnASwitchWithoutEffort(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.applyAvailableModels(json.RawMessage(reasoningModels)))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = "xhigh"
	r.agent.effectiveThinking = "xhigh"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		return &rigReply{
			Before: []string{`{"type":"model_changed"}`, `{"type":"thinking_level_changed","thinkingLevel":"high"}`},
			Data:   json.RawMessage(`{"id":"mock-model-3","provider":"mock","reasoning":true}`),
		}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-3"})
	require.True(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel))
	assert.Empty(t, result.ConfirmedOptions()[agent.OptionIDEffort], "the new model lacks xhigh, so the held level is dropped")
	effort := groupByID(r.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Equal(t, "high", effort.GetObservedValue(), "the level that omp runs is observed")
	assert.Empty(t, r.sink.LastSettingsRefresh().Effort)
}

// A held level that the new model offers stays chosen on a switch whose request states no effort.
func TestUpdateSettingsKeepsAnOfferedLevelOnASwitchWithoutEffort(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.agent.applyAvailableModels(json.RawMessage(reasoningModels)))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = "low"
	r.agent.effectiveThinking = "low"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetModel {
			return nil
		}
		return &rigReply{Data: json.RawMessage(`{"id":"mock-model-3","provider":"mock","reasoning":true}`)}
	})

	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-3"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
}

// The effort group reports the selection as its current value, and the level that omp is
// configured to as the observed value only while nobody chose an effort.
func TestOptionGroupsReportTheConfiguredLevelOfAnUnsetEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		selection, configured, current, observed string
	}{
		{selection: "", configured: agent.EffortAuto, current: "", observed: agent.EffortAuto},
		{selection: "", configured: "low", current: "", observed: "low"},
		{selection: "high", configured: "high", current: "high", observed: ""},
		{selection: agent.EffortAuto, configured: agent.EffortAuto, current: agent.EffortAuto, observed: ""},
	} {
		t.Run(tc.selection+"/"+tc.configured, func(t *testing.T) {
			t.Parallel()
			r := withCatalog(newRig(t))
			r.emit(`{"type":"thinking_level_changed","thinkingLevel":"medium","configured":"` + tc.configured + `"}`)
			r.agent.Mu.Lock()
			r.agent.thinkingLevel = tc.selection
			r.agent.Mu.Unlock()

			effort := groupByID(r.agent.OptionGroups(), agent.OptionIDEffort)
			assert.Equal(t, tc.current, effort.GetCurrentValue())
			assert.Equal(t, tc.observed, effort.GetObservedValue())
		})
	}
}

// ompRefreshRecorder records each settings refresh as the agent sent it. The Worker merges a
// refresh as a delta: an empty value deletes the stored option, and an absent key keeps it. So a
// test must tell an absent effort from an empty one, which agenttest.ControlSink cannot.
type ompRefreshRecorder struct {
	*agenttest.ControlSink
	mu        sync.Mutex
	refreshes []optionmap.Map
}

func (r *ompRefreshRecorder) PersistSettingsRefresh(refresh optionmap.Map) {
	r.mu.Lock()
	r.refreshes = append(r.refreshes, refresh.Clone())
	r.mu.Unlock()
	r.ControlSink.PersistSettingsRefresh(refresh)
}

// An effort that nobody chose is absent from every refresh: an empty effort would delete a level
// that the Worker stored for a request before it called the agent.
func TestUnsetEffortPublishesNoEmptyEffort(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	recorder := &ompRefreshRecorder{ControlSink: r.sink}
	r.agent.sink = agent.NewModelProgressResetSink(agent.NewProviderServices(recorder))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = ""
	r.agent.Mu.Unlock()

	r.emit(`{"type":"thinking_level_changed","thinkingLevel":"high","configured":"auto"}`)
	r.emit(`{"type":"config_update","model":{"id":"mock-model-2","provider":"mock"},"thinkingLevel":"low"}`)

	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	require.Len(t, recorder.refreshes, 2)
	for index, refresh := range recorder.refreshes {
		_, stated := refresh[agent.OptionIDEffort]
		assert.False(t, stated, "refresh %d states the effort of an unset selection: %v", index, refresh)
	}
}

// A level that a slash command sets moves the observed level of an unset effort, and the
// selection stays unset.
func TestConfigUpdateObservesTheLevelOfAnUnsetEffort(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = ""
	r.agent.Mu.Unlock()

	r.emit(`{"type":"config_update","thinkingLevel":"low"}`)

	require.Equal(t, 1, r.sink.SettingsRefreshCount())
	assert.Empty(t, r.sink.LastSettingsRefresh().Effort)
	effort := groupByID(r.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Equal(t, "low", effort.GetObservedValue())
}

func TestUpdateSettingsFromAutoToALevelAppliesLive(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = agent.EffortAuto
	r.agent.effectiveThinking = "medium"
	r.agent.Mu.Unlock()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandSetThinkingLevel {
			return nil
		}
		return &rigReply{Before: []string{`{"type":"thinking_level_changed","thinkingLevel":"low"}`}}
	})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
}

func TestUpdateSettingsRestartsForAnApprovalMode(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeAlwaysAsk})
	assert.False(t, result.AppliedLive)
	assert.Contains(t, result.Settlements, agent.OptionIDPermissionMode)

	same := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: "write"})
	assert.True(t, same.AppliedLive, "the running mode needs no restart")
}

func TestUpdateSettingsRestartsWhenTheModelSwitchFails(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandSetModel {
			return &rigReply{Error: "Model not found: mock/does-not-exist"}
		}
		return nil
	})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/does-not-exist", agent.OptionIDEffort: "low"})
	assert.False(t, result.AppliedLive)
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel), "nothing more is tried once the model failed")
	assert.Equal(t, "mock/mock-model", r.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDModel], "the running values stay")
}

func TestUpdateSettingsRestoresAPartialApply(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.respond(func(command recordedCommand) *rigReply {
		switch command.Type {
		case CommandSetModel:
			return &rigReply{Data: json.RawMessage(`{"id":"mock-model-2","provider":"mock"}`)}
		case CommandSetThinkingLevel:
			return &rigReply{Error: "busy"}
		}
		return nil
	})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/mock-model-2", agent.OptionIDEffort: "low"})
	assert.False(t, result.AppliedLive)
	snapshot := r.agent.SettingsSnapshot().ConfirmedOptions()
	assert.Equal(t, "mock/mock-model", snapshot[agent.OptionIDModel], "no half-applied mix is observable before the restart")
	assert.Equal(t, "high", snapshot[agent.OptionIDEffort])
}

// A request that states the running values changes nothing, so it sends omp no
// command.
func TestUpdateSettingsWithTheRunningValuesSendsNothing(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	for _, options := range []optionmap.Map{
		{},
		{agent.OptionIDModel: "mock/mock-model", agent.OptionIDEffort: "high", agent.OptionIDPermissionMode: "write"},
	} {
		result := r.agent.UpdateSettings(options)
		assert.True(t, result.AppliedLive)
	}
	assert.Empty(t, r.commandsOfType(CommandSetModel))
	assert.Empty(t, r.commandsOfType(CommandSetThinkingLevel))
}

// omp answers set_model with the model it settled on, which can differ from the
// request: an alias, or a provider it resolved another way. The agent records
// omp's answer.
func TestApplyModelRecordsTheModelOmpSettledOn(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandSetModel {
			return &rigReply{Data: json.RawMessage(`{"id":"mock-model-2","provider":"mock","name":"Mock Model Two"}`)}
		}
		return nil
	})
	require.NoError(t, r.agent.applyModel("mock/two", r.agent.APITimeout()))
	assert.Equal(t, "two", r.waitForCommand(CommandSetModel, 1)[0].Payload["modelId"])
	r.agent.Mu.Lock()
	assert.Equal(t, "mock/mock-model-2", r.agent.model)
	r.agent.Mu.Unlock()

	// An answer that states no model leaves the request as the running model.
	r.respond(nil)
	require.NoError(t, r.agent.applyModel("mock/mock-model", r.agent.APITimeout()))
	r.agent.Mu.Lock()
	defer r.agent.Mu.Unlock()
	assert.Equal(t, "mock/mock-model", r.agent.model)
}

func TestApplyModelFindsTheProviderInTheCatalog(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	require.NoError(t, r.agent.applyModel("mock-model-2", r.agent.APITimeout()))
	command := r.waitForCommand(CommandSetModel, 1)[0]
	assert.Equal(t, "mock", command.Payload["provider"])
	assert.Equal(t, "mock-model-2", command.Payload["modelId"])

	assert.ErrorContains(t, r.agent.applyModel("unknown-model", r.agent.APITimeout()), "states no provider")
}

func TestThinkingLevelChanged(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		current   string
		frame     string
		want      string
		effective string
		published bool
	}{
		{name: "a clamped level", current: "high", frame: `{"type":"thinking_level_changed","thinkingLevel":"xhigh"}`, want: "xhigh", effective: "xhigh", published: true},
		{name: "a model with no thinking", current: "high", frame: `{"type":"thinking_level_changed"}`, want: "off", effective: "off", published: true},
		{name: "omp's own auto", current: "high", frame: `{"type":"thinking_level_changed","thinkingLevel":"high","configured":"auto"}`, want: agent.EffortAuto, effective: "high", published: true},
		{name: "the level it already runs", current: "high", frame: `{"type":"thinking_level_changed","thinkingLevel":"high"}`, want: "high", effective: "high"},
		{name: "the level of one prompt keeps Auto", current: agent.EffortAuto, frame: `{"type":"thinking_level_changed","thinkingLevel":"low","configured":"auto","resolved":"low"}`, want: agent.EffortAuto, effective: "low"},
		{name: "a level that omp runs outside its auto replaces Auto", current: agent.EffortAuto, frame: `{"type":"thinking_level_changed","thinkingLevel":"medium"}`, want: "medium", effective: "medium", published: true},
		{name: "omp's own auto stays unchosen", current: "", frame: `{"type":"thinking_level_changed","thinkingLevel":"high","configured":"auto"}`, want: "", effective: "high", published: true},
		{name: "a level stays unchosen", current: "", frame: `{"type":"thinking_level_changed","thinkingLevel":"low"}`, want: "", effective: "low", published: true},
		{name: "a garbled frame changes nothing", current: "high", frame: `{"type":"thinking_level_changed","thinkingLevel":7}`, want: "high", effective: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.agent.Mu.Lock()
			r.agent.thinkingLevel = tc.current
			r.agent.Mu.Unlock()
			r.emit(tc.frame)
			r.agent.Mu.Lock()
			got, effective := r.agent.thinkingLevel, r.agent.effectiveThinking
			r.agent.Mu.Unlock()
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.effective, effective)
			if tc.published {
				assert.Equal(t, tc.want, r.sink.LastSettingsRefresh().Effort)
				assert.Equal(t, "write", r.sink.LastSettingsRefresh().PermissionMode, "every axis rides along")
			} else {
				assert.Zero(t, r.sink.SettingsRefreshCount())
			}
		})
	}
}

func TestConfigUpdateFoldsASlashCommandBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"config_update","model":{"id":"mock-model-2","provider":"mock"},"thinkingLevel":"low"}`)
	refresh := r.sink.LastSettingsRefresh()
	assert.Equal(t, "mock/mock-model-2", refresh.Model)
	assert.Equal(t, "low", refresh.Effort)

	count := r.sink.SettingsRefreshCount()
	r.emit(`{"type":"config_update","model":{"id":"mock-model-2","provider":"mock"},"thinkingLevel":"low"}`)
	assert.Equal(t, count, r.sink.SettingsRefreshCount(), "an unchanged report publishes nothing")
}

// While the reader runs on Auto, a level that a slash command set is omp's own
// business: it moves the effective level, and the reader's choice stays Auto.
func TestConfigUpdateKeepsTheReadersAuto(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.Mu.Lock()
	r.agent.thinkingLevel = agent.EffortAuto
	r.agent.Mu.Unlock()

	r.emit(`{"type":"config_update","thinkingLevel":"low"}`)
	assert.Zero(t, r.sink.SettingsRefreshCount(), "nothing the reader chose moved")
	r.agent.Mu.Lock()
	assert.Equal(t, agent.EffortAuto, r.agent.thinkingLevel)
	assert.Equal(t, "low", r.agent.effectiveThinking)
	r.agent.Mu.Unlock()

	r.emit(`{"type":"config_update","model":{"id":"mock-model-2","provider":"mock"},"thinkingLevel":"high"}`)
	refresh := r.sink.LastSettingsRefresh()
	assert.Equal(t, "mock/mock-model-2", refresh.Model)
	assert.Equal(t, agent.EffortAuto, refresh.Effort)
}

func TestConfigUpdateWithNothingToFoldChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		`{"type":"config_update"}`,
		`{"type":"config_update","model":{"id":"","provider":"mock"}}`,
		`{"type":"config_update","model":7}`,
	)
	assert.Zero(t, r.sink.SettingsRefreshCount())
	r.agent.Mu.Lock()
	defer r.agent.Mu.Unlock()
	assert.Equal(t, "mock/mock-model", r.agent.model)
	assert.Equal(t, "high", r.agent.thinkingLevel)
}

// A get_state that reports another session -- an extension replaced it -- moves
// the resume handle.
func TestAModelChangeThatReportsANewSessionMovesTheHandle(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandGetState {
			return nil
		}
		return &rigReply{Data: json.RawMessage(`{"model":{"id":"mock-model","provider":"mock"},"thinkingLevel":"high","sessionId":"s-new","sessionFile":"/sessions/s-new.jsonl"}`)}
	})
	r.emit(`{"type":"model_changed"}`)
	waitFor(t, func() bool { return r.sink.SessionIDCount() > 0 && r.sink.LastResumeHandle() != "" })
	assert.Equal(t, "s-new", r.sink.LastSessionID())
	assert.Equal(t, "/sessions/s-new.jsonl", r.sink.LastResumeHandle())
	assert.Zero(t, r.sink.SettingsRefreshCount(), "the model and the level did not move")
}

// A read that fails leaves the refresher free for the next frame.
func TestAFailedStateRefreshAllowsTheNextOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandGetState {
			return &rigReply{Error: "busy"}
		}
		return nil
	})
	r.emit(`{"type":"model_changed"}`)
	r.waitForCommand(CommandGetState, 1)
	waitFor(t, func() bool {
		r.agent.stateRefresh.mu.Lock()
		defer r.agent.stateRefresh.mu.Unlock()
		return !r.agent.stateRefresh.running
	})
	assert.Zero(t, r.sink.SettingsRefreshCount())

	r.emit(`{"type":"model_changed"}`)
	r.waitForCommand(CommandGetState, 2)
}

func TestAModelChangeRefreshesTheState(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandGetState {
			return nil
		}
		return &rigReply{Data: json.RawMessage(`{"model":{"id":"mock-model-2","provider":"mock"},"sessionId":"01a0cf77-9ae4-72d8-9a42-665c431d3beb","sessionFile":"/sessions/2026-09-23T18-11-57-284Z_01a0cf77-9ae4-72d8-9a42-665c431d3beb.jsonl"}`)}
	})
	r.emit(`{"type":"model_changed"}`)
	waitFor(t, func() bool {
		return r.sink.SettingsRefreshCount() > 0 && r.sink.LastSettingsRefresh().Model == "mock/mock-model-2"
	})
	assert.Equal(t, "off", r.sink.LastSettingsRefresh().Effort, "the state states no level for a model that does not reason")
	assert.Zero(t, r.sink.SessionIDCount(), "the session did not change")
}

func TestStateRefresherCoalesces(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	release := make(chan struct{})
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandGetState {
			<-release
		}
		return nil
	})
	r.emit(`{"type":"model_changed"}`, `{"type":"model_changed"}`, `{"type":"model_changed"}`)
	r.waitForCommand(CommandGetState, 1)
	close(release)
	r.waitForCommand(CommandGetState, 2)
	waitFor(t, func() bool {
		r.agent.stateRefresh.mu.Lock()
		defer r.agent.stateRefresh.mu.Unlock()
		return !r.agent.stateRefresh.running
	})
	assert.Len(t, r.commandsOfType(CommandGetState), 2, "the frames during a read ask for ONE more read")

	r.agent.stateRefresh.stop()
	r.emit(`{"type":"model_changed"}`)
	assert.Len(t, r.commandsOfType(CommandGetState), 2, "a stopped refresher reads nothing")
}

// A stop during a read drops the read that a frame asked for meanwhile: the
// stopped agent has no settings left to refresh.
func TestAStopDropsTheQueuedStateRefresh(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	release := make(chan struct{})
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandGetState {
			<-release
		}
		return nil
	})
	r.emit(`{"type":"model_changed"}`)
	r.waitForCommand(CommandGetState, 1)
	r.emit(`{"type":"model_changed"}`)

	r.agent.stateRefresh.stop()
	close(release)
	waitFor(t, func() bool {
		r.agent.stateRefresh.mu.Lock()
		defer r.agent.stateRefresh.mu.Unlock()
		return !r.agent.stateRefresh.running
	})
	assert.Len(t, r.commandsOfType(CommandGetState), 1)
}

func TestFallbackModelIsNotPersisted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"retry_fallback_applied","from":"mock/mock-model","to":"mock/fallback","role":"default"}`)
	r.agent.applyRefreshedState(json.RawMessage(`{"model":{"provider":"mock","id":"fallback"},"thinkingLevel":"low"}`))
	require.Positive(t, r.sink.SettingsRefreshCount())
	assert.Equal(t, "mock/mock-model", r.sink.LastSettingsRefresh().Model)
	assert.Equal(t, "mock/mock-model", groupByID(r.agent.OptionGroups(), agent.OptionIDModel).GetCurrentValue())
	require.Len(t, r.sink.PersistedNotifications(), 1)
}

func TestRestoredPrimaryClearsTheFallback(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"retry_fallback_applied","from":"mock/mock-model","to":"mock/fallback","role":"default"}`)
	r.agent.applyRefreshedState(json.RawMessage(`{"model":{"provider":"mock","id":"fallback"}}`))
	r.agent.applyRefreshedState(json.RawMessage(`{"model":{"provider":"mock","id":"mock-model"}}`))
	// A later explicit selection of the former fallback must become the primary.
	r.agent.applyRefreshedState(json.RawMessage(`{"model":{"provider":"mock","id":"fallback"}}`))
	assert.Equal(t, "mock/fallback", r.sink.LastSettingsRefresh().Model)
}

func TestOhMyPiRefreshedStateHandleUpdatePreservesOpenSpans(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	initialID := r.agent.sessionID
	r.sink.UpdateSessionID(initialID)
	r.sink.UpdateSessionHandle(r.agent.sessionFile)
	r.sink.OpenSpan("tool-1", "")

	// Same sessionID with a relocated sessionFile updates resume handle and preserves open tool spans.
	r.agent.applyRefreshedState(json.RawMessage(`{"sessionId":"` + initialID + `","sessionFile":"/sessions/moved-state.jsonl"}`))
	assert.Equal(t, initialID, r.sink.LastSessionID())
	assert.Equal(t, "/sessions/moved-state.jsonl", r.sink.LastResumeHandle())
	assert.Equal(t, []agenttest.SpanOpen{{SpanID: "tool-1"}}, r.probeOpenSpans())

	// New sessionID replaces the session and resets open tool spans.
	r.agent.applyRefreshedState(json.RawMessage(`{"sessionId":"session-2","sessionFile":"/sessions/session-2.jsonl"}`))
	assert.Equal(t, "session-2", r.sink.LastSessionID())
	assert.Equal(t, "/sessions/session-2.jsonl", r.sink.LastResumeHandle())
	assert.Empty(t, r.probeOpenSpans())
}
