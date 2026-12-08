//go:build unix

package copilot

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeCopilotRejectsAnUnavailableModel(t *testing.T) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
	})
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-model-validation", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
		Options:    optionmap.Map{agent.OptionIDModel: "probe-model"},
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	result := provider.UpdateSettings(optionmap.Map{agent.OptionIDModel: "missing-model"})
	require.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	require.Equal(t, "probe-model", provider.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel])
	result = provider.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model"})
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
}

// copilotEffortReadings are the two answers that session.model.getCurrent can give for a
// session that holds no effort override. Copilot 1.0.105 states that it reports "the level
// currently applied, when one is set", which reads both ways, so each effort test runs
// against both.
var copilotEffortReadings = []struct {
	name string
	// env configures the fake runtime.
	env []string
	// unpinned is the effort that the agent reports for a session that holds no override.
	unpinned string
}{
	{name: "the runtime reports no level", unpinned: ""},
	{name: "the runtime reports the default level", env: []string{"LEAPMUX_TEST_COPILOT_DEFAULT_EFFORT=medium"}, unpinned: "medium"},
}

// startEffortCopilot starts an agent on the fake runtime with options and the extra
// environment of the fake runtime. It returns the agent and the path of the log that
// records every request that the runtime receives.
func startEffortCopilot(t *testing.T, opts agent.Options, env ...string) (*Agent, string) {
	t.Helper()
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
		Env:     append([]string{"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath}, env...),
	})
	opts.AgentID, opts.WorkingDir, opts.Shell, opts.APITimeout = "native-effort", t.TempDir(), testutil.TestShell(), time.Second
	provider, err := startNativeCopilot(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	return provider.(*Agent), requestsPath
}

// copilotRequestsNamed returns the parameters of each recorded request of method, in the
// order that the runtime received them.
func copilotRequestsNamed(t *testing.T, requestsPath, method string) []map[string]any {
	t.Helper()
	var params []map[string]any
	for _, request := range readRecordedCopilotRequests(t, requestsPath) {
		if request.Method == method {
			params = append(params, request.Params)
		}
	}
	return params
}

// clearsEffort reports whether a session.model.switchTo states a null reasoningEffort,
// which clears the session's override so the model's default runs.
func clearsEffort(params map[string]any) bool {
	value, present := params["reasoningEffort"]
	return present && value == nil
}

// surfacedEffort is the effort that the agent reports.
func surfacedEffort(a *Agent) string {
	return a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort]
}

// A new agent states no effort, so the runtime's own default decides. The agent reports
// the level that the runtime reports, or no effort when it reports none, and never Auto:
// Auto is a choice that nobody made.
func TestNativeCopilotNewAgentStatesNoEffort(t *testing.T) {
	for _, reading := range copilotEffortReadings {
		t.Run(reading.name, func(t *testing.T) {
			a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model"}}, reading.env...)
			assert.Equal(t, reading.unpinned, surfacedEffort(a))
			created := copilotRequestsNamed(t, requests, "session.create")
			require.Len(t, created, 1)
			assert.NotContains(t, created[0], "reasoningEffort")
			for _, params := range copilotRequestsNamed(t, requests, "session.model.switchTo") {
				assert.NotContains(t, params, "reasoningEffort", "nothing states an effort for the new agent")
			}
			assert.Empty(t, copilotRequestsNamed(t, requests, "session.model.setReasoningEffort"))
		})
	}
}

// Auto clears the session's override with session.model.switchTo {reasoningEffort: null},
// live, so the model's own default runs. The runtime reports that default as a level or as
// nothing, so the agent keeps a record of its request and reports Auto while it holds, also
// in a later readback.
func TestNativeCopilotAutoAppliesLive(t *testing.T) {
	for _, reading := range copilotEffortReadings {
		t.Run(reading.name, func(t *testing.T) {
			a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"}}, reading.env...)
			require.Equal(t, "high", surfacedEffort(a))

			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto})
			require.True(t, result.AppliedLive)
			settlement := result.Settlements[agent.OptionIDEffort]
			require.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
			require.NotNil(t, settlement.Value)
			assert.Equal(t, agent.EffortAuto, *settlement.Value)
			assert.Equal(t, agent.EffortAuto, surfacedEffort(a))

			switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
			require.Len(t, switches, 1, "the model and Auto travel in one switch")
			assert.Equal(t, "probe-model", switches[0]["modelId"])
			assert.True(t, clearsEffort(switches[0]), "Auto clears the override")
			assert.Empty(t, copilotRequestsNamed(t, requests, "session.model.setReasoningEffort"))

			// A later readback keeps Auto: the runtime reports the default as a level or as
			// nothing, and neither replaces the choice.
			a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: copilotSafePermissionMode})
			assert.Equal(t, agent.EffortAuto, surfacedEffort(a))
		})
	}
}

// A request that changes the effort alone states Auto on the model that runs.
func TestNativeCopilotAutoWithoutAModelTargetsTheCurrentModel(t *testing.T) {
	a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"}})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
	switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
	require.Len(t, switches, 1)
	assert.Equal(t, "probe-model", switches[0]["modelId"])
	assert.True(t, clearsEffort(switches[0]))
	assert.Equal(t, agent.EffortAuto, surfacedEffort(a))
}

// session.create and session.resume cannot carry the null that selects the model's
// default, so a session that opens with Auto stored states it right after the open. A
// resumed session can restore an override from its journal, and the null clears it too.
func TestNativeCopilotStartupStatesAStoredAuto(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume=%v", resume), func(t *testing.T) {
			opts := agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}}
			method := "session.create"
			if resume {
				opts.Session = agent.ResumeSession("stored-session")
				method = "session.resume"
			}
			a, requests := startEffortCopilot(t, opts, "LEAPMUX_TEST_COPILOT_RESUMED_EFFORT=high")
			opened := copilotRequestsNamed(t, requests, method)
			require.Len(t, opened, 1)
			assert.NotContains(t, opened[0], "reasoningEffort", "the open cannot carry the null")
			switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
			require.Len(t, switches, 1)
			assert.Equal(t, "probe-model", switches[0]["modelId"])
			assert.True(t, clearsEffort(switches[0]))
			assert.Equal(t, agent.EffortAuto, surfacedEffort(a))
		})
	}
}

// Auto follows a model switch: the switch states the null again for the new model, in the
// same request. A switch that states no effort keeps Auto too.
func TestNativeCopilotModelSwitchKeepsAuto(t *testing.T) {
	a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}},
		"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model", agent.OptionIDEffort: agent.EffortAuto})
	for key, want := range map[string]string{agent.OptionIDModel: "other-model", agent.OptionIDEffort: agent.EffortAuto} {
		settlement := result.Settlements[key]
		require.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, want, *settlement.Value, key)
	}
	// A plan states the model alone.
	result = a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model"})
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, agent.EffortAuto, surfacedEffort(a))

	switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
	require.Len(t, switches, 3, "the startup, the switch with Auto, and the switch that states no effort")
	for index, want := range []string{"probe-model", "other-model", "probe-model"} {
		assert.Equal(t, want, switches[index]["modelId"], index)
		assert.True(t, clearsEffort(switches[index]), index)
	}
	assert.Empty(t, copilotRequestsNamed(t, requests, "session.model.setReasoningEffort"))
}

// Auto on a request that also switches the model, from a held level: one switch carries the
// new model and the null, so the new model runs its own default.
func TestNativeCopilotAutoWithAModelSwitchFromALevel(t *testing.T) {
	for _, reading := range copilotEffortReadings {
		t.Run(reading.name, func(t *testing.T) {
			env := append([]string{"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model", "LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS=low,high"}, reading.env...)
			a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"}}, env...)
			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model", agent.OptionIDEffort: agent.EffortAuto})
			require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
			require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
			assert.Equal(t, agent.EffortAuto, surfacedEffort(a))
			switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
			require.Len(t, switches, 1)
			assert.Equal(t, "other-model", switches[0]["modelId"])
			assert.True(t, clearsEffort(switches[0]))
		})
	}
}

// A level after Auto pins that level, and the agent reports it.
func TestNativeCopilotLevelAfterAuto(t *testing.T) {
	for _, reading := range copilotEffortReadings {
		t.Run(reading.name, func(t *testing.T) {
			a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}}, reading.env...)
			require.Equal(t, agent.EffortAuto, surfacedEffort(a))
			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"})
			settlement := result.Settlements[agent.OptionIDEffort]
			require.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
			assert.Equal(t, "high", *settlement.Value)
			assert.Equal(t, "high", surfacedEffort(a))
			levels := copilotRequestsNamed(t, requests, "session.model.setReasoningEffort")
			require.Len(t, levels, 1)
			assert.Equal(t, "high", levels[0]["reasoningEffort"])
			switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
			require.Len(t, switches, 2)
			assert.NotContains(t, switches[1], "reasoningEffort", "the level follows the switch")
		})
	}
}

// The Worker clears a held tier that the new model does not offer, so the update states the
// model with no effort. The switch then stops stating the tier: it clears the override, and
// the agent reports what the runtime runs, never Auto. A held Auto that the new model does
// not offer ends the same way. A tier that the new model offers stays.
func TestNativeCopilotModelSwitchWithoutEffortClearsAnUnofferedTier(t *testing.T) {
	for _, reading := range copilotEffortReadings {
		t.Run(reading.name, func(t *testing.T) {
			env := append([]string{"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model", "LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS=low,medium"}, reading.env...)
			a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"}}, env...)
			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model"})
			require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
			assert.Equal(t, reading.unpinned, surfacedEffort(a))
			switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
			require.Len(t, switches, 1)
			assert.True(t, clearsEffort(switches[0]), "the switch stops stating the tier")
		})
	}
	t.Run("a held Auto that the new model does not offer ends", func(t *testing.T) {
		a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}},
			"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model", "LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS=")
		a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model"})
		a.stateMu.Lock()
		autoEffort := a.autoEffort
		a.stateMu.Unlock()
		assert.False(t, autoEffort, "the Worker cleared Auto, so the record ends")
		switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
		require.Len(t, switches, 2)
		assert.True(t, clearsEffort(switches[1]))
	})
	t.Run("a tier that the new model offers stays", func(t *testing.T) {
		a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "low"}},
			"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model", "LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS=low,medium")
		a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model"})
		assert.Equal(t, "low", surfacedEffort(a))
		switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
		require.Len(t, switches, 1)
		assert.NotContains(t, switches[0], "reasoningEffort", "the runtime keeps the tier")
	})
}

// session.model.setReasoningEffort takes a level that the model lacks, and the next turn then
// fails, so the agent does not send it. The settlement stays unresolved, and the agent
// reports what the session runs.
func TestNativeCopilotLevelThatTheModelLacksIsNotSent(t *testing.T) {
	a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "low"}},
		"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model", "LEAPMUX_TEST_COPILOT_SECOND_MODEL_EFFORTS=low,high")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model", agent.OptionIDEffort: "medium"})
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State, "the model still switches")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Empty(t, copilotRequestsNamed(t, requests, "session.model.setReasoningEffort"))
	assert.Equal(t, "low", surfacedEffort(a), "the session keeps the level that it ran")

	// The level goes to the model that the session runs after the switch, not the one before.
	result = a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "medium"})
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, "medium", surfacedEffort(a))
}

// A refused Auto leaves the settlement unresolved and the agent reports the level that the
// session still runs, never Auto.
func TestNativeCopilotRefusedAutoStaysUnresolved(t *testing.T) {
	a, _ := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"}},
		"LEAPMUX_TEST_COPILOT_REFUSE_EFFORT_CLEAR=1")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto})
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, "high", surfacedEffort(a))
	result = a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State,
		"Auto on the model that runs fails the same way")
	assert.Equal(t, "high", surfacedEffort(a))
}

// A session that replaces the current one holds no override, and the restore states Auto
// on it again.
func TestNativeCopilotContextClearStatesAutoAgain(t *testing.T) {
	a, requests := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}})
	_, err := a.ClearContext()
	require.NoError(t, err)
	assert.Equal(t, agent.EffortAuto, surfacedEffort(a))
	switches := copilotRequestsNamed(t, requests, "session.model.switchTo")
	require.Len(t, switches, 2, "the startup and the restore")
	assert.True(t, clearsEffort(switches[1]))
}

// A level that something outside LeapMux pins, such as `/model` in the composer, ends Auto:
// the session no longer runs the model's default.
func TestNativeCopilotExternalLevelEndsAuto(t *testing.T) {
	a, _ := startEffortCopilot(t, agent.Options{Options: optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: agent.EffortAuto}},
		"LEAPMUX_TEST_COPILOT_DEFAULT_EFFORT=medium")
	_, err := a.SendRequest("probe.externalModelChange", json.RawMessage(`{"effort":"low"}`), time.Second)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return surfacedEffort(a) == "low" }, offReaderWait, time.Millisecond)
}

// A model switch keeps the effort. The worker sends the model and the kept tier in ONE update,
// because the new model offers the tier. The update must switch the model first and then set the
// tier, so the tier lands on the new model whatever the runtime does with the tier at a switch.
// The settlement of each axis then states the value that the runtime reports.
func TestNativeCopilotModelSwitchSetsTheKeptEffortOnTheNewModel(t *testing.T) {
	requestsPath := filepath.Join(t.TempDir(), "requests.jsonl")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
		Env: []string{
			"LEAPMUX_TEST_COPILOT_SESSION_REQUESTS=" + requestsPath,
			"LEAPMUX_TEST_COPILOT_SECOND_MODEL=other-model",
		},
	})
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-model-switch-effort", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second,
		Options:    optionmap.Map{agent.OptionIDModel: "probe-model", agent.OptionIDEffort: "high"},
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })

	result := provider.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other-model", agent.OptionIDEffort: "high"})
	require.True(t, result.AppliedLive)
	for key, want := range map[string]string{agent.OptionIDModel: "other-model", agent.OptionIDEffort: "high"} {
		settlement := result.Settlements[key]
		require.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, want, *settlement.Value, key)
	}

	var methods []string
	for _, request := range readRecordedCopilotRequests(t, requestsPath) {
		switch request.Method {
		case "session.model.switchTo":
			assert.Equal(t, "other-model", request.Params["modelId"])
			methods = append(methods, request.Method)
		case "session.model.setReasoningEffort":
			assert.Equal(t, "high", request.Params["reasoningEffort"])
			methods = append(methods, request.Method)
		}
	}
	assert.Equal(t, []string{"session.model.switchTo", "session.model.setReasoningEffort"}, methods,
		"the update switches the model, then sets the tier on it")
}

// startFleetCopilot starts an agent on the fake runtime with the given options.
func startFleetCopilot(t *testing.T, options optionmap.Map) (agent.Agent, error) {
	t.Helper()
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection",
		WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
	})
	provider, err := startNativeCopilot(t.Context(), agent.Options{
		AgentID: "native-fleet", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		APITimeout: time.Second, Options: options,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	if err == nil {
		t.Cleanup(func() { provider.Stop(); _ = provider.Wait() })
	}
	return provider, err
}

// Fleet is LeapMux's own setting: Copilot applies it to one request at a time,
// so a change sends nothing to the runtime and the next turn reads it. Off is
// the default, a value other than On and Off is refused, and a replaced session
// keeps the value.
func TestNativeCopilotFleetIsALocalSetting(t *testing.T) {
	provider, err := startFleetCopilot(t, nil)
	require.NoError(t, err)
	assert.Equal(t, "false", provider.SettingsSnapshot().SurfacedOptions[copilotOptionFleet], "Fleet starts off")

	result := provider.UpdateSettings(optionmap.Map{copilotOptionFleet: "true"})
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[copilotOptionFleet].State)
	require.NotNil(t, result.Settlements[copilotOptionFleet].Value)
	assert.Equal(t, "true", *result.Settlements[copilotOptionFleet].Value)
	assert.Equal(t, "true", result.SurfacedOptions[copilotOptionFleet])

	for _, invalid := range []string{"maybe", "TRUE", "1"} {
		result = provider.UpdateSettings(optionmap.Map{copilotOptionFleet: invalid})
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[copilotOptionFleet].State, invalid)
		assert.Equal(t, "true", provider.SettingsSnapshot().SurfacedOptions[copilotOptionFleet], "a refused value keeps the current one")
	}

	clearer, ok := provider.(interface{ ClearContext() (string, error) })
	require.True(t, ok)
	_, err = clearer.ClearContext()
	require.NoError(t, err)
	assert.Equal(t, "true", provider.SettingsSnapshot().SurfacedOptions[copilotOptionFleet], "a replaced session keeps Fleet")

	result = provider.UpdateSettings(optionmap.Map{copilotOptionFleet: "false"})
	require.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[copilotOptionFleet].State)
	assert.Equal(t, "false", provider.SettingsSnapshot().SurfacedOptions[copilotOptionFleet])
}

// The launch value of Fleet comes from the stored options. A stored value
// other than On and Off fails the start rather than running a mode nobody chose.
func TestNativeCopilotStartReadsTheStoredFleet(t *testing.T) {
	provider, err := startFleetCopilot(t, optionmap.Map{copilotOptionFleet: "true"})
	require.NoError(t, err)
	assert.Equal(t, "true", provider.SettingsSnapshot().SurfacedOptions[copilotOptionFleet])

	_, err = startFleetCopilot(t, optionmap.Map{copilotOptionFleet: "maybe"})
	require.ErrorContains(t, err, "fleet")
}

// Only a level that something other than an RPC caller pinned ends the record of Auto. A
// change that LeapMux made reports the `sdk` source, and a change that reports no level
// leaves the model's default running.
func TestNoteNativeModelChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		data     string
		keepAuto bool
	}{
		{name: "a level from the composer", data: `{"newModel":"m","reasoningEffort":"low","source":"model_command"}`},
		{name: "a level from a plan model", data: `{"newModel":"m","reasoningEffort":"high","source":"plan_mode"}`},
		{name: "a level from an unknown source", data: `{"newModel":"m","reasoningEffort":"high"}`},
		{name: "a level from LeapMux", data: `{"newModel":"m","reasoningEffort":"low","source":"sdk"}`, keepAuto: true},
		{name: "a null level", data: `{"newModel":"m","reasoningEffort":null,"source":"model_command"}`, keepAuto: true},
		{name: "an empty level", data: `{"newModel":"m","reasoningEffort":"","source":"model_command"}`, keepAuto: true},
		{name: "no level", data: `{"newModel":"m","source":"model_command"}`, keepAuto: true},
		{name: "a malformed change", data: `{"reasoningEffort":7}`, keepAuto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newNativeCopilotForEvents(t)
			a.autoEffort = true
			a.noteNativeModelChange(json.RawMessage(tc.data))
			assert.Equal(t, tc.keepAuto, a.autoEffort)
		})
	}
}
