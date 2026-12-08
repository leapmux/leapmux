package pi

import (
	"log/slog"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ThinkingLevelLabel is Pi's display label for its effort axis: Pi's CLI exposes a
// "thinking level" (set_thinking_level), not a generic reasoning "effort", so the
// settings popover names it accordingly (matching the pre-unification Pi panel).
const ThinkingLevelLabel = "Thinking Level"

// Pi option keys persisted in the agents table.
const (
	// OptionProvider stores the underlying LLM provider name (e.g.
	// "openai-codex", "anthropic") so model switches can be sent with the
	// correct {provider, modelId} pair via Pi's set_model RPC.
	OptionProvider = "pi_provider"
)

// Pi thinking-level values. These match Pi's set_thinking_level wire values
// and are stored as the agent's `effort`.
const (
	ThinkingOff     = "off"
	ThinkingMinimal = "minimal"
	ThinkingLow     = "low"
	ThinkingMedium  = "medium"
	ThinkingHigh    = "high"
	ThinkingXHigh   = "xhigh"
)

// nativeThinkingLevel returns the level that set_thinking_level sends for a selected
// effort.
//
// Pi has no Auto level and no default level per model: with no level from LeapMux, it
// runs the level of its settings files (modelThinkingLevels, then defaultThinkingLevel),
// or of the session it resumes. Auto runs Pi's built-in default, DefaultThinkingLevel,
// which Pi clamps to the model, and ignores the settings files.
func nativeThinkingLevel(selection string) string {
	if selection == agent.EffortAuto {
		return DefaultThinkingLevel
	}
	return selection
}

// applyModel sends set_model, then reads Pi's own state back so the local
// model, provider and thinking level hold what Pi settled on.
//
// The request is not the answer. set_model picks the thinking level for the new
// model by itself, and a Pi build that resolves an alias or refuses a provider
// settles on a model this caller did not name. get_state is the ONE route to
// that answer: Pi has no `model_changed` event, and the `model_change` session
// entry it appends reaches no `entry_appended` event either (see
// handlePiModelChangeEntry). Recording the request instead left the model
// segment showing a model the running agent had already left.
//
// The requested pair goes in FIRST, so a failed state read still moves off the
// prior model. set_model already succeeded, so the prior model is certainly
// wrong and the requested one is the best answer left.
//
// The caller holds sessionMu and marks its settings change (beginSettingsChange).
func (a *Agent) applyModel(modelID, providerID string, timeout time.Duration) error {
	if err := a.stateModel(modelID, providerID, timeout); err != nil {
		return err
	}
	a.refreshStateAfter(CommandSetModel, timeout)
	return nil
}

// stateModel sends set_model and records the requested pair once Pi accepts it. An
// empty providerID takes the provider of the model from the catalog. The caller reads
// what Pi then runs.
func (a *Agent) stateModel(modelID, providerID string, timeout time.Duration) error {
	if providerID == "" {
		providerID = a.providerForModel(modelID)
	}
	params := map[string]any{"provider": providerID, "modelId": modelID}
	if _, err := a.sendPiCommand(CommandSetModel, params, timeout); err != nil {
		return err
	}
	a.Mu.Lock()
	a.model = modelID
	a.provider = providerID
	a.Mu.Unlock()
	return nil
}

// applyThinkingLevel states a selected effort with stateThinkingLevel, then reads Pi's
// own state back so the local level holds what Pi settled on.
//
// The request is not the answer here either. Pi clamps a level to what the model
// supports (xhigh becomes high on a model without xhigh), and set_thinking_level
// answers no level. The catalog offers xhigh for every reasoning model, so a request
// can name a level that Pi runs as another one.
//
// The caller holds sessionMu and marks its settings change (beginSettingsChange).
func (a *Agent) applyThinkingLevel(selection string, timeout time.Duration) error {
	if err := a.stateThinkingLevel(selection, timeout); err != nil {
		return err
	}
	a.refreshStateAfter(CommandSetThinkingLevel, timeout)
	return nil
}

// stateThinkingLevel records a selected effort and sends its level (see
// nativeThinkingLevel) with set_thinking_level. The caller reads the level that Pi then
// runs.
//
// The selection goes in BEFORE the command, so a failed state read still moves off the
// prior selection. A refused command restores the prior selection, because Pi keeps the
// prior level.
func (a *Agent) stateThinkingLevel(selection string, timeout time.Duration) error {
	a.Mu.Lock()
	prior := a.thinkingLevel
	a.thinkingLevel = selection
	a.Mu.Unlock()
	params := map[string]any{"level": nativeThinkingLevel(selection)}
	if _, err := a.sendPiCommand(CommandSetThinkingLevel, params, timeout); err != nil {
		a.Mu.Lock()
		if a.thinkingLevel == selection {
			a.thinkingLevel = prior
		}
		a.Mu.Unlock()
		return err
	}
	return nil
}

// refreshStateAfter reads Pi's state with get_state and folds the model, the
// provider and the thinking level into the agent. A failed read keeps the values
// that the caller recorded from its request, because the command that precedes the
// read already succeeded, so the prior values are certainly wrong. The caller holds
// sessionMu.
func (a *Agent) refreshStateAfter(command string, timeout time.Duration) {
	stateRaw, err := a.sendPiCommand(CommandGetState, nil, timeout)
	if err != nil {
		slog.Warn("pi get_state failed; keeping the requested values",
			"agent_id", a.AgentID(), "after", command, "error", err)
		return
	}
	update := a.applyStateResponse(stateRaw)
	update.publish(a.sink)
}

// beginSettingsChange marks the settings commands that LeapMux sends now, and
// returns the function that ends the mark. Pi announces a level that one of them
// moves, and the operation reads Pi's state back when it ends, so an announcement
// in the mark is no change of Pi's own: the handlers neither publish it nor state
// Auto again for it (see handlePiThinkingLevelChanged). The caller holds sessionMu,
// which serializes the operations that set the mark.
func (a *Agent) beginSettingsChange() func() {
	a.Mu.Lock()
	a.applyingSettings = true
	a.Mu.Unlock()
	return func() {
		a.Mu.Lock()
		a.applyingSettings = false
		a.Mu.Unlock()
	}
}

// piSettingsValues are the axes that the agent publishes: the model, its provider,
// and the selected thinking level, with the level that Pi runs, which the agent
// observes while nobody chose one.
type piSettingsValues struct {
	model, provider, effort, running string
}

// settingsValuesLocked returns the axes that the agent holds now. The caller holds Mu.
func (a *Agent) settingsValuesLocked() piSettingsValues {
	return piSettingsValues{model: a.model, provider: a.provider, effort: a.thinkingLevel, running: a.effectiveThinkingLevel}
}

// publishSettingsSince publishes each axis that moved since prior, and nothing when
// nothing moved. The effort is in the refresh only when the selection itself moved;
// it is empty only for a selection that Pi refused and that the agent dropped on
// purpose. When only the observed level of an unset effort moved, the refresh holds no
// axis, and the Worker broadcasts the changed catalog.
func (a *Agent) publishSettingsSince(prior piSettingsValues) {
	a.publishPiSettings(func() map[string]string {
		refresh := map[string]string{}
		if a.model != prior.model {
			refresh[agent.OptionIDModel] = a.model
		}
		if a.provider != prior.provider {
			refresh[OptionProvider] = a.provider
		}
		if a.thinkingLevel != prior.effort {
			refresh[agent.OptionIDEffort] = a.thinkingLevel
		}
		if len(refresh) == 0 && (a.thinkingLevel != "" || a.effectiveThinkingLevel == prior.running) {
			return nil
		}
		return refresh
	})
}

// scheduleAutoRestate states Auto again, off the calling goroutine, after a change
// that LeapMux did not make moved Pi off the level of Auto: an extension that
// switches the model makes Pi take the level of its settings. The reader goroutine
// calls this, and the work waits for sessionMu, which a settings operation holds
// while it waits for a response that only the reader goroutine delivers. Requests
// during a run coalesce into one more run.
func (a *Agent) scheduleAutoRestate() {
	a.autoRestate.Run("auto", a.restateAuto)
}

// restateAuto sends the level of Auto again while Auto is selected, reads Pi's
// state, and publishes what moved: the model that the extension chose, or, when Pi
// refuses the level, the level that Pi runs, because a selected Auto must not stay
// on a session that does not run it. It holds sessionMu, so it runs between the
// settings operations, and it re-reads the selection under that lock, so a level
// that the user chose meanwhile stays.
func (a *Agent) restateAuto() {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.Mu.Lock()
	held := !a.StoppedLocked() && a.thinkingLevel == agent.EffortAuto
	prior := a.settingsValuesLocked()
	a.Mu.Unlock()
	if !held {
		return
	}
	end := a.beginSettingsChange()
	timeout := a.APITimeout()
	if err := a.stateThinkingLevel(agent.EffortAuto, timeout); err != nil {
		slog.Warn("pi set_thinking_level for Auto after a native change failed; showing the level that Pi runs",
			"agent_id", a.AgentID(), "error", err)
		a.Mu.Lock()
		if a.thinkingLevel == agent.EffortAuto {
			a.thinkingLevel = ""
		}
		a.Mu.Unlock()
	}
	a.refreshStateAfter(CommandSetThinkingLevel, timeout)
	end()
	a.publishSettingsSince(prior)
}

// OptionGroups returns the model group and the thinking-level (effort) group
// for the current model. Pi exposes its underlying provider (OptionProvider)
// only as a persisted option, not a visible group.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	model, effort, running := a.model, a.thinkingLevel, a.effectiveThinkingLevel
	models := a.availableModels
	a.Mu.Unlock()

	groups := providerkit.ModelAndEffortGroups(models, model, effort, ThinkingLevelLabel, nil)
	// An effort that nobody chose reports the level that Pi runs, without making it a value.
	return agent.WithObservedValue(groups, agent.OptionIDEffort, running)
}

// modelOffersEffortLocked reports whether the running model offers effort. A model that
// the catalog does not list offers every effort, because its levels are unknown. The
// caller holds Mu.
func (a *Agent) modelOffersEffortLocked(effort string) bool {
	m := agent.FindAvailableModel(a.availableModels, a.model)
	if m == nil || len(m.SupportedEfforts) == 0 {
		return true
	}
	return slices.ContainsFunc(m.SupportedEfforts, func(e *agent.EffortInfo) bool { return e.GetId() == effort })
}

// UpdateSettings applies model, thinking-level, and provider changes live so
// the next prompt picks them up without a restart.
//
// It holds sessionMu for the whole update, so a restatement of Auto (restateAuto)
// runs before or after it, never between its commands.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	end := a.beginSettingsChange()
	defer end()
	a.Mu.Lock()
	curEffort := a.thinkingLevel
	curModel := a.model
	curProvider := a.provider
	a.Mu.Unlock()

	timeout := a.APITimeout()

	// A live apply that fails leaves the agent on its prior value. Reporting success
	// anyway (return true) would strand the UI on the requested value while the running
	// agent keeps the old one, with no error surfaced. Instead signal a restart (return
	// false): the caller relaunches with the requested settings as launch options, so the
	// change actually takes effect rather than being silently dropped.
	applied := true
	modelChanged := false
	if model := options[agent.OptionIDModel]; model != "" && model != curModel {
		providerID := curProvider
		if v := options[OptionProvider]; v != "" {
			providerID = v
		}
		if err := a.applyModel(model, providerID, timeout); err != nil {
			slog.Warn("pi UpdateSettings set_model failed; restarting to apply", "agent_id", a.AgentID(), "model", model, "error", err)
			applied = false
		} else {
			modelChanged = true
		}
	} else if v := options[OptionProvider]; v != "" && v != curProvider {
		// Agent changed without a model change — re-send set_model so Pi
		// switches to the new provider's instance of the same model id.
		if err := a.applyModel(curModel, v, timeout); err != nil {
			slog.Warn("pi UpdateSettings provider switch failed; restarting to apply", "agent_id", a.AgentID(), "provider", v, "error", err)
			applied = false
		} else {
			modelChanged = true
		}
	}

	// The selection that this update leaves is the requested effort, else the held one. A
	// request that names no effort keeps the held selection, except on a switch to a model
	// that does not offer it (D1): the Worker drops it then, so the selection becomes "",
	// and Pi's settings decide the level, which the agent only observes. A plan sends only
	// its own axes, so a held selection can reach this point without a request too.
	//
	// set_model can move the level: Pi takes the level for the new model from its settings
	// (modelThinkingLevels, then defaultThinkingLevel) before it keeps the current level
	// (verified against Pi 1.0.0 and the source of Pi 1.7.0). So a selection is stated
	// whenever it changes, or whenever Pi runs another level than the selection sends;
	// Auto sends Pi's built-in default. An empty selection is never stated. curEffort
	// serves the rollback below, which refers to the state before this update.
	selection := options[agent.OptionIDEffort]
	a.Mu.Lock()
	if selection == "" {
		selection = curEffort
		if modelChanged && selection != "" && !a.modelOffersEffortLocked(selection) {
			selection = ""
		}
	}
	if selection == "" {
		a.thinkingLevel = ""
	}
	running := a.effectiveThinkingLevel
	a.Mu.Unlock()
	if selection != "" && (selection != curEffort || nativeThinkingLevel(selection) != running) {
		if err := a.applyThinkingLevel(selection, timeout); err != nil {
			slog.Warn("pi UpdateSettings set_thinking_level failed; restarting to apply", "agent_id", a.AgentID(), "level", selection, "error", err)
			applied = false
		}
	}

	if !applied {
		// A partial live apply (e.g. set_model landed but set_thinking_level was rejected) leaves
		// a.model/a.provider/a.thinkingLevel a half-applied mix -- applyModel/applyThinkingLevel each
		// mutate on their own success. Restore the captured pre-change values so no inconsistent pair
		// is observable (OptionGroups, a status read) in the window before the caller's restart, which
		// then applies the full requested settings atomically as launch options.
		a.Mu.Lock()
		a.model, a.thinkingLevel, a.provider = curModel, curEffort, curProvider
		a.Mu.Unlock()
		return agent.RestartRequiredSettings(options)
	}

	a.Mu.Lock()
	model, eff, prov := a.model, a.thinkingLevel, a.provider
	a.Mu.Unlock()
	// Pi has no permission-mode axis, so omit it (preserves any stored value). An empty
	// selection omits the effort too: an empty value would delete a stored effort, and a
	// level that the Worker dropped (D1) leaves this update unsurfaced, which the Worker's
	// settlement removes itself.
	refresh := map[string]string{
		agent.OptionIDModel: model,
		OptionProvider:      prov,
	}
	if eff != "" {
		refresh[agent.OptionIDEffort] = eff
	}
	a.sink.PersistSettingsRefresh(refresh)
	return a.SettingsSnapshot()
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	result := agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
	a.Mu.Lock()
	provider := a.provider
	a.Mu.Unlock()
	result.Settlements[OptionProvider] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &provider}
	return result
}
