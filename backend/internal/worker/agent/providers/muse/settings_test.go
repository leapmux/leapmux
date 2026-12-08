package muse

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelAdmissionDoesNotClaimTheRequestedModel(t *testing.T) {
	a, _ := testAgent(t)
	reads := 0
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		if method == methodSessionRead {
			reads++
			return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"session","modelId":"native","activeTurnId":null},"history":{"mode":"none","items":null,"snapshot":null},"viewCursor":"head"}`)}
		}
		require.Equal(t, methodSetModel, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, a.applyOption(agent.OptionIDModel, "requested", time.Second))
	assert.Equal(t, "native", a.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel])
	assert.Equal(t, 1, reads)
}

func TestApprovalSettingsUseTheNativeEffectiveMode(t *testing.T) {
	a, _ := testAgent(t)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSetApprovalMode, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted", "applyOutcome": "pinned", "effectiveMode": map[string]any{"mode": "denyUnmatched"}})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, a.applyOption(agent.OptionIDPermissionMode, "allowAll", time.Second))
	assert.Equal(t, "denyUnmatched", a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
}

func TestApprovalSettingsRejectAnInvalidNativeEffectiveMode(t *testing.T) {
	a, _ := testAgent(t)
	a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeOnRequest
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted", "effectiveMode": map[string]any{"mode": "invalid"}})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.Error(t, a.applyOption(agent.OptionIDPermissionMode, contracts.MuseApprovalModeAllowAll, time.Second))
	assert.Equal(t, contracts.MuseApprovalModeOnRequest, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
}

// Muse applies an accepted level to the next turn, so the agent records it with no settings read.
// A refused level leaves the chosen level that runs.
func TestEffortAdmissionReportsTheAcceptedLevelOrTheRefusal(t *testing.T) {
	for _, tc := range []struct {
		label   string
		refused bool
	}{{"applied", false}, {"refused", true}} {
		t.Run(tc.label, func(t *testing.T) {
			a, _ := testAgent(t)
			a.effortChoice, a.settings[agent.OptionIDEffort] = "low", "low"
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
				require.Equal(t, methodSetEffort, method)
				var params map[string]any
				require.NoError(t, json.Unmarshal(raw, &params))
				assert.Equal(t, "high", params["reasoningEffort"])
				if tc.refused {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"native effort refused"}`)}
				}
				result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
				require.NoError(t, err)
				return agenttest.RPCReply{Result: result}
			}})
			result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"})
			if tc.refused {
				assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
				assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
			} else {
				assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
				assert.NotEqual(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
			}
		})
	}
}

func TestSettingsReadCannotChangeAReplacementSession(t *testing.T) {
	a, _ := testAgent(t)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSessionRead, method)
		a.stateMu.Lock()
		a.sessionID = "replacement"
		a.settings = optionmap.Map{agent.OptionIDModel: "replacement-model"}
		a.stateMu.Unlock()
		return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"session","modelId":"old-model"}}`)}
	}})
	require.ErrorIs(t, a.refreshNativeSettings("session", time.Second), agent.ErrInputSessionChanged)
	assert.Equal(t, "replacement-model", a.SettingsSnapshot().SurfacedOptions[agent.OptionIDModel])
}

func TestApprovalSettingsReplyCannotClaimAReplacementSession(t *testing.T) {
	a, _ := testAgent(t)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSetApprovalMode, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		a.stateMu.Lock()
		a.sessionID = "replacement"
		a.settings = optionmap.Map{agent.OptionIDPermissionMode: contracts.MuseApprovalModeOnRequest}
		a.stateMu.Unlock()
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted", "effectiveMode": map[string]any{"mode": contracts.MuseApprovalModeAllowAll}})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.ErrorIs(t, a.applyOption(agent.OptionIDPermissionMode, contracts.MuseApprovalModeAllowAll, time.Second), agent.ErrInputSessionChanged)
	assert.Equal(t, contracts.MuseApprovalModeOnRequest, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode])
}

func TestSettingsReadRejectsAnUnknownModeBeforeAnySettingChanges(t *testing.T) {
	a, _ := testAgent(t)
	a.settings[agent.OptionIDPermissionMode] = contracts.MuseApprovalModeOnRequest
	before := a.SettingsSnapshot().SurfacedOptions
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSessionRead, method)
		return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"session","modelId":"another-model","approvalMode":{"mode":"futureMode"}}}`)}
	}})
	require.Error(t, a.refreshNativeSettings("session", time.Second))
	assert.Equal(t, before, a.SettingsSnapshot().SurfacedOptions)
}

// The catalog rows of the effort tests. Muse states the default of a row in defaultReasoningEffort,
// and states none for a row whose tiers it does not know.
const (
	museNativeRow  = `{"modelId":"native","variants":["low","medium","high"],"defaultReasoningEffort":"high"}`
	museSmallRow   = `{"modelId":"small","variants":["low","medium"],"defaultReasoningEffort":"medium"}`
	museUnknownRow = `{"modelId":"unknown","variants":"unknown"}`
)

// useMuseCatalog installs the catalog that model/list would report.
func useMuseCatalog(t *testing.T, a *Agent, rows ...string) {
	t.Helper()
	models, err := decodeCatalog([]byte(`{"models":[` + strings.Join(rows, ",") + `]}`))
	require.NoError(t, err)
	a.stateMu.Lock()
	a.models = models
	a.stateMu.Unlock()
}

// museEffortHost answers the settings commands of one session as Muse 1.4.25 does. An accepted
// setReasoningEffort emits session/reasoningEffortChanged before its reply, an accepted setModel
// emits session/modelChanged, and session/read reports the model and no effort, because its inline
// history carries no snapshot.
type museEffortHost struct {
	t      *testing.T
	agent  *Agent
	model  string
	refuse string   // A method that the host refuses with invalid params.
	levels []string // The tier of each setReasoningEffort that reached the host, in order.
	calls  []string // Each method that reached the host, in order.
}

func newMuseEffortHost(t *testing.T, a *Agent, model string) *museEffortHost {
	t.Helper()
	host := &museEffortHost{t: t, agent: a, model: model}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: host.reply})
	return host
}

func (h *museEffortHost) reply(method string, raw json.RawMessage) agenttest.RPCReply {
	h.calls = append(h.calls, method)
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32700,"message":"unreadable params"}`)}
	}
	if method == methodSetEffort {
		level, _ := params["reasoningEffort"].(string)
		h.levels = append(h.levels, level)
	}
	if method == h.refuse {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"Invalid params"}`)}
	}
	switch method {
	case methodSessionRead:
		return agenttest.RPCReply{Result: museJSON(h.t, map[string]any{"session": map[string]any{"sessionId": "session", "modelId": h.model}, "history": map[string]any{"mode": "inline", "items": []any{}}, "viewCursor": "head"})}
	case methodSetEffort:
		feed(h.t, h.agent, methodSessionEffortChanged, map[string]any{"sessionId": "session", "reasoningEffort": params["reasoningEffort"], "source": "user"})
	case methodSetModel:
		model, _ := params["model"].(map[string]any)
		h.model, _ = model["modelId"].(string)
		feed(h.t, h.agent, methodSessionModelChanged, map[string]any{"sessionId": "session", "modelId": h.model, "source": "user"})
	default:
		assert.Failf(h.t, "unexpected Muse request", "method %s", method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
	}
	return agenttest.RPCReply{Result: museJSON(h.t, map[string]any{"commandId": params["commandId"], "status": "accepted"})}
}

func museJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return raw
}

// museEffortGroup returns the effort group that the agent reports.
func museEffortGroup(t *testing.T, a *Agent) *leapmuxv1.AvailableOptionGroup {
	t.Helper()
	for _, group := range a.OptionGroups() {
		if group.Id == agent.OptionIDEffort {
			return group
		}
	}
	require.Fail(t, "the agent reports no effort group")
	return nil
}

// Auto is the model's own default effort. Muse refuses `auto` as a tier, so the agent sends the
// catalog default of the model as the standing default, and keeps reporting Auto although Muse
// reports the level.
func TestUpdateSettingsAppliesAutoAsTheCatalogDefault(t *testing.T) {
	a, sink := testAgent(t)
	useMuseCatalog(t, a, museNativeRow)
	a.effortChoice, a.settings[agent.OptionIDEffort] = "low", "low"
	host := newMuseEffortHost(t, a, "native")

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "native", agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, []string{"high"}, host.levels, "Auto sends the catalog default of the model")
	assert.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
	require.Positive(t, sink.SettingsRefreshCount(), "the change event persists a refresh")
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort, "the event of the request reports Auto, not the level")
	group := museEffortGroup(t, a)
	assert.Equal(t, agent.EffortAuto, group.CurrentValue)
	assert.Empty(t, group.ObservedValue, "a choice has no observed value")
}

// Muse reports no level for a session that no request gave a standing default: the Muse
// configuration decides. The catalog default must not stand in for it.
func TestNewAgentReportsNoEffort(t *testing.T) {
	a, _ := testAgent(t)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodModelList, method)
		return agenttest.RPCReply{Result: json.RawMessage(`{"models":[` + museNativeRow + `]}`)}
	}})

	require.NoError(t, a.refreshCatalog(time.Second))

	assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort)
	group := museEffortGroup(t, a)
	assert.Empty(t, group.CurrentValue)
	assert.Empty(t, group.ObservedValue, "Muse reports no level, so the configuration decides unseen")
	assert.Equal(t, "high", group.DefaultValue, "the menu still marks the catalog default")
}

func TestUpdateSettingsKeepsARefusedAutoUnresolved(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow)
	a.effortChoice, a.settings[agent.OptionIDEffort] = "low", "low"
	host := newMuseEffortHost(t, a, "native")
	host.refuse = methodSetEffort

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, []string{"high"}, host.levels)
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort], "the session still runs the old level")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, "low", museEffortGroup(t, a).CurrentValue, "a refused Auto leaves no record")
}

// A model whose catalog row states no default has no level that Auto could send, so the agent
// sends nothing and leaves the request unresolved.
func TestUpdateSettingsRefusesAutoForAModelWithoutADefault(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museUnknownRow)
	a.settings[agent.OptionIDModel] = "unknown"
	a.effortChoice, a.settings[agent.OptionIDEffort] = "low", "low"
	host := newMuseEffortHost(t, a, "unknown")

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.Empty(t, host.calls)
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
}

func TestUpdateSettingsReplacesAutoWithAConcreteLevel(t *testing.T) {
	a, sink := testAgent(t)
	useMuseCatalog(t, a, museNativeRow)
	host := newMuseEffortHost(t, a, "native")
	require.Equal(t, agent.EffortAuto, a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}).SurfacedOptions[agent.OptionIDEffort])

	held := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "native", agent.OptionIDEffort: agent.EffortAuto})
	assert.Equal(t, []string{"high"}, host.levels, "the held Auto is no new request")
	assert.Equal(t, agent.EffortAuto, held.SurfacedOptions[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})

	assert.Equal(t, []string{"high", "low"}, host.levels)
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, "low", sink.LastSettingsRefresh().Effort)
}

// Muse keeps the standing default of the session across a model switch, so a held Auto states the
// catalog default of the new model again.
func TestModelSwitchRestatesAutoForTheNewModel(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	host := newMuseEffortHost(t, a, "native")
	require.Equal(t, agent.EffortAuto, a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}).SurfacedOptions[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small", agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, []string{methodSetEffort, methodSetModel, methodSessionRead, methodSetEffort}, host.calls, "the model applies before the effort")
	assert.Equal(t, []string{"high", "medium"}, host.levels)
	assert.Equal(t, "small", result.SurfacedOptions[agent.OptionIDModel])
	assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
}

// The Worker clears Auto on a switch to a model that offers no Auto, and Muse then runs the
// standing level of the old model. Nobody chose that level, so the agent reports no effort.
func TestModelSwitchToAModelWithoutADefaultDropsAuto(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museUnknownRow)
	host := newMuseEffortHost(t, a, "native")
	require.Equal(t, agent.EffortAuto, a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}).SurfacedOptions[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "unknown"})

	assert.Equal(t, []string{"high"}, host.levels, "the model offers no level that Auto could send")
	assert.Equal(t, "unknown", result.SurfacedOptions[agent.OptionIDModel])
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort, "no choice remains")
}

// With no choice, a standing level that the new model does not offer, such as the level that an
// earlier D1 switch stated, is replaced by the catalog default of the new model. The agent reports
// the level that runs as observed, and stores nothing (D7).
func TestModelSwitchReplacesAnUnchosenStandingLevelThatTheNewModelLacks(t *testing.T) {
	a, sink := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	host := newMuseEffortHost(t, a, "native")
	a.settings[agent.OptionIDEffort] = "high"
	require.Equal(t, "high", museEffortGroup(t, a).ObservedValue)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small"})

	assert.Equal(t, []string{"medium"}, host.levels)
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
	group := museEffortGroup(t, a)
	assert.Empty(t, group.CurrentValue)
	assert.Equal(t, "medium", group.ObservedValue, "the observed value follows the new model")
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "no refresh persists the stated level")
}

// D1: the Worker clears a held level that the new model does not offer, and sends the switch with
// no effort. Muse would send that level to the new model, and no request removes a standing
// default, so the agent states the catalog default of the new model. Nobody chose that level, so
// the agent reports it as the observed value and stores nothing (D7).
func TestModelSwitchReplacesALevelThatTheNewModelLacks(t *testing.T) {
	a, sink := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	host := newMuseEffortHost(t, a, "native")
	require.Equal(t, "high", a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"}).SurfacedOptions[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small"})

	assert.Equal(t, []string{"high", "medium"}, host.levels)
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort, "nobody chose the level that the agent stated")
	group := museEffortGroup(t, a)
	assert.Empty(t, group.CurrentValue)
	assert.Equal(t, "medium", group.ObservedValue)
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "no refresh persists the stated level")
}

// D7: an effort that nobody chose stays unset, also when Muse reports a standing level. The agent
// reports that level as the observed value, and no refresh persists it.
func TestEffortEventLeavesAnUnsetEffortUnset(t *testing.T) {
	a, sink := testAgent(t)
	useMuseCatalog(t, a, museNativeRow)

	feed(t, a, methodSessionEffortChanged, map[string]any{"sessionId": "session", "reasoningEffort": "high", "source": "user"})

	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
	assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort)
	group := museEffortGroup(t, a)
	assert.Empty(t, group.CurrentValue)
	assert.Equal(t, "high", group.ObservedValue)
}

// A settings read needs the model and the approval mode, which the session metadata holds. It asks
// for no item history: Muse serves that history inline, with no effort in it.
func TestSettingsReadAsksForTheSessionMetadataOnly(t *testing.T) {
	a, _ := testAgent(t)
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodSessionRead, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, true, params["excludeItems"], "the read asks for metadata only")
		return agenttest.RPCReply{Result: json.RawMessage(`{"session":{"sessionId":"session","modelId":"other","approvalMode":{"mode":"allowAll","source":"startup"}},"history":{"mode":"none","items":null,"snapshot":null,"noneReason":"excluded"}}`)}
	}})

	require.NoError(t, a.refreshNativeSettings("session", time.Second))

	snapshot := a.SettingsSnapshot().SurfacedOptions
	assert.Equal(t, "other", snapshot[agent.OptionIDModel])
	assert.Equal(t, contracts.MuseApprovalModeAllowAll, snapshot[agent.OptionIDPermissionMode])
}

func TestModelSwitchKeepsALevelThatTheNewModelOffers(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	a.effortChoice, a.settings[agent.OptionIDEffort] = "low", "low"
	host := newMuseEffortHost(t, a, "native")

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small", agent.OptionIDEffort: "low"})

	assert.Empty(t, host.levels)
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
}

// An agent that holds no effort keeps none across a model switch: no request set a standing
// default, so the Muse configuration still decides.
func TestModelSwitchKeepsAnAbsentEffortAbsent(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	host := newMuseEffortHost(t, a, "native")

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small"})

	assert.Equal(t, []string{methodSetModel, methodSessionRead}, host.calls)
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
}

// A combined edit states the level that it asks for, once, after the model.
func TestModelSwitchWithANewLevelStatesThatLevel(t *testing.T) {
	a, _ := testAgent(t)
	useMuseCatalog(t, a, museNativeRow, museSmallRow)
	host := newMuseEffortHost(t, a, "native")
	require.Equal(t, agent.EffortAuto, a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}).SurfacedOptions[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "small", agent.OptionIDEffort: "low"})

	assert.Equal(t, []string{"high", "low"}, host.levels)
	assert.Equal(t, "small", result.SurfacedOptions[agent.OptionIDModel])
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
}

// A new session, at startup or after a context clear, has no standing default. Every stored effort
// is stated, Auto as the catalog default of the model, and an absent effort states nothing.
func TestNewSessionEffortStatesTheStoredEffort(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stored   string
		model    string
		levels   []string
		reported string
	}{
		{name: "an absent effort", stored: "", model: "native", reported: ""},
		{name: "Auto", stored: agent.EffortAuto, model: "native", levels: []string{"high"}, reported: agent.EffortAuto},
		{name: "a level", stored: "low", model: "native", levels: []string{"low"}, reported: "low"},
		{name: "Auto on a model without a default", stored: agent.EffortAuto, model: "unknown", reported: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testAgent(t)
			useMuseCatalog(t, a, museNativeRow, museUnknownRow)
			a.settings[agent.OptionIDModel] = tc.model
			host := newMuseEffortHost(t, a, tc.model)

			require.NoError(t, a.applyEffortToNewSession(tc.stored, time.Second))

			assert.Equal(t, tc.levels, host.levels)
			assert.Equal(t, tc.reported, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
			if tc.model == "native" {
				group := museEffortGroup(t, a)
				assert.Equal(t, tc.reported, group.CurrentValue)
				assert.Empty(t, group.ObservedValue, "a choice has no observed value, and an unset effort runs a level that Muse does not report")
			}
		})
	}
}

// A refused level fails the startup as before. The Worker then reports the startup failure.
func TestNewSessionEffortReportsARefusal(t *testing.T) {
	for _, stored := range []string{agent.EffortAuto, "low"} {
		t.Run(stored, func(t *testing.T) {
			a, _ := testAgent(t)
			useMuseCatalog(t, a, museNativeRow)
			host := newMuseEffortHost(t, a, "native")
			host.refuse = methodSetEffort

			require.Error(t, a.applyEffortToNewSession(stored, time.Second))

			assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort, "a refused effort leaves no record")
		})
	}
}
