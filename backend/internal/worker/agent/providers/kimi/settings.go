package kimi

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Kimi Code's settings.
//
// A session's model, thinking level, permission mode, plan mode and swarm mode
// all live on its main agent, and POST /sessions/{id}/profile changes any of
// them at once. Flat agent frames report the effective settings.
// Flat usage frames report the current context.
//
// Plan mode is a switch beside the permission mode on the server, and one value
// of the permission-mode axis in LeapMux: the plan toggle and the plan approval
// read one axis for every provider. `plan` therefore means "plan mode on", and
// every other value means "plan mode off, in this permission mode". The
// permission mode the server keeps under plan mode stays what it was, so a plan
// the model leaves by itself returns to it.

// kimiOptionSwarmMode is the option-group id of the swarm-mode switch.
const kimiOptionSwarmMode = "swarmMode"

// The two values of the swarm-mode switch.
const (
	kimiSwarmOff = "off"
	kimiSwarmOn  = "on"
)

// kimiSettings is the live configuration of the session's main agent.
type kimiSettings struct {
	model string
	// effort is LeapMux's effort value, the selection:
	//   - "" when nobody chose one. The session states no level, so the server
	//     binds the level that the user's Kimi configuration gives. A status read
	//     never makes that level the selection: it stays observed
	//     (observedEffortLocked), so LeapMux never stores it, and each launch lets
	//     the configuration decide again.
	//   - A thinking level, which the session states. A status read takes the
	//     level that the server settles on.
	//   - EffortAuto, which states `on`. The server then runs the model's own
	//     default and ignores the configuration. It reports the level that `on`
	//     resolved to, so this value is the only record of the choice. A status
	//     read replaces it only with a level that came from outside LeapMux
	//     (foldThinkingLocked).
	effort string
	// permission is the server's permission mode, manual, yolo or auto. It
	// keeps its value under plan mode.
	permission string
	planMode   bool
	swarmMode  bool
}

// permissionOption is the value of LeapMux's permission-mode axis.
func (s kimiSettings) permissionOption() string {
	if s.planMode {
		return contracts.KimiModePlan
	}
	return s.permission
}

// swarmOption is the value of the swarm-mode switch.
func (s kimiSettings) swarmOption() string {
	if s.swarmMode {
		return kimiSwarmOn
	}
	return kimiSwarmOff
}

// kimiPermissionModes are LeapMux's permission-mode axis for Kimi Code, with
// the names and descriptions Kimi's own UI gives them.
var kimiPermissionModes = []agent.OptionDef{
	{Id: contracts.KimiModeManual, Name: "Always Ask", Default: true, Description: "Read files freely; ask before everything else"},
	{Id: contracts.KimiModeYolo, Name: "Ask When Needed", Description: "Run routine edits and commands; ask for risky actions, questions and plans"},
	{Id: contracts.KimiModeAuto, Name: "Never Ask", Description: "Run everything and decide every request automatically"},
	{Id: contracts.KimiModePlan, Name: "Plan", Description: "Research and write a plan; no edits until you approve it"},
}

// kimiSwarmModes are the two values of the swarm-mode switch.
var kimiSwarmModes = []agent.OptionDef{
	{Id: kimiSwarmOff, Name: "Off", Default: true, Description: "Run one agent, which starts subagents when it decides to"},
	{Id: kimiSwarmOn, Name: "On", Description: "Plan the work as a swarm of parallel subagents"},
}

func kimiPermissionGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Permissions", agent.OptionOrderPermissionMode, current, kimiPermissionModes)
}

func kimiSwarmGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(kimiOptionSwarmMode, "Swarm", agent.OptionOrderProviderFirst, current, kimiSwarmModes)
}

// kimiStaticOptionGroups are the axes that do not depend on a running agent.
// The registration and OptionGroups both read them.
var kimiStaticOptionGroups = []*leapmuxv1.AvailableOptionGroup{kimiPermissionGroup(""), kimiSwarmGroup("")}

// OptionGroups returns every axis with its current value, and the level that runs
// as the observed value of an effort that nobody chose.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	settings, models := a.settings, a.catalog.models
	observed := a.observedEffortLocked()
	a.Mu.Unlock()
	groups := providerkit.ModelAndEffortGroups(models, settings.model, settings.effort, agent.EffortGroupLabel, nil)
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, observed)
	return append(groups, kimiPermissionGroup(settings.permissionOption()), kimiSwarmGroup(settings.swarmOption()))
}

// observedEffortLocked returns the level that the current model runs while
// nobody chose an effort, or "". The caller holds a.Mu.
func (a *Agent) observedEffortLocked() string {
	if a.settings.effort != "" || a.lastThinking.model != a.settings.model {
		return ""
	}
	return a.lastThinking.level
}

// SettingsSnapshot confirms every current value.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

// kimiStatus is the main agent's current settings and usage from native push frames.
type kimiStatus struct {
	HasContextUsage  bool
	Busy             bool
	Model            string
	ThinkingLevel    string
	Permission       string
	PlanMode         bool
	SwarmMode        bool
	ContextTokens    int64
	MaxContextTokens int64
}

// readStatus reads the native push state, subscribing first when it has not arrived.
func (a *Agent) readStatus(ctx context.Context, sessionID string) (kimiStatus, error) {
	if err := ctx.Err(); err != nil {
		return kimiStatus{}, err
	}
	if !a.stream.tracksSession(sessionID) {
		if err := a.stream.subscribe(ctx, sessionID); err != nil {
			return kimiStatus{}, err
		}
	}
	return a.stream.waitSessionStatus(ctx, sessionID, func(kimiStatus) bool { return true })
}

func (a *Agent) confirmProfileStatus(ctx context.Context, sessionID string, config map[string]any) (kimiStatus, error) {
	if _, err := a.readStatus(ctx, sessionID); err != nil {
		return kimiStatus{}, err
	}
	return a.stream.waitSessionStatus(ctx, sessionID, func(status kimiStatus) bool {
		return kimiStatusMatchesProfile(status, config)
	})
}

// applyStatus folds a status read into the settings. The reported level never
// becomes a selection that nobody made (foldThinkingLocked).
func (a *Agent) applyStatus(status kimiStatus) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	a.applyStatusLocked(status, false)
}

// applyStatusLocked is applyStatus for a caller that holds a.Mu. frame is true
// for a status frame that the stream's dispatcher folds in stream order, and
// false for a status read, which is the newest state that the stream observed:
// the dispatcher can still hold older frames.
func (a *Agent) applyStatusLocked(status kimiStatus, frame bool) bool {
	if status.Model != "" {
		a.settings.model = status.Model
	}
	if status.ThinkingLevel != "" {
		a.foldThinkingLocked(a.settings.model, status.ThinkingLevel, frame)
	}
	if status.Permission != "" {
		a.settings.permission = status.Permission
	}
	a.settings.planMode = status.PlanMode
	a.settings.swarmMode = status.SwarmMode
	if status.HasContextUsage || status.MaxContextTokens > 0 || status.ContextTokens > 0 {
		var tokens, window *int64
		if status.HasContextUsage || status.ContextTokens != 0 {
			tokens = &status.ContextTokens
		}
		if status.HasContextUsage || status.MaxContextTokens != 0 {
			window = &status.MaxContextTokens
		}
		return a.recordContextLocked(tokens, window)
	}
	return false
}

// kimiModelLevel is a thinking level that the server reported on a model.
type kimiModelLevel struct {
	model, level string
}

// kimiAutoResolution is what the worker knows of the level that Kimi Code
// resolved for LeapMux's own Auto request. The status reports that resolved level,
// so only this record tells it from a level that came from outside LeapMux.
type kimiAutoResolution struct {
	// resolved is the level that the reply of the request reported, or the zero
	// value while the reply is unknown.
	resolved kimiModelLevel
	// settling is true while the request's own status frames may still arrive:
	// from the request until the worker folds a status equal to its reply. The
	// stream queues frames for its dispatcher, so a frame of the request can
	// arrive after the reply, with the level that the old model carried over.
	settling bool
}

// foldThinkingLocked folds a level that a status reports on model. The caller
// holds a.Mu.
//
//   - With no selection, the level stays observed: it never becomes the selection.
//   - A chosen level takes the level that the server settles on.
//   - Auto stays Auto while the level is unknown, while its own request settles,
//     and on a model other than the one that Auto resolved for. On that model,
//     another level came from outside LeapMux: another client's profile write or
//     prompt with a `thinking` override, or the `/effort` command of a Kimi
//     terminal UI on the session. That level replaces Auto.
//
// Only a frame judges Auto. A status read (frame is false) is the newest state
// that the stream observed, and the dispatcher can still hold an older frame of
// LeapMux's own request, with the level that the old model carried over.
func (a *Agent) foldThinkingLocked(model, level string, frame bool) {
	reported := kimiModelLevel{model: model, level: level}
	a.lastThinking = reported
	if frame {
		a.lastFrameThinking = reported
	}
	switch a.settings.effort {
	case "":
		return
	case agent.EffortAuto:
	default:
		a.settings.effort = level
		return
	}
	if !frame {
		return
	}
	auto := &a.autoResolution
	switch {
	case auto.resolved.model == "":
	case auto.settling:
		auto.settling = reported != auto.resolved
	case auto.resolved.model == model && auto.resolved.level != level:
		a.settings.effort = level
		*auto = kimiAutoResolution{}
	}
}

// kimiProfileReply is the part of the reply of POST /sessions/{id}/profile that the
// worker reads: the main agent's state after the write (`readAgentState`).
type kimiProfileReply struct {
	Agent *struct {
		Model    string `json:"model"`
		Thinking string `json:"thinking"`
	} `json:"agent"`
}

// postSettingsProfile posts a settings write that moves the session to an effort.
// A write that states the thinking word of Auto is LeapMux's own Auto request, and
// its reply records the level that the server resolved for it.
func (a *Agent) postSettingsProfile(ctx context.Context, sessionID, effort string, config map[string]any) error {
	if _, states := config[kimiConfigThinking]; !states || effort != agent.EffortAuto {
		return a.postProfile(ctx, sessionID, config)
	}
	a.Mu.Lock()
	a.autoResolution = kimiAutoResolution{settling: true}
	a.Mu.Unlock()
	var reply kimiProfileReply
	err := a.api.post(ctx, kimiSessionPath(sessionID, "/profile"), map[string]any{"agent_config": config}, &reply)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	switch {
	case err != nil, reply.Agent == nil, reply.Agent.Model == "", reply.Agent.Thinking == "":
		// The level stays unknown, so Auto stays until LeapMux changes it.
		a.autoResolution = kimiAutoResolution{}
	default:
		resolved := kimiModelLevel{model: reply.Agent.Model, level: reply.Agent.Thinking}
		// The dispatcher can fold the frame of the request before the reply arrives.
		a.autoResolution = kimiAutoResolution{resolved: resolved, settling: a.lastFrameThinking != resolved}
	}
	return err
}

// foldStatus folds a status frame of the stream's dispatcher into the settings and
// the context readout, and reports what moved. A new connection receives current
// state after its subscription acknowledgement.
func (a *Agent) foldStatus(status kimiStatus) {
	a.foldStatusFrom(status, true)
}

// foldReadStatus is foldStatus for a status read (applyStatusLocked).
func (a *Agent) foldReadStatus(status kimiStatus) {
	a.foldStatusFrom(status, false)
}

func (a *Agent) foldStatusFrom(status kimiStatus, frame bool) {
	a.Mu.Lock()
	before := a.settings
	observedBefore := a.observedEffortLocked()
	contextChanged := a.applyStatusLocked(status, frame)
	after := a.settings
	observedMoved := a.observedEffortLocked() != observedBefore
	// A model that the catalog lists with no level has no effort axis. An unknown
	// model may be one that the configuration gained after the catalog was read.
	entry := a.catalog.model(after.model)
	effortAxis := entry == nil || kimiModelTakesAnyEffort(entry)
	var usage map[string]any
	if contextChanged {
		usage = maps.Clone(a.contextUsage)
	}
	a.Mu.Unlock()
	if len(usage) > 0 {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: usage})
	}
	a.reportSettingsChange(before, after, effortAxis, observedMoved)
}

// reportSettingsChange reports each confirmed axis change. The permission-mode axis goes through
// UpdatePermissionMode, and the other axes are persisted as a settings refresh.
//
// The effort is reported only on a model with an effort axis. The `off` of a model that cannot
// think is no value to store: the Worker merges a stored effort into the next model switch, so
// that `off` would return as a chosen level of the next model.
//
// A moved observed level stores nothing. It still sends a refresh, empty when nothing else
// moved, because the refresh makes the Worker publish the option groups again.
//
// A refresh never carries an empty effort: the merge deletes a key whose value is empty, so ""
// could delete a choice that the Worker stored a moment earlier. A status never empties the
// selection (foldThinkingLocked); only UpdateSettings drops it, and its own result reports that.
func (a *Agent) reportSettingsChange(before, after kimiSettings, effortAxis, observedMoved bool) {
	if before.permissionOption() != after.permissionOption() {
		a.sink.UpdatePermissionMode(after.permissionOption())
	}
	refresh := optionmap.Map{}
	if before.model != after.model {
		refresh[agent.OptionIDModel] = after.model
		// The plan limits only its own models, so the windows follow the model.
		a.requestUsageRefresh()
	}
	if effortAxis && after.effort != "" && before.effort != after.effort {
		refresh[agent.OptionIDEffort] = after.effort
	}
	if before.swarmMode != after.swarmMode {
		refresh[kimiOptionSwarmMode] = after.swarmOption()
	}
	if len(refresh) > 0 || observedMoved {
		a.sink.PersistSettingsRefresh(refresh)
	}
}

// profileConfig builds the `agent_config` that moves the session to want.
// It states every axis whose value differs from have, and every axis when have
// is nil -- the first profile of a session. An effort that nobody chose states
// no thinking level.
func (a *Agent) profileConfig(want kimiSettings, have *kimiSettings) map[string]any {
	config := map[string]any{}
	if want.model != "" && (have == nil || want.model != have.model) {
		config[kimiConfigModel] = want.model
	}
	if have == nil || want.effort != have.effort {
		// A resume that states no model keeps the model of the stored session.
		model := want.model
		if model == "" && have != nil {
			model = have.model
		}
		if word := a.thinkingWord(want.effort, model); word != "" {
			config[kimiConfigThinking] = word
		}
	}
	if want.permission != "" && (have == nil || want.permission != have.permission) {
		config[kimiConfigPermissionMode] = want.permission
	}
	if have == nil || want.planMode != have.planMode {
		config[kimiConfigPlanMode] = want.planMode
	}
	if have == nil || want.swarmMode != have.swarmMode {
		config[kimiConfigSwarmMode] = want.swarmMode
	}
	return config
}

// kimiSettingsFromOptions reads LeapMux's option values into the server's
// settings. An axis the options leave empty keeps its value in base.
func kimiSettingsFromOptions(base kimiSettings, options optionmap.Map) kimiSettings {
	out := base
	if model := options.Get(agent.OptionIDModel); model != "" {
		out.model = model
	}
	if effort := options.Get(agent.OptionIDEffort); effort != "" {
		out.effort = effort
	}
	switch mode := options.Get(agent.OptionIDPermissionMode); mode {
	case "":
	case contracts.KimiModePlan:
		out.planMode = true
	default:
		out.permission = mode
		out.planMode = false
	}
	switch options.Get(kimiOptionSwarmMode) {
	case kimiSwarmOn:
		out.swarmMode = true
	case kimiSwarmOff:
		out.swarmMode = false
	}
	return out
}

// kimiValidPermission reports whether mode is one of the server's permission
// modes. `plan` is not: it is plan mode, on LeapMux's axis.
func kimiValidPermission(mode string) bool {
	return mode == contracts.KimiModeManual || mode == contracts.KimiModeYolo || mode == contracts.KimiModeAuto
}

// UpdateSettings applies the requested axes to the running session with one
// profile write, then reads the status back and settles each axis against it.
func (a *Agent) UpdateSettings(requested optionmap.Map) agent.SettingsApplyResult {
	a.sessionMu.Lock()
	defer a.finishSessionMutation()
	defer a.approvePendingPermissions()
	result := agent.SettingsApplyResult{AppliedLive: true, Settlements: make(agent.OptionSettlements)}

	a.Mu.Lock()
	have := a.settings
	sessionID := a.sessionID
	catalog := a.catalog
	a.Mu.Unlock()

	valid := optionmap.Map{}
	for key, value := range requested {
		if value == "" {
			continue
		}
		result.Settlements[key] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
		switch key {
		case agent.OptionIDModel:
			if !catalog.has(value) {
				continue
			}
		case agent.OptionIDEffort:
			model := requested.Get(agent.OptionIDModel)
			if model == "" {
				model = have.model
			}
			// Auto is one of the levels that a model offers, and only a model that
			// thinks offers it.
			if !kimiModelTakesEffort(catalog.model(model), value) {
				continue
			}
		case agent.OptionIDPermissionMode:
			if value != contracts.KimiModePlan && !kimiValidPermission(value) {
				continue
			}
		case kimiOptionSwarmMode:
			if value != kimiSwarmOn && value != kimiSwarmOff {
				continue
			}
		default:
			continue
		}
		valid[key] = value
	}
	want := kimiSettingsFromOptions(have, valid)
	modelMoved := want.model != have.model
	// A plan passes only its own axes, so a switch whose request states no effort
	// keeps the held one where the new model offers it. The Worker clears a held
	// level that the new model lacks, and the level of a model that takes none is
	// no choice either. Then nobody chose a level for the new model, and the
	// configuration decides it (restateThinkingOnModelSwitch).
	if _, stated := valid[agent.OptionIDEffort]; modelMoved && !stated &&
		(!kimiModelTakesAnyEffort(catalog.model(have.model)) || !kimiModelTakesEffort(catalog.model(want.model), want.effort)) {
		want.effort = ""
	}
	config := a.profileConfig(want, &have)
	if modelMoved {
		a.restateThinkingOnModelSwitch(config, want)
	}

	if len(config) > 0 {
		if err := kimiCheckID("session", sessionID); err != nil {
			slog.Warn("kimi apply settings", "agent_id", a.AgentID(), "error", err)
			return result
		}
		ctx, cancel := a.requestContext()
		err := a.postSettingsProfile(ctx, sessionID, want.effort, config)
		cancel()
		if err != nil {
			slog.Warn("kimi apply settings", "agent_id", a.AgentID(), "error", err)
			return result
		}
	}
	if want.effort != have.effort {
		// The effort that the user picked is the axis value from now on: Auto, or
		// the level. A dropped one is "". The status read below then settles a
		// level against the one that the server runs, observes the level for "",
		// and leaves Auto as Auto (applyStatus).
		a.Mu.Lock()
		a.settings.effort = want.effort
		a.Mu.Unlock()
	}
	ctx, cancel := a.requestContext()
	status, err := a.confirmProfileStatus(ctx, sessionID, config)
	cancel()
	if err != nil {
		slog.Warn("kimi read settings after an update", "agent_id", a.AgentID(), "error", err)
		result.SurfacedOptions = agent.CurrentOptions(a.OptionGroups())
		return result
	}
	a.foldReadStatus(status)
	result.SurfacedOptions = agent.CurrentOptions(a.OptionGroups())
	for key := range result.Settlements {
		value := result.SurfacedOptions[key]
		if value != "" && value == requested[key] {
			result.Settlements[key] = agent.OptionSettlement{State: agent.OptionSettlementConfirmed, Value: &value}
		}
	}
	a.sink.PersistSettingsRefresh(result.SurfacedOptions)
	return result
}

// kimiStatusMatchesProfile confirms only the fields that a successful write changed.
// Native "on" selects an effective level, while "off" can omit the level.
func kimiStatusMatchesProfile(status kimiStatus, config map[string]any) bool {
	for key, actual := range map[string]string{
		kimiConfigModel: status.Model, kimiConfigPermissionMode: status.Permission,
	} {
		if expected, present := config[key].(string); present && expected != actual {
			return false
		}
	}
	for key, actual := range map[string]bool{
		kimiConfigPlanMode: status.PlanMode, kimiConfigSwarmMode: status.SwarmMode,
	} {
		if expected, present := config[key].(bool); present && expected != actual {
			return false
		}
	}
	if expected, present := config[kimiConfigThinking].(string); present {
		switch expected {
		case kimiThinkingOn:
			return status.ThinkingLevel != "" && status.ThinkingLevel != kimiThinkingOff
		case kimiThinkingOff:
			return status.ThinkingLevel == "" || status.ThinkingLevel == kimiThinkingOff
		default:
			return status.ThinkingLevel == expected
		}
	}
	return true
}

// restateThinkingOnModelSwitch adds to config the thinking word that a model
// switch needs, when config states none. The server keeps the session's level
// across a switch and resolves it again for the new model. It never reads the
// configuration again, and no word unsets a level. So:
//   - Auto states `on` again. The level that it resolved to belongs to the old
//     model.
//   - An effort that nobody chose states the level that the user's
//     configuration gives the new model, which a new session would bind to.
//     Without it, the `off` of a model that cannot think would reach the next
//     model that thinks. The level stays observed: the selection stays empty.
//   - A level that the new model offers needs nothing: the server keeps it.
func (a *Agent) restateThinkingOnModelSwitch(config map[string]any, want kimiSettings) {
	if _, stated := config[kimiConfigThinking]; stated {
		return
	}
	switch want.effort {
	case agent.EffortAuto:
		config[kimiConfigThinking] = a.autoThinking(want.model)
	case "":
		config[kimiConfigThinking] = a.configuredThinking(want.model)
	}
}

// kimiModelTakesEffort reports whether model offers the thinking level effort.
func kimiModelTakesEffort(model *agent.ModelInfo, effort string) bool {
	if model == nil {
		return false
	}
	return slices.ContainsFunc(model.SupportedEfforts, func(e *agent.EffortInfo) bool { return e.GetId() == effort })
}

// kimiModelTakesAnyEffort reports whether model takes a thinking level at all. A
// model that cannot think, and a model that the catalog does not list, take none.
func kimiModelTakesAnyEffort(model *agent.ModelInfo) bool {
	return model != nil && len(model.SupportedEfforts) > 0
}

// thinkingWord is the `thinking` word that states effort on model: the level
// itself, or the word of Auto. An effort that nobody chose states nothing.
func (a *Agent) thinkingWord(effort, model string) string {
	if effort == agent.EffortAuto {
		return a.autoThinking(model)
	}
	return effort
}

// autoThinking is the thinking word of Auto on model: `on`, which the server
// resolves to the model's own default level, and which ignores the user's Kimi
// configuration. A model that cannot think, and a model that the catalog does
// not list, take `off`: Kimi's own providers refuse `on` for a model that cannot
// think.
func (a *Agent) autoThinking(model string) string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !kimiModelTakesAnyEffort(a.catalog.model(model)) {
		return kimiThinkingOff
	}
	return kimiThinkingOn
}

// configuredThinking is the thinking word of the level that the user's Kimi
// configuration gives model, the level that a new session binds to. A model
// that cannot think, and a model that the catalog does not list, take `off`.
// When the configuration states no level that the model takes, `on` stands
// for the model's own default, as it does for the server. A configuration that
// turns thinking off gives a model that refuses `off` (kimiModelEfforts) its
// configured level, else `on`, as Kimi does for a model that always thinks: the
// server would bind `off` and then fail every turn.
func (a *Agent) configuredThinking(model string) string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	entry := a.catalog.model(model)
	if !kimiModelTakesAnyEffort(entry) {
		return kimiThinkingOff
	}
	defaults := a.catalog.thinking
	switch {
	case defaults.Enabled != nil && !*defaults.Enabled && kimiModelTakesEffort(entry, kimiThinkingOff):
		return kimiThinkingOff
	case defaults.Effort != "" && kimiModelTakesEffort(entry, defaults.Effort):
		return defaults.Effort
	default:
		return kimiThinkingOn
	}
}

// applyApprovalPermissionMode moves the session to the permission mode an
// approval switches to, before the worker posts the approval.
//
// A change of LeapMux's permission-mode axis is reported here, because the
// server reports a mode switch on no event. Under plan mode the axis reads
// Plan, so a plan approval changes nothing yet: the status update that leaves
// plan mode reports the new mode.
func (a *Agent) applyApprovalPermissionMode(sessionID, mode string) error {
	if !kimiValidPermission(mode) {
		return fmt.Errorf("the permission mode %q is not one Kimi Code offers", mode)
	}
	ctx, cancel := a.requestContext()
	defer cancel()
	if err := a.postProfile(ctx, sessionID, map[string]any{kimiConfigPermissionMode: mode}); err != nil {
		return fmt.Errorf("switch the permission mode for the approval: %w", err)
	}
	a.Mu.Lock()
	before := a.settings.permissionOption()
	a.settings.permission = mode
	after := a.settings.permissionOption()
	a.Mu.Unlock()
	if before != after {
		a.sink.UpdatePermissionMode(after)
	}
	return nil
}

// recordContextLocked records the context the main agent holds. The caller
// holds a.Mu.
func (a *Agent) recordContextLocked(tokens, window *int64) bool {
	changed := a.contextUsage == nil
	if a.contextUsage == nil {
		a.contextUsage = providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
	}
	if tokens != nil && *tokens >= 0 {
		previous, valid := a.contextUsage[contracts.ContextUsageFieldContextTokens].(int64)
		changed = changed || !valid || previous != *tokens
		a.contextUsage[contracts.ContextUsageFieldContextTokens] = *tokens
	}
	if window != nil && *window >= 0 {
		previous, valid := a.contextUsage[contracts.ContextUsageFieldContextWindow].(int64)
		changed = changed || !valid || previous != *window
		a.contextUsage[contracts.ContextUsageFieldContextWindow] = *window
	}
	return changed
}

func (a *Agent) handleNativeUsage(frame kimiFrame) {
	state, valid := decodeKimiUsageState(frame)
	if !valid || state.AgentID != kimiMainAgentID {
		return
	}
	var window int64
	if state.MaxContextTokens != nil {
		window = *state.MaxContextTokens
	}
	a.Mu.Lock()
	changed := a.recordContextLocked(state.ContextTokens, &window)
	var usage map[string]any
	if changed {
		usage = maps.Clone(a.contextUsage)
	}
	a.Mu.Unlock()
	if changed {
		a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: usage})
	}
}

func (a *Agent) publishContextTokenCounts(counts providerkit.ContextTokenCounts) {
	a.Mu.Lock()
	if a.contextUsage == nil {
		a.contextUsage = providerkit.ContextUsageMap(counts)
	} else {
		if providerkit.TokenCountsFrom(a.contextUsage) == counts {
			a.Mu.Unlock()
			return
		}
		counts.Into(a.contextUsage)
	}
	usage := maps.Clone(a.contextUsage)
	a.Mu.Unlock()
	a.sink.BroadcastSessionInfo(map[string]any{contracts.SessionInfoKeyContextUsage: usage})
}
