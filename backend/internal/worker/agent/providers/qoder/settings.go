package qoder

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const qoderSettingsTimeout = 2 * time.Second

// OptionGroups returns every configuration axis this agent currently reports.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.mu.Lock()
	model := a.model
	models := qoderMergedModels(a.models, a.customModels)
	modelsReported := a.modelsReported
	effort, observedEffort := a.effort, a.observedEffort
	thinking := qoderThinkingValue(a.thinking)
	outputStyleGroup := a.outputStyleGroupLocked()
	mode := a.displayedModeLocked()
	permissionGroup := qoderPermissionModeGroup(mode)
	permissionGroup.Options = slices.DeleteFunc(permissionGroup.Options, func(option *leapmuxv1.AvailableOption) bool {
		return slices.Contains(a.disabledPermissionModes, option.Id)
	})
	a.mu.Unlock()
	groups := []*leapmuxv1.AvailableOptionGroup{
		qoderEffortGroup(effort),
		qoderThinkingGroup(thinking),
		outputStyleGroup,
		permissionGroup,
	}
	// An effort that nobody chose shows the level that the Qoder configuration gives the model.
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, observedEffort)
	if modelGroup := qoderModelGroup(models, model, !modelsReported); modelGroup != nil {
		groups = append([]*leapmuxv1.AvailableOptionGroup{modelGroup}, groups...)
	}
	return groups
}

// handlePermissionPolicy applies the SDK's restrictions to the mode picker.
func (a *Agent) handlePermissionPolicy(raw []byte) {
	var update struct {
		Policy *struct {
			DisabledModes *[]string `json:"disabledModes"`
		} `json:"permissionPolicy"`
	}
	if json.Unmarshal(raw, &update) != nil || update.Policy == nil || update.Policy.DisabledModes == nil {
		return
	}
	disabled := slices.Clone(*update.Policy.DisabledModes)
	slices.Sort(disabled)
	disabled = slices.Compact(disabled)
	a.mu.Lock()
	changed := !slices.Equal(disabled, a.disabledPermissionModes)
	a.disabledPermissionModes = disabled
	a.mu.Unlock()
	if changed {
		a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	}
}

// SettingsSnapshot returns the live option values.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return agent.ConfirmedSettings(a.surfacedSettingsLocked())
}

// surfacedSettingsLocked returns the option values that the agent reports. An agent that holds no
// effort reports none, so the browser shows that the Qoder configuration decides. The caller holds
// a.mu.
func (a *Agent) surfacedSettingsLocked() optionmap.Map {
	values := optionmap.Map{
		OptionThinking:               qoderThinkingValue(a.thinking),
		OptionOutputStyle:            a.displayedOutputStyleLocked(),
		agent.OptionIDPermissionMode: a.displayedModeLocked(),
	}
	if a.effort != "" {
		values[agent.OptionIDEffort] = a.effort
	}
	if a.model != "" {
		values[agent.OptionIDModel] = a.model
	}
	return values
}

// displayedOutputStyleLocked shows Auto for an agent that launched with Auto.
// Otherwise it shows the style that the initialize reply reports, so a name
// that Qoder does not know shows `default`, the style that runs. Before the
// reply, it shows the launch value.
func (a *Agent) displayedOutputStyleLocked() string {
	if strings.TrimSpace(a.outputStyle) == "" || a.outputStyle == qoderOutputStyleAuto {
		return qoderOutputStyleAuto
	}
	if a.runningOutputStyle != "" {
		return a.runningOutputStyle
	}
	return a.outputStyle
}

// outputStyleGroupLocked lists the styles that the session reports, or the
// built-in styles before a report. It keeps the current style visible when the
// list lacks it.
func (a *Agent) outputStyleGroupLocked() *leapmuxv1.AvailableOptionGroup {
	current := a.displayedOutputStyleLocked()
	styles := qoderBuiltinOutputStyles
	if a.outputStyles != nil {
		styles = a.outputStyles
	}
	if current != qoderOutputStyleAuto && !slices.Contains(styles, current) {
		styles = append(slices.Clone(styles), current)
	}
	return qoderOutputStyleGroup(current, styles)
}

// displayedModeLocked shows Plan while Qoder's separate Plan state is active.
func (a *Agent) displayedModeLocked() string {
	if a.planMode {
		return contracts.QoderModePlan
	}
	return a.permissionMode
}

// UpdateSettings sends model, effort and mode choices to Qoder's control channel. A model switch
// and an effort change both go through set_model, which states the effort for the model that it
// selects (qoderNativeEffort): Qoder keeps an effort for each model, so a switch that stated none
// would leave the new model on its own effort. An Extended Thinking or Output Style change needs a
// restart, because Qoder takes each at launch. A model switch with an explicit thinking choice
// restarts too: the launch applies `--thinking` to the launch model only, set_model carries no
// thinking state, and Qoder 1.1.101 has no control that sets adaptive thinking. A choice of the
// running value needs none.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.mu.Lock()
	running := map[string]string{
		OptionThinking:    qoderThinkingValue(a.thinking),
		OptionOutputStyle: a.displayedOutputStyleLocked(),
	}
	currentModel, effort := a.model, a.effort
	thinking := qoderThinkingValue(a.thinking)
	a.mu.Unlock()
	thinkingOff := thinking == qoderThinkingOff
	for id, value := range running {
		if requested, ok := options[id]; ok && requested != value {
			return agent.RestartRequiredSettings(options)
		}
	}
	requestedEffort := options[agent.OptionIDEffort]
	effortChanges := requestedEffort != "" && requestedEffort != effort
	if effortChanges {
		effort = requestedEffort
	}
	model, modelGiven := options[agent.OptionIDModel]
	if !modelGiven {
		model = currentModel
	}
	if modelGiven && model != currentModel && thinking != qoderThinkingAuto {
		return agent.RestartRequiredSettings(options)
	}
	// Thinking Off states `none` for every model, so an effort change alone needs no request. The
	// chosen effort applies when thinking returns, which restarts the agent.
	sendModel := modelGiven || effortChanges && !thinkingOff
	if sendModel && !modelGiven && currentModel == "" {
		// set_model needs a model, and the agent knows none yet. The launch states the effort.
		return agent.RestartRequiredSettings(options)
	}

	result := agent.SettingsApplyResult{AppliedLive: true, Settlements: agent.OptionSettlements{}}
	if sendModel {
		if err := a.applyModel(model, effort); err != nil {
			result.AppliedLive = false
			if modelGiven {
				result.Settlements[agent.OptionIDModel] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			}
			if effortChanges {
				result.Settlements[agent.OptionIDEffort] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			}
		} else {
			if modelGiven {
				result.Settlements[agent.OptionIDModel] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &model}
			}
			if effort == "" && model != currentModel {
				a.readConfiguredEffort()
			}
		}
	} else if effortChanges {
		a.mu.Lock()
		a.effort = effort
		a.mu.Unlock()
	}
	if value, ok := options[agent.OptionIDPermissionMode]; ok {
		if err := a.applyPermissionMode(value); err != nil {
			result.Settlements[agent.OptionIDPermissionMode] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			result.AppliedLive = false
		} else {
			result.Settlements[agent.OptionIDPermissionMode] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &value}
		}
	}
	for id, value := range options {
		if _, settled := result.Settlements[id]; settled {
			continue
		}
		switch id {
		case agent.OptionIDEffort, OptionThinking, OptionOutputStyle:
			result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &value}
		default:
			result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
			result.AppliedLive = false
		}
	}
	a.mu.Lock()
	result.SurfacedOptions = a.surfacedSettingsLocked()
	a.mu.Unlock()
	return result
}

// applyModel sends set_model and records the model that Qoder acknowledged and the effort that the
// request stated for it.
func (a *Agent) applyModel(model, effort string) error {
	if model == "" {
		return errors.New("the qoder model id is empty")
	}
	request := map[string]any{
		"subtype": contracts.QoderControlRequestSubtypeSetModel,
		"model":   model,
	}
	a.mu.Lock()
	thinking := a.thinking
	a.mu.Unlock()
	if level, stated := qoderNativeEffort(effort, thinking); stated {
		// Qoder 1.1.111 reads the effort as `reasoningEffort ?? reasoning_effort`, so a null
		// `reasoningEffort` falls through to the absent snake-case key and arrives as no effort at
		// all. The snake-case key alone carries both a level and null.
		request["reasoning_effort"] = level
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if _, err := a.sendControlAndWait(string(body), qoderSettingsTimeout); err != nil {
		return err
	}
	a.mu.Lock()
	if a.model != model {
		// `--reasoning-effort auto` applies to the launch model only.
		a.launchAutoEffort = false
	}
	a.model = model
	a.effort = effort
	a.mu.Unlock()
	return nil
}

// qoderNativeEffort returns the `reasoning_effort` of a set_model request for a value of the effort
// axis, and whether the request states one. Qoder writes the value into the configuration of the
// model that the request selects, for this session only.
//   - Thinking Off states `none`, as its launch does. A model switch with thinking Off restarts
//     (UpdateSettings), so this request selects the model that already runs.
//   - Auto states null. Qoder then drops the effort of the model, also the user's preference for
//     it, and the model runs its own default. Qoder ignores its word `auto` here.
//   - A level states that level.
//   - An absent effort states nothing, so the model runs the effort of the Qoder configuration.
func qoderNativeEffort(effort, thinking string) (level *string, stated bool) {
	switch {
	case qoderThinkingValue(thinking) == qoderThinkingOff:
		none := contracts.QoderEffortLevelNone
		return &none, true
	case effort == "":
		return nil, false
	case effort == agent.EffortAuto:
		return nil, true
	default:
		return &effort, true
	}
}

// readConfiguredEffort reads the effort that the Qoder configuration gives the running model, for an
// agent that holds no effort, and records a level that the effort menu offers as the observed value.
// get_settings reports the effort of the model's configuration (the user's preference for it), or
// null when the model runs its own default. Nobody chose that level, so it never becomes the effort,
// and nothing persists it (D7): every launch states no effort, and the configuration decides again.
// Thinking Off runs `none`, which the Extended Thinking setting owns, so the agent then reads
// nothing. A read that fails leaves no observed value.
//
// A resume of an unset effort states `auto` (qoderLaunchStatesAuto), so until a model switch the
// launch model runs Qoder's Auto, its own default, and get_settings reports null. The observed value
// is then Auto, so the chip says what runs. A level that get_settings reports replaces it.
func (a *Agent) readConfiguredEffort() {
	a.mu.Lock()
	skip := a.effort != "" || qoderThinkingValue(a.thinking) == qoderThinkingOff
	a.observedEffort = ""
	if !skip && a.launchAutoEffort {
		a.observedEffort = agent.EffortAuto
	}
	a.mu.Unlock()
	if skip {
		return
	}
	body, err := json.Marshal(map[string]string{"subtype": contracts.QoderControlRequestSubtypeGetSettings})
	if err != nil {
		return
	}
	result, err := a.sendControlAndWait(string(body), qoderSettingsTimeout)
	if err != nil {
		slog.Warn("qoder: read the configured effort", "agent_id", a.AgentID(), "error", err)
		return
	}
	var settings struct {
		Applied struct {
			Effort *string `json:"effort"`
		} `json:"applied"`
	}
	if json.Unmarshal(result.RawResponse, &settings) != nil || settings.Applied.Effort == nil || !qoderMenuLevel(*settings.Applied.Effort) {
		return
	}
	a.mu.Lock()
	a.observedEffort = *settings.Applied.Effort
	a.mu.Unlock()
}

// qoderMenuLevel reports whether the effort menu offers level as a level. Auto is no level, and
// `none` belongs to the Extended Thinking setting.
func qoderMenuLevel(level string) bool {
	return level != agent.EffortAuto && slices.ContainsFunc(qoderEffortLevels, func(def agent.OptionDef) bool { return def.Id == level })
}

// applyPermissionMode sends set_permission_mode and records the mode.
func (a *Agent) applyPermissionMode(mode string) error {
	body, err := json.Marshal(map[string]string{
		"subtype": contracts.QoderControlRequestSubtypeSetPermissionMode,
		"mode":    mode,
	})
	if err != nil {
		return err
	}
	resp, err := a.sendControlAndWait(string(body), qoderSettingsTimeout)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if resp.Mode != "" {
		a.permissionMode = resp.Mode
	} else {
		a.permissionMode = mode
	}
	a.mu.Unlock()
	return nil
}
