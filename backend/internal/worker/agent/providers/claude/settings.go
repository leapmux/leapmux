package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Option keys for Claude Code option groups.
const (
	OptionOutputStyle    = "outputStyle"
	OptionFastMode       = "fastMode"
	OptionAlwaysThinking = "alwaysThinkingEnabled"
)

// Extended Thinking option IDs. Claude Code only exposes a single
// alwaysThinkingEnabled boolean — it picks thinking.type:"adaptive" vs
// "enabled" per-model — so there is nothing to store beyond on/off. The
// UI label for the "on" option is set per-model in AvailableOptionGroups
// ("Adaptive" for Opus/Sonnet, "On" for Haiku).
const (
	AlwaysThinkingOn  = "on"
	AlwaysThinkingOff = "off"
)

// Fast Mode option IDs.
const (
	FastModeOn  = "on"
	FastModeOff = "off"
)

// OptionGroups returns every Claude configuration axis as config option
// groups: model and effort (omitted for third-party providers that hide
// model/effort UI), output style (when the CLI reports styles), fast mode,
// extended thinking, and the permission mode group (with "auto" filtered when
// the startup probe rejected it). Each group carries its confirmed current
// value; the manager re-derives the model group's default badge.
//
// The current value of the effort group is the chosen effort only. While nobody
// chose one, the level that the CLI reports is the group's observed value, which
// the Worker never stores, so every launch states no effort and the settings files
// of Claude Code decide the level again.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	model, chosenEffort, reportedEffort, mode := a.model, a.chosenEffort, a.reportedEffort, a.permissionModeLocked()
	outputStyle, fastMode, thinking := a.outputStyle, a.fastMode, a.alwaysThinking
	availStyles := a.availableOutputStyles
	autoAvail := a.autoModeAvailable
	a.Mu.Unlock()

	var groups []*leapmuxv1.AvailableOptionGroup

	if catalog := a.availableModelCatalog(); len(catalog) > 0 {
		// Each model carries effort and thinking groups from the native catalog.
		groups = append(groups, providerkit.ModelAndEffortGroups(catalog, model, chosenEffort, agent.EffortGroupLabel, a.modelSubGroups)...)
	} else if model != "" {
		// Hidden model/effort UI (a third-party session, or can_change_model_and_effort
		// =false): there is no selectable catalog, but the session is running a concrete
		// model. Surface it (and its chosen effort, Auto included) as READ-ONLY groups so
		// `remote agent get`/list and the UI show what's running instead of a blank --
		// the model isn't user-changeable here, so the groups are non-mutable. The model
		// name is humanized (claudeFallbackDisplayName) so the readout shows the
		// friendly name of the static catalog row, or a derived name for a model
		// with no row, rather than the raw bracketed id.
		groups = append(groups, providerkit.ReadOnlyModelAndEffortGroups(model, claudeFallbackDisplayName(model), chosenEffort)...)
		if chosenEffort == "" && reportedEffort != "" {
			groups = append(groups, readOnlyUnchosenEffortGroup(reportedEffort))
		}
	}
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, reportedEffort)

	if len(availStyles) > 0 {
		defs := make([]agent.OptionDef, 0, len(availStyles))
		for _, s := range availStyles {
			defs = append(defs, agent.OptionDef{Id: s, Name: providerkit.TitleCaseID(s, ""), Default: s == "default"})
		}
		groups = append(groups, agent.SelectGroup(OptionOutputStyle, "Output Style", agent.OptionOrderProviderThird, outputStyle, defs))
	}

	groups = append(groups, agent.SelectGroup(OptionFastMode, "Fast Mode", agent.OptionOrderProviderSecond, fastMode, []agent.OptionDef{
		{Id: FastModeOn, Name: "On"},
		{Id: FastModeOff, Name: "Off", Default: true},
	}))

	groups = append(groups, a.thinkingGroup(model, thinking))

	if pg := optionids.GroupByID(claudeStaticOptionGroups, agent.OptionIDPermissionMode); pg != nil {
		groups = append(groups, livePermissionModeGroup(pg, mode, autoAvail))
	}

	return groups
}

// readOnlyUnchosenEffortGroup builds the read-only effort group of a session that
// hides its model and effort controls while nobody chose an effort. It offers the
// level that runs and selects none, so OptionGroups reports that level as the
// observed value only. A chosen effort takes ReadOnlyModelAndEffortGroups' group,
// which selects it.
func readOnlyUnchosenEffortGroup(level string) *leapmuxv1.AvailableOptionGroup {
	group := agent.ReadOnlyValueGroup(agent.OptionIDEffort, agent.EffortGroupLabel, agent.OptionOrderEffort, level, providerkit.EffortLabel(level))
	group.CurrentValue, group.DefaultValue = "", ""
	return group
}

// thinkingGroupForModel builds the fallback thinking options for a model.
// The enabled option keeps the ID "on" and follows the native picker's label.
// The label does not select the native request's thinking type.
func thinkingGroupForModel(model, current string) *leapmuxv1.AvailableOptionGroup {
	enabledName := "On"
	if modelUsesAdaptiveThinkingLabel(model) {
		enabledName = "Adaptive"
	}
	return agent.SelectGroup(OptionAlwaysThinking, "Extended Thinking", agent.OptionOrderProviderFirst, current, []agent.OptionDef{
		{Id: AlwaysThinkingOn, Name: enabledName, Default: true},
		{Id: AlwaysThinkingOff, Name: "Off"},
	})
}

// claudeModelSubGroups is Claude's ModelSubGroupsFunc: each model carries its
// effort group AND its extended-thinking group (whose enabled label is per
// model), so the frontend rebuilds both the instant the model selection changes
// rather than waiting for the relaunch a model switch triggers. The carried
// groups hold no current value (the frontend overlays the live selection); only
// their option lists and defaults are model-dependent.
func claudeModelSubGroups(m *agent.ModelInfo) []*leapmuxv1.AvailableOptionGroup {
	groups := agent.EffortSubGroups(m)
	if m != nil {
		groups = append(groups, thinkingGroupForModel(m.Id, ""))
	}
	return groups
}

// livePermissionModeGroup builds a writable permission-mode group from the
// static template. It sets the confirmed value and hides "auto" if the startup
// probe rejects it. The group keeps the template's DefaultValue.
func livePermissionModeGroup(static *leapmuxv1.AvailableOptionGroup, current string, autoAvail bool) *leapmuxv1.AvailableOptionGroup {
	// The catalog also serves resumed sessions, which do not request the
	// new-session mode. Registration.PermissionDefaults.NewSession defines that
	// request. A probe result must not give default_value a second meaning.
	if static != nil && !autoAvail {
		// Filter a copy of the template so the UI cannot offer an unavailable
		// mode. LiveGroup keeps the template's ID, label, default, and order.
		// It then sets the current value from the session.
		//
		// Keep the current mode even if the probe rejected it. A later live switch
		// can succeed after a transient probe failure. Removing that mode leaves
		// CurrentValue without an option, so the frontend shows the wrong mode.
		// This keeps the current value selectable, as ACP's buildOptionGroup does.
		static = providerkit.FilterGroupOptions(static, func(o *leapmuxv1.AvailableOption) bool {
			return o.GetId() != contracts.ClaudeModeAuto || o.GetId() == current
		})
	}
	return providerkit.LiveGroup(static, current)
}

// UpdateSettings applies settings through live control requests when possible.
// The result identifies values that need a restart or a later readback.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.Mu.Lock()
	curModel, held := a.model, a.heldEffortLocked()
	curPermissionMode := a.permissionModeLocked()
	_, permissionUnresolved := a.unresolvedSettings[agent.OptionIDPermissionMode]
	curOutputStyle, curFastMode, curThinking := a.outputStyle, a.fastMode, a.alwaysThinking
	availStyles := a.availableOutputStyles
	a.Mu.Unlock()

	// Normalize the requested model to the same canonical id space a.model and the catalog
	// use, so a re-spelled-but-identical model (a CLI alias like "claude-opus-4-8[1m]" vs the
	// stored "opus[1m]") is recognized as unchanged -- no redundant apply_flag_settings, and
	// the effort resolver's per-model lookup (which keys on normalized catalog ids) can still
	// find the model to apply its ultracode-downgrade guard. The DefaultModelSentinel ("default")
	// passes through normalization unchanged, so the sentinel restart check below still fires.
	reqModel := normalizeClaudeCodeModel(options[agent.OptionIDModel])
	reqEffort := options[agent.OptionIDEffort]

	// Switching to the account-default sentinel can't be done live:
	// apply_flag_settings stores the model string verbatim (it does NOT resolve
	// "default" the way set_model and the --model-omitted launch path do), so it
	// would strand the session on a bogus "default" model. Re-launch so startup
	// resolves it to the concrete model.
	if reqModel == agent.DefaultModelSentinel && reqModel != curModel {
		return agent.RestartRequiredSettings(options)
	}

	flagSettings := map[string]interface{}{}
	changedFlagOptionIDs := make([]string, 0, len(claudeFlagOptionIDs))

	modelChanged := reqModel != "" && reqModel != curModel
	if modelChanged {
		flagSettings["model"] = reqModel
		changedFlagOptionIDs = append(changedFlagOptionIDs, agent.OptionIDModel)
	}
	// Resolve the requested effort against the model it will run under (the new model
	// when this update also switches model) so a combined model+effort change can't
	// push an unsupported effort -- e.g. {model:"sonnet", ultracode:true} -- to the
	// CLI. It keeps the live path consistent with buildModelEffortArgs's launch-time
	// downgrade.
	targetModel := curModel
	if reqModel != "" {
		targetModel = reqModel
	}
	resolver := a.effortResolver()
	effortSettings := resolver.updateFlagSettings(targetModel, reqEffort, held)
	// The worker keeps a chosen effort across a model switch when the new model offers it,
	// so reqEffort then equals the choice and the delta above is empty. A choice that the
	// session does not pin follows the settings files of the new model instead (see
	// pinFlagSettings), so pin it in the same request. pinFlagSettings pins nothing for
	// EffortAuto, which follows the model by itself, and nothing for an effort that nobody
	// chose, whose level the settings files of the new model decide. A session that hides
	// the model and effort controls takes no effort push (see reconcileStartupEffortFlags).
	if len(effortSettings) == 0 && modelChanged && !a.hidesModelEffortUI() {
		effortSettings = resolver.pinFlagSettings(targetModel, reqEffort)
	}
	if len(effortSettings) > 0 {
		maps.Copy(flagSettings, effortSettings)
		changedFlagOptionIDs = append(changedFlagOptionIDs, agent.OptionIDEffort)
	}
	// The choice after this request:
	//   - A requested effort that this request states becomes the choice, resolved against
	//     the model that it runs under, as the request states it. A request that states no
	//     effort, such as one for a session stuck on the account-default placeholder (see
	//     updateFlagSettings), leaves the choice as it is.
	//   - A model switch without an effort ends a choice that the active model catalog
	//     cannot confirm for the new model (D1): the worker cleared it from the request
	//     (clearEffortUnsupportedByModel clears whenever ModelEffortKnown is false or the
	//     model lacks the tier), LeapMux states no level of its own, and the readback
	//     reports the level that then runs as the observed value.
	//   - Any other request without an effort keeps the choice, because a missing effort
	//     does not mean a cleared one: a plan carries only its own options
	//     (applyPlanOptionsLocked).
	chosenEffort := held.chosen
	switch {
	case reqEffort == "":
		if modelChanged && held.chosen != "" && !a.catalogConfirmsEffort(targetModel, held.chosen) {
			chosenEffort = ""
		}
	case len(effortSettings) > 0:
		chosenEffort = resolver.resolveEffort(targetModel, reqEffort)
	}

	if v := options[OptionOutputStyle]; v != "" && v != curOutputStyle {
		if !slices.Contains(availStyles, v) {
			return agent.RestartRequiredSettings(options)
		}
		flagSettings[OptionOutputStyle] = v
		changedFlagOptionIDs = append(changedFlagOptionIDs, OptionOutputStyle)
	}
	if v := options[OptionFastMode]; v != "" && v != curFastMode {
		flagSettings[OptionFastMode] = flagSettingOnOff(v)
		changedFlagOptionIDs = append(changedFlagOptionIDs, OptionFastMode)
	}
	thinkingChange := ""
	requestedThinking := options[OptionAlwaysThinking]
	if !a.supportsThinkingOff(targetModel) {
		requestedThinking = AlwaysThinkingOn
	}
	if v := requestedThinking; v != "" && (v != curThinking || modelChanged) {
		flagSettings[OptionAlwaysThinking] = flagSettingThinking(v)
		changedFlagOptionIDs = append(changedFlagOptionIDs, OptionAlwaysThinking)
		thinkingChange = v
	}

	if len(flagSettings) > 0 {
		if err := a.sendApplyFlagSettings(a.Context(), flagSettings, a.APITimeout()); err != nil {
			slog.Error("apply_flag_settings failed", "agent_id", a.AgentID(), "error", err)
			return agent.RestartRequiredSettings(options)
		}
	}
	// After the flag, which the "on" case resolves against. A refusal leaves the
	// running session thinking the old way, so the live apply did not land, and a
	// relaunch applies the value from the start instead.
	if thinkingChange != "" {
		if err := a.applySessionThinking(a.Context(), thinkingChange, a.APITimeout()); err != nil {
			slog.Error("set_max_thinking_tokens failed", "agent_id", a.AgentID(), "error", err)
			return agent.RestartRequiredSettings(options)
		}
	}

	if mode := options[agent.OptionIDPermissionMode]; mode != "" && (mode != curPermissionMode || permissionUnresolved) {
		if !a.applyPermissionModeLive(mode) {
			return agent.RestartRequiredSettings(options)
		}
	}

	// Read back, persist, and broadcast the flag-settings result ONLY after every live apply has
	// landed -- NOT right after sendApplyFlagSettings above. This keeps a combined change
	// all-or-nothing: if the permission-mode apply fails and returns false for a restart, no
	// half-applied model/effort is broadcast (or folded into a.model/a.chosenEffort) first. The flag
	// settings were already pushed to the CLI; deferring only their read-back/broadcast leaves the
	// in-memory state consistent on the failure path, and the restart supersedes the live apply.
	// The choice lands before the readback, which persists it and confirms it against the CLI.
	if chosenEffort != held.chosen {
		a.Mu.Lock()
		a.chosenEffort = chosenEffort
		a.Mu.Unlock()
	}
	var observedSettings map[string]struct{}
	if len(flagSettings) > 0 {
		observedSettings = a.refreshSettingsFromAgent(a.APITimeout())
		a.refreshAutoCompact()
	}

	if len(flagSettings) > 0 {
		unresolved := make([]string, 0, len(changedFlagOptionIDs))
		for _, id := range changedFlagOptionIDs {
			if _, observed := observedSettings[id]; !observed {
				unresolved = append(unresolved, id)
			}
		}
		a.markSettingsUnresolved(unresolved...)
	}
	return a.SettingsSnapshot()
}

var claudeFlagOptionIDs = []string{
	agent.OptionIDModel,
	agent.OptionIDEffort,
	OptionOutputStyle,
	OptionFastMode,
	OptionAlwaysThinking,
}

func (a *Agent) markSettingsUnresolved(ids ...string) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.unresolvedSettings == nil {
		a.unresolvedSettings = make(map[string]struct{})
	}
	for _, id := range ids {
		a.unresolvedSettings[id] = struct{}{}
	}
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	result := agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
	a.Mu.Lock()
	unresolved := make([]string, 0, len(a.unresolvedSettings))
	for id := range a.unresolvedSettings {
		unresolved = append(unresolved, id)
	}
	permissionPending := a.permissionModeChange != nil
	permissionMode := a.permissionModeLocked()
	a.Mu.Unlock()
	// Read the value and its settlement from the same state, even if a reply followed OptionGroups.
	if permissionMode != "" {
		result.SurfacedOptions[agent.OptionIDPermissionMode] = permissionMode
		result.Settlements[agent.OptionIDPermissionMode] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &permissionMode}
	}
	for _, id := range unresolved {
		result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	if permissionPending {
		result.Settlements[agent.OptionIDPermissionMode] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	return result
}

type permissionModeChange struct {
	requestID string
	requested string
	deferred  bool
	completed bool
	response  claudeCodeControlResult
	err       error
}

// permissionModeLocked derives the displayed mode without overwriting the last native confirmation.
func (a *Agent) permissionModeLocked() string {
	if change := a.permissionModeChange; change != nil && change.deferred {
		return change.requested
	}
	return a.confirmedPermissionMode
}

// completePermissionModeLocked consumes one correlated reply. The caller holds Mu.
func (a *Agent) completePermissionModeLocked(change *permissionModeChange, response claudeCodeControlResult, err error, late bool) {
	if change.completed {
		return
	}
	change.completed = true
	change.response, change.err = response, err
	if a.permissionModeChange != change {
		return
	}
	a.permissionModeChange = nil
	mode := response.Mode
	if err == nil && mode == "" {
		mode = change.requested
	}
	if mode != "" {
		a.confirmPermissionModeLocked(mode)
		change.response.Mode = mode
	} else if late || errors.Is(err, agent.ErrDeliveryUncertain) {
		if a.unresolvedSettings == nil {
			a.unresolvedSettings = make(map[string]struct{})
		}
		a.unresolvedSettings[agent.OptionIDPermissionMode] = struct{}{}
	}
}

// confirmPermissionModeLocked records the mode that Claude Code runs, from its reply to a mode
// request or from its own report. The caller holds Mu.
func (a *Agent) confirmPermissionModeLocked(mode string) {
	if mode == contracts.ClaudeModePlan && a.confirmedPermissionMode != contracts.ClaudeModePlan {
		a.prePlanMode = a.confirmedPermissionMode
	}
	a.confirmedPermissionMode = mode
	delete(a.unresolvedSettings, agent.OptionIDPermissionMode)
	if mode == contracts.ClaudeModeAuto {
		a.autoModeAvailable = true
	}
}

// observePermissionMode follows a change of the permission mode that LeapMux did not ask for.
//
// Claude Code reports each change of its mode on a `status` frame: a change by EnterPlanMode or
// ExitPlanMode, by the answer to a plan, and by a set_permission_mode request. The report is
// the only source for the first ones. Claude Code 2.1.355 returns from plan mode to the mode
// that it had before the plan, and the answer to ExitPlanMode does not state that mode.
//
// The report of a request follows its reply, so the reply confirmed that mode already. While a
// request waits, its reply settles the mode, and the caller of the request publishes it.
//
// The caller is the reader, before it holds the frame back for a resume that is not verified
// yet: a held report would later replace the mode of a newer reply. A session that is not
// verified yet publishes nothing. The settings of its startup state the mode.
func (a *Agent) observePermissionMode(content []byte) {
	if !bytes.Contains(content, []byte(`"permissionMode"`)) ||
		providerkit.StringField(content, "subtype") != contracts.ClaudeSystemSubtypeStatus || !claudeIsLiveRootFrame(content) {
		return
	}
	mode := providerkit.StringField(content, "permissionMode")
	if mode == "" {
		return
	}
	a.Mu.Lock()
	changed := mode != a.confirmedPermissionMode
	if changed {
		a.confirmPermissionModeLocked(mode)
	}
	requested := a.permissionModeChange != nil
	a.Mu.Unlock()
	if !changed || requested || a.resumeOutput != nil && !a.resumeOutput.OutputAdmitted() {
		return
	}
	a.routeClaudeOutput(func() { a.sink.UpdatePermissionMode(mode) })
	a.queuePermissionApprovals()
}

// PlanExitMode is the mode from before the plan, to which Claude Code returns when the approval
// of the plan states none (agent.PlanExitModeReporter).
func (a *Agent) PlanExitMode() string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.prePlanMode
}

// A deferred mode request authorizes pending tools without restarting the active turn.
// Its reply later confirms or replaces the displayed mode.
func (a *Agent) applyPermissionModeLive(mode string) bool {
	_, err := a.sendSetPermissionMode(a.Context(), mode, min(permissionModeApplyTimeout, a.APITimeout()))
	if err != nil && !errors.Is(err, errControlTimeout) {
		slog.Error("set_permission_mode failed", "agent_id", a.AgentID(), "mode", mode, "error", err)
		return false
	}
	a.queuePermissionApprovals()
	return true
}

// refreshSettingsFromAgent sends get_settings and updates internal state with
// the actual applied values from Claude Code.
func (a *Agent) refreshSettingsFromAgent(timeout time.Duration) map[string]struct{} {
	resp, err := a.sendControlAndWait(a.Context(), `{"subtype":"get_settings"}`, timeout)
	if err != nil {
		slog.Warn("get_settings failed", "agent_id", a.AgentID(), "error", err)
		return nil
	}
	if len(resp.RawResponse) == 0 {
		return nil
	}

	var settings struct {
		Effective *struct {
			OutputStyle           string `json:"outputStyle"`
			FastMode              *bool  `json:"fastMode"`
			AlwaysThinkingEnabled *bool  `json:"alwaysThinkingEnabled"`
		} `json:"effective"`
		Applied *struct {
			Model     string  `json:"model"`
			Effort    *string `json:"effort"`
			Ultracode *bool   `json:"ultracode"`
		} `json:"applied"`
	}
	if err := json.Unmarshal(resp.RawResponse, &settings); err != nil {
		slog.Warn("get_settings response parse failed", "agent_id", a.AgentID(), "error", err)
		return nil
	}
	observed := make(map[string]struct{}, len(claudeFlagOptionIDs))
	if settings.Applied != nil {
		if settings.Applied.Effort != nil || settings.Applied.Ultracode != nil {
			observed[agent.OptionIDEffort] = struct{}{}
		}
		if settings.Applied.Model != "" {
			observed[agent.OptionIDModel] = struct{}{}
		}
	}
	if settings.Effective != nil {
		observed[OptionFastMode] = struct{}{}
		observed[OptionAlwaysThinking] = struct{}{}
		if settings.Effective.OutputStyle != "" {
			observed[OptionOutputStyle] = struct{}{}
		}
	}

	a.Mu.Lock()
	for id := range observed {
		delete(a.unresolvedSettings, id)
	}
	if settings.Applied != nil && settings.Applied.Model != "" {
		// Settle a.model onto the concrete model the CLI resolved. Once the concrete
		// identity is known it -- not the "default" sentinel -- is what the tab selects,
		// persists, broadcasts, and resolves effort/window against: the sentinel is only
		// the pre-resolution placeholder and never reclaims precedence once a concrete
		// model exists (so a relaunch pins the concrete model rather than re-resolving
		// the account default -- intended). ensureSettledModelListed then surfaces this
		// model in the picker when the CLI's selectable list omitted it.
		a.model = normalizeClaudeCodeModel(settings.Applied.Model)
		if a.accountDefaultModel == agent.DefaultModelSentinel {
			a.accountDefaultModel = a.model
		}
	} else if a.model == agent.DefaultModelSentinel {
		// The account-default sentinel launches without --model and relies on
		// get_settings echoing the concrete model the CLI resolved. Claude Code 2.1.x
		// always populates applied.model with a concrete id -- get_settings computes it
		// eagerly via getMainLoopModel(), which resolves the account default and never
		// returns empty or the literal "default" (verified against the 2.1.170 binary).
		// So this branch is defense-in-depth against a malformed/forward-incompatible
		// response: an empty applied.model would otherwise strand a.model on the literal
		// "default" and leak it into persistence, the broadcast, and the settings-changed
		// notification. We can't synthesize the concrete model, so surface it.
		slog.Warn("get_settings omitted applied.model for the account-default launch; model stays unresolved",
			"agent_id", a.AgentID())
	}
	// a.model is updated just above from applied.model, so the ultracode/model
	// gate inside effortFromApplied sees the model the CLI actually applied.
	if _, effortObserved := observed[agent.OptionIDEffort]; effortObserved {
		a.applyReportedEffortLocked(settings.Applied.Effort, settings.Applied.Ultracode)
	}
	if settings.Effective != nil && settings.Effective.OutputStyle != "" {
		a.outputStyle = settings.Effective.OutputStyle
	}
	// get_settings' `effective` is the CLI's MERGED settings map (verified by
	// disassembling the 2.1.170 binary: getSettings spreads PU().settings).
	// apply_flag_settings DELETES a key when sent null, so a flag cleared to its
	// default is ABSENT from `effective` and decodes here as a nil *bool. A nil thus
	// means "at the CLI default", NOT "unchanged": settle the field on that concrete
	// default rather than leaving the previous value stale. Otherwise turning Fast
	// Mode off (flagSettingOnOff sends null) or Extended Thinking on
	// (flagSettingThinking sends null) strands a.fastMode/a.alwaysThinking on the
	// prior setting, which then persists -- desyncing the settings-changed baseline
	// from the running session, so a later toggle compares against the wrong stored
	// value and its notification silently no-ops or shows a reversed transition.
	if settings.Effective != nil && settings.Effective.FastMode != nil && *settings.Effective.FastMode {
		a.fastMode = FastModeOn
	} else if settings.Effective != nil {
		a.fastMode = FastModeOff // nil == cleared to the CLI default (off)
	}
	if settings.Effective != nil && settings.Effective.AlwaysThinkingEnabled != nil && !*settings.Effective.AlwaysThinkingEnabled {
		a.alwaysThinking = AlwaysThinkingOff
	} else if settings.Effective != nil {
		a.alwaysThinking = AlwaysThinkingOn // nil == cleared to the CLI default (on)
	}
	if !a.supportsThinkingOffLocked(a.model) {
		a.alwaysThinking = AlwaysThinkingOn
	}
	model, chosenEffort, reportedEffort := a.model, a.chosenEffort, a.reportedEffort
	outputStyle, fastMode, thinking := a.outputStyle, a.fastMode, a.alwaysThinking
	a.Mu.Unlock()

	slog.Info("agent settings refreshed",
		"agent_id", a.AgentID(),
		"model", model,
		"effort", chosenEffort,
		"reportedEffort", reportedEffort,
		"outputStyle", outputStyle,
		"fastMode", fastMode,
		"alwaysThinking", thinking,
	)

	// get_settings does not report permission mode, so OMIT it from the refresh
	// map: an absent key preserves the stored DB value, including startup-time raw
	// set_permission_mode changes that are applied again after startup. model/
	// outputStyle/fastMode/thinking are all concrete here, so they upsert. The effort
	// is persisted only when someone chose it: the level that runs for an effort that
	// nobody chose is never stored, and the stored value is then empty as well.
	refresh := optionmap.Map{
		agent.OptionIDModel:  model,
		OptionOutputStyle:    outputStyle,
		OptionFastMode:       fastMode,
		OptionAlwaysThinking: thinking,
	}
	if chosenEffort != "" {
		refresh[agent.OptionIDEffort] = chosenEffort
	}
	if a.resumeOutput.SettingsReady() {
		a.sink.PersistSettingsRefresh(refresh)
	}
	return observed
}

// applyReportedEffortLocked folds the effort that get_settings reported into the
// agent. The report always becomes reportedEffort. It replaces the choice only while
// a choice exists, so no readback turns a level that nobody chose into a choice. The
// caller holds a.Mu. effortResolver reads a.availableModels lock-free, so it is safe
// to call here.
func (a *Agent) applyReportedEffortLocked(appliedEffort *string, ultracode *bool) {
	reported := a.effortResolver().effortFromApplied(appliedEffort, ultracode, a.runningEffortLocked(), a.model)
	a.reportedEffort = reported
	switch {
	case a.chosenEffort == "":
		// Nobody chose an effort: the report is the observed value only.
	case a.chosenEffort == agent.EffortAuto && a.builtInAutoEffort:
		// The CLI runs LeapMux's own Auto request. get_settings reports the built-in
		// automatic effort as the concrete level that it resolves to for the current
		// model, and Claude Code 2.1.334 sends no field that tells it apart from a
		// pinned level. The record of the request that selected it (see
		// sendApplyFlagSettings) keeps EffortAuto instead.
	case reported != "":
		// Any other choice takes the level that the CLI runs: a level that the CLI
		// clamped for a model that lacks it, or the settings level of a startup whose
		// Auto request the CLI refused.
		a.chosenEffort = reported
	}
}

// runningEffortLocked returns the effort that the session runs as far as LeapMux
// knows: the effort that get_settings reported last, else the choice before the
// first report. It is never EffortAuto, because the CLI runs a concrete level for
// it. The caller holds a.Mu.
func (a *Agent) runningEffortLocked() string {
	if a.reportedEffort != "" || a.chosenEffort == agent.EffortAuto {
		return a.reportedEffort
	}
	return a.chosenEffort
}

// catalogConfirmsEffort reports whether the active model catalog exposed by
// OptionGroups describes modelID and offers effort. It matches the Worker's
// ModelEffortKnown and EffortSupportedByModel rules so a model switch whose
// effort the Worker cleared never leaves a stale chosenEffort behind for
// refreshSettingsFromAgent or SettingsSnapshot to persist again.
func (a *Agent) catalogConfirmsEffort(modelID, effort string) bool {
	if agent.UsesAccountDefaultModel(modelID) {
		return false
	}
	model := agent.FindAvailableModel(a.availableModelCatalog(), modelID)
	if model == nil {
		return false
	}
	return effortListContains(model.SupportedEfforts, effort)
}

// heldEffortLocked returns the effort that a live change starts from. The caller
// holds a.Mu.
func (a *Agent) heldEffortLocked() heldEffort {
	return heldEffort{chosen: a.chosenEffort, running: a.runningEffortLocked()}
}

// flagSettingOnOff maps an "on"/"off" string to a boolean flag setting value
// for apply_flag_settings. "on" → true, anything else → nil (which resets
// the flag to its default).
func flagSettingOnOff(v string) interface{} {
	if v == FastModeOn {
		return true
	}
	return nil
}

// flagSettingThinking maps an "on"/"off" string to the alwaysThinkingEnabled
// flag value for apply_flag_settings. "off" → false (thinking disabled).
// Anything else returns nil, which removes the key from flagSettings and
// lets Claude Code fall back to its default-on behavior — internally picking
// type:"adaptive" or type:"enabled" per its own model gate.
//
// The flag changes the SETTINGS only. applySessionThinking states why the
// running session needs a second request.
func flagSettingThinking(v string) interface{} {
	if v == AlwaysThinkingOff {
		return false
	}
	return nil
}

// sessionThinkingTokens maps an "on"/"off" string to the set_max_thinking_tokens
// value that applies it to the running session. "off" → 0 (thinking disabled).
// Anything else returns nil, which returns the session to the default that
// alwaysThinkingEnabled selects.
func sessionThinkingTokens(v string) *int {
	if v == AlwaysThinkingOff {
		disabled := 0
		return &disabled
	}
	return nil
}

// applySessionThinking applies an Extended Thinking value to the running session.
//
// apply_flag_settings alone is not enough. It changes alwaysThinkingEnabled in
// the settings, which get_settings reads back, but Claude Code computes the
// session's thinking configuration ONCE, at startup (verified against the 2.1.289
// binary: the print-mode session keeps that value, and no settings change
// refreshes it). A flag change alone therefore left every later request thinking
// as it did at startup, while the readback and the UI reported "Off".
// set_max_thinking_tokens is the control request that changes the running value.
//
// The native catalog states whether a model accepts disabled thinking.
// Models that require thinking coerce a disabled session back to adaptive thinking.
//
// Call it AFTER the apply_flag_settings that carries the same value. The CLI
// resolves the null of the "on" case against alwaysThinkingEnabled, so the flag
// must already be cleared, or "on" resolves to disabled thinking again.
func (a *Agent) applySessionThinking(ctx context.Context, v string, timeout time.Duration) error {
	return a.sendSetMaxThinkingTokens(ctx, sessionThinkingTokens(v), timeout)
}
