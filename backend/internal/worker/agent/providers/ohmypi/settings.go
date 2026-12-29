package ohmypi

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Native /plan commands and the exact command_output strings omp emits when toggling
// plan mode in rpc-ui mode.
const (
	planCommandOn     = "/plan on"
	planCommandOff    = "/plan off"
	planCommandOutOn  = "Plan mode on."
	planCommandOutOff = "Plan mode off."
)

// modeValueLocked returns the current Mode option value. The caller holds Process.Mu.
func (a *Agent) modeValueLocked() string {
	if a.planMode {
		return contracts.OhMyPiModePlan
	}
	return contracts.OhMyPiModeDefault
}

// OptionGroups returns the model group, the current model's thinking-level group,
// the mode group, the approval-mode group, the output-style group, and the fast-mode group.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	model, effort, approval := a.model, a.thinkingLevel, a.approvalMode
	configured := a.configuredThinking
	style := a.outputStyle
	fastMode := strconv.FormatBool(a.fastMode)
	mode := a.modeValueLocked()
	models := a.availableModels
	a.Mu.Unlock()

	var groups []*leapmuxv1.AvailableOptionGroup
	if len(models) > 0 {
		groups = providerkit.ModelAndEffortGroups(models, model, effort, ThinkingLevelLabel, nil)
	} else {
		// No catalog yet: the running values read back, and nothing can be picked.
		groups = providerkit.ReadOnlyModelAndEffortGroups(model, model, effort)
	}
	// An effort that nobody chose reports the level that omp is configured to, omp's own
	// auto included, without making it a value.
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, configured)
	return append(groups,
		providerkit.LiveGroup(modeGroup, mode),
		providerkit.LiveGroup(approvalModeGroup, approval),
		providerkit.LiveGroup(outputStyleGroup, style),
		providerkit.LiveGroup(fastModeGroup, fastMode),
	)
}

// modelOffersEffortLocked reports whether the running model offers effort. A model that
// the catalog does not list offers every effort, because its levels are unknown. The
// caller holds Process.Mu.
func (a *Agent) modelOffersEffortLocked(effort string) bool {
	m := agent.FindAvailableModel(a.availableModels, a.model)
	if m == nil || len(m.SupportedEfforts) == 0 {
		return true
	}
	return slices.ContainsFunc(m.SupportedEfforts, func(e *agent.EffortInfo) bool { return e.GetId() == effort })
}

// SettingsSnapshot confirms the settings applied to the running agent.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

// UpdateSettings applies model, thinking-level, fast-mode, and Yolo changes live.
// Other approval-mode changes and output-style changes restart the agent.
//
// omp applies its native approval mode at launch. The Worker grants Yolo tool approvals itself.
// Auto is omp's own `auto` level, which set_thinking_level selects like any level. omp keeps
// it across a model switch, so a held Auto needs no command then.
// A failed model or thinking-level change requires a restart. A refused fast-mode choice stays unresolved.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	defer a.approvePendingDialogs()
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.Mu.Lock()
	curModel, curEffort, curApproval := a.model, a.thinkingLevel, a.approvalMode
	if style := options[OptionOutputStyle]; style != "" && style != a.outputStyle {
		a.Mu.Unlock()
		return agent.RestartRequiredSettings(options)
	}
	if options[agent.OptionIDPermissionMode] == contracts.OhMyPiApprovalModeYolo {
		a.approvalMode = contracts.OhMyPiApprovalModeYolo
	}
	a.Mu.Unlock()

	if mode := options[agent.OptionIDPermissionMode]; mode != "" && mode != curApproval && mode != contracts.OhMyPiApprovalModeYolo {
		return agent.RestartRequiredSettings(options)
	}

	timeout := a.APITimeout()
	applied := true
	if model := options[agent.OptionIDModel]; model != "" && model != curModel {
		if err := a.applyModel(model, timeout); err != nil {
			slog.Warn("omp set_model failed; restarting to apply", "agent_id", a.AgentID(), "model", model, "error", err)
			applied = false
		} else if options[agent.OptionIDEffort] == "" {
			// A switch whose request states no effort keeps a held level that the new model
			// offers: omp keeps it too. A held level that the new model lacks is dropped (D1):
			// omp then runs its clamp of it, which the agent only observes.
			a.Mu.Lock()
			if curEffort != "" && !a.modelOffersEffortLocked(curEffort) {
				a.thinkingLevel = ""
			}
			a.Mu.Unlock()
		}
	}
	if applied {
		if effort := options[agent.OptionIDEffort]; effort != "" && effort != curEffort {
			if err := a.applyThinkingLevel(effort, timeout); err != nil {
				slog.Warn("omp set_thinking_level failed; restarting to apply", "agent_id", a.AgentID(), "level", effort, "error", err)
				applied = false
			}
		}
	}
	if !applied {
		// A partial apply (the model landed, the level did not) leaves a mix that
		// no one asked for. Restore the prior values, so nothing observes the mix
		// before the restart applies the whole request at launch.
		a.Mu.Lock()
		a.model, a.thinkingLevel = curModel, curEffort
		a.Mu.Unlock()
		return agent.RestartRequiredSettings(options)
	}

	var fastModeErr error
	if value := options[OptionFastMode]; value != "" {
		a.Mu.Lock()
		current := strconv.FormatBool(a.fastMode)
		a.Mu.Unlock()
		// A different model can select a different native service-tier family.
		modelChanged := options[agent.OptionIDModel] != "" && options[agent.OptionIDModel] != curModel
		if value != current || modelChanged {
			fastModeErr = a.applyFastMode(value, timeout)
			if fastModeErr != nil {
				slog.Warn("omp fast-mode change failed", "agent_id", a.AgentID(), "error", fastModeErr)
				a.stateRefresh.schedule(a)
			}
		}
	}
	var planModeErr error
	if value := options[contracts.OhMyPiOptionMode]; value != "" {
		a.Mu.Lock()
		current := a.modeValueLocked()
		a.Mu.Unlock()
		if value != current {
			planModeErr = a.applyPlanMode(value, timeout)
			if planModeErr != nil {
				slog.Warn("omp plan-mode change failed", "agent_id", a.AgentID(), "error", planModeErr)
				a.stateRefresh.schedule(a)
			}
		}
	}
	a.Mu.Lock()
	settings := a.currentSettingsLocked()
	a.Mu.Unlock()
	a.sink.PersistSettingsRefresh(settings)
	result := a.SettingsSnapshot()
	if value := options[OptionFastMode]; value != "" && (fastModeErr != nil || result.SurfacedOptions[OptionFastMode] != value) {
		result.Settlements[OptionFastMode] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	if value := options[contracts.OhMyPiOptionMode]; value != "" && (planModeErr != nil || result.SurfacedOptions[contracts.OhMyPiOptionMode] != value) {
		result.Settlements[contracts.OhMyPiOptionMode] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	return result
}

// applyPlanMode switches native plan mode through omp's `/plan on` and `/plan off`
// commands and confirms the settled state via get_state.
//
// The caller holds sessionMu so an older state read cannot replace this reply.
// omp emits a `command_output` frame ("Plan mode on." / "Plan mode off.") before the
// prompt response; suppressPlanCommandOutput drops only that matching echo so LeapMux's
// own settings_changed notice is not duplicated while keeping any refusal warning visible.
func (a *Agent) applyPlanMode(value string, timeout time.Duration) (err error) {
	var command, expectedOutput string
	switch value {
	case contracts.OhMyPiModePlan:
		command, expectedOutput = planCommandOn, planCommandOutOn
	case contracts.OhMyPiModeDefault:
		command, expectedOutput = planCommandOff, planCommandOutOff
	default:
		return fmt.Errorf("unsupported Oh My Pi mode value %q", value)
	}
	a.Mu.Lock()
	a.suppressPlanCommandOutput = expectedOutput
	a.Mu.Unlock()
	defer func() {
		// During resumed startup, command_output stays held in resumeFrames until
		// Release(), so start.go clears any remaining suppression right after Release().
		if err != nil || !a.startupSnapshot.Load() {
			a.Mu.Lock()
			if a.suppressPlanCommandOutput == expectedOutput {
				a.suppressPlanCommandOutput = ""
			}
			a.Mu.Unlock()
		}
	}()
	if _, err = a.sendCommand(CommandPrompt, map[string]any{"message": command}, timeout); err != nil {
		return err
	}
	stateRaw, err := a.sendCommand(CommandGetState, nil, timeout)
	if err != nil {
		return err
	}
	a.applyState(stateRaw)
	return nil
}

// applyFastMode records the state that the native command acknowledges.
// The caller holds sessionMu so an older state read cannot replace this reply.
func (a *Agent) applyFastMode(value string, timeout time.Duration) error {
	if value != "true" && value != "false" {
		return fmt.Errorf("unsupported Oh My Pi fast-mode value %q", value)
	}
	raw, err := a.sendCommand(CommandSetFastMode, map[string]any{"enabled": value == "true"}, timeout)
	if err != nil {
		return err
	}
	var result struct {
		Enabled *bool `json:"enabled"`
		Active  *bool `json:"active"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("decode the Oh My Pi fast-mode response: %w", err)
	}
	if result.Enabled == nil || result.Active == nil {
		return fmt.Errorf("the Oh My Pi fast-mode response has no enabled or active state")
	}
	a.Mu.Lock()
	a.fastMode = *result.Enabled
	a.Mu.Unlock()
	return nil
}

// currentSettingsLocked retains every option when a native event changes only one.
// An effort that nobody chose is absent: the Worker merges the refresh as a delta, and an
// empty effort would delete a level that it stored for a request before it called the
// agent. The caller holds Process.Mu.
func (a *Agent) currentSettingsLocked() map[string]string {
	settings := map[string]string{
		agent.OptionIDModel:          a.model,
		contracts.OhMyPiOptionMode:   a.modeValueLocked(),
		agent.OptionIDPermissionMode: a.approvalMode,
		OptionOutputStyle:            a.outputStyle,
		OptionFastMode:               strconv.FormatBool(a.fastMode),
	}
	if a.thinkingLevel != "" {
		settings[agent.OptionIDEffort] = a.thinkingLevel
	}
	return settings
}

// applyModel switches the model with set_model. omp answers with the model it
// settled on, which is the value the agent records: an alias or a provider omp
// resolved differently is omp's answer, not the request.
func (a *Agent) applyModel(model string, timeout time.Duration) error {
	provider, id := splitModelID(model)
	if provider == "" {
		provider = a.providerForModel(id)
	}
	if provider == "" {
		return fmt.Errorf("the model %q states no provider, and the catalog holds none for it", model)
	}
	raw, err := a.sendCommand(CommandSetModel, map[string]any{"provider": provider, "modelId": id}, timeout)
	if err != nil {
		return err
	}
	settled := joinModelID(provider, id)
	var response struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
	}
	if json.Unmarshal(raw, &response) == nil && response.ID != "" {
		settled = joinModelID(response.Provider, response.ID)
	}
	a.Mu.Lock()
	a.model = settled
	a.effectiveModel = settled
	a.fallbackModel = ""
	a.Mu.Unlock()
	return nil
}

// applyThinkingLevel sets the thinking level with set_thinking_level, and records
// the level omp settled on.
//
// omp clamps a level the model does not offer ("max" becomes "xhigh", anything
// becomes "off" on a model that does not reason), and it states a level only
// when the level MOVED, in a thinking_level_changed frame that arrives before the
// command's response. So the settled level is effectiveThinking once the response
// arrives: the frame's level, or the unchanged level when no frame came. omp
// accepts its own `auto` as it is, and then runs a level that it resolves for
// each prompt, so an accepted Auto settles on Auto.
func (a *Agent) applyThinkingLevel(level string, timeout time.Duration) error {
	if _, err := a.sendCommand(CommandSetThinkingLevel, map[string]any{"level": level}, timeout); err != nil {
		return err
	}
	a.Mu.Lock()
	settled := a.effectiveThinking
	if level == agent.EffortAuto || settled == "" {
		settled = level
	}
	a.thinkingLevel = settled
	a.configuredThinking = settled
	a.Mu.Unlock()
	return nil
}

// handleThinkingLevelChanged folds the thinking level omp settled on back into the
// settings.
//
// omp CLAMPS a level to what the model offers, so a model switch alone can move
// it, and it announces the level it settled on. The frame states the effective
// level, and `configured: "auto"` while omp runs its own auto: when it enters
// auto, after a model switch in auto, and for the level that it resolves for
// each prompt. omp states `configured` in no other frame, so a frame without it
// means a level, even for a reader on Auto. A model with no thinking states
// neither, and runs "off". An effort that nobody chose stays unset: the agent
// observes the configured level, omp's own auto included, and publishes the
// settings without an effort, so the Worker broadcasts the observed level.
func (a *Agent) handleThinkingLevelChanged(raw []byte) {
	var frame struct {
		ThinkingLevel string `json:"thinkingLevel"`
		Configured    string `json:"configured"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		slog.Warn("omp thinking_level_changed decode failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	effective := frame.ThinkingLevel
	if effective == "" {
		effective = thinkingOff
	}
	level := frame.Configured
	if level == "" {
		level = effective
	}
	a.publishSettings(func() bool {
		a.effectiveThinking = effective
		observedMoved := a.configuredThinking != level
		a.configuredThinking = level
		if a.thinkingLevel == "" {
			return observedMoved
		}
		if a.thinkingLevel == level {
			return false
		}
		a.thinkingLevel = level
		return true
	})
}

// handleConfigUpdate folds the model and the level that a slash command such as
// `/model` or `/switch` set back into the settings.
//
// The frame states only the level that omp runs, which cannot tell omp's own auto
// apart from a level, so a held or configured Auto stays. A slash command that leaves
// omp's auto also sends a thinking_level_changed frame, which moves the selection. An
// effort that nobody chose stays unset, and the agent observes the level.
func (a *Agent) handleConfigUpdate(raw []byte) {
	var frame struct {
		Model *struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"model"`
		ThinkingLevel string `json:"thinkingLevel"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		slog.Warn("omp config_update decode failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.publishSettings(func() bool {
		changed := false
		if frame.Model != nil && frame.Model.ID != "" {
			changed = a.applyReportedModelLocked(joinModelID(frame.Model.Provider, frame.Model.ID))
		}
		if frame.ThinkingLevel != "" {
			a.effectiveThinking = frame.ThinkingLevel
			configured := a.configuredWithoutReportLocked(frame.ThinkingLevel)
			if configured != a.configuredThinking {
				a.configuredThinking = configured
				changed = changed || a.thinkingLevel == ""
			}
			if a.thinkingLevel != "" && configured != a.thinkingLevel {
				a.thinkingLevel = configured
				changed = true
			}
		}
		return changed
	})
}

// publishSettings states the settings the running agent settled on, whenever a
// value it reports differs from the one this worker holds. `apply` runs under
// a.Mu and reports whether anything moved; nothing publishes when nothing moved.
//
// Every unchanged setting stays in the snapshot: the settings pipeline takes every axis
// at once, and one left out would read as deleted.
func (a *Agent) publishSettings(apply func() bool) {
	a.Mu.Lock()
	changed := apply()
	settings := a.currentSettingsLocked()
	a.Mu.Unlock()
	if !changed {
		return
	}
	a.sink.PersistSettingsRefresh(settings)
}

// stateRefresher coalesces reads requested by native events, local commands, and failed settings writes.
// A request during a read schedules one more read after it. Each native response is about 100 KB.
type stateRefresher struct {
	mu      sync.Mutex
	running bool
	again   bool
	stopped bool
}

// schedule starts a read, or asks the running one for one more.
func (r *stateRefresher) schedule(a *Agent) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	if r.running {
		r.again = true
		r.mu.Unlock()
		return
	}
	r.running = true
	r.mu.Unlock()
	go r.run(a)
}

func (r *stateRefresher) run(a *Agent) {
	for {
		a.sessionMu.Lock()
		raw, err := a.sendCommand(CommandGetState, nil, a.APITimeout())
		if err != nil {
			if !a.IsStopped() {
				slog.Warn("omp state refresh failed", "agent_id", a.AgentID(), "error", err)
			}
		} else {
			a.applyRefreshedState(raw)
		}
		a.sessionMu.Unlock()
		r.mu.Lock()
		if r.again && !r.stopped {
			r.again = false
			r.mu.Unlock()
			continue
		}
		r.running = false
		r.mu.Unlock()
		return
	}
}

// stop ends the refresher. A read that runs finishes; none starts after it.
func (r *stateRefresher) stop() {
	r.mu.Lock()
	r.stopped = true
	r.again = false
	r.mu.Unlock()
}

// applyRefreshedState folds a get_state response into the agent and publishes
// what moved.
func (a *Agent) applyRefreshedState(raw json.RawMessage) {
	a.Mu.Lock()
	prevModel, prevEffort := a.model, a.thinkingLevel
	prevFastMode, prevPlanMode := a.fastMode, a.planMode
	a.Mu.Unlock()
	update := a.applyState(raw)
	a.publishSettings(func() bool {
		return a.model != prevModel || a.thinkingLevel != prevEffort || a.fastMode != prevFastMode || a.planMode != prevPlanMode
	})
	update.publish(a.sink)
}

// handleRetryFallback records a temporary model without changing the selected primary.
func (a *Agent) handleRetryFallback(raw []byte) {
	model := providerkit.StringField(raw, "to")
	if model == "" {
		return
	}
	provider, id := splitModelID(model)
	a.Mu.Lock()
	a.fallbackModel = joinModelID(provider, id)
	a.Mu.Unlock()
}

// applyReportedModelLocked records native state while a temporary fallback runs.
// The caller holds a.Mu. The result states whether the selected primary changed.
func (a *Agent) applyReportedModelLocked(model string) bool {
	a.effectiveModel = model
	if model == a.fallbackModel {
		return false
	}
	a.fallbackModel = ""
	changed := a.model != model
	a.model = model
	return changed
}
