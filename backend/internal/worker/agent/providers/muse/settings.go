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
	// An effort that nobody chose shows the standing level that Muse reports, when it reports one.
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, a.settings[agent.OptionIDEffort])
	groups = append(groups, livePermissionGroup(a.profiles, view[agent.OptionIDPermissionMode]))
	return append(groups, startupGroups(view)...)
}
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return agent.ConfirmedSettings(a.settingsViewLocked())
}

// settingsViewLocked returns the settings that the agent reports. Their effort is the choice,
// effortChoice: the level or the Auto that someone chose, or none when nobody chose one. settings
// keeps the standing level that Muse reports, which is the level that runs. A snapshot never
// reports that level, because nobody chose it (D7): OptionGroups shows it as the observed value of
// an unset effort. Muse reports the level that Auto runs as a concrete level, so the choice is also
// the record of an Auto request. The caller holds stateMu.
func (a *Agent) settingsViewLocked() optionmap.Map {
	view := a.settings.Clone()
	// settings keeps the native approval mode, which the bypass of pending approvals reads.
	// The view states the LeapMux mode of that approval mode and the committed profile.
	if approval, ok := view[agent.OptionIDPermissionMode]; ok {
		view[agent.OptionIDPermissionMode] = musePermissionMode(approval, a.profileID)
	}
	if a.effortChoice == "" {
		delete(view, agent.OptionIDEffort)
	} else {
		view[agent.OptionIDEffort] = a.effortChoice
	}
	return view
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
		approval, profile := musePermissionWire(value)
		if !validApprovalMode(approval) {
			return fmt.Errorf("the Muse approval mode is invalid")
		}
		a.stateMu.Lock()
		catalog, current := a.profiles, a.profileID
		a.stateMu.Unlock()
		if value == museModeAutoReview && !catalog[profile] {
			return fmt.Errorf("the Muse host offers no %s profile", profile)
		}
		// Muse changes the profile and the approval mode in two commands, and the profile
		// goes first. A refused approval mode leaves the new profile on the earlier mode,
		// which the view reports. A withheld :ask-me leaves the profile of the Muse settings.
		if catalog[profile] && current != profile {
			if err := a.selectPermissionProfile(session, profile, timeout); err != nil {
				return err
			}
		}
		method = methodSetApprovalMode
		params["mode"] = approval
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

// applyEffort makes value the chosen effort: a level, or Auto, which sends the catalog default of
// the session's model. The choice changes before the command, because Muse reports the change in
// session/reasoningEffortChanged before its reply, and the refresh that the event persists must
// state this choice. A refused command restores the prior choice.
func (a *Agent) applyEffort(value string, timeout time.Duration) error {
	a.stateMu.Lock()
	level := value
	if value == agent.EffortAuto {
		level = ""
		if model := a.modelLocked(); model != nil {
			level = model.DefaultEffort
		}
		if level == "" {
			a.stateMu.Unlock()
			return errAutoWithoutDefault
		}
	}
	if !validEffort(level) {
		a.stateMu.Unlock()
		return fmt.Errorf("the Muse effort is invalid")
	}
	session, prior := a.sessionID, a.effortChoice
	a.effortChoice = value
	a.stateMu.Unlock()
	if err := a.setStandingEffort(session, level, timeout); err != nil {
		a.stateMu.Lock()
		if a.sessionID == session {
			a.effortChoice = prior
		}
		a.stateMu.Unlock()
		return err
	}
	return nil
}

// setStandingEffort sets the standing reasoning-effort default of session to level. Muse applies it
// to the turns that start after it accepts the command, so the agent records it as the level that
// runs. The change event that Muse sends records it too.
func (a *Agent) setStandingEffort(session, level string, timeout time.Duration) error {
	if _, err := a.command(methodSetEffort, map[string]any{"sessionId": session, "reasoningEffort": level}, timeout, nil); err != nil {
		return err
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.sessionID != session {
		return agent.ErrInputSessionChanged
	}
	a.settings[agent.OptionIDEffort] = level
	return nil
}

// applyEffortToNewSession states the stored choice to a session that the agent knows no standing
// level of: a launched or resumed one, or the replacement of a context clear. An effort that nobody
// chose states nothing, so the Muse configuration decides on a new session. A model without a
// catalog default has no level that Auto could send, so the session keeps the configured level,
// and the agent holds no choice.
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

// settleEffortAfterModelSwitch settles the effort after a model switch whose request changes no
// effort. Muse keeps the standing default of the session across a model switch, and sends that tier
// to the new model whether the model offers it or not.
//   - A chosen Auto states the catalog default of the new model. A model without a default offers
//     no Auto: the Worker clears Auto from the request, and nobody's choice remains.
//   - D1: a chosen level that the new model does not offer is no choice any more either.
//   - With no choice, a standing level that the new model does not offer is replaced by the catalog
//     default of the new model. No request removes a standing default, so the Muse configuration
//     cannot decide again for this session, and the model's own default is the closest level. Nobody
//     chose that level, so the agent reports it as observed and stores nothing (D7).
func (a *Agent) settleEffortAfterModelSwitch(timeout time.Duration) error {
	a.stateMu.Lock()
	model := a.modelLocked()
	if model == nil {
		a.stateMu.Unlock()
		return nil
	}
	choice := a.effortChoice
	switch {
	case choice == agent.EffortAuto && model.DefaultEffort != "":
		a.stateMu.Unlock()
		return a.applyEffort(agent.EffortAuto, timeout)
	case choice == agent.EffortAuto, choice != "" && !modelOffersEffort(model, choice):
		a.effortChoice = ""
	}
	session, standing := a.sessionID, a.settings[agent.OptionIDEffort]
	replace := a.effortChoice == "" && standing != "" && model.DefaultEffort != "" && !modelOffersEffort(model, standing)
	a.stateMu.Unlock()
	if !replace {
		return nil
	}
	return a.setStandingEffort(session, model.DefaultEffort, timeout)
}

// refreshNativeSettings reads the model and the approval mode that the session runs, because command
// admission supplies no model confirmation. It asks for the session metadata only. The item history
// grows with the session, and Muse serves it inline, with no effort in it: the effort comes from
// session/reasoningEffortChanged and from the accepted setReasoningEffort (setStandingEffort).
func (a *Agent) refreshNativeSettings(session string, timeout time.Duration) error {
	raw, err := a.request(methodSessionRead, map[string]any{"sessionId": session, "excludeItems": true}, timeout, nil)
	if err != nil {
		return err
	}
	var result sessionResult
	if json.Unmarshal(raw, &result) != nil || result.Session.ID != session {
		return fmt.Errorf("the Muse settings read returned another or invalid session")
	}
	if result.Session.ApprovalMode != nil && !validApprovalMode(result.Session.ApprovalMode.Mode) {
		return fmt.Errorf("the Muse settings read returned an invalid approval mode")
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
	if result.Session.PermissionState != nil {
		a.profileID = result.Session.PermissionState.profile()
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
