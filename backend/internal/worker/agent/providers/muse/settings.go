package muse

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// errAutoWithoutDefault reports an Auto request for a model whose catalog row states no default
// effort: Auto then has no level to send.
var errAutoWithoutDefault = errors.New("the Muse model states no default effort, so Auto has no level to send")

func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	view := a.settingsViewLocked()
	groups := providerkit.ModelAndEffortGroups(a.models, view[agent.OptionIDModel], view[agent.OptionIDEffort], "Effort", nil)
	groups = append(groups, providerkit.LiveGroup(permissionGroup(), view[agent.OptionIDPermissionMode]))
	return append(groups, startupGroups(view)...)
}
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return agent.ConfirmedSettings(a.settingsViewLocked())
}

// settingsViewLocked returns the settings that the agent reports: the native settings, with Auto in
// place of the level that Muse reports while the agent holds the user's Auto request. autoEffort
// records that request, because Muse reports the level that Auto runs as a concrete level, and
// settings keeps that level. A concrete level clears the record (applyEffort), and a new session
// starts without it (openSession). The caller holds stateMu and must not change the result.
func (a *Agent) settingsViewLocked() optionmap.Map {
	if !a.autoEffort {
		return a.settings
	}
	view := a.settings.Clone()
	view[agent.OptionIDEffort] = agent.EffortAuto
	return view
}

// effortAxisLocked returns the value of the effort axis: Auto while the agent holds the user's Auto
// request, else the standing level that Muse reports, or "" when no request set one. The caller
// holds stateMu.
func (a *Agent) effortAxisLocked() string {
	if a.autoEffort {
		return agent.EffortAuto
	}
	return a.settings[agent.OptionIDEffort]
}

// modelLocked returns the catalog row of the session's model, or nil when the catalog lists none.
// The caller holds stateMu.
func (a *Agent) modelLocked() *agent.ModelInfo {
	return agent.FindAvailableModel(a.models, a.settings[agent.OptionIDModel])
}

// modelOffersEffort reports whether the catalog row of model lists the tier level.
func modelOffersEffort(model *agent.ModelInfo, level string) bool {
	return slices.ContainsFunc(model.SupportedEfforts, func(effort *agent.EffortInfo) bool { return effort.GetId() == level })
}

// refreshCatalog reads the model catalog. It leaves an absent effort absent: Muse reports no level
// for a session that no request gave a standing default (session/read carries none), so the Muse
// configuration decides, and the catalog default must not stand in for that level.
func (a *Agent) refreshCatalog(timeout time.Duration) error {
	a.stateMu.Lock()
	id := a.sessionID
	a.stateMu.Unlock()
	raw, err := a.request(methodModelList, map[string]string{"sessionId": id}, timeout, nil)
	if err != nil {
		return err
	}
	models, err := decodeCatalog(raw)
	if err != nil {
		return err
	}
	a.stateMu.Lock()
	a.models = models
	a.stateMu.Unlock()
	return nil
}

func (a *Agent) applyOption(id, value string, timeout time.Duration) error {
	if id == agent.OptionIDEffort {
		return a.applyEffort(value, timeout)
	}
	a.stateMu.Lock()
	session := a.sessionID
	a.stateMu.Unlock()
	params := map[string]any{"sessionId": session}
	method := ""
	switch id {
	case agent.OptionIDModel:
		if agent.UsesAccountDefaultModel(value) {
			return fmt.Errorf("the Muse host cannot restore its launch default model on a running session")
		}
		method = methodSetModel
		params["model"] = map[string]string{"modelId": value}
	case agent.OptionIDPermissionMode:
		if !validApprovalMode(value) {
			return fmt.Errorf("the Muse approval mode is invalid")
		}
		method = methodSetApprovalMode
		params["mode"] = value
	default:
		return fmt.Errorf("the Muse option %q requires a new agent", id)
	}
	raw, err := a.command(method, params, timeout, nil)
	if err != nil {
		return err
	}
	if id == agent.OptionIDPermissionMode {
		var reply struct {
			EffectiveMode struct {
				Mode string `json:"mode"`
			} `json:"effectiveMode"`
		}
		if json.Unmarshal(raw, &reply) != nil || !validApprovalMode(reply.EffectiveMode.Mode) {
			return fmt.Errorf("the Muse approval reply supplies an invalid effective mode")
		}
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		if a.sessionID != session {
			return agent.ErrInputSessionChanged
		}
		a.settings[id] = reply.EffectiveMode.Mode
		return nil
	}
	return a.refreshNativeSettings(session, timeout)
}

// applyEffort sets the standing reasoning-effort default of the session to a value of the effort
// axis. Auto sends the catalog default of the session's model and records the Auto request, and a
// level clears that record. The record changes before the command, because Muse reports the change
// in session/reasoningEffortChanged before its reply, and the refresh that the event persists must
// state the axis that this request sets. A refused command restores the prior record.
func (a *Agent) applyEffort(value string, timeout time.Duration) error {
	auto := value == agent.EffortAuto
	a.stateMu.Lock()
	session := a.sessionID
	level := value
	if auto {
		level = ""
		if model := a.modelLocked(); model != nil {
			level = model.DefaultEffort
		}
	}
	switch {
	case auto && level == "":
		a.stateMu.Unlock()
		return errAutoWithoutDefault
	case !validEffort(level):
		a.stateMu.Unlock()
		return fmt.Errorf("the Muse effort is invalid")
	}
	prior := a.autoEffort
	a.autoEffort = auto
	a.stateMu.Unlock()
	if _, err := a.command(methodSetEffort, map[string]any{"sessionId": session, "reasoningEffort": level}, timeout, nil); err != nil {
		a.stateMu.Lock()
		if a.sessionID == session {
			a.autoEffort = prior
		}
		a.stateMu.Unlock()
		return err
	}
	return a.refreshNativeSettings(session, timeout)
}

// applyEffortToNewSession states a stored value of the effort axis to a session that has no standing
// default yet: a launched or resumed one, or the replacement of a context clear. An absent effort
// states nothing, so the Muse configuration decides. A model without a catalog default has no level
// that Auto could send, so the session keeps the configured level, and the agent reports no Auto.
func (a *Agent) applyEffortToNewSession(value string, timeout time.Duration) error {
	if value == "" {
		return nil
	}
	err := a.applyEffort(value, timeout)
	if errors.Is(err, errAutoWithoutDefault) {
		slog.Info("the Muse session keeps its configured effort", "agent_id", a.AgentID(), "reason", err)
		return nil
	}
	return err
}

// settleEffortAfterModelSwitch states the effort that the new model needs after a model switch whose
// request changes no effort. Muse keeps the standing default of the session across a model switch,
// and sends that tier to the new model whether the model offers it or not.
//   - A held Auto states the catalog default of the new model. A model without a default has no
//     level that Auto could send, so the record drops, and the agent reports the level that stands.
//   - A standing level that the new model does not offer (the Worker cleared it from the request)
//     is replaced by the catalog default of the new model. No request removes a standing default,
//     so the Muse configuration cannot decide again, and the model's own default is the closest.
func (a *Agent) settleEffortAfterModelSwitch(timeout time.Duration) error {
	a.stateMu.Lock()
	auto, standing := a.autoEffort, a.settings[agent.OptionIDEffort]
	model := a.modelLocked()
	a.stateMu.Unlock()
	if model == nil {
		return nil
	}
	switch {
	case auto && model.DefaultEffort == "":
		a.stateMu.Lock()
		a.autoEffort = false
		a.stateMu.Unlock()
		return nil
	case auto:
		return a.applyEffort(agent.EffortAuto, timeout)
	case standing != "" && model.DefaultEffort != "" && !modelOffersEffort(model, standing):
		return a.applyEffort(model.DefaultEffort, timeout)
	}
	return nil
}

// refreshNativeSettings reads applied state. Command admission supplies no model confirmation.
func (a *Agent) refreshNativeSettings(session string, timeout time.Duration) error {
	raw, err := a.request(methodSessionRead, map[string]any{"sessionId": session, "excludeItems": false}, timeout, nil)
	if err != nil {
		return err
	}
	var result sessionResult
	if json.Unmarshal(raw, &result) != nil || result.Session.ID != session {
		return fmt.Errorf("the Muse settings read returned another or invalid session")
	}
	var history struct {
		Snapshot *struct {
			State struct {
				ReasoningEffort *struct {
					Value string `json:"reasoningEffort"`
				} `json:"reasoningEffort"`
			} `json:"state"`
		} `json:"snapshot"`
	}
	if len(result.History) > 0 && json.Unmarshal(result.History, &history) != nil {
		return fmt.Errorf("the Muse settings read returned invalid history")
	}
	if result.Session.ApprovalMode != nil && !validApprovalMode(result.Session.ApprovalMode.Mode) {
		return fmt.Errorf("the Muse settings read returned an invalid approval mode")
	}
	if history.Snapshot != nil && history.Snapshot.State.ReasoningEffort != nil && !validEffort(history.Snapshot.State.ReasoningEffort.Value) {
		return fmt.Errorf("the Muse settings read returned an invalid effort")
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.sessionID != session {
		return agent.ErrInputSessionChanged
	}
	if result.Session.ModelID == nil || *result.Session.ModelID == "" {
		delete(a.settings, agent.OptionIDModel)
	} else {
		a.settings[agent.OptionIDModel] = *result.Session.ModelID
	}
	if result.Session.ApprovalMode != nil {
		a.settings[agent.OptionIDPermissionMode] = result.Session.ApprovalMode.Mode
	}
	if history.Snapshot != nil && history.Snapshot.State.ReasoningEffort != nil {
		a.settings[agent.OptionIDEffort] = history.Snapshot.State.ReasoningEffort.Value
	}
	return nil
}

func validApprovalMode(value string) bool {
	switch value {
	case contracts.MuseApprovalModeAllowAll, contracts.MuseApprovalModeOnRequest, contracts.MuseApprovalModePromptUnmatched, contracts.MuseApprovalModeDenyUnmatched:
		return true
	default:
		return false
	}
}

// UpdateSettings applies each changed option live. The model applies first, because Auto and the
// replacement of a level that a model does not offer resolve against the model that runs.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.sendMu.Lock()
	defer func() { a.sendMu.Unlock(); a.drainControls(); a.queuePermissionApprovals() }()
	result := a.SettingsSnapshot()
	timeout := a.APITimeout()
	effort := options[agent.OptionIDEffort]
	effortChanges := effort != "" && effort != result.SurfacedOptions[agent.OptionIDEffort]
	for _, id := range settingsApplyOrder(options) {
		value := options[id]
		if value == "" || value == result.SurfacedOptions[id] {
			continue
		}
		err := a.applyOption(id, value, timeout)
		if err != nil {
			slog.Warn("apply a Muse option", "option", id, "error", err)
			result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
		}
		if a.SettingsSnapshot().SurfacedOptions[id] != value {
			result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
		}
		// A change of the effort in the same edit applies next, against the new model.
		if id == agent.OptionIDModel && err == nil && !effortChanges {
			if err := a.settleEffortAfterModelSwitch(timeout); err != nil {
				slog.Warn("state the Muse effort for the new model", "error", err)
			}
		}
	}
	refreshed := a.SettingsSnapshot()
	for id, settlement := range result.Settlements {
		if settlement.State == agent.OptionSettlementUnresolved {
			refreshed.Settlements[id] = settlement
		}
	}
	return refreshed
}

// settingsApplyOrder lists the options of an edit in the order that UpdateSettings applies them: the
// model, then the effort, then every other option by its ID.
func settingsApplyOrder(options optionmap.Map) []string {
	rank := func(id string) int {
		switch id {
		case agent.OptionIDModel:
			return 0
		case agent.OptionIDEffort:
			return 1
		default:
			return 2
		}
	}
	return slices.SortedFunc(maps.Keys(options), func(x, y string) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(x, y))
	})
}
