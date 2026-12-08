package commandcode

import (
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OptionGroups returns the live configuration axes. The effort group holds the
// effort that someone chose, and the host's level of an effort that nobody
// chose as its observed value.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	groups := providerkit.ModelAndEffortGroups(a.models, a.model, a.selectedEffortLocked(), "Effort", nil)
	if !a.effortChosen {
		groups = agent.WithObservedValue(groups, agent.OptionIDEffort, a.effort)
	}
	permission := providerkit.LiveGroup(permissionModeGroup, a.permissionMode)
	return append(groups, permission)
}

// SettingsSnapshot reports the live option values. An effort that nobody chose
// is "", so no readback stores the host's level.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return agent.ConfirmedSettings(map[string]string{agent.OptionIDModel: a.model, agent.OptionIDEffort: a.selectedEffortLocked(), agent.OptionIDPermissionMode: a.permissionMode})
}

// selectedEffortLocked is the effort that someone chose: the host's level for a
// chosen level, or "" when nobody chose. The caller holds a.Mu.
func (a *Agent) selectedEffortLocked() string {
	if !a.effortChosen {
		return ""
	}
	return a.effort
}

// UpdateSettings applies native RPC setters or requests a native session restart for permission changes.
//
// A level is a choice: the update sets it and reports the level that the host
// then holds. The effort `auto` is no native tier: the host refuses it as an
// unknown effort, and the menu does not offer it. A request can still carry
// it, for example `leapmux agent set --effort auto`. `auto` sends no setter and
// leaves the effort unchosen, so the host's configuration decides and its level
// is only observed. The host cannot drop a level that it holds, and a relaunch
// resumes the last level of the session, so no request reaches the model's own
// default once the host holds a level.
//
// An empty effort sends no setter either, and it keeps the choice while the
// model stays. On a model switch it means that the Worker cleared a tier that
// the new model does not offer (clearEffortUnsupportedByModel), or that nobody
// chose an effort: the effort is then unchosen, and the host's level for the
// new model is observed.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	a.Mu.Lock()
	mode, busy := a.permissionMode, a.operationActiveLocked()
	model, chosen := a.model, a.effortChosen
	a.Mu.Unlock()
	if value := options[agent.OptionIDPermissionMode]; value != "" && value != mode {
		return agent.RestartRequiredSettings(options)
	}
	if busy {
		return agent.RestartRequiredSettings(options)
	}
	for _, choice := range []struct{ id, method, field string }{
		{agent.OptionIDModel, methodSetModel, "model"}, {agent.OptionIDEffort, methodSetEffort, "effort"},
	} {
		value := options[choice.id]
		if value == "" || (choice.id == agent.OptionIDEffort && value == agent.EffortAuto) {
			continue
		}
		if _, err := a.request(choice.method, map[string]string{choice.field: value}, a.APITimeout()); err != nil {
			slog.Warn("apply a Command Code setting", "option", choice.id, "error", err)
			return agent.RestartRequiredSettings(options)
		}
	}
	switch effort := options[agent.OptionIDEffort]; {
	case effort == agent.EffortAuto:
		chosen = false
	case effort != "":
		chosen = true
	case options[agent.OptionIDModel] != "" && options[agent.OptionIDModel] != model:
		chosen = false
	}
	raw, err := a.request(methodSessionState, nil, a.APITimeout())
	var state stateResponse
	if err == nil {
		state, err = decodeState(raw)
	}
	if err == nil {
		// The host's level and who decides it change together, so no reader sees
		// the new level reported as the old choice.
		a.Mu.Lock()
		if err = a.adoptStateLocked(state); err == nil {
			a.effortChosen = chosen
		}
		a.Mu.Unlock()
	}
	if err != nil {
		slog.Warn("confirm the Command Code settings", "error", err)
		return agent.RestartRequiredSettings(options)
	}
	// The host's level of an unchosen effort is no stored value, so the settled
	// options of the update do not carry it. This refresh publishes the catalog
	// with the level that the host now runs.
	snapshot := a.SettingsSnapshot()
	a.sink.PersistSettingsRefresh(snapshot.SurfacedOptions)
	return snapshot
}
