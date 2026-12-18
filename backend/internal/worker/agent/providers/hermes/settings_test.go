package hermes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func group(groups []*leapmuxv1.AvailableOptionGroup, id string) *leapmuxv1.AvailableOptionGroup {
	for _, group := range groups {
		if group.GetId() == id {
			return group
		}
	}
	return nil
}

func TestObservedEffortRefreshesOnlyTheCatalog(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	before, stored := r.sink.StatusActiveCount(), r.sink.SettingsRefreshCount()
	r.emit("session.info", "", object{"reasoning_effort": "high"})
	assert.Equal(t, "high", group(r.agent.OptionGroups(), agent.OptionIDEffort).GetObservedValue())
	assert.Equal(t, before+1, r.sink.StatusActiveCount())
	assert.Equal(t, stored, r.sink.SettingsRefreshCount())
}

func TestOptionGroupsFollowTheModel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	groups := r.agent.OptionGroups()
	assert.Equal(t, "acme/fast-1", group(groups, agent.OptionIDModel).GetCurrentValue())
	effort := group(groups, agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue(), "nobody chose an effort")
	assert.Equal(t, "medium", effort.GetObservedValue())
	assert.Equal(t, []string{"auto", "high", "medium", "low", "none"}, agenttest.OptionIDs(effort.GetOptions()))
	assert.Equal(t, "off", group(groups, contracts.HermesOptionFastMode).GetCurrentValue())
	assert.Equal(t, "ask", group(groups, agent.OptionIDPermissionMode).GetCurrentValue())

	r.gateway.reply(methodSessionMutate, object{"revision": 2, "execution_generation": 1})
	result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
	assert.Equal(t, "acme/plain-1", result.SurfacedOptions[agent.OptionIDModel])
	groups = r.agent.OptionGroups()
	assert.Nil(t, group(groups, contracts.HermesOptionFastMode), "the model has no fast mode")
	assert.Nil(t, group(groups, agent.OptionIDEffort), "the model has no reasoning")
}

// Hermes keeps the level of a session over a change of its model.
func TestAModelWithoutTheChosenEffortReturnsItToTheProfile(t *testing.T) {
	t.Parallel()
	for effort, sent := range map[string][]any{
		"low":            {object{"effort": "low"}, object{"model": "plain-1", "provider": "acme"}, object{"effort": nil}},
		agent.EffortAuto: {object{"effort": nil}, object{"model": "plain-1", "provider": "acme"}},
	} {
		t.Run(effort, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.reply(methodSessionMutate, object{"revision": 2, "execution_generation": 1})
			r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: effort})
			result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			var payloads []any
			for _, mutation := range r.gateway.called(methodSessionMutate) {
				payloads = append(payloads, mutation["payload"])
			}
			assert.Equal(t, sent, payloads)
			assert.Empty(t, r.errorTexts())
		})
	}
}

func TestUpdateSettingsSendsEachChangeOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.replyOnce(methodSessionMutate, object{"revision": 2, "execution_generation": 1}, object{"revision": 3, "execution_generation": 2})
	result := r.agent.UpdateSettings(optionmap.Map{
		agent.OptionIDModel: "acme/fast-1", agent.OptionIDEffort: "low", agent.OptionIDPermissionMode: "yolo", contracts.HermesOptionFastMode: "on",
	})
	mutations := r.gateway.called(methodSessionMutate)
	require.Len(t, mutations, 1, "the session has the model already")
	assert.Equal(t, "reasoning", mutations[0]["operation"])
	assert.Equal(t, object{"effort": "low"}, mutations[0]["payload"])
	assert.EqualValues(t, 1, mutations[0]["expected_revision"])
	assert.EqualValues(t, 0, mutations[0]["expected_generation"])
	assert.NotEmpty(t, mutations[0]["request_id"])
	assert.Equal(t, []map[string]any{
		{"session_id": testSession, "key": "yolo", "value": "1"}, {"session_id": testSession, "key": "service_tier", "value": "fast"},
	}, r.gateway.called(methodConfigSet))
	assert.Equal(t, optionmap.Map{
		agent.OptionIDModel: "acme/fast-1", agent.OptionIDEffort: "low", agent.OptionIDPermissionMode: "yolo", contracts.HermesOptionFastMode: "on",
	}, result.SurfacedOptions)

	r.agent.UpdateSettings(result.SurfacedOptions)
	assert.Len(t, r.gateway.called(methodSessionMutate), 1, "equal settings send nothing")
	assert.Len(t, r.gateway.called(methodConfigSet), 2)

	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto, agent.OptionIDPermissionMode: "ask", contracts.HermesOptionFastMode: "off"})
	mutations = r.gateway.called(methodSessionMutate)
	require.Len(t, mutations, 2)
	assert.Equal(t, object{"effort": nil}, mutations[1]["payload"], "null returns the session to the default of the profile")
	assert.EqualValues(t, 2, mutations[1]["expected_revision"])
	assert.Equal(t, "0", r.gateway.called(methodConfigSet)[2]["value"])
	assert.Equal(t, "normal", r.gateway.called(methodConfigSet)[3]["value"])
	assert.Empty(t, r.errorTexts())
}

func TestASettingThatHermesDoesNotTakeIsReported(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		options optionmap.Map
		prepare func(g *fakeGateway)
		want    string
	}{
		"a model without its provider": {options: optionmap.Map{agent.OptionIDModel: "plain"}, want: "needs its provider"},
		"a model that Hermes refuses": {
			options: optionmap.Map{agent.OptionIDModel: "acme/gone"}, want: "unknown_model",
			prepare: func(g *fakeGateway) { g.refuse(methodSessionMutate, "unknown_model") },
		},
		"an effort that the model lacks": {options: optionmap.Map{agent.OptionIDEffort: "ultra"}, want: `does not offer the effort "ultra"`},
		"an unknown mode":                {options: optionmap.Map{agent.OptionIDPermissionMode: "smart"}, want: `no Hermes mode "smart"`},
		"an unknown fast mode":           {options: optionmap.Map{contracts.HermesOptionFastMode: "maybe"}, want: "neither on nor off"},
		"a refused mode": {
			options: optionmap.Map{agent.OptionIDPermissionMode: "yolo"}, want: "managed",
			prepare: func(g *fakeGateway) { g.refuse(methodConfigSet, "managed") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if tc.prepare != nil {
				tc.prepare(r.gateway)
			}
			before := r.agent.SettingsSnapshot().SurfacedOptions
			result := r.agent.UpdateSettings(tc.options)
			assert.Equal(t, before, result.SurfacedOptions, "the setting did not change")
			require.Len(t, r.errorTexts(), 1)
			assert.Contains(t, r.errorTexts()[0], tc.want)
		})
	}
}

func TestFastModeNeedsAModelThatOffersIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodSessionMutate, object{})
	r.agent.UpdateSettings(optionmap.Map{contracts.HermesOptionFastMode: "on"})
	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
	r.agent.UpdateSettings(optionmap.Map{contracts.HermesOptionFastMode: "on"})
	require.Len(t, r.errorTexts(), 1)
	assert.Contains(t, r.errorTexts()[0], "no fast mode")
	assert.Len(t, r.gateway.called(methodConfigSet), 1)
}

// Hermes asks before some models, for example about the cost. Nothing changes
// until the client sends the confirmation.
func TestAModelThatNeedsAConfirmation(t *testing.T) {
	t.Parallel()
	t.Run("confirmed", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.gateway.replyOnce(methodSessionMutate,
			object{"status": "confirmation_required", "confirm": "token", "confirm_message": "This model is expensive."}, object{"revision": 2})
		result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
		assert.Equal(t, "acme/plain-1", result.SurfacedOptions[agent.OptionIDModel])
		mutations := r.gateway.called(methodSessionMutate)
		require.Len(t, mutations, 2)
		assert.Equal(t, object{"model": "plain-1", "provider": "acme", "confirm": "token"}, mutations[1]["payload"])
		r.expectWarning("This model is expensive.")
	})
	t.Run("a stored model", func(t *testing.T) {
		t.Parallel()
		gateway := newFakeGateway(t)
		gateway.replyOnce(methodSessionMutate, object{"confirm": "token", "confirm_message": "This model is expensive."}, object{"revision": 2})
		r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession), Options: optionmap.Map{agent.OptionIDModel: "acme/plain-1"}})
		assert.Equal(t, "acme/plain-1", r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel])
		r.expectWarning("This model is expensive.")
	})
	t.Run("asked again", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.gateway.reply(methodSessionMutate, object{"confirm": "token"})
		result := r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
		assert.Equal(t, "acme/fast-1", result.SurfacedOptions[agent.OptionIDModel])
		assert.Len(t, r.errorTexts(), 1)
	})
}

func TestAChangeWithOldCountersIsSentAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answers []any
		sent    int
		failed  bool
	}{
		"once":            {[]any{fakeRefusal{reasonRevisionConflict}, object{}}, 2, false},
		"a new turn":      {[]any{fakeRefusal{reasonStaleGeneration}, object{}}, 2, false},
		"always refused":  {[]any{fakeRefusal{reasonRevisionConflict}}, 2, true},
		"another refusal": {[]any{fakeRefusal{"session_busy"}}, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.gateway.replyOnce(methodSessionMutate, tc.answers...)
			r.gateway.reply(methodSessionResume, snapshotWith(object{"revision": 9, "execution_generation": 8}))
			r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
			mutations := r.gateway.called(methodSessionMutate)
			require.Len(t, mutations, tc.sent)
			if tc.sent == 2 {
				assert.EqualValues(t, 9, mutations[1]["expected_revision"])
				assert.EqualValues(t, 8, mutations[1]["expected_generation"])
			}
			assert.Equal(t, tc.failed, len(r.errorTexts()) == 1)
		})
	}
}

// Another client of the session can change each setting.
func TestSessionInfoUpdatesTheSettings(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodSessionMutate, object{})
	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
	refreshes := r.sink.SettingsRefreshCount()
	r.emit("session.info", "", object{"model": "fast-1", "provider": "acme", "reasoning_effort": "low", "yolo": false, "service_tier": ""})
	r.emit("session.info", "", object{"running": true, "pending": []any{}})
	assert.Equal(t, refreshes, r.sink.SettingsRefreshCount(), "nothing changed")
	assert.Equal(t, "low", r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])

	r.gateway.replySwitches("1", serviceTierFast)
	r.emit("session.info", "", object{"reasoning_effort": "high", "yolo": true, "service_tier": "priority"})
	assert.Greater(t, r.sink.SettingsRefreshCount(), refreshes)
	r.settle()
	assert.Equal(t, "yolo", r.sink.PermissionMode())
	options := r.agent.SettingsSnapshot().SurfacedOptions
	assert.NotContains(t, options, agent.OptionIDEffort, "the choice of LeapMux no longer holds")
	assert.Equal(t, "on", options[contracts.HermesOptionFastMode])
	assert.Equal(t, "high", group(r.agent.OptionGroups(), agent.OptionIDEffort).GetObservedValue())

	r.emit("session.info", "", "not an object")
	r.emit("session.info", "", object{"model": "plain-1", "provider": ""})
	assert.Equal(t, "acme/fast-1", r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel], "a model without its provider is no model")
}

// Hermes states YOLO for the whole life of a session that was created with it.
func TestASessionThatWasCreatedWithYolo(t *testing.T) {
	t.Parallel()
	claim := object{"info": object{"model": "fast-1", "provider": "acme", "yolo": true, "service_tier": "priority"}}
	for name, tc := range map[string]struct {
		yolo, tier any
		mode, fast string
	}{
		"that a client turned off": {yolo: "0", tier: "normal", mode: "ask", fast: "off"},
		"that is still on":         {yolo: "1", tier: "fast", mode: "yolo", fast: "on"},
		"without an answer":        {yolo: fakeRefusal{"busy"}, tier: fakeRefusal{"busy"}, mode: "", fast: "off"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeGateway(t)
			gateway.reply(methodSessionResume, snapshotWith(claim))
			gateway.replySwitches(tc.yolo, tc.tier)
			r := newRigWith(t, gateway, agent.Options{Session: agent.ResumeSession(testSession)})
			check := func() {
				options := r.agent.SettingsSnapshot().SurfacedOptions
				assert.Equal(t, tc.mode, options[agent.OptionIDPermissionMode])
				assert.Equal(t, tc.fast, options[contracts.HermesOptionFastMode])
			}
			check()
			r.emit("session.info", "", claim["info"])
			r.settle()
			check()
			assert.Equal(t, map[string]any{"session_id": testSession, "key": "yolo"}, gateway.called(methodConfigGet)[0])
		})
	}
}

// An event can wait while LeapMux changes the setting that it states.
func TestAnOldSessionInfoChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.reply(methodSessionMutate, object{"revision": 7})
	r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low", agent.OptionIDPermissionMode: "yolo"})
	r.gateway.replySwitches("1", serviceTierNormal)
	r.emit("session.info", "", object{"revision": 6, "model": "plain-1", "provider": "acme", "reasoning_effort": "medium", "yolo": false})
	r.settle()
	options := r.agent.SettingsSnapshot().SurfacedOptions
	assert.Equal(t, "acme/fast-1", options[agent.OptionIDModel])
	assert.Equal(t, "low", options[agent.OptionIDEffort])
	assert.Equal(t, "yolo", options[agent.OptionIDPermissionMode])

	r.emit("session.info", "", object{"revision": 7, "reasoning_effort": "medium"})
	assert.NotContains(t, r.agent.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort, "the same revision states a newer value")
}

// Hermes keeps the route of a running turn, and changes it before the next prompt.
func TestASettingThatChangesDuringATurn(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) *rig {
		r := newRig(t)
		admission := r.prompt("Work.")
		r.gateway.reply(methodSessionMutate, object{"status": "deferred", "revision": 4})
		r.agent.UpdateSettings(optionmap.Map{agent.OptionIDModel: "acme/plain-1"})
		r.emit("session.info", admission, object{"revision": 4, "model": "fast-1", "provider": "acme"})
		assert.Equal(t, "acme/plain-1", r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel], "the event states the model of the turn that runs")
		r.finish(admission, "completed", nil)
		return r
	}
	modelOf := func(r *rig) string { return r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel] }

	t.Run("applies before the next prompt", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.emit("session.updated", "", object{"operation": "model", "revision": 5})
		r.emit("session.info", "", object{"revision": 5, "model": "plain-1", "provider": "acme"})
		assert.Equal(t, "acme/plain-1", modelOf(r))
		r.emit("session.info", "", object{"revision": 6, "model": "fast-1", "provider": "acme"})
		assert.Equal(t, "acme/fast-1", modelOf(r), "another client can change the model again")
		assert.Empty(t, r.errorTexts())
	})
	t.Run("is refused", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.emit("session.updated", "", object{"operation": "model", "status": "refused", "reason": "no_credential", "target_model": "plain-1", "model": "fast-1", "provider": "acme"})
		assert.Equal(t, "acme/fast-1", modelOf(r))
		require.Len(t, r.errorTexts(), 1)
		assert.Contains(t, r.errorTexts()[0], "plain-1: no_credential")
	})
	t.Run("a later confirmation replaces the first", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.agent.opMu.Lock()
		r.emit("session.updated", "", object{"operation": "model", "confirm": "old"})
		r.gateway.reply(methodSessionMutate, object{"status": "deferred", "revision": 5})
		err := r.agent.applyModel(t.Context(), "acme/fast-1")
		r.emit("session.updated", "", object{"operation": "model", "confirm": "current"})
		r.gateway.reply(methodSessionMutate, object{"revision": 6})
		r.agent.opMu.Unlock()
		require.NoError(t, err)
		r.settle()
		calls := r.gateway.called(methodSessionMutate)
		require.Len(t, calls, 3)
		assert.Equal(t, object{"model": "fast-1", "provider": "acme", "confirm": "current"}, calls[2]["payload"])
	})
	t.Run("needs a confirmation", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.gateway.reply(methodSessionMutate, object{"revision": 5})
		ask := object{"operation": "model", "status": "confirmation_required", "confirm": "token", "confirm_message": "This model is expensive."}
		r.emit("session.updated", "", ask)
		r.settle()
		mutations := r.gateway.called(methodSessionMutate)
		require.Len(t, mutations, 2)
		assert.Equal(t, object{"model": "plain-1", "provider": "acme", "confirm": "token"}, mutations[1]["payload"])
		r.expectWarning("This model is expensive.")
		r.emit("session.updated", "", ask)
		r.settle()
		assert.Len(t, r.gateway.called(methodSessionMutate), 2, "the change does not wait any more")
		assert.Empty(t, r.errorTexts())
	})
	t.Run("needs a confirmation that Hermes does not take", func(t *testing.T) {
		t.Parallel()
		r := start(t)
		r.gateway.reply(methodSessionMutate, object{"confirm": "another"})
		r.emit("session.updated", "", object{"operation": "model", "confirm": "token", "confirm_message": "This model is expensive."})
		r.settle()
		require.Len(t, r.errorTexts(), 1)
		assert.Contains(t, r.errorTexts()[0], "still needs a confirmation")
	})
	t.Run("an effort", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		effortOf := func() string { return r.agent.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort] }
		admission := r.prompt("Work.")
		r.gateway.reply(methodSessionMutate, object{"status": "deferred", "revision": 4})
		r.agent.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
		r.emit("session.info", admission, object{"revision": 4, "reasoning_effort": "medium"})
		assert.Equal(t, "low", effortOf())
		r.emit("session.updated", "", object{"operation": "reasoning", "revision": 5})
		r.emit("session.info", "", object{"revision": 5, "reasoning_effort": "low"})
		assert.Equal(t, "low", effortOf())
		r.emit("session.info", "", object{"revision": 6, "reasoning_effort": "high"})
		assert.Empty(t, effortOf(), "another client can change the level again")
	})
}

func TestAnAutomaticEffortKeepsTheChoice(t *testing.T) {
	t.Parallel()
	level, wire := "", "xhigh"
	settings := sessionSettings{effort: agent.EffortAuto}
	settings.noteInfo(sessionInfo{ReasoningEffort: &level, ReasoningWire: &wire})
	assert.Equal(t, agent.EffortAuto, settings.effort)
	assert.Equal(t, "xhigh", settings.observed, "Hermes states the level that it sends")
}

func TestCountersNeverGoBack(t *testing.T) {
	t.Parallel()
	low, high := int64(2), int64(9)
	settings := sessionSettings{}
	settings.noteCounters(&high, &high)
	settings.noteCounters(&low, nil)
	assert.Equal(t, high, settings.revision)
	assert.Equal(t, high, settings.generation)
}

func TestStoredOptionsThatHermesRefusesDoNotStopTheStart(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	gateway.refuse(methodSessionMutate, "unknown_model")
	r := newRigWith(t, gateway, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "acme/plain-1", agent.OptionIDPermissionMode: "yolo"}})
	require.Len(t, r.errorTexts(), 1)
	assert.Contains(t, r.errorTexts()[0], "unknown_model")
	assert.Len(t, gateway.called(methodConfigSet), 1, "the other options still apply")
}
