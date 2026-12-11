package droid

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// OptionGroups returns the live configuration axes. The effort group holds the
// effort that someone chose, and the level that runs while nobody chose one as
// its observed value.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	settings := a.settings
	catalog := a.catalog
	a.Mu.Unlock()

	groups := make([]*leapmuxv1.AvailableOptionGroup, 0, 3)
	if len(catalog.models) > 0 {
		groups = append(groups, droidModelGroup(catalog.models, settings.model))
	}
	groups = append(groups, droidEffortGroup(settings.selection(), catalog.models, settings.model))
	groups = append(groups, &leapmuxv1.AvailableOptionGroup{
		Id:           agent.OptionIDPermissionMode,
		Label:        PermissionModeLabel,
		CurrentValue: settings.permissionMode,
		Mutable:      true,
		Order:        agent.OptionOrderPermissionMode,
		Options:      permissionModeGroup.GetOptions(),
	})
	return agent.WithObservedValue(groups, agent.OptionIDEffort, settings.observed())
}

// SettingsSnapshot reports the live option values. An effort that nobody chose
// is no value, so no readback stores the level that it observes.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	groups := a.OptionGroups()
	values := map[string]string{}
	for _, g := range groups {
		if g.GetId() != "" && g.GetCurrentValue() != "" {
			values[g.GetId()] = g.GetCurrentValue()
		}
	}
	return agent.ConfirmedSettings(values)
}

// UpdateSettings applies each included option and reads Droid's settled values.
//
// Droid has no automatic level, so Auto states the default of the model that
// the update settles on, and the choice record keeps the effort at Auto
// (droidSettings.effortChoice). A held Auto applies to a model switch too, also
// when the request states no effort: Droid keeps the level of the old model
// when the new model offers it, so the default of the new model must be stated
// again. A model that states no default gives Auto no native meaning: the
// update states no level, leaves the effort unchosen, and observes the level
// that Droid runs, never a false Auto.
//
// Droid is not in Registry.ManagesEffort, so the Worker echoes the full option
// map (including any held level) on a model switch. Comparing the effort in the
// request against current.selection() distinguishes a held choice from a new
// request. On a model switch to a model whose ladder does not offer the held or
// requested level (D1), the choice ends (droidEffortUnchosen), no level is
// stated, and the level that Droid settles on stays observed rather than stored.
// A held level that the new model offers stays chosen. A request that states no
// effort leaves an unchosen effort unchosen, also on a model switch.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.settingsApplyMu.Lock()
	defer func() { a.settingsApplyMu.Unlock(); a.queuePermissionApprovals() }()

	a.Mu.Lock()
	sessionID := a.sessionID
	stopped := a.stopped
	current := a.settings
	models := a.catalog.models
	a.Mu.Unlock()
	if sessionID == "" || stopped {
		return agent.RestartRequiredSettings(options)
	}

	params := updateSettingsParams{}
	model := current.model
	if requested := options[agent.OptionIDModel]; requested != "" && requested != current.model {
		params.ModelID = requested
		model = requested
	}
	modelChanged := params.ModelID != ""
	curEffort := current.selection()
	choice := current.effortChoice
	switch effort := options[agent.OptionIDEffort]; {
	case effort == agent.EffortAuto, effort == "" && current.effortChoice == droidEffortAuto:
		level := droidModelDefaultEffort(models, model)
		if level == "" {
			choice = droidEffortUnchosen
			slog.Warn("droid model states no default effort for Auto", "agent_id", a.AgentID(), "model", model)
			break
		}
		choice = droidEffortAuto
		if level != current.reasoningEffort || modelChanged {
			params.ReasoningEffort = level
		}
	case effort != "":
		if modelChanged && !droidModelOffersEffort(models, model, effort) {
			choice = droidEffortUnchosen
			break
		}
		choice = droidEffortLevel
		if effort != curEffort && effort != current.reasoningEffort {
			params.ReasoningEffort = effort
		}
	case modelChanged && current.effortChoice == droidEffortLevel:
		if !droidModelOffersEffort(models, model, current.reasoningEffort) {
			choice = droidEffortUnchosen
		}
	}
	if mode := options[agent.OptionIDPermissionMode]; mode != "" && mode != current.permissionMode {
		params.InteractionMode, params.AutonomyLevel = droidWireMode(mode)
		if params.InteractionMode == "" {
			return agent.RestartRequiredSettings(options)
		}
	}
	// The choice changes before the request, so the settings_updated readback of
	// the request reports the effort that the request asks for. A failed request
	// restores it.
	a.recordEffortChoice(choice)
	if params != (updateSettingsParams{}) {
		if err := a.applyNativeSettings(params); err != nil {
			a.recordEffortChoice(current.effortChoice)
			slog.Warn("droid settings update failed", "agent_id", a.AgentID(), "error", err)
			return agent.RestartRequiredSettings(options)
		}
	}
	return a.SettingsSnapshot()
}

// recordEffortChoice sets who decides the effort (droidSettings.effortChoice).
func (a *Agent) recordEffortChoice(choice droidEffortChoice) {
	a.Mu.Lock()
	a.settings.effortChoice = choice
	a.Mu.Unlock()
}

// applyNativeSettings sends one droid.update_session_settings request and
// waits until Droid replies and reports settings that match the request. The
// caller holds settingsApplyMu, so one readback cannot confirm another
// caller's request.
func (a *Agent) applyNativeSettings(params updateSettingsParams) error {
	id := a.nextRequestID()
	reply := a.registerReply(id)
	updated := a.registerSettingsUpdate(id)
	defer a.unregisterReply(id)
	defer a.unregisterSettingsUpdate(id)
	if err := a.writeRequest(id, droidMethodUpdateSessionSettings, params); err != nil {
		return fmt.Errorf("send the settings request: %w", err)
	}
	ctx := a.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, a.APITimeout())
	defer cancel()
	for reply != nil || updated != nil {
		select {
		case response := <-reply:
			if response.Error != nil {
				return response.Error
			}
			reply = nil
		case event := <-updated:
			if !event.confirms(params) {
				return fmt.Errorf("droid reported settings that do not match request %s", id)
			}
			updated = nil
		case <-a.ProcessDone():
			return errAgentStopped
		case <-ctx.Done():
			return fmt.Errorf("wait for the settings reply: %w", ctx.Err())
		}
	}
	return nil
}

// droidWireMode maps a LeapMux mode to Droid's two live settings axes.
func droidWireMode(mode string) (string, string) {
	switch mode {
	case contracts.DroidModeDefault:
		return "auto", "off"
	case contracts.DroidModeSpec:
		return "spec", "off"
	case contracts.DroidModeAutoLow:
		return "auto", "low"
	case contracts.DroidModeAutoMedium:
		return "auto", "medium"
	case contracts.DroidModeAutoHigh:
		return "auto", "high"
	default:
		return "", ""
	}
}

// droidModeFromSettings reads the current mode from the native pair.
func droidModeFromSettings(settings droidNativeSettings) string {
	switch settings.InteractionMode {
	case "spec":
		return contracts.DroidModeSpec
	case "auto":
		switch settings.AutonomyLevel {
		case "off":
			return contracts.DroidModeDefault
		case "low":
			return contracts.DroidModeAutoLow
		case "medium":
			return contracts.DroidModeAutoMedium
		case "high":
			return contracts.DroidModeAutoHigh
		}
		return ""
	case "":
		return droidModeForAutonomy(settings.AutonomyMode)
	default:
		return ""
	}
}

// droidAutonomyForMode maps LeapMux's permission mode onto Droid's autonomy axis.
func droidAutonomyForMode(mode string) string {
	switch mode {
	case contracts.DroidModeAutoLow:
		return droidAutonomyAutoLow
	case contracts.DroidModeAutoMedium:
		return droidAutonomyAutoMedium
	case contracts.DroidModeAutoHigh:
		return droidAutonomyAutoHigh
	case contracts.DroidModeSpec:
		return droidAutonomySpec
	default:
		return droidAutonomyNormal
	}
}

// droidModeForAutonomy maps Droid's autonomy axis back onto LeapMux's mode.
func droidModeForAutonomy(autonomy string) string {
	switch autonomy {
	case droidAutonomyAutoLow:
		return contracts.DroidModeAutoLow
	case droidAutonomyAutoMedium:
		return contracts.DroidModeAutoMedium
	case droidAutonomyAutoHigh:
		return contracts.DroidModeAutoHigh
	case droidAutonomyNormal:
		return contracts.DroidModeDefault
	case droidAutonomySpec:
		return contracts.DroidModeSpec
	default:
		return ""
	}
}

// droidNativeSettings is the part of a native snapshot that LeapMux reads.
type droidNativeSettings struct {
	ModelID         string `json:"modelId"`
	ReasoningEffort string `json:"reasoningEffort"`
	InteractionMode string `json:"interactionMode"`
	AutonomyLevel   string `json:"autonomyLevel"`
	AutonomyMode    string `json:"autonomyMode"`
}

// droidSettingsUpdated identifies a native snapshot caused by one request.
type droidSettingsUpdated struct {
	Type      string              `json:"type"`
	RequestID string              `json:"requestId"`
	Settings  droidNativeSettings `json:"settings"`
}

func (n droidSettingsUpdated) confirms(request updateSettingsParams) bool {
	if request.ModelID != "" && n.Settings.ModelID != request.ModelID {
		return false
	}
	if request.ReasoningEffort != "" && n.Settings.ReasoningEffort != request.ReasoningEffort {
		return false
	}
	if request.InteractionMode != "" && n.Settings.InteractionMode != request.InteractionMode {
		return false
	}
	if request.AutonomyLevel != "" && n.Settings.AutonomyLevel != request.AutonomyLevel {
		return false
	}
	return true
}

func (a *Agent) registerSettingsUpdate(id string) chan droidSettingsUpdated {
	a.rpcMu.Lock()
	defer a.rpcMu.Unlock()
	if a.pendingSettings == nil {
		a.pendingSettings = make(map[string]chan droidSettingsUpdated)
	}
	updated := make(chan droidSettingsUpdated, 1)
	a.pendingSettings[id] = updated
	return updated
}

func (a *Agent) unregisterSettingsUpdate(id string) {
	a.rpcMu.Lock()
	delete(a.pendingSettings, id)
	a.rpcMu.Unlock()
}

// onSettingsUpdated stores the native snapshot, persists changed choices, and
// settles its matching request. ExitSpecMode has no request ID but still moves
// the permission mode, so its event must reach the Worker settings row. The
// persisted effort is the choice only: Auto while it holds, and nothing for an
// effort that nobody chose, whose reported level stays observed.
func (a *Agent) onSettingsUpdated(payload []byte) {
	var n droidSettingsUpdated
	if err := json.Unmarshal(payload, &n); err != nil {
		return
	}
	a.Mu.Lock()
	previous := a.settings
	if n.Settings.ModelID != "" {
		a.settings.model = n.Settings.ModelID
	}
	if n.Settings.ReasoningEffort != "" {
		a.settings.reasoningEffort = n.Settings.ReasoningEffort
	}
	if n.Settings.InteractionMode != "" {
		a.settings.interactionMode = n.Settings.InteractionMode
	}
	if n.Settings.AutonomyLevel != "" {
		a.settings.autonomyLevel = n.Settings.AutonomyLevel
	}
	if mode := droidModeFromSettings(n.Settings); mode != "" {
		a.settings.permissionMode = mode
	}
	current := a.settings
	sessionID := a.sessionID
	a.Mu.Unlock()
	if n.RequestID != "" {
		a.rpcMu.Lock()
		updated := a.pendingSettings[n.RequestID]
		a.rpcMu.Unlock()
		if updated != nil {
			select {
			case updated <- n:
			default:
			}
		}
	}
	if sessionID != "" && current != previous {
		refresh := optionmap.Map{}
		if current.model != "" {
			refresh[agent.OptionIDModel] = current.model
		}
		if effort := current.selection(); effort != "" {
			refresh[agent.OptionIDEffort] = effort
		}
		if current.permissionMode != "" {
			refresh[agent.OptionIDPermissionMode] = current.permissionMode
		}
		a.sink.PersistSettingsRefresh(refresh)
	}
	a.queuePermissionApprovals()
}
