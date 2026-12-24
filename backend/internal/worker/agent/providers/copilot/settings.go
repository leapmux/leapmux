package copilot

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	groups := providerkit.ModelAndEffortGroups(a.models, a.options[agent.OptionIDModel], a.options[agent.OptionIDEffort], agent.EffortGroupLabel, nil)
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, a.observedEffort)
	return append(groups,
		copilotSessionModeGroup(a.options[copilotOptionSessionMode]),
		copilotPermissionModeGroup(a.options[agent.OptionIDPermissionMode]),
		copilotFleetGroup(a.options[copilotOptionFleet]),
	)
}

// copilotFleetFromOptions reads a value of Fleet. An absent value is Off, and a
// value other than `true` and `false` is refused.
func copilotFleetFromOptions(options optionmap.Map) (bool, error) {
	switch value := options.Get(copilotOptionFleet); value {
	case "":
		return false, nil
	case "true", "false":
		return value == "true", nil
	default:
		return false, fmt.Errorf("fleet takes true or false, not %q", value)
	}
}

// fleetOnLocked reports whether Fleet is on. The caller holds stateMu.
func (a *Agent) fleetOnLocked() bool {
	return a.options[copilotOptionFleet] == "true"
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

// refreshNativeSettings reads the independent native axes before it publishes one settings snapshot.
// The caller holds sessionMu or owns startup before the agent becomes available to other callers.
//
// The three reads do not depend on each other, so they run at the same time: the
// transport serializes each write under its own lock and correlates every response by
// request ID, which makes three requests in flight one round trip rather than three.
// This function runs at startup, at each settings update, at each restore, and for
// each external change event. The error it returns is the first one in the order
// below, so a failure reads the same way on every run.
func (a *Agent) refreshNativeSettings() error {
	var modelRaw, modeRaw, permissionRaw json.RawMessage
	reads := [...]struct {
		method string
		into   *json.RawMessage
	}{
		{"model.getCurrent", &modelRaw},
		{"mode.get", &modeRaw},
		{"permissions.getMode", &permissionRaw},
	}
	var failures [len(reads)]error
	var wait sync.WaitGroup
	wait.Add(len(reads))
	for index, read := range reads {
		go func() {
			defer wait.Done()
			*read.into, failures[index] = a.requestNativeSession(read.method, nil)
		}()
	}
	wait.Wait()
	for _, err := range failures {
		if err != nil {
			return err
		}
	}
	var model struct {
		ModelID         string `json:"modelId"`
		ReasoningEffort string `json:"reasoningEffort"`
	}
	if err := json.Unmarshal(modelRaw, &model); err != nil {
		return fmt.Errorf("decode Copilot model settings: %w", err)
	}
	var mode string
	if err := json.Unmarshal(modeRaw, &mode); err != nil {
		return fmt.Errorf("decode Copilot session mode: %w", err)
	}
	var permission struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(permissionRaw, &permission); err != nil {
		return fmt.Errorf("decode Copilot permission mode: %w", err)
	}
	if mode == "" || permission.Mode == "" {
		return fmt.Errorf("the Copilot response omitted a required session setting")
	}
	a.stateMu.Lock()
	if model.ModelID != "" {
		a.options[agent.OptionIDModel] = model.ModelID
	}
	a.observedEffort = ""
	switch chosen := a.options[agent.OptionIDEffort]; {
	case chosen == agent.EffortAuto:
		// The session runs the model's default, which the runtime reports as a level or
		// as nothing. Neither replaces the choice of Auto.
	case chosen == "":
		// Nobody chose an effort, so the level that runs is only observed.
		a.observedEffort = model.ReasoningEffort
	case model.ReasoningEffort == "":
		// The session no longer runs the chosen level, as after a switch to a model that
		// lacks it, so no choice remains to report.
		delete(a.options, agent.OptionIDEffort)
	default:
		// A chosen level, or the level that the runtime runs in its place.
		a.options[agent.OptionIDEffort] = model.ReasoningEffort
	}
	a.options[copilotOptionSessionMode] = mode
	a.options[agent.OptionIDPermissionMode] = permission.Mode
	a.stateMu.Unlock()
	return nil
}

// refreshNativeSettingsInBackground re-reads the axes off the reader goroutine.
//
// The runtime reports `session.mode_changed`, `session.permissions_changed` and
// `session.model_change` when something OUTSIDE LeapMux moves an axis -- a slash
// command in the composer, or a mode that an approved plan switched. The event states
// that the axis moved and not the complete settlement, so the answer needs a request.
// offReader states why that request cannot run on the goroutine that handles the
// event, and it also keeps a burst of the three events to one read at a time: three
// goroutines that each published a snapshot would leave the last writer's mixed view
// standing.
func (a *Agent) refreshNativeSettingsInBackground() {
	a.offReader(copilotReadSettings, func() {
		if err := a.refreshNativeSettings(); err != nil {
			slog.Debug("Read Copilot settings after a native change", "agent_id", a.AgentID(), "error", err)
			return
		}
		a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	})
}

// copilotModelChangeFromSDK is the `source` of a `session.model_change` that an RPC caller
// such as LeapMux caused. The runtime records every transport call under it.
const copilotModelChangeFromSDK = "sdk"

// noteNativeModelChange ends a choice of Auto when a `session.model_change` of the root
// session reports a level that something other than an RPC caller pinned: `/model` in the
// composer, a plan model, or a custom agent's model. The session then runs that level, not
// the model's default, so it takes the place of Auto as a chosen level takes the place of
// a level that the runtime clamps. A change that LeapMux made itself is in the effort
// already (switchNativeModel), and a change that reports no level leaves the default
// running. While nobody chose an effort, the pinned level stays a level that nobody chose
// in LeapMux: the refresh that follows reports it as observed. The caller is the reader
// goroutine.
func (a *Agent) noteNativeModelChange(data json.RawMessage) {
	var change struct {
		ReasoningEffort *string `json:"reasoningEffort"`
		Source          string  `json:"source"`
	}
	if err := json.Unmarshal(data, &change); err != nil {
		slog.Debug("Decode a Copilot model change", "agent_id", a.AgentID(), "error", err)
		return
	}
	if change.Source == copilotModelChangeFromSDK || change.ReasoningEffort == nil || *change.ReasoningEffort == "" {
		return
	}
	a.stateMu.Lock()
	if a.options[agent.OptionIDEffort] == agent.EffortAuto {
		a.options[agent.OptionIDEffort] = *change.ReasoningEffort
	}
	a.stateMu.Unlock()
}

// UpdateSettings applies a settings change that the user asked for. The user chose each
// value, so a refusal is never replaced with another value. See applyOpeningSettings.
func (a *Agent) UpdateSettings(requested optionmap.Map) agent.SettingsApplyResult {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	result := a.applyNativeSettings(requested)
	a.approvePendingPermissions()
	return result
}

// applyOpeningSettings applies the settings that a session opens with.
//
// Three paths use it: startup, the context clear, and the goal clear. It differs from
// applyNativeSettings in one rule. LeapMux can choose the permission mode for the user,
// and `defaulted` holds the ids that it chose (agent.Options.NewSessionDefaultOptionIDs).
// When the runtime refuses such a mode, the agent falls back to Manual, the safe mode.
//
// The user did not cause that refusal and cannot see its reason. A policy that blocks
// auto-approval refuses Assisted although the session sends AUTO_APPROVAL. The runtime's
// own `defaultPermissionMode` setting says that Assisted is "ignored when it is off or
// policy blocks auto-approval". A user who never chose Assisted must still get an agent
// that runs.
//
// The fallback sends its own request for Manual, and the runtime must confirm it. The
// agent does not keep the mode that the runtime reports after the refusal, because the
// `defaultPermissionMode` setting can start a session in a mode that is wider than
// Manual. The permission mode in the result then carries the settlement of that request.
//
// In these cases the result of the first request stays as it is, and the caller fails:
//   - The user chose the mode. Manual would ignore that choice.
//   - The refused mode is Manual already.
//   - The read after the request failed. No answer shows a refusal then.
//   - The runtime does not report Manual after the request for Manual.
//
// The caller holds sessionMu or owns startup before the agent becomes available to other callers.
func (a *Agent) applyOpeningSettings(requested optionmap.Map, defaulted map[string]bool) agent.SettingsApplyResult {
	applied := a.applyNativeSettings(requested)
	const key = agent.OptionIDPermissionMode
	mode := requested[key]
	if mode == "" || mode == copilotSafePermissionMode || !defaulted[key] {
		return applied
	}
	if applied.SurfacedOptions == nil || applied.Settlements[key].State == agent.OptionSettlementConfirmed {
		return applied
	}
	slog.Warn("The Copilot runtime refused the default permission mode. The agent asks for the safe mode.",
		"agent_id", a.AgentID(), "requested", mode, "reported", applied.SurfacedOptions[key],
		"fallback", copilotSafePermissionMode)
	fallback := a.applyNativeSettings(optionmap.Map{key: copilotSafePermissionMode})
	if fallback.Settlements[key].State != agent.OptionSettlementConfirmed {
		return applied
	}
	applied.Settlements[key] = fallback.Settlements[key]
	applied.SurfacedOptions = fallback.SurfacedOptions
	return applied
}

func (a *Agent) applyNativeSettings(requested optionmap.Map) agent.SettingsApplyResult {
	result := agent.SettingsApplyResult{AppliedLive: true, Settlements: make(agent.OptionSettlements)}
	// Mode changes can select a plan model. Apply an explicit model and effort after that change.
	order := []string{copilotOptionSessionMode, agent.OptionIDModel, agent.OptionIDEffort, agent.OptionIDPermissionMode}
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(requested)), func(key string) bool { return slices.Contains(order, key) })
	keys := slices.Concat(order, others)
	// running is the model that the session runs: the model step below moves it, and the
	// effort step applies to it.
	a.stateMu.Lock()
	running := a.options[agent.OptionIDModel]
	a.stateMu.Unlock()
	for _, key := range keys {
		value := requested[key]
		if value == "" {
			continue
		}
		result.Settlements[key] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
		var method string
		var params map[string]any
		switch key {
		case agent.OptionIDModel:
			if a.switchNativeModel(value, a.modelSwitchEffort(value, requested[agent.OptionIDEffort])) {
				running = value
			}
			continue
		case agent.OptionIDEffort:
			switch {
			case value != agent.EffortAuto:
				a.setNativeEffortLevel(running, value)
			case requested[agent.OptionIDModel] == "":
				// A request that also states a model selected Auto with the switch above.
				// The readback below settles both cases.
				a.switchNativeModel(running, switchSelectsAuto)
			}
			continue
		case agent.OptionIDPermissionMode:
			method, params = "permissions.setMode", map[string]any{"mode": value}
		case copilotOptionSessionMode:
			method, params = "mode.set", map[string]any{"mode": value}
		case copilotOptionFleet:
			// Fleet is LeapMux's own setting, and the next turn reads it, so the
			// runtime receives no request for it.
			fleet, err := copilotFleetFromOptions(optionmap.Map{key: value})
			if err != nil {
				slog.Warn("Refuse a Copilot Fleet value", "agent_id", a.AgentID(), "error", err)
				continue
			}
			surfaced := strconv.FormatBool(fleet)
			a.stateMu.Lock()
			a.options[key] = surfaced
			a.stateMu.Unlock()
			result.Settlements[key] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &surfaced}
			continue
		default:
			continue
		}
		if _, err := a.requestNativeSession(method, params); err != nil {
			slog.Warn("Apply Copilot setting", "option", key, "error", err)
		}
	}
	if err := a.refreshNativeSettings(); err != nil {
		slog.Warn("Read Copilot settings after an update", "error", err)
		return result
	}
	result.SurfacedOptions = agent.CurrentOptions(a.OptionGroups())
	for key, settlement := range result.Settlements {
		if settlement.State == agent.OptionSettlementConfirmed {
			continue
		}
		value := result.SurfacedOptions[key]
		if value == requested[key] {
			result.Settlements[key] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &value}
		}
	}
	a.sink.PersistSettingsRefresh(result.SurfacedOptions)
	return result
}

// copilotSwitchEffort is what one session.model.switchTo states about the effort.
type copilotSwitchEffort int

const (
	// switchKeepsEffort omits reasoningEffort, so the runtime keeps the session's effort. A
	// level that the same request states follows the switch (setNativeEffortLevel).
	switchKeepsEffort copilotSwitchEffort = iota
	// switchClearsEffort states a null reasoningEffort: the runtime drops the session's
	// override, and the agent reports what then runs.
	switchClearsEffort
	// switchSelectsAuto states the same null as the user's choice of Auto, which becomes
	// the effort (Agent.options).
	switchSelectsAuto
)

// copilotAppliedSwitch reports whether the status of a session.model.switchTo states that
// the runtime took the switch. The runtime answers a switch that it does not take with
// another status, not with an error: `cancelled` for a model that is not available, for
// example. `unchanged` states that the session already runs what the switch asks for. The
// runtime queues a switch behind a running turn (`deferred`) and applies it when the queue
// drains, so the readback can still report the previous model.
func copilotAppliedSwitch(status string) bool {
	return status == "applied" || status == "unchanged"
}

// switchNativeModel sends one session.model.switchTo to model, with the effort field that
// effort states, and reports whether the runtime took it. A switch that the runtime takes
// with a null also sets the chosen effort: switchSelectsAuto makes it Auto, and
// switchClearsEffort leaves no choice, so the readback observes the level that then runs.
// A switch that the runtime refuses leaves the effort unchanged, and the readback that
// follows reports what the session still runs. The caller holds sessionMu.
//
// The null travels in a switch because session.model.setReasoningEffort takes a level only.
// The schema of Copilot 1.0.105: "Pass null to clear any session effort override and fall
// back to the model's default. When omitted, the session's current effort is kept."
// session.create and session.resume cannot carry the null either, so a session that opens
// with Auto selects it here after the open (startNativeCopilotWithClock,
// restoreNativeSettings).
func (a *Agent) switchNativeModel(model string, effort copilotSwitchEffort) bool {
	if model == "" {
		slog.Warn("Switch the Copilot model: no model to switch to", "agent_id", a.AgentID())
		return false
	}
	params := map[string]any{"modelId": model, "requireAvailable": true}
	if effort != switchKeepsEffort {
		params["reasoningEffort"] = nil
	}
	raw, err := a.requestNativeSession("model.switchTo", params)
	if err != nil {
		slog.Warn("Switch the Copilot model", "agent_id", a.AgentID(), "model", model, "error", err)
		return false
	}
	var switched struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &switched); err != nil {
		slog.Warn("Decode a Copilot model switch", "agent_id", a.AgentID(), "error", err)
		return false
	}
	if !copilotAppliedSwitch(switched.Status) {
		slog.Warn("The Copilot runtime did not apply a model switch",
			"agent_id", a.AgentID(), "model", model, "status", switched.Status)
		return false
	}
	a.stateMu.Lock()
	switch effort {
	case switchSelectsAuto:
		a.options[agent.OptionIDEffort] = agent.EffortAuto
	case switchClearsEffort:
		delete(a.options, agent.OptionIDEffort)
	case switchKeepsEffort:
		// The session keeps its effort, and the readback follows what it runs.
	}
	a.stateMu.Unlock()
	return true
}

// modelSwitchEffort decides what a switch to model states about the effort, from the
// effort that the same request states (requested) and the effort that the session holds.
//
//   - Auto states the null, as the user's choice.
//   - A level states nothing: setNativeEffortLevel pins it after the switch.
//   - No effort states that the request leaves the effort alone, as a plan that changes
//     the model does, or that the Worker cleared a held tier that the new model does not
//     offer (clearEffortUnsupportedByModel). The switch keeps a held tier that the new
//     model offers, and states Auto again for a held Auto, so Auto runs the default of the
//     new model. It clears a held effort that the new model does not offer, so the model's
//     default runs instead of a tier that the model lacks.
func (a *Agent) modelSwitchEffort(model, requested string) copilotSwitchEffort {
	switch requested {
	case agent.EffortAuto:
		return switchSelectsAuto
	case "":
	default:
		return switchKeepsEffort
	}
	a.stateMu.Lock()
	held := a.options[agent.OptionIDEffort]
	a.stateMu.Unlock()
	switch {
	case held == "":
		return switchKeepsEffort
	case !a.modelOffersEffort(model, held):
		return switchClearsEffort
	case held == agent.EffortAuto:
		return switchSelectsAuto
	default:
		return switchKeepsEffort
	}
}

// modelOffersEffort reports whether the session's catalog lists effort for model. A model
// that the catalog does not list offers no tier.
func (a *Agent) modelOffersEffort(model, effort string) bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	info := agent.FindAvailableModel(a.models, model)
	return info != nil && slices.ContainsFunc(info.SupportedEfforts, func(e *agent.EffortInfo) bool { return e.GetId() == effort })
}

// setNativeEffortLevel pins a level on model, the model that the session runs, with
// session.model.setReasoningEffort, and makes it the chosen effort. The session then runs
// that level, not the model's default, so a choice of Auto ends. The caller holds
// sessionMu.
//
// The request takes a level that the model lacks without an error, and the next turn then
// fails: Copilot 1.0.105 answered setReasoningEffort("medium") on gpt-5.4, which offers Low
// and High, and the turn failed with "Reasoning effort 'medium' is not supported for model
// 'gpt-5.4'". The schema leaves that check to the caller ("The host is responsible for
// validating the value against the model's supported levels"). So a level that the model's
// catalog does not list is not sent, and the readback reports what the session runs.
func (a *Agent) setNativeEffortLevel(model, level string) {
	if !a.modelOffersEffort(model, level) {
		slog.Warn("Refuse a Copilot effort that the model does not offer", "agent_id", a.AgentID(), "model", model, "effort", level)
		return
	}
	if _, err := a.requestNativeSession("model.setReasoningEffort", map[string]any{"reasoningEffort": level}); err != nil {
		slog.Warn("Apply Copilot setting", "agent_id", a.AgentID(), "option", agent.OptionIDEffort, "error", err)
		return
	}
	a.stateMu.Lock()
	a.options[agent.OptionIDEffort] = level
	a.stateMu.Unlock()
}
