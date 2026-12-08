package opencode

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These ACP family tests drive one model switch with the stored effort. The user changes
// only the model, and the worker merges the stored effort into the update, so
// UpdateSettings receives {model: B, effort: X}.
//
// The fake server enforces these ACP family rules:
//
//   - A model write to a different model resets the effort to the first variant of the
//     new model.
//   - The server sends config_option_update before it replies to the model write.
//   - A write of an effort that the current model lacks fails with -32602.
//   - A model without variants has no effort option.

const (
	openCodeModelA = "leapmux/model-a"
	openCodeModelB = "leapmux/model-b"
)

// openCodeSwitchServer models the ACP family with two models. model-a offers low, medium and
// high. The variants of model-b are the caller's.
func openCodeSwitchServer(variantsOfB ...string) *acptest.ModelSwitchServer {
	server := &acptest.ModelSwitchServer{
		EffortID: agent.OptionIDEffort,
		Models:   []string{openCodeModelA, openCodeModelB},
		Levels:   map[string][]string{openCodeModelA: {"low", "medium", "high"}, openCodeModelB: variantsOfB},
	}
	server.Reset = func(model, _ string) string { return server.Levels[model][0] }
	server.Start(openCodeModelA, "high")
	return server
}

func newOpenCodeSwitchAgent(t *testing.T, server *acptest.ModelSwitchServer) (*familyTestAgent, *agenttest.Sink, func() []agenttest.RecordedRequest) {
	t.Helper()
	ag, requests := acptest.NewAgentForRPCWithRequestResponder(t,
		func() *familyTestAgent {
			a := &familyTestAgent{}
			*a.HooksForTest() = FamilyHooks(&a.FamilyBase)
			return a
		},
		func(a *familyTestAgent) *acp.Base { return &a.Base },
		server.Respond,
	)
	return ag, server.Seed(ag, true), requests
}

func TestOpenCodeModelSwitchKeepsTheChosenEffortAfterTheNativeReset(t *testing.T) {
	t.Parallel()
	server := openCodeSwitchServer("none", "low", "medium", "high")
	ag, sink, requests := newOpenCodeSwitchAgent(t, server)
	before := sink.SettingsRefreshCount()

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: openCodeModelB, agent.OptionIDEffort: "medium"})

	require.True(t, result.AppliedLive)
	writes := openCodeEffortWrites(requests())
	require.NotEmpty(t, writes)
	assert.Equal(t, "medium", writes[len(writes)-1].Params["value"],
		"the stored effort is the last write, after the reset to the first variant")
	assert.Equal(t, "medium", agent.CurrentOptions(ag.OptionGroups())[agent.OptionIDEffort])
	require.NotNil(t, result.Settlements[agent.OptionIDEffort].Value)
	assert.Equal(t, "medium", *result.Settlements[agent.OptionIDEffort].Value)
	require.Greater(t, sink.SettingsRefreshCount(), before, "the notification persists the reset effort")
	assert.Equal(t, "medium", sink.LastSettingsRefresh().Effort,
		"the last persisted refresh states the effort that the session runs")
}

// A user who turned the effort off keeps it off. The base raises the effort of a new
// model that starts at none, and then writes the stored level again.
func TestOpenCodeModelSwitchKeepsAnExplicitNoneEffort(t *testing.T) {
	t.Parallel()
	server := openCodeSwitchServer("none", "low", "medium", "high")
	server.Levels[openCodeModelA] = []string{"none", "low", "medium", "high"}
	server.Start(openCodeModelA, "none")
	ag, sink, _ := newOpenCodeSwitchAgent(t, server)

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: openCodeModelB, agent.OptionIDEffort: "none"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "none", agent.CurrentOptions(ag.OptionGroups())[agent.OptionIDEffort])
	assert.Equal(t, "none", sink.LastSettingsRefresh().Effort, "the persisted refresh states none")
}

// A model without variants has no effort option, and the server refuses a write of
// one. The switch must not write the stored effort, because the refusal would restart
// the agent.
func TestOpenCodeModelSwitchToAModelWithoutVariantsWritesNoEffort(t *testing.T) {
	t.Parallel()
	server := openCodeSwitchServer()
	ag, _, requests := newOpenCodeSwitchAgent(t, server)

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: openCodeModelB, agent.OptionIDEffort: "high"})

	require.True(t, result.AppliedLive, "the server refuses an effort write for a model without variants")
	assert.Empty(t, openCodeEffortWrites(requests()))
	assert.Nil(t, optionids.GroupByID(ag.OptionGroups(), agent.OptionIDEffort))
	_, surfaced := result.SurfacedOptions[agent.OptionIDEffort]
	assert.False(t, surfaced)
}

func TestOpenCodeRuntimeSettingsApplyNativeAgentModelAndVariant(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var paths []string
	var models []openCodeModelRef
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/api/session/ses_1/model" {
			var body struct {
				Model openCodeModelRef `json:"model"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			models = append(models, body.Model)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan", agent.OptionIDModel: "provider/model", agent.OptionIDEffort: "variant:auto"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, "plan", result.ConfirmedOptions()[agent.OptionIDPrimaryAgent])
	assert.Equal(t, "provider/model", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "variant:auto", result.ConfirmedOptions()[agent.OptionIDEffort])
	result = runtime.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"/api/session/ses_1/model", "/api/session/ses_1/agent", "/api/session/ses_1/model"}, paths,
		"the model request goes before the agent request")
	assert.Equal(t, []openCodeModelRef{{ProviderID: "provider", ID: "model", Variant: "auto"}, {ProviderID: "provider", ID: "model"}}, models)
}

func TestOpenCodeRuntimeSettingsRejectInvalidChoicesWithoutHTTP(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(http.StatusNoContent) })
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "general", agent.OptionIDModel: "missing/model", agent.OptionIDEffort: "variant:missing"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "build", result.ConfirmedOptions()[agent.OptionIDPrimaryAgent])
	assert.Equal(t, "provider/model", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Zero(t, calls.Load())
}

func TestOpenCodeRuntimeSettingsFailureDoesNotConfirmUnknownValues(t *testing.T) {
	t.Parallel()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	options := optionmap.Map{agent.OptionIDPrimaryAgent: "plan"}
	assert.Equal(t, agent.RestartRequiredSettings(options), runtime.UpdateSettings(options))
	assert.Equal(t, "build", runtime.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDPrimaryAgent])
}

func TestOpenCodeRuntimeSettingsLateHTTPReplyKeepsNewerNativeSelection(t *testing.T) {
	t.Parallel()
	var runtime *openCodeSessionRuntime
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		assert.NoError(t, runtime.observeSessionInfo(openCodeSessionInfo{ID: "ses_1", Agent: "custom"}))
		w.WriteHeader(http.StatusNoContent)
	})
	runtime = inputRuntime(t, rpc, &agenttest.Sink{})
	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "custom", result.ConfirmedOptions()[agent.OptionIDPrimaryAgent])
}

func TestOpenCodeRuntimeEmptySettingsKeepInheritedSelections(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(http.StatusNoContent) })
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	runtime.selectedAgentID = ""
	result := runtime.UpdateSettings(optionmap.Map{})
	assert.True(t, result.AppliedLive)
	assert.Zero(t, calls.Load())
	assert.Empty(t, runtime.selectedAgentID)
	assert.Nil(t, runtime.selectedModel)
}

func TestOpenCodeRuntimeAgentChangeKeepsTheNativeModelInheritance(t *testing.T) {
	t.Parallel()
	var pathsMu sync.Mutex
	var paths []string
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths = append(paths, r.URL.Path)
		pathsMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	runtime := inputRuntime(t, rpc, &agenttest.Sink{})
	runtime.catalog.agents[1].Model = &openCodeModelRef{ProviderID: "other", ID: "model/special"}
	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "other/model/special", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Nil(t, runtime.selectedModel)
	pathsMu.Lock()
	defer pathsMu.Unlock()
	assert.Equal(t, []string{"/api/session/ses_1/agent"}, paths)
}

// A session that inherits its agent's model runs the agent's configured
// variant. Nobody chose an effort, so the group states no current value and
// observes that variant, which the Worker never stores. An agent switch then
// lets the new agent's variant apply, because the configuration decides.
func TestOpenCodeRuntimeSettingsUseEffectiveVariant(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, variant, observed string }{
		{"a variant", "high", "variant:high"},
		{"no variant", "", ""},
		{"the default variant", "default", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorder := &openCodeSettingsRecorder{}
			runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
			runtime.selectedAgentID = ""
			runtime.catalog.agents[0].Model = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: tc.variant}
			assertOpenCodeEffort(t, runtime, "", tc.observed)
			assertNoOpenCodeEffortSurfaced(t, runtime.SettingsSnapshot())
			runtime.catalog.agents[1].Model = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "low"}
			result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan"})
			require.True(t, result.AppliedLive)
			assertNoOpenCodeEffortSurfaced(t, result)
			assertOpenCodeEffort(t, runtime, "", "variant:low")
			assert.Nil(t, runtime.selectedModel)
			assert.Equal(t, []string{"/api/session/ses_1/agent"}, recorder.paths())
		})
	}
}

// A session that holds a model with a variant that nobody chose, such as a
// resumed session whose row stores no effort, observes that variant. No
// readback makes it the selection.
func TestOpenCodeRuntimeObservesAVariantThatNobodyChose(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	require.NoError(t, runtime.observeSessionInfo(openCodeSessionInfo{ID: "ses_1", Agent: "build", Model: &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "high"}}))

	assertOpenCodeEffort(t, runtime, "", "variant:high")
	assertNoOpenCodeEffortSurfaced(t, runtime.SettingsSnapshot())
}

// A model switch with no selection states no variant, and stores no effort.
// The new selection runs no variant, so nothing is observed either.
func TestOpenCodeRuntimeModelSwitchWithoutASelectionStoresNoEffort(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	runtime.catalog.models[1].Variants = runtime.catalog.models[0].Variants
	runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "high"}

	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other/model/special"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, []openCodeModelRef{{ProviderID: "other", ID: "model/special"}}, recorder.models())
	assertNoOpenCodeEffortSurfaced(t, result)
	assertOpenCodeEffort(t, runtime, "", "")
}

// Auto runs the model's own default and ignores the agent's configured variant.
// The session inherits a model that carries a variant, so the agent pins that
// model without the variant, live.
func TestOpenCodeRuntimeSettingsApplyAutoLive(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	runtime.catalog.agents[0].Model = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "high"}
	assertOpenCodeEffort(t, runtime, "", "variant:high")

	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assertOpenCodeEffort(t, runtime, agent.EffortAuto, "")
	assert.Equal(t, []string{"/api/session/ses_1/model"}, recorder.paths())
	assert.Equal(t, []openCodeModelRef{{ProviderID: "provider", ID: "model"}}, recorder.models(), "the selection states no variant")
}

// A session that runs no variant already runs the model's default. Auto then
// needs no request, and the readback states Auto because the user chose it.
func TestOpenCodeRuntimeSettingsRecordAutoWithoutARequest(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	assertOpenCodeEffort(t, runtime, "", "")

	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Empty(t, recorder.paths(), "the session runs no variant already")
	assert.Nil(t, runtime.selectedModel, "the session still inherits its agent's model")
}

// An agent switch with Auto held must not let the new agent's configured
// variant replace Auto. The session follows the new agent's configured model and
// runs it without the variant. The model goes first, so the echo of the agent
// switch never reads back the variant.
func TestOpenCodeRuntimeAgentSwitchKeepsAHeldAuto(t *testing.T) {
	t.Parallel()

	t.Run("an agent whose model carries a variant", func(t *testing.T) {
		t.Parallel()
		recorder := &openCodeSettingsRecorder{}
		runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
		runtime.catalog.agents[1].Model = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "low"}
		runtime.setEffortSelection(agent.EffortAuto)

		result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "plan"})

		require.True(t, result.AppliedLive)
		assert.Equal(t, "plan", result.ConfirmedOptions()[agent.OptionIDPrimaryAgent])
		assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
		assert.Equal(t, []string{"/api/session/ses_1/model", "/api/session/ses_1/agent"}, recorder.paths())
		assert.Equal(t, []openCodeModelRef{{ProviderID: "provider", ID: "model"}}, recorder.models())
	})

	t.Run("an agent without a variant", func(t *testing.T) {
		t.Parallel()
		recorder := &openCodeSettingsRecorder{}
		runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
		runtime.catalog.models[1].Variants = runtime.catalog.models[0].Variants
		runtime.catalog.agents[2].Model = &openCodeModelRef{ProviderID: "other", ID: "model/special"}
		runtime.setEffortSelection(agent.EffortAuto)

		result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDPrimaryAgent: "custom"})

		require.True(t, result.AppliedLive)
		assert.Equal(t, "other/model/special", result.ConfirmedOptions()[agent.OptionIDModel], "the session follows the new agent's model")
		assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
		assert.Equal(t, []string{"/api/session/ses_1/agent"}, recorder.paths(), "nothing needs a pin")
		assert.Nil(t, runtime.selectedModel)
	})
}

// A model switch with Auto held states the new model without a variant, whether
// or not the request repeats Auto.
func TestOpenCodeRuntimeModelSwitchKeepsAHeldAuto(t *testing.T) {
	t.Parallel()
	for name, options := range map[string]optionmap.Map{
		"the model alone":    {agent.OptionIDModel: "other/model/special"},
		"the model and Auto": {agent.OptionIDModel: "other/model/special", agent.OptionIDEffort: agent.EffortAuto},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			recorder := &openCodeSettingsRecorder{}
			runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
			runtime.catalog.models[1].Variants = runtime.catalog.models[0].Variants
			runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: "model"}
			runtime.setEffortSelection(agent.EffortAuto)

			result := runtime.UpdateSettings(options)

			require.True(t, result.AppliedLive)
			assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, []openCodeModelRef{{ProviderID: "other", ID: "model/special"}}, recorder.models())
		})
	}
}

// A level after Auto is stated and replaces Auto. A later model switch whose
// request states no effort keeps the chosen level on the new model.
func TestOpenCodeRuntimeLevelAfterAutoReplacesIt(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	runtime.catalog.models[1].Variants = runtime.catalog.models[0].Variants
	runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: "model"}
	runtime.setEffortSelection(agent.EffortAuto)

	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "variant:high"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, "variant:high", result.ConfirmedOptions()[agent.OptionIDEffort])
	assertOpenCodeEffort(t, runtime, "variant:high", "")

	result = runtime.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other/model/special"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, "variant:high", result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, []openCodeModelRef{{ProviderID: "provider", ID: "model", Variant: "high"}, {ProviderID: "other", ID: "model/special", Variant: "high"}}, recorder.models())
}

// D1: a model switch whose new model lacks the held level stops stating it. The
// selection becomes empty, the session runs no variant, and the readback states
// no effort, neither the dropped level nor Auto.
func TestOpenCodeRuntimeModelSwitchDropsAnUnofferedVariant(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	require.NoError(t, json.Unmarshal([]byte(`[{"id":"low"}]`), &runtime.catalog.models[1].Variants))
	runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "high"}
	runtime.setEffortSelection("variant:high")

	result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDModel: "other/model/special", agent.OptionIDEffort: "variant:high"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, []openCodeModelRef{{ProviderID: "other", ID: "model/special"}}, recorder.models())
	assertOpenCodeEffort(t, runtime, "", "")
	assertNoOpenCodeEffortSurfaced(t, result)
}

// A refused Auto keeps the existing failure path, and the readback keeps the
// level that the user chose and that still runs.
func TestOpenCodeRuntimeRefusedAutoKeepsTheRunningLevel(t *testing.T) {
	t.Parallel()
	recorder := &openCodeSettingsRecorder{modelStatus: http.StatusInternalServerError}
	runtime := inputRuntime(t, recorder.rpc(t), &agenttest.Sink{})
	runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "high"}
	runtime.setEffortSelection("variant:high")
	options := optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}

	assert.Equal(t, agent.RestartRequiredSettings(options), runtime.UpdateSettings(options))
	assertOpenCodeEffort(t, runtime, "variant:high", "")
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	assert.Equal(t, "variant:high", runtime.effortSelection, "the selection returns to its prior value")
}

// openCodeSettingsRecorder answers the settings requests of a runtime and keeps
// each path and each model that a POST /model states.
type openCodeSettingsRecorder struct {
	mu sync.Mutex
	// modelStatus is the status of a POST /model, or 204 when it is zero.
	modelStatus    int
	recordedPaths  []string
	recordedModels []openCodeModelRef
}

func (r *openCodeSettingsRecorder) rpc(t *testing.T) openCodeRPC {
	t.Helper()
	return openCodeTestRPC(t, func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.recordedPaths = append(r.recordedPaths, req.URL.Path)
		if req.URL.Path == "/api/session/ses_1/model" {
			var body struct {
				Model openCodeModelRef `json:"model"`
			}
			assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			r.recordedModels = append(r.recordedModels, body.Model)
			if r.modelStatus != 0 {
				w.WriteHeader(r.modelStatus)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (r *openCodeSettingsRecorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.recordedPaths...)
}

func (r *openCodeSettingsRecorder) models() []openCodeModelRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]openCodeModelRef(nil), r.recordedModels...)
}

// assertOpenCodeEffort requires the runtime's effort group to state current as
// the effort that someone chose, and observed as the level that runs while
// nobody chose one.
func assertOpenCodeEffort(t *testing.T, runtime *openCodeSessionRuntime, current, observed string) {
	t.Helper()
	group := optionids.GroupByID(runtime.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group, "the model offers an effort")
	assert.Equal(t, current, group.GetCurrentValue(), "the current effort")
	assert.Equal(t, observed, group.GetObservedValue(), "the observed effort")
}

// assertNoOpenCodeEffortSurfaced requires a settings result to report and
// confirm no effort, so the Worker stores none.
func assertNoOpenCodeEffortSurfaced(t *testing.T, result agent.SettingsApplyResult) {
	t.Helper()
	_, surfaced := result.SurfacedOptions[agent.OptionIDEffort]
	assert.False(t, surfaced, "the result reports no effort")
	assert.Empty(t, result.ConfirmedOptions()[agent.OptionIDEffort], "the result confirms no effort")
}

func TestOpenCodeRuntimeSettingsReplaceUnavailableModel(t *testing.T) {
	t.Parallel()
	for _, old := range []string{"missing", "disabled"} {
		t.Run(old, func(t *testing.T) {
			t.Parallel()
			var requested openCodeModelRef
			rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model openCodeModelRef `json:"model"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				requested = body.Model
				w.WriteHeader(http.StatusNoContent)
			})
			runtime := inputRuntime(t, rpc, &agenttest.Sink{})
			runtime.selectedModel = &openCodeModelRef{ProviderID: "provider", ID: old, Variant: "high"}
			groups := runtime.OptionGroups()
			var mutable bool
			for _, g := range groups {
				if g.Id == agent.OptionIDModel {
					mutable = g.Mutable
				}
			}
			assert.True(t, mutable)
			result := runtime.UpdateSettings(optionmap.Map{agent.OptionIDModel: "provider/model", agent.OptionIDEffort: "variant:low"})
			require.True(t, result.AppliedLive)
			assert.Equal(t, openCodeModelRef{ProviderID: "provider", ID: "model", Variant: "low"}, requested)
			assert.Equal(t, "provider/model", result.ConfirmedOptions()[agent.OptionIDModel])
			assert.Equal(t, "variant:low", result.ConfirmedOptions()[agent.OptionIDEffort])
		})
	}
}
