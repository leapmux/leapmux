package commandcode

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingsApplyReadsNativeConfirmation(t *testing.T) {
	var calls []string
	a := agentWithPeer(t, func(method string, params json.RawMessage) agenttest.RPCReply {
		calls = append(calls, method)
		switch method {
		case methodSetModel:
			assert.JSONEq(t, `{"model":"requested-model"}`, string(params))
		case methodSetEffort:
			assert.JSONEq(t, `{"effort":"high"}`, string(params))
		case methodSessionState:
			return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"confirmed-model","effort":"low","permissionMode":"default"}}`)}
		default:
			t.Errorf("unexpected native settings method: %s", method)
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "requested-model", agent.OptionIDEffort: "high"})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, []string{methodSetModel, methodSetEffort, methodSessionState}, calls)
	assert.Equal(t, optionmap.Map{agent.OptionIDModel: "confirmed-model", agent.OptionIDEffort: "low", agent.OptionIDPermissionMode: "default"}, result.SurfacedOptions)
	a.Mu.Lock()
	sessionID := a.sessionID
	a.Mu.Unlock()
	assert.Equal(t, "native-session", sessionID)
}

// `auto` is no native tier: the native host refuses it as an unknown effort,
// and the menu does not offer it. A request can still carry it, for example
// `leapmux agent set --effort auto`. A live update therefore sends no
// `session/set_effort` for `auto`. The confirmed state of the host then states
// the effort that runs. A host that holds no level for the model reports none,
// and the update confirms none, never `auto`.
func TestSettingsAutoEffortSendsNoNativeEffort(t *testing.T) {
	var calls []string
	a := agentWithPeer(t, func(method string, params json.RawMessage) agenttest.RPCReply {
		calls = append(calls, method)
		switch method {
		case methodSetModel:
			assert.JSONEq(t, `{"model":"next-model"}`, string(params))
		case methodSessionState:
			return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"next-model","permissionMode":"default"}}`)}
		default:
			t.Errorf("a settings update with effort auto must send no %s", method)
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"Unknown effort: auto"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "next-model", agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, []string{methodSetModel, methodSessionState}, calls)
	require.True(t, result.AppliedLive, "a host with no explicit effort already matches auto")
	assert.Equal(t, optionmap.Map{agent.OptionIDModel: "next-model", agent.OptionIDEffort: "", agent.OptionIDPermissionMode: "default"}, result.SurfacedOptions)
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
}

// The native host cannot drop a level that it holds, and a relaunch resumes the
// last level of the session (`restoreEffort` in Command Code 1.93.5), so a
// restart never reaches the model's own default. A request for `auto` while the
// host holds a level therefore confirms that level live. This covers `auto` for
// the same model, and `auto` with a model switch to a model for which the host
// holds a level.
func TestSettingsAutoEffortConfirmsTheLevelThatTheHostHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		options optionmap.Map
		calls   []string
	}{
		"Auto for the same model":  {options: optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}, calls: []string{methodSessionState}},
		"Auto with a model switch": {options: optionmap.Map{agent.OptionIDModel: "next-model", agent.OptionIDEffort: agent.EffortAuto}, calls: []string{methodSetModel, methodSessionState}},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
				calls = append(calls, method)
				switch method {
				case methodSetModel:
				case methodSessionState:
					return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"next-model","effort":"high","permissionMode":"default"}}`)}
				default:
					t.Errorf("a settings update with effort auto must send no %s", method)
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"Unknown effort: auto"}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})

			result := a.UpdateSettings(tc.options)

			assert.Equal(t, tc.calls, calls, "no setter for auto, and no restart")
			require.True(t, result.AppliedLive)
			assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
			assert.Equal(t, "high", result.ConfirmedOptions()[agent.OptionIDEffort], "the level that the host holds, never auto")
		})
	}
}

func TestSettingsChangesDuringATurnRequireRestartWithoutRPC(t *testing.T) {
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		t.Errorf("a busy native session must receive no setting RPC: %s", method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
	})
	a.startTurn("turn-settings")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"})
	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
}

func TestPermissionChangeRequiresRestartWithoutRPC(t *testing.T) {
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		t.Errorf("a permission change must receive no live RPC: %s", method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
	})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: "plan"})
	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State)
}

func TestSettingsSetterFailureKeepsAllChoicesUnresolved(t *testing.T) {
	var calls []string
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		calls = append(calls, method)
		if method == methodSetModel {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"the native effort is unavailable"}`)}
	})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "next-model", agent.OptionIDEffort: "high"})
	assert.Equal(t, []string{methodSetModel, methodSetEffort}, calls)
	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
}

func TestSettingsConfirmationRejectsMalformedState(t *testing.T) {
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		if method == methodSessionState {
			return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"","permissionMode":"default"}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"})
	assert.False(t, result.AppliedLive)
	a.Mu.Lock()
	sessionID, model := a.sessionID, a.model
	a.Mu.Unlock()
	assert.Equal(t, "native-model", model)
	assert.Equal(t, "native-session", sessionID)
}

func TestSettingsConfirmationCannotReplaceTheNativeSession(t *testing.T) {
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		if method == methodSessionState {
			return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"foreign-session","model":"next-model","effort":"high","permissionMode":"default"}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "high"})
	require.False(t, result.AppliedLive, "a settings confirmation must not silently replace the native session")
	a.Mu.Lock()
	sessionID, model := a.sessionID, a.model
	a.Mu.Unlock()
	assert.Equal(t, "native-session", sessionID)
	assert.Equal(t, "native-model", model)
}

// Command Code 1.93.5 applies `--effort` as an in-memory override, and a relaunch with
// `--resume` restores the last effort change of the session, so the first state that the host
// reports can hold that level instead of the requested one. The launch confirms the
// effort that it requested through `session/set_effort`, then reads the state again.
func TestConfirmLaunchEffortSetsTheRequestedEffortWhenTheHostHoldsAnother(t *testing.T) {
	for name, held := range map[string]*string{"the host holds another effort": ptr("high"), "the host holds no effort": nil} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			a := agentWithPeer(t, func(method string, params json.RawMessage) agenttest.RPCReply {
				calls = append(calls, method)
				switch method {
				case methodSetEffort:
					assert.JSONEq(t, `{"effort":"low"}`, string(params))
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				case methodSessionState:
					return agenttest.RPCReply{Result: json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"native-model","effort":"low","permissionMode":"default"}}`)}
				}
				t.Errorf("unexpected native method: %s", method)
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
			})
			a.Mu.Lock()
			if held != nil {
				a.effort = *held
			}
			a.Mu.Unlock()

			require.NoError(t, a.confirmLaunchEffort("low", time.Second))

			assert.Equal(t, []string{methodSetEffort, methodSessionState}, calls)
			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.Equal(t, "low", a.effort)
		})
	}
}

func TestConfirmLaunchEffortSendsNothingWhenTheHostHoldsTheRequestedEffortOrNoneWasRequested(t *testing.T) {
	for name, tc := range map[string]struct{ held, want string }{
		"the host holds the requested effort": {held: "low", want: "low"},
		"no effort was requested":             {held: "high", want: ""},
		"auto was requested":                  {held: "high", want: agent.EffortAuto},
	} {
		t.Run(name, func(t *testing.T) {
			a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
				t.Errorf("the confirmation must send no native request: %s", method)
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
			})
			a.Mu.Lock()
			a.effort = tc.held
			a.Mu.Unlock()

			require.NoError(t, a.confirmLaunchEffort(tc.want, time.Second))

			a.Mu.Lock()
			defer a.Mu.Unlock()
			assert.Equal(t, tc.held, a.effort)
		})
	}
}

// A refusal keeps the state that the host reports. The model may offer no such tier, and the
// confirmation must never fail a startup that the host completed.
func TestConfirmLaunchEffortKeepsTheHostStateWhenTheHostRefuses(t *testing.T) {
	var calls []string
	a := agentWithPeer(t, func(method string, _ json.RawMessage) agenttest.RPCReply {
		calls = append(calls, method)
		if method == methodSetEffort {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"Unknown effort: low"}`)}
		}
		t.Errorf("a refused effort must trigger no further native request: %s", method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"the fixture rejects this method"}`)}
	})
	a.Mu.Lock()
	a.effort = "high"
	a.Mu.Unlock()

	require.NoError(t, a.confirmLaunchEffort("low", time.Second))

	assert.Equal(t, []string{methodSetEffort}, calls)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, "high", a.effort)
}

func ptr[T any](value T) *T { return &value }
