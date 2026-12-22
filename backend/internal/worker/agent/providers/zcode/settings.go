package zcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Errors the setters return for a request the catalog or the session cannot satisfy.
var errNoZCodeSession = errors.New("agent has no ZCode session")
var errInvalidZCodeModel = errors.New("the model is unavailable in ZCode's catalog")
var errZCodeModelSelectionRequired = errors.New("the current ZCode model is unavailable; select an available model before sending a message")

// newInvalidZCodeModelError reports a model id the catalog does not hold. The
// message gives the id because the usual cause is a stale model selection.
func newInvalidZCodeModelError(modelID string) error {
	return fmt.Errorf("%w: %q", errInvalidZCodeModel, modelID)
}

// ZCode exposes three settable axes, and every one of them is applied through a
// session RPC that returns the app-server's own state snapshot. So the model and
// mode setters report the OBSERVED value, never the requested one: the app-server
// refuses a mode it does not know, and a UI showing the request rather than the
// result would be lying about what the next turn will do.
//
// The thought level is reported in two parts. Its axis value is the selection, the
// level or Auto that someone chose, which no snapshot replaces and which the Worker
// stores. The level that the session runs is what the snapshot states; while nobody
// chose one, the effort group reports it as the observed value, which the Worker
// never stores.
//
// The plan flag is the one exception to the setter rule, because no snapshot carries
// it -- see recordPlanRequestLocked for the evidence that replaces the snapshot there.

// ThoughtLevelLabel is ZCode's display label for its effort axis. The
// app-server calls it a "thought level" (session/setThoughtLevel), not a generic
// reasoning effort, so the settings popover uses the same label.
const ThoughtLevelLabel = "Thought Level"

// ModeLabel labels the mode axis, which LeapMux carries on its permission-mode
// channel so the plan-mode toggle and the mode chip drive it.
const ModeLabel = "Mode"

// --- the plan flag ---
//
// ZCode keeps plan mode in a `planEnabled` flag beside the native mode (build, edit,
// yolo or auto). Its mode requests -- the `mode` of session/create and of
// session/setMode -- still accept `plan`, and the runtime folds every request by one
// rule (resolveExecutionState in the app-server bundle): `plan` turns the flag on and
// keeps the native mode, and any other mode replaces the native mode and turns the
// flag off. EnterPlanMode and ExitPlanMode change the flag alone.
//
// LeapMux's permission-mode axis carries plan mode as its `plan` value.
// The plan toggle and the plan approval read one axis for every provider. So
// `plan` means "the flag is on", and every other value means "the flag is off, in
// this native mode".

// permissionModeLocked returns the value of LeapMux's permission-mode axis.
//
// A build that kept plan mode as a native mode reports `plan` in
// `settings.mode.current`, and that value passes through unchanged.
//
// Caller holds a.Mu.
func (a *Agent) permissionModeLocked() string {
	if a.planEnabled {
		return contracts.ZCodeModePlan
	}
	return a.mode
}

// pinPermissionModeLocked stores the launch request before a session exists.
// It splits the value as ZCode's runtime splits the request. It is not an
// observation, so it leaves planObserved alone.
//
// Caller holds a.Mu.
func (a *Agent) pinPermissionModeLocked(value string) {
	if value == contracts.ZCodeModePlan {
		a.planEnabled = true
		return
	}
	a.mode = value
	a.planEnabled = false
}

// recordPlanRequestLocked records the plan flag that an ACCEPTED mode request left
// the session in.
//
// The reply of session/create and session/setMode carries `settings.mode.current`,
// the native mode, and no flag. The event that states the flag is a separate frame,
// and nothing promises that it arrives before the reply. ZCode's fold of the request
// is fixed, so the request itself is the evidence: `plan` turns the flag on, and any
// other mode turns it off. The native mode stays with the reply's snapshot.
//
// Caller holds a.Mu.
func (a *Agent) recordPlanRequestLocked(requested string) {
	a.planEnabled = requested == contracts.ZCodeModePlan
	a.planObserved = true
}

// handleZCodeModeChanged folds ZCode's SessionModeChanged event, which states the
// native mode and the plan flag together. It is the only frame that reports a plan
// flag that the AGENT changed: EnterPlanMode, and ExitPlanMode after an approval.
//
// A change of the axis is persisted, so a plan mode that the agent entered or left
// survives a restart.
//
// The result is the stored plan exit that this event ends, or nil. The caller settles
// it, because its mode request needs a goroutine of its own.
func (a *Agent) handleZCodeModeChanged(mode string, planEnabled bool, source string) *zcodePlanExit {
	a.dispatchMu.Lock()
	defer a.unlockZCodeDispatch()
	return a.handleZCodeModeChangedLocked(mode, planEnabled, source)
}

func (a *Agent) handleZCodeModeChangedLocked(mode string, planEnabled bool, source string) *zcodePlanExit {
	defer a.queuePermissionApprovals()
	a.Mu.Lock()
	planBefore := a.planEnabled
	knownBefore := a.modeObserved && a.planObserved
	before := a.permissionModeLocked()
	a.mode = mode
	a.modeObserved = true
	a.planEnabled = planEnabled
	a.planObserved = true
	a.modeChanges++
	a.observationSequence++
	// Every mode event drops a stored plan exit, and only the exit itself
	// ends it: an event of a plan tool that turns the flag OFF. A flag-off
	// event of another source, such as the request of the user to leave plan
	// mode, is a later choice that the stored mode must not override. Entering
	// plan mode again drops the exit too: that session chose to keep planning,
	// and a stale exit mode must not fire at a later exit.
	ended := a.pendingExit
	a.pendingExit = nil
	if !planBefore || planEnabled || source != zcodeModeSourceTool {
		ended = nil
	}
	// The event states both halves of the axis, so it settles a setter reply that
	// carried no mode.
	delete(a.unresolvedSettings, agent.OptionIDPermissionMode)
	after := a.permissionModeLocked()
	a.Mu.Unlock()
	if before != after || !knownBefore || ended != nil {
		a.captureZCodeSessionObservationLocked()
	}
	return ended
}

// zcodeSettingsRequest is the trio a caller ASKS a session to run on: the launch
// options at startup, and the current axes at a context clear.
//
// It exists because opening a session folds the app-server's own settings over the
// agent's mirror, so the request is unreadable from those fields afterwards. The caller
// captures it before, and applyStartupSettings applies it. An empty field means "the
// caller asked for nothing here", and the observed value stands.
type zcodeSettingsRequest struct {
	Model        string
	ThoughtLevel string
	Mode         string
}

// --- the app-server's settings snapshot ---

// zcodeThoughtLevelOption is one selectable thought level.
type zcodeThoughtLevelOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// zcodeAvailableModel is one live model option in the settings snapshot. The
// current protocol nests media support under properties.inputFormat and states
// every model's reasoning levels here.
type zcodeAvailableModel struct {
	Ref            zcodeModelRef `json:"ref"`
	Label          string        `json:"label"`
	ProviderLabel  string        `json:"providerLabel"`
	Description    string        `json:"description"`
	ContextWindow  int64         `json:"contextWindow"`
	DisabledReason string        `json:"disabledReason"`
	Reasoning      *struct {
		Levels       []zcodeThoughtLevelOption `json:"levels"`
		DefaultLevel string                    `json:"defaultLevel"`
	} `json:"reasoning"`
	Properties *struct {
		InputFormat struct {
			SupportsText  bool `json:"supportsText"`
			SupportsImage bool `json:"supportsImage"`
			SupportsVideo bool `json:"supportsVideo"`
			SupportsAudio bool `json:"supportsAudio"`
			SupportsPdf   bool `json:"supportsPdf"`
		} `json:"inputFormat"`
	} `json:"properties"`
}

type zcodeLiveModelRecord struct {
	info       *agent.ModelInfo
	ref        zcodeModelRef
	modalities []string
}

// zcodeSettingsSnapshot is the `settings` object every state-changing session RPC
// returns, and that the top-level state.updated notification patches.
//
// Each axis is a POINTER, because a state.updated patch carries only the axes that
// changed -- an absent axis must leave the agent's value alone, which a value type
// could not express.
type zcodeSettingsSnapshot struct {
	Mode *struct {
		// Current is the AUTHORITATIVE native mode. `session.mode` is the
		// creation-time record and never tracks a switch, so it is deliberately not
		// read. Current does not state plan mode: a session in plan mode reports its
		// native mode here, and no snapshot carries the plan flag (see
		// Agent.planEnabled).
		Current string `json:"current"`
	} `json:"mode"`
	Model *struct {
		Current   zcodeModelRef         `json:"current"`
		Available []zcodeAvailableModel `json:"available"`
		LastUsed  *zcodeModelRef        `json:"lastUsed"`
	} `json:"model"`
	// ThoughtLevel omits the snapshot's `defaultLevel` on purpose. ZCode fills it
	// with the level of a selection (the session's own, or the default selection
	// that it owns), not with the model's default, which is reasoning.defaultLevel of
	// the model list.
	ThoughtLevel *struct {
		Enabled   bool                      `json:"enabled"`
		Current   string                    `json:"current"`
		Available []zcodeThoughtLevelOption `json:"available"`
	} `json:"thoughtLevel"`
}

// setZCodeModelLocked invalidates the reasoning axis when its model changes.
func (a *Agent) setZCodeModelLocked(modelID string, observed bool) {
	if a.model != modelID {
		a.thoughtLevelObserved = false
		a.observedThoughtLevels = nil
	}
	a.model = modelID
	a.modelObserved = observed
	if observed {
		delete(a.unresolvedSettings, agent.OptionIDModel)
	}
}

// applySettingsSnapshotLocked folds a settings snapshot into the agent's state.
//
// Caller holds a.Mu.
//
// Every value read here is the app-server's own: `mode.current`, `model.current`
// and `thoughtLevel.current`. Where a field is absent the previous value stands,
// which is what makes this safe to call with a partial state.updated patch. The plan
// flag is not in the snapshot, so it stands also: the patch that ends a turn in plan
// mode states `build` and leaves plan mode on. The selection stands too: a snapshot
// reports the level that runs, which this stores as the running level only.
func (a *Agent) applySettingsSnapshotLocked(snap *zcodeSettingsSnapshot) {
	if snap == nil {
		return
	}
	if snap.Mode != nil && snap.Mode.Current != "" {
		a.mode = snap.Mode.Current
		// applyStartupSettings skips the mode setter for a session that already runs in
		// the requested mode, and this is the only place that evidence comes from.
		a.modeObserved = true
		if a.planObserved {
			delete(a.unresolvedSettings, agent.OptionIDPermissionMode)
		}
	}
	if m := snap.Model; m != nil {
		a.mergeZCodeLiveModelsLocked(m.Available, m.Current)
		if m.Current.ModelID != "" {
			a.setZCodeModelLocked(zcodeModelID(m.Current.ProviderID, m.Current.ModelID), true)
		} else if ref := m.LastUsed; ref != nil && ref.ModelID != "" && a.model == "" {
			a.setZCodeModelLocked(zcodeModelID(ref.ProviderID, ref.ModelID), false)
		}
	}
	if tl := snap.ThoughtLevel; tl != nil {
		a.thoughtLevelObserved = false
		// The model offers no thought level at all. A non-nil empty slice overrides any
		// configured catalog entry in zcodeModelsForUI so EffortGroupForModel hides the
		// axis instead of listing an Auto option that sends nothing. No level runs, so
		// the session reports none. The selection stays: a snapshot changes the running
		// level only.
		//
		// Checked BEFORE the list is built, because this branch discards it: the
		// build, the sort and the prepend all ran under a.Mu for a result nothing
		// read. The `available` half cannot move up with it -- it counts the
		// non-empty values, which only the loop knows.
		offAxis := func() {
			a.observedThoughtLevels = []*agent.EffortInfo{}
			a.thoughtLevel = ""
		}
		if !tl.Enabled {
			offAxis()
			a.thoughtLevelObserved = true
			if a.selectionRunsLocked("") {
				delete(a.unresolvedSettings, agent.OptionIDEffort)
			}
			return
		}
		levels := make([]*agent.EffortInfo, 0, len(tl.Available))
		available := make(map[string]bool, len(tl.Available))
		for _, l := range tl.Available {
			if l.Value == "" {
				continue
			}
			available[l.Value] = true
			levels = append(levels, zcodeEffortTier(l.Value, l.Label, l.Description))
		}
		if len(available) == 0 {
			offAxis()
			return
		}
		// Auto first when the model declares a default level, then the levels strongest
		// first, matching the configured and live catalogs. The app-server reports the
		// levels in the model's own configured order, so sorting here keeps the menu
		// stable when the first snapshot lands.
		a.observedThoughtLevels = zcodeThoughtLevels(levels, a.zcodeDefaultThoughtLevelLocked(a.model))
		switch {
		case tl.Current != "" && available[tl.Current]:
			a.thoughtLevel = tl.Current
			a.thoughtLevelObserved = true
			if a.selectionRunsLocked(tl.Current) {
				delete(a.unresolvedSettings, agent.OptionIDEffort)
			}
		case a.thoughtLevel != "" && !available[a.thoughtLevel]:
			// The level was set for a different model, and this one does not offer it.
			// The snapshot states no level that runs, so none is known.
			a.thoughtLevel = ""
		}
	}
}

// thoughtLevelAxisLocked returns the value of LeapMux's effort axis: the selection.
// It is "" while nobody chose a level; the effort group then reports the level that
// runs as observed (OptionGroups).
//
// Caller holds a.Mu.
func (a *Agent) thoughtLevelAxisLocked() string {
	return a.selectedThoughtLevel
}

// setThoughtLevelAxisLocked takes the selection that a launch asks for, before any
// session reports a level. An empty value asks for nothing.
//
// Caller holds a.Mu.
func (a *Agent) setThoughtLevelAxisLocked(value string) {
	a.selectedThoughtLevel = value
}

// selectionRunsLocked reports whether the session runs the selection when it runs
// level: nothing was chosen, the chosen level runs, or Auto runs the model's default.
// Only then does a snapshot settle an unresolved effort.
//
// Caller holds a.Mu.
func (a *Agent) selectionRunsLocked(level string) bool {
	switch a.selectedThoughtLevel {
	case "", level:
		return true
	case agent.EffortAuto:
		return level == "" || level == a.zcodeDefaultThoughtLevelLocked(a.model)
	}
	return false
}

// stateThoughtLevelSelection sets the selection to value before request states it,
// and restores the prior selection when request fails. A successful request settles
// its reply under the new selection, so the refresh that the settle publishes states
// the selection that the request stated. A refused request leaves the prior
// selection, which the session still runs.
func (a *Agent) stateThoughtLevelSelection(value string, request func() error) error {
	a.Mu.Lock()
	prior := a.selectedThoughtLevel
	a.selectedThoughtLevel = value
	a.Mu.Unlock()
	err := request()
	if err != nil {
		a.Mu.Lock()
		a.selectedThoughtLevel = prior
		a.Mu.Unlock()
	}
	return err
}

// holdsThoughtLevelAxis reports whether the selection is value now. A model switch
// states the selection, so the edit then needs no second request.
func (a *Agent) holdsThoughtLevelAxis(value string) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.thoughtLevelAxisLocked() == value
}

// mergeZCodeLiveModelsLocked folds a live model list into the catalog cache.
//
// ZCode's create snapshot lists all models. A later setModel response can list
// only the selected model, so an absent entry in a later response does not remove
// an entry that the running app server already offered.
func (a *Agent) mergeZCodeLiveModelsLocked(available []zcodeAvailableModel, current zcodeModelRef) {
	if len(available) == 0 {
		return
	}
	records := make(map[string]zcodeLiveModelRecord, max(len(a.liveModels), len(available)))
	maps.Copy(records, a.liveModels)
	order := make([]string, 0, max(len(available), len(a.liveModelOrder)))
	seen := make(map[string]struct{}, len(available))
	currentID := a.model
	if current.ModelID != "" {
		currentID = zcodeModelID(current.ProviderID, current.ModelID)
	}
	for _, wire := range available {
		if wire.Ref.ProviderID == "" || wire.Ref.ModelID == "" {
			continue
		}
		id := zcodeModelID(wire.Ref.ProviderID, wire.Ref.ModelID)
		if a.liveCatalogComplete {
			if _, exists := a.liveModels[id]; !exists {
				continue
			}
		}
		info := &agent.ModelInfo{
			Id:            id,
			DisplayName:   zcodeModelDisplayName(wire.Label, wire.ProviderLabel),
			Description:   wire.Description,
			ContextWindow: wire.ContextWindow,
			IsDefault:     id == currentID,
			Hidden:        wire.DisabledReason != "",
		}
		// Partial snapshots may omit availability. Only a complete replacement can
		// confirm that a model which was disabled is available again.
		if previous := a.liveModels[id]; previous.info != nil && previous.info.Hidden && wire.DisabledReason == "" {
			info.Hidden = true
		}

		if info.DisplayName == "" {
			info.DisplayName = zcodeModelDisplayName(wire.Ref.ModelID, wire.ProviderLabel)
		}
		if wire.Reasoning != nil && len(wire.Reasoning.Levels) > 0 {
			levels := make([]*agent.EffortInfo, 0, len(wire.Reasoning.Levels))
			for _, level := range wire.Reasoning.Levels {
				if level.Value != "" {
					levels = append(levels, zcodeEffortTier(level.Value, level.Label, level.Description))
				}
			}
			if len(levels) > 0 {
				info.SupportedEfforts = zcodeThoughtLevels(levels, wire.Reasoning.DefaultLevel)
				// The declared default, or none. Auto is a choice, not the default of a model.
				info.DefaultEffort = wire.Reasoning.DefaultLevel
			}
		}
		input := []string{zcodeModalityText}
		if wire.Properties != nil {
			input = input[:0]
			formats := wire.Properties.InputFormat
			if formats.SupportsText {
				input = append(input, zcodeModalityText)
			}
			if formats.SupportsImage {
				input = append(input, zcodeModalityImage)
			}
			if formats.SupportsPdf {
				input = append(input, zcodeModalityPDF)
			}
			if formats.SupportsVideo {
				input = append(input, "video")
			}
			if formats.SupportsAudio {
				input = append(input, "audio")
			}
		}
		records[id] = zcodeLiveModelRecord{info: info, ref: wire.Ref, modalities: input}
		if _, duplicate := seen[id]; !duplicate {
			order = append(order, id)
			seen[id] = struct{}{}
		}
	}
	for _, id := range a.liveModelOrder {
		if _, replaced := seen[id]; replaced {
			continue
		}
		record, ok := records[id]
		if !ok || record.info == nil {
			continue
		}
		clone := *record.info
		clone.IsDefault = clone.Id == currentID
		record.info = &clone
		records[id] = record
		order = append(order, id)
	}
	a.liveModels = records
	a.liveModelOrder = order
}

// replaceZCodeLiveModelsLocked replaces membership from an unrestricted snapshot.
// Caller holds Mu. An explicit empty list is an authoritative empty catalog.
func (a *Agent) replaceZCodeLiveModelsLocked(available []zcodeAvailableModel, current zcodeModelRef) {
	a.liveModels = make(map[string]zcodeLiveModelRecord)
	a.liveModelOrder = nil
	a.liveCatalogComplete = false
	a.mergeZCodeLiveModelsLocked(available, current)
	a.liveCatalogComplete = true
}

// zcodeSelectableModelsLocked derives the one catalog used by display and selection.
// Before complete discovery, configured models supplement native records.
func (a *Agent) zcodeSelectableModelsLocked() []*agent.ModelInfo {
	models := make([]*agent.ModelInfo, 0, max(len(a.liveModelOrder), len(a.catalog.Models)))
	seen := make(map[string]bool)
	for _, id := range a.liveModelOrder {
		if record, ok := a.liveModels[id]; ok && record.info != nil {
			seen[id] = true
			if !record.info.Hidden {
				models = append(models, record.info)
			}
		}
	}
	if !a.liveCatalogComplete {
		for _, info := range a.catalog.Models {
			if info == nil || info.Hidden {
				continue
			}
			id := a.normalizeZCodeSelectionLocked(info.Id)
			if seen[id] {
				continue
			}
			clone := *info
			clone.Id = id
			models = append(models, &clone)
			seen[id] = true
		}
	}
	return models
}

func (a *Agent) normalizeZCodeSelectionLocked(model string) string {
	model = normalizeZCodeModelID(model)
	if _, exists := a.liveModels[model]; exists {
		return model
	}
	if providerID, modelID, ok := splitZCodeModelID(model); ok {
		if accountID, mapped := a.catalog.accountProviderID(providerID); mapped {
			return zcodeModelID(accountID, modelID)
		}
	}
	return model
}

// resolveZCodeModelIDLocked uses the same catalog as the model picker.
func (a *Agent) resolveZCodeModelIDLocked(model string) (string, bool) {
	model = a.normalizeZCodeSelectionLocked(model)
	if model == "" {
		return "", false
	}
	models := a.zcodeSelectableModelsLocked()
	for _, info := range models {
		if info.Id == model {
			return info.Id, true
		}
	}
	if _, _, composite := splitZCodeModelID(model); !composite {
		for _, info := range models {
			if _, id, ok := splitZCodeModelID(info.Id); ok && id == model {
				return info.Id, true
			}
		}
	}
	return "", false
}

// zcodeCurrentModelUnavailableLocked preserves the native observation separately
// from complete catalog membership. The caller holds Mu.
func (a *Agent) zcodeCurrentModelUnavailableLocked() bool {
	record, available := a.liveModels[a.model]
	if available && record.info != nil && record.info.Hidden {
		return true
	}
	if !a.liveCatalogComplete {
		return false
	}
	return a.model == "" || !available || record.info == nil

}

// zcodeDefaultThoughtLevelLocked returns the live model default when available.
// Caller holds a.Mu.
func (a *Agent) zcodeDefaultThoughtLevelLocked(modelID string) string {
	if record, ok := a.liveModels[modelID]; ok && record.info != nil {
		return record.info.DefaultEffort
	}
	if a.liveCatalogComplete {
		return ""
	}
	return a.catalog.defaultThoughtLevel(modelID)
}

// zcodeThoughtLevelsLocked returns the thought levels that a model offers, or nil when nothing
// states them. The live catalog wins over the legacy configuration. Caller holds a.Mu.
func (a *Agent) zcodeThoughtLevelsLocked(modelID string) []*agent.EffortInfo {
	if record, ok := a.liveModels[modelID]; ok && record.info != nil {
		return record.info.SupportedEfforts
	}
	if a.liveCatalogComplete {
		return nil
	}
	if info := agent.FindAvailableModel(a.catalog.Models, modelID); info != nil {
		return info.SupportedEfforts
	}
	return nil
}

// zcodeModelsForUI returns the live model catalog when the app server supplied
// one. It falls back to the legacy desktop configuration. It also returns the
// running model and the selection.
//
// The live thought-level axis covers only the running model. It replaces that
// model's levels because it is what the next setThoughtLevel request accepts.
func (a *Agent) zcodeModelsForUI() ([]*agent.ModelInfo, string, string) {
	a.Mu.Lock()
	current, level := a.model, a.thoughtLevelAxisLocked()
	observed := a.observedThoughtLevels
	models := a.zcodeSelectableModelsLocked()
	a.Mu.Unlock()

	// A nil slice means no live thought-level snapshot has arrived yet; a non-nil empty
	// slice means the live snapshot reported no thought levels and must override the
	// catalog entry so the axis stays hidden.
	if observed == nil || current == "" {
		return models, current, level
	}
	out := make([]*agent.ModelInfo, 0, len(models))
	for _, m := range models {
		if m == nil {
			continue
		}
		if m.GetId() != current {
			out = append(out, m)
			continue
		}
		// A shallow copy: the catalog entry is shared with every other reader, so the
		// live override must not mutate it. The default stays the one that the model
		// declares: the snapshot's thoughtLevel.defaultLevel restates the level that
		// the session runs, which is not the model's default.
		clone := *m
		clone.SupportedEfforts = observed
		out = append(out, &clone)
	}
	return out, current, level
}

// OptionGroups reports the model, thought-level and mode axes. The thought-level
// group's current value is the selection. While nobody chose a level, the group also
// reports the level that the session runs, which the Worker never stores.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	models, model, effort := a.zcodeModelsForUI()

	a.Mu.Lock()
	running := a.thoughtLevel
	mode := a.permissionModeLocked()
	a.Mu.Unlock()
	groups := agent.WithObservedValue(
		providerkit.ModelAndEffortGroups(models, model, effort, ThoughtLevelLabel, nil),
		agent.OptionIDEffort, running)
	if g := providerkit.LiveGroup(optionids.GroupByID(zcodeStaticOptionGroups, agent.OptionIDPermissionMode), mode); g != nil {
		groups = append(groups, g)
	}
	return groups
}

// --- the setters ---

// resolveZCodeThoughtLevel reports the reasoning level a model switch must carry.
//
// The session's own level wins, when the new model offers it. Auto falls back to the
// model's declared default, because Auto is the user's choice of that default. An unset
// level falls back to it too, because ZCode refuses a selection that carries no level. The
// default is itself empty for a model that declares none. A level that the new model does
// not offer falls back in the same way, because the app-server refuses a selection that
// carries such a level. LeapMux's Auto sentinel is no level, so it never reaches the wire.
//
// The current model selection carries the resolved level in options.reasoningLevel.
func resolveZCodeThoughtLevel(level, defaultLevel string, offered []*agent.EffortInfo) string {
	if level != "" && level != agent.EffortAuto && zcodeOffersLevel(offered, level) {
		return level
	}
	return defaultLevel
}

// zcodeOffersLevel reports whether the concrete levels in offered include level. A list that
// states no concrete level states nothing, so it refuses nothing.
func zcodeOffersLevel(offered []*agent.EffortInfo, level string) bool {
	concrete := false
	for _, tier := range offered {
		switch tier.GetId() {
		case "", agent.EffortAuto:
		case level:
			return true
		default:
			concrete = true
		}
	}
	return !concrete
}

// --- reasoning-level recovery with an attempt limit ---

// The two verified reasoning-level failure classes of the current app-server.
// Both arrive with data.code "invalid_model_request", and the message states
// which level the model refused: either no level was sent where one is required,
// or the level the selection carried is not one the model offers. The message
// matches one class exactly -- the provider and model spell the same composite
// the wire uses -- so a schema error that merely mentions reasoning does not
// qualify.
var (
	zcodeReasoningLevelRequiredRE     = regexp.MustCompile(`^Reasoning level is required for [^/]+/.+$`)
	zcodeReasoningEffortUnsupportedRE = regexp.MustCompile(`^Reasoning effort "[^"]*" is not supported by [^/]+/.+$`)
)

// zcodeIsReasoningLevelRejection reports whether err states one of the two
// verified reasoning-level failure classes -- the only errors another selection
// of the same model switch can resolve. Everything else, including the same
// data.code with a message outside the two classes, stops the switch at once.
func zcodeIsReasoningLevelRejection(err error) bool {
	var wire *zcodeError
	if !errors.As(err, &wire) {
		return false
	}
	var data struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(wire.Data, &data) != nil || data.Code != "invalid_model_request" {
		return false
	}
	return zcodeReasoningLevelRequiredRE.MatchString(wire.Message) ||
		zcodeReasoningEffortUnsupportedRE.MatchString(wire.Message)
}

// zcodeModelLevelAttempts caps how many reasoning-level selections one model
// switch tries.
const zcodeModelLevelAttempts = 5

// zcodeModelLevelCandidates builds the reasoning-level ladder of one model
// switch: the selected or live-default level first, then the remaining levels
// the authoritative live model record offers. A duplicate collapses into its
// earlier entry, and the ladder stops at five selections. A model that declares
// no levels therefore supplies no alternate level.
//
// Every rung carries a level. ZCode 3.18.2 refuses a model selection object
// without options.reasoningLevel ("Reasoning level is required"): session/setModel
// accepts only an object, and the app's setModel allows a missing level only for a
// model given as a string. The one selection without a level belongs to a switch
// that knows no level at all, which has nothing else to state.
func zcodeModelLevelCandidates(selected string, offered []*agent.EffortInfo) []string {
	candidates := make([]string, 0, zcodeModelLevelAttempts)
	seen := make(map[string]bool, zcodeModelLevelAttempts)
	add := func(level string) {
		if level == "" || seen[level] || len(candidates) >= zcodeModelLevelAttempts {
			return
		}
		seen[level] = true
		candidates = append(candidates, level)
	}
	add(selected)
	for _, tier := range offered {
		if tier == nil {
			continue
		}
		if id := tier.GetId(); id != agent.EffortAuto {
			add(id)
		}
	}
	if len(candidates) == 0 {
		return []string{""}
	}
	return candidates
}

// zcodeModelApplyResult is what one model switch settled on.
type zcodeModelApplyResult struct {
	// ThoughtLevel is the OBSERVED level that the session runs after the successful
	// snapshot, never the requested one, and never Auto.
	ThoughtLevel string
	// Recovered records that the ladder settled the switch on a different
	// candidate than the selected or live-default level.
	Recovered bool
}

// applyZCodeModel pins the session's model and reports what the app-server settled
// on.
//
// Current model switches send the selected model and reasoning level. A verified
// reasoning-level refusal tries the remaining offered levels within a fixed limit.
func (a *Agent) applyZCodeModel(modelID, level string, timeout time.Duration) (zcodeModelApplyResult, error) {
	a.Mu.Lock()
	resolved, ok := a.resolveZCodeModelIDLocked(modelID)
	sessionID := a.sessionID
	identity := a.captureZCodeSettingsRequestLocked()
	ref := a.liveModels[resolved].ref
	defaultLevel := a.zcodeDefaultThoughtLevelLocked(resolved)
	offered := a.zcodeThoughtLevelsLocked(resolved)
	a.Mu.Unlock()
	if !ok {
		return zcodeModelApplyResult{}, newInvalidZCodeModelError(modelID)
	}
	if sessionID == "" {
		return zcodeModelApplyResult{}, errNoZCodeSession
	}
	thoughtLevel := resolveZCodeThoughtLevel(level, defaultLevel, offered)

	if ref.ModelID == "" {
		providerID, providerModelID, valid := splitZCodeModelID(resolved)
		if !valid {
			return zcodeModelApplyResult{}, newInvalidZCodeModelError(modelID)
		}
		ref = zcodeModelRef{ProviderID: providerID, ModelID: providerModelID}
	}
	candidates := zcodeModelLevelCandidates(thoughtLevel, offered)
	var lastErr error
	for i, candidate := range candidates {
		if i > 0 && !a.isCurrentZCodeSettingsRequest(identity) {
			// A context clear replaced the session. The next selection would reach
			// a session this switch does not serve.
			return zcodeModelApplyResult{}, errNoZCodeSession
		}
		selection := zcodeModelSelection{zcodeModelRef: ref}
		// A candidate with no level leaves the level to the app-server, so the
		// selection carries no options.reasoningLevel at all.
		if candidate != "" {
			selection.Options = &zcodeModelSelectionOptions{ReasoningLevel: candidate}
		}
		params := map[string]any{
			"sessionId": sessionID,
			"model":     selection,
			// A model switch of one agent must not rewrite the workspace default.
			"persistAsWorkspaceLastUsed": false,
		}
		raw, err := a.sendZCodeSessionRequest(a.Context(), identity.observation, MethodSetModel, params, timeout, nil)
		if err == nil {
			result, settleErr := a.settleZCodeModelSnapshot(identity, resolved, raw)
			result.Recovered = i > 0
			return result, settleErr
		}
		if !zcodeIsReasoningLevelRejection(err) {
			return zcodeModelApplyResult{}, err
		}
		lastErr = err
	}
	// Every selection carried a level the app-server refused. The last rejection
	// says why.
	return zcodeModelApplyResult{}, lastErr
}

// settleZCodeModelSnapshot folds a successful session/setModel reply through the
// session-identity check and the settings fold, and reports the observed level.
func (a *Agent) isCurrentZCodeSettingsRequest(identity zcodeSettingsRequestIdentity) bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.zcodeSessionLifetimeCurrentLocked(identity.observation)
}

func (a *Agent) settleZCodeModelSnapshot(identity zcodeSettingsRequestIdentity, resolved string, raw json.RawMessage) (zcodeModelApplyResult, error) {
	_, _, err := a.settleZCodeSettingsSnapshot(identity, &zcodeSettingsFallback{axis: agent.OptionIDModel, value: resolved}, raw)
	if err != nil {
		return zcodeModelApplyResult{}, err
	}
	a.Mu.Lock()
	thoughtLevel := a.thoughtLevel
	a.Mu.Unlock()
	return zcodeModelApplyResult{ThoughtLevel: thoughtLevel}, nil
}

// applyZCodeThoughtLevelAxis makes value the selection and states it live, and reports
// whether a request stated it. A level goes to session/setThoughtLevel as it is. Auto
// sends the model's own default, which the model list states as reasoning.defaultLevel:
// the request requires a level, and the snapshot's thoughtLevel.defaultLevel restates the
// current level, not the model's default. A model that declares no default has no level
// that Auto could send, so this sends no request, leaves the selection unchanged, and
// returns stated == false.
func (a *Agent) applyZCodeThoughtLevelAxis(value string, timeout time.Duration) (stated bool, err error) {
	level := value
	if value == agent.EffortAuto {
		a.Mu.Lock()
		model := a.model
		level = resolveZCodeThoughtLevel(agent.EffortAuto, a.zcodeDefaultThoughtLevelLocked(model), nil)
		a.Mu.Unlock()
		if level == "" {
			slog.Warn("zcode model states no default thought level for Auto", "agent_id", a.AgentID(), "model", model)
			return false, nil
		}
	}
	if level == "" {
		return false, nil
	}
	err = a.stateThoughtLevelSelection(value, func() error { return a.applyZCodeThoughtLevel(level, timeout) })
	return err == nil, err
}

// applyZCodeThoughtLevel sets the session's thought level.
//
// The parameter is REQUIRED even though the app-server's schema marks it optional:
// the handler throws for a missing value. EffortAuto never reaches here:
// applyZCodeThoughtLevelAxis turns it into the model's default level.
func (a *Agent) applyZCodeThoughtLevel(level string, timeout time.Duration) error {
	a.Mu.Lock()
	sessionID := a.sessionID
	identity := a.captureZCodeSettingsRequestLocked()
	a.Mu.Unlock()
	if sessionID == "" {
		return errNoZCodeSession
	}
	raw, err := a.sendZCodeSessionRequest(a.Context(), identity.observation, MethodSetThoughtLevel, map[string]any{
		"sessionId":    sessionID,
		"thoughtLevel": level,
		// A thought-level change of one agent must not rewrite the workspace default.
		"persistAsWorkspaceLastUsed": false,
	}, timeout, nil)
	if err != nil {
		return err
	}
	_, _, err = a.settleZCodeSettingsSnapshot(identity, &zcodeSettingsFallback{axis: agent.OptionIDEffort, value: level}, raw)
	return err
}

// applyZCodeMode switches the session's mode and reports the observed value.
//
// mode is a value of LeapMux's axis, and session/setMode accepts each of them: `plan`
// turns the plan flag on, and any other mode turns it off.
func (a *Agent) applyZCodeMode(mode string, timeout time.Duration) error {
	defer a.queuePermissionApprovals()
	a.Mu.Lock()
	sessionID := a.sessionID
	identity := a.captureZCodeSettingsRequestLocked()
	a.Mu.Unlock()
	if sessionID == "" {
		return errNoZCodeSession
	}
	raw, err := a.sendZCodeSessionRequest(a.Context(), identity.observation, MethodSetMode, map[string]any{
		"sessionId": sessionID,
		"mode":      mode,
	}, timeout, nil)
	if err != nil {
		return err
	}
	_, _, err = a.settleZCodeSettingsSnapshot(identity, &zcodeSettingsFallback{axis: agent.OptionIDPermissionMode, value: mode}, raw)
	return err
}

// UpdateSettings applies a settings change live.
//
// Returning false asks the caller to RESTART the agent with the requested values as
// launch options. That is the honest answer for any failed apply: reporting success
// would strand the picker on a value the running session does not have.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	defer a.queuePermissionApprovals()
	a.Mu.Lock()
	// The axis values, not the native ones: plan mode reads `build` natively, so a
	// switch from Plan to Build would otherwise compare equal and send nothing, and
	// the effort axis is the selection, not the level that runs.
	curModel, curEffort, curMode := a.model, a.thoughtLevelAxisLocked(), a.permissionModeLocked()
	running := a.thoughtLevel
	a.Mu.Unlock()

	timeout := a.APITimeout()
	applied := true
	// skipEffortSetter suppresses the separate thought-level request after a model
	// switch that owns the level: the ladder just rejected the request, or settled
	// on some level of its own.
	skipEffortSetter := false
	effort := options[agent.OptionIDEffort]

	if model := options[agent.OptionIDModel]; model != "" && normalizeZCodeModelID(model) != curModel {
		combinedEdit := effort != "" && effort != curEffort
		// A combined edit states the pair the user asked for, so the ladder starts
		// from the requested selection rather than the held one.
		selection := curEffort
		if combinedEdit {
			selection = effort
		}
		// D1: a chosen level that the new model does not offer, or Auto when the new model
		// declares no default level, ends the selection. ZCode is not in Registry.ManagesEffort,
		// so the Worker sends the full option map including the held effort; comparing effort
		// against curEffort above tells a held selection apart from a combined edit, and both
		// drop an unsupported selection here.
		a.Mu.Lock()
		resolved, _ := a.resolveZCodeModelIDLocked(model)
		offered := a.zcodeThoughtLevelsLocked(resolved)
		defaultLevel := a.zcodeDefaultThoughtLevelLocked(resolved)
		a.Mu.Unlock()
		switch {
		case selection == agent.EffortAuto && defaultLevel == "":
			selection = ""
		case selection != "" && selection != agent.EffortAuto && !zcodeOffersLevel(offered, selection):
			selection = ""
		}
		// ZCode refuses a selection without a level, so an empty selection states the
		// level that the session runs, which resolveZCodeThoughtLevel turns into the
		// new model's declared default when the model lacks it. Auto states that
		// default too. The stated level never becomes the selection.
		stated := selection
		if stated == "" {
			stated = running
		}
		var res zcodeModelApplyResult
		err := a.stateThoughtLevelSelection(selection, func() error {
			var err error
			res, err = a.applyZCodeModel(model, stated, timeout)
			return err
		})
		switch {
		case err == nil:
			// The switch stated the selection, so no separate setter follows.
			skipEffortSetter = true
			if res.Recovered && selection != "" {
				// The ladder settled on a level that the selection did not ask for.
				// The selection stays, unresolved, so nothing confirms a level that
				// does not run.
				a.markSettingUnresolved(agent.OptionIDEffort)
			}
		case errors.Is(err, errInvalidZCodeModel), zcodeIsReasoningLevelRejection(err):
			// Every selection carried a level the app-server refused. Restarting
			// would repeat the rejected pair, so the edit reports the observed
			// settings instead and leaves the request unresolved.
			slog.Warn("zcode UpdateSettings could not apply the model selection; keeping the observed settings", "agent_id", a.AgentID(), "model", model, "error", err)
			a.markSettingUnresolved(agent.OptionIDModel)
			if combinedEdit {
				a.markSettingUnresolved(agent.OptionIDEffort)
				skipEffortSetter = true
			}
		default:
			slog.Warn("zcode UpdateSettings setModel failed; restarting to apply", "agent_id", a.AgentID(), "model", model, "error", err)
			applied = false
		}
	}
	// An effort that equals the axis before the edit is the stored value that the Worker sends
	// with every edit, so it is no request for a change. The model switch above can also settle
	// on the value that this edit states.
	if !skipEffortSetter && effort != "" && effort != curEffort && !a.holdsThoughtLevelAxis(effort) {
		if _, err := a.applyZCodeThoughtLevelAxis(effort, timeout); err != nil {
			slog.Warn("zcode UpdateSettings setThoughtLevel failed; restarting to apply", "agent_id", a.AgentID(), "level", effort, "error", err)
			applied = false
		}
	}
	if mode := options[agent.OptionIDPermissionMode]; mode != "" && mode != curMode {
		if err := a.applyZCodeMode(mode, timeout); err != nil {
			slog.Warn("zcode UpdateSettings setMode failed; restarting to apply", "agent_id", a.AgentID(), "mode", mode, "error", err)
			applied = false
		}
	}

	if !applied {
		// A partial apply (the model landed, the thought level was refused) is reported
		// as-is, and the caller restarts to settle it. A model switch whose reasoning
		// level the app-server refused never reaches this branch: restarting would
		// repeat the rejected pair, so that edit reports the observed settings instead.
		//
		// The trio is deliberately NOT rolled back. A setter that succeeded moved the live
		// session, and applyStateSnapshot folded that model's own thought levels, its
		// default and its context window over this agent's mirror. Restoring the three
		// axes alone would leave every DERIVED field pointing at the model the rollback
		// reverted away from: the settings bar would offer the old model with the new
		// model's levels, the context gauge would size the old model with the new model's
		// window, and an image attachment would be refused by the name of a model the
		// session is no longer on. That is the half-applied state the rollback was meant
		// to prevent, one layer down. The file's own rule decides it -- the setters
		// report the OBSERVED value, never the requested one -- so the mirror keeps what
		// the app-server settled on until the restart re-derives every axis. The
		// selection of a refused thought level returns to its prior value
		// (stateThoughtLevelSelection).
		return agent.RestartRequiredSettings(options)
	}

	a.dispatchMu.Lock()
	a.captureZCodeSessionObservationLocked()
	a.unlockZCodeDispatch()
	return a.SettingsSnapshot()
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	result := agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
	a.Mu.Lock()
	if a.model != "" {
		result.SurfacedOptions[agent.OptionIDModel] = a.model
	}
	unresolved := make([]string, 0, len(a.unresolvedSettings))
	if a.zcodeCurrentModelUnavailableLocked() {
		unresolved = append(unresolved, agent.OptionIDModel)
	}
	for id := range a.unresolvedSettings {
		unresolved = append(unresolved, id)
	}
	a.Mu.Unlock()
	for _, id := range unresolved {
		result.Settlements[id] = agent.OptionSettlement{State: agent.OptionSettlementUnresolved}
	}
	return result
}

// zcodeStatePatch is the top-level state.updated notification.
//
// It is NOT a session event: it arrives at the top level with its own `type`, and
// it covers three scopes. Only the `session` scope carries settings, and the patch
// is partial -- it holds the axes that changed and nothing else.
type zcodeStatePatch struct {
	revisionKnown bool
	raw           json.RawMessage
	Scope         string          `json:"scope"`
	SessionID     string          `json:"sessionId"`
	Revision      int64           `json:"revision"`
	Reason        string          `json:"reason"`
	Patch         json.RawMessage `json:"patch"`
}

func (patch *zcodeStatePatch) UnmarshalJSON(raw []byte) error {
	type statePatch zcodeStatePatch
	var decoded statePatch
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	*patch = zcodeStatePatch(decoded)
	patch.revisionKnown = providerkit.RawPresent(fields["revision"])
	return nil
}

// zcodeStatePatchBody is the shape LeapMux reads out of a session-scope patch.
//
// The settings axes sit at the TOP LEVEL of the patch -- there is no `settings`
// wrapper, although `session/read` nests the same object under that name. So the
// snapshot is EMBEDDED here, which promotes `mode`, `model` and `thoughtLevel` to
// the keys the patch actually uses. A wrapper struct silently matched nothing and
// dropped every mid-turn mode switch.
//
// `runtime` is read opportunistically. The shipped build sends it only in the
// `session/read` reply, never in a patch, so the usual runtime refresh comes from
// refreshZCodeUsageFromSession; reading it here costs nothing and keeps a build
// that starts sending it working without a change.
type zcodeStatePatchBody struct {
	revision     *int64
	readIdentity *zcodeSessionObservationIdentity
	zcodeSettingsSnapshot
	Runtime    *zcodeRuntimeState    `json:"runtime"`
	Projection *zcodeProjectionState `json:"projection"`
	// Status is the only other session-scope key the build emits (reason
	// `prompt_started`). The struct lists it to document the shape, and nothing
	// reads it: turn.started/turn.completed already drive the turn state.
	Status string `json:"status"`
}

// zcodeWorkspacePatch is the part of a workspace-scope state.updated patch that
// LeapMux reads. `modelCatalog` announces that the app-server reloaded its
// provider registry: the session's live model catalog needs the same
// registry-plus-catalog refresh that a catalog generation triggers. The patch's
// own data never folds into session settings or the event watermark.
type zcodeWorkspacePatch struct {
	ModelCatalog json.RawMessage `json:"modelCatalog"`
}

// isCurrentZCodeSession reports whether sessionID is the session this agent
// serves right now. An empty id passes: a notification that states no session
// cannot contradict the current one.
func (a *Agent) isCurrentZCodeSession(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	a.Mu.Lock()
	current := a.sessionID
	a.Mu.Unlock()
	return current == "" || current == sessionID
}

// zcodeStateReasonModeChanged is the `reason` of a state patch that records a change of the native
// mode. Source: the app-server of ZCode 3.14.4 sends a `mode_changed` patch for each mode request.
const zcodeStateReasonModeChanged = "mode_changed"

// dropStaleMode removes the native mode from a patch that cannot be trusted to state it.
//
// ZCode puts a full settings snapshot on the patch of every reason. It emits the
// `prompt_completed` patch of a turn beside the `mode_changed` patch of a mode request that the
// turn ran, and both carry the same revision. The `prompt_completed` snapshot states the mode
// that held before the request, and either patch can arrive last. Applying that snapshot after
// the `mode_changed` patch put the session back on the old mode, in the agent and in the
// persisted settings, until a restart.
//
// Once a source has stated the mode, only a `mode_changed` patch changes it. Before that, any
// snapshot is the only evidence, so it applies.
func (b *zcodeStatePatchBody) dropStaleMode(reason string, modeObserved bool) {
	if modeObserved && reason != zcodeStateReasonModeChanged {
		b.Mode = nil
	}
}

// hasSettings reports whether the patch carries any settings axis. A patch
// that changes only status needs no settings fold.
func (b *zcodeStatePatchBody) hasSettings() bool {
	return b.Mode != nil || b.Model != nil || b.ThoughtLevel != nil
}

// handleZCodeStateUpdated folds a top-level state.updated notification into the
// agent's settings and usage, so a native mode or a model that changed during a turn
// reaches the picker, and the context-usage readout tracks the turn.
//
// The plan flag is not here. ZCode's EnterPlanMode and ExitPlanMode tools change the
// flag alone, and only the SessionModeChanged event reports that -- see
// handleZCodeModeChanged.
func (a *Agent) handleZCodeStateUpdated(params json.RawMessage) {
	defer a.queuePermissionApprovals()
	if len(params) == 0 {
		return
	}
	var notif zcodeStatePatch
	if err := json.Unmarshal(params, &notif); err != nil {
		slog.Warn("zcode state.updated unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	notif.raw = append(json.RawMessage(nil), params...)
	defer a.handleZCodeCompactionState(notif)
	if len(notif.Patch) == 0 {
		return
	}
	var body zcodeStatePatchBody
	if err := json.Unmarshal(notif.Patch, &body); err != nil {
		// The patch is declared as free-form on the wire, so a shape LeapMux does not
		// read is normal rather than an error worth a warning at every arrival.
		slog.Debug("zcode state.updated patch not a session patch", "agent_id", a.AgentID(), "scope", notif.Scope)
		return
	}
	// Only session patches can change this agent's runtime and settings. A
	// workspace patch carrying `modelCatalog` schedules the registry-plus-catalog
	// refresh beside the read loop; it must not change session state.
	if notif.Scope != contracts.ZCodeScopeSession {
		if notif.Scope == contracts.ZCodeScopeWorkspace {
			var workspace zcodeWorkspacePatch
			if err := json.Unmarshal(notif.Patch, &workspace); err == nil && workspace.ModelCatalog != nil {
				a.scheduleZCodeCatalogRefresh()
			}
		}
		return
	}
	// A prompt boundary (prompt_completed / prompt_failed) is evidence of a
	// turn end. Attribute it to a turn owner before the generic observation:
	// the attribution needs the owner's admission revision and baseline.
	a.handleZCodePromptBoundary(notif, body)
	if notif.revisionKnown {
		body.revision = &notif.Revision
	}
	a.applyZCodeSessionObservation(notif.SessionID, body, &notif.Reason)
}

// applyZCodeSessionObservation validates identity and commits runtime and settings
// together. Sinks run after the commit and cannot split it across two sessions.
// A nil patchReason identifies an unrestricted mode observation from session/read.
func (a *Agent) applyZCodeSessionObservation(sessionID string, body zcodeStatePatchBody, patchReason *string) bool {
	a.dispatchMu.Lock()
	a.Mu.Lock()
	// A context clear adopts a new session before the old one stops. Reject
	// late observations of the old session. An empty ID cannot contradict it.
	if a.StoppedLocked() || a.sessionChanging || (sessionID != "" && a.sessionID != "" && sessionID != a.sessionID) ||
		!a.zcodeReadObservationCurrentLocked(body.readIdentity, body.Runtime) ||
		(body.revision != nil && *body.revision < a.stateRevision) {
		a.Mu.Unlock()
		a.unlockZCodeDispatch()
		return false
	}
	before := a.zcodeSessionPublicationViewLocked()
	a.applyZCodeRuntimeStateLocked(body.Runtime)
	if body.revision != nil {
		a.noteZCodeStateRevisionLocked(*body.revision)
	}
	a.observationSequence++
	if patchReason != nil {
		body.dropStaleMode(*patchReason, a.modeObserved)
	}
	// A patch never states the goal. ZCode 3.14.5 sends a patch of status
	// alone or of the settings. Its target_changed event announces each
	// goal transition through handleZCodeGoalChanged.
	if body.hasSettings() {
		a.applySettingsSnapshotLocked(&body.zcodeSettingsSnapshot)
	}
	after := a.zcodeSessionPublicationViewLocked()
	metadata := body.ThoughtLevel != nil || body.Model != nil && body.Model.Available != nil
	a.Mu.Unlock()
	if metadata || !before.equal(after) {
		a.captureZCodeSessionObservationLocked()
	}
	a.unlockZCodeDispatch()
	return true
}

// handleZCodeCompactionState reacts to a native compaction state transition.
//
// The compaction lifecycle events own the compaction rows now, so a `state.updated`
// reason persists nothing: one row from both would draw the same rewrite twice.
// The reason switch stays because a final one releases the queue turn.
func (a *Agent) handleZCodeCompactionState(notif zcodeStatePatch) {
	if notif.Scope != contracts.ZCodeScopeSession || !a.isCurrentZCodeSession(notif.SessionID) {
		return
	}
	switch notif.Reason {
	case contracts.ZCodeStateReasonCompactStarted,
		contracts.ZCodeStateReasonSessionCompacted,
		contracts.ZCodeStateReasonSessionCompactFailed,
		contracts.ZCodeStateReasonSessionCompactCancelled:
	default:
		return
	}
	if notif.Reason != contracts.ZCodeStateReasonCompactStarted {
		a.finishZCodeCompaction(notif.SessionID)
	}
}

// zcodePlanExit is an approved plan exit and the permission mode that it chose.
type zcodePlanExit struct {
	mode    string
	settled func(refusal error)
}

// errZCodePlanModeKept settles an approved plan whose turn ended before ZCode left plan mode.
var errZCodePlanModeKept = errors.New("the turn ended before ZCode left plan mode")

// DeferPlanExitMode stores the permission mode an approved plan exit chose and
// sends it once ZCode reports the exit finished (agent.PlanExitModeDeferrer).
//
// ZCode folds session/setMode as "any value other than plan turns the plan flag
// off", so a mode sent while the approved ExitPlanMode still runs turns the flag
// off early and the exit fails with "You are not in plan mode". The flag-off
// SessionModeChanged of the ExitPlanMode tool is the first moment the mode can go
// out, so that is where the stored value fires. A flag-off event of another
// source drops the stored value without a request. The end of the turn refuses it.
// An exit that already ran when the approval settles takes its mode at once.
func (a *Agent) DeferPlanExitMode(mode string, settled func(refusal error)) {
	if mode == "" || mode == contracts.ZCodeModePlan {
		return
	}
	exit := &zcodePlanExit{mode: mode, settled: settled}
	a.Mu.Lock()
	exitAlreadyRan := !a.planEnabled && a.sessionID != ""
	if !exitAlreadyRan {
		a.pendingExit = exit
	}
	a.Mu.Unlock()
	if exitAlreadyRan {
		a.settleZCodePlanExit(exit)
	}
}

// settleZCodePlanExit brings the session into the mode of an exit that ran, and reports
// the outcome. The caller sits on the event goroutine, so the RPC goes on a goroutine of
// its own: the reader must keep reading frames while the request is in flight.
func (a *Agent) settleZCodePlanExit(exit *zcodePlanExit) {
	go func() {
		a.Mu.Lock()
		running := a.permissionModeLocked()
		a.Mu.Unlock()
		var refusal error
		if running != exit.mode {
			refusal = a.applyZCodeMode(exit.mode, a.APITimeout())
		}
		if refusal == nil {
			// ZCode can accept the request and state another mode in its reply.
			if kept := a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDPermissionMode]; kept != "" && kept != exit.mode {
				refusal = fmt.Errorf("the reply of ZCode states the mode %s", kept)
			}
		}
		if !a.IsStopped() {
			exit.settled(refusal)
		}
	}()
}

// zcodeSessionObservationEffects contains only immutable publication inputs.
type zcodeSessionObservationEffects struct {
	writer  agent.CapturedSessionObservationWriter
	refresh optionmap.Map
	info    map[string]interface{}
	agentID string
	err     error
}

func (effects *zcodeSessionObservationEffects) publish() {
	if effects.err != nil {
		slog.Warn("zcode session observation could not capture its source", "agent_id", effects.agentID, "error", effects.err)
		return
	}
	if len(effects.refresh) > 0 {
		effects.writer.PersistSettingsRefresh(effects.refresh)
	}
	if len(effects.info) > 0 {
		effects.writer.PublishSessionInfo(effects.info)
	}
}

// confirmedZCodeSettingsLocked omits axes whose current native value is unknown.
func (a *Agent) confirmedZCodeSettingsLocked() optionmap.Map {
	refresh := make(optionmap.Map)
	if a.modelObserved && !a.zcodeCurrentModelUnavailableLocked() {
		refresh[agent.OptionIDModel] = a.model
	}
	// The effort is the selection, so a level that nobody chose is never published for
	// storage.
	if a.thoughtLevelObserved && a.selectedThoughtLevel != "" {
		refresh[agent.OptionIDEffort] = a.selectedThoughtLevel
	}
	if a.modeObserved && a.planObserved {
		refresh[agent.OptionIDPermissionMode] = a.permissionModeLocked()
	}
	for axis := range a.unresolvedSettings {
		delete(refresh, axis)
	}
	return refresh
}

// captureZCodeSessionObservationLocked requires dispatchMu. Every successor
// carries the complete confirmed state so expiring an older writer loses no effect.
func (a *Agent) captureZCodeSessionObservationLocked() {
	a.Mu.Lock()
	if a.StoppedLocked() || a.OutputDispatchFinishedLocked() || a.IntentionalStopRequested() || a.sessionChanging || a.sessionID == "" {
		a.Mu.Unlock()
		return
	}
	sessionID := a.sessionID
	view := a.zcodeSessionPublicationViewLocked()
	refresh, info := view.refresh, view.info
	a.Mu.Unlock()
	if len(refresh) == 0 && len(info) == 0 {
		return
	}
	captured := agent.CaptureTranscript(a.sink, agent.MessageContent{AgentSessionID: sessionID}, agent.SpanInfo{})
	writer, err := a.sink.SessionObservationWriterFor(captured)
	if err != nil {
		a.retireZCodeSessionObservationLocked()
		a.pendingSessionObservation = &zcodeSessionObservationEffects{agentID: a.AgentID(), err: err}
		return
	}
	a.sessionObservationWriter = writer
	a.pendingSessionObservation = &zcodeSessionObservationEffects{writer: writer, refresh: refresh, info: info}
}

func (a *Agent) retireZCodeSessionObservationLocked() {
	if a.sessionObservationWriter != nil {
		a.sessionObservationWriter.Retire()
		a.sessionObservationWriter = nil
	}
	a.pendingSessionObservation = nil
}

// unlockZCodeDispatch runs observation callbacks only after provider locks release.
func (a *Agent) unlockZCodeDispatch() {
	var effects *zcodeSessionObservationEffects
	if a.sessionPublicationDeferrals == 0 {
		effects = a.pendingSessionObservation
		a.pendingSessionObservation = nil
	}
	a.dispatchMu.Unlock()
	if effects != nil {
		effects.publish()
	}
}

func (a *Agent) beginZCodeSessionPublicationDeferral() {
	a.dispatchMu.Lock()
	a.sessionPublicationDeferrals++
	a.unlockZCodeDispatch()
}

func (a *Agent) endZCodeSessionPublicationDeferral() {
	a.dispatchMu.Lock()
	a.sessionPublicationDeferrals--
	a.unlockZCodeDispatch()
}

func (a *Agent) lockZCodeSessionLifecycle() {
	a.beginZCodeSessionPublicationDeferral()
	a.sessionLifecycleMu.Lock()
}

func (a *Agent) unlockZCodeSessionLifecycle() {
	a.sessionLifecycleMu.Unlock()
	a.endZCodeSessionPublicationDeferral()
}

// zcodeSettingsRequestIdentity fixes the native lifetime and settings order before a setter RPC.
type zcodeSettingsRequestIdentity struct {
	observation zcodeSessionObservationIdentity
	modeChanges uint64
}

type zcodeSettingsFallback struct{ axis, value string }

func (a *Agent) captureZCodeSettingsRequestLocked() zcodeSettingsRequestIdentity {
	return zcodeSettingsRequestIdentity{observation: a.captureZCodeObservationIdentityLocked(), modeChanges: a.modeChanges}
}

// settleZCodeSettingsSnapshot applies requested fallback only while the receipt
// still owns the observation. Native values override permitted fallback.
//
// It never reports the goal. A model, effort, or mode reply must not write goal
// columns or interpret a null target as removal. Only create/resume and native
// goal events establish goal state.
func (a *Agent) settleZCodeSettingsSnapshot(identity zcodeSettingsRequestIdentity, fallback *zcodeSettingsFallback, raw json.RawMessage) (zcodeStateSnapshot, bool, error) {
	snapshot, observed := a.parseStateSnapshot(raw)
	if !observed && fallback == nil {
		return zcodeStateSnapshot{}, false, nil
	}
	needsReplay := false
	defer func() {
		if needsReplay {
			a.scheduleZCodeReplay()
		}
	}()
	a.lockZCodeSessionLifecycle()
	defer a.unlockZCodeSessionLifecycle()
	a.dispatchMu.Lock()
	defer a.unlockZCodeDispatch()
	a.Mu.Lock()
	if !identity.observation.usable || a.StoppedLocked() || a.sessionChanging || identity.observation.sessionID != a.sessionID || identity.observation.epoch != a.sessionEpoch {
		a.Mu.Unlock()
		return zcodeStateSnapshot{}, false, errNoZCodeSession
	}
	if observed && snapshot.Session.SessionID != "" && (!zcodeUsableSessionID(snapshot.Session.SessionID) || snapshot.Session.SessionID != a.sessionID) {
		a.Mu.Unlock()
		return zcodeStateSnapshot{}, false, errNoZCodeSession
	}
	var runtime *zcodeRuntimeState
	if observed {
		runtime = &snapshot.Runtime
	}
	if !a.zcodeReadObservationCurrentLocked(&identity.observation, runtime) || (runtime != nil && runtime.predates(a.lastSeq)) {
		a.Mu.Unlock()
		return zcodeStateSnapshot{}, false, nil
	}
	modeChanged := identity.modeChanges != a.modeChanges
	if modeChanged && snapshot.Settings != nil {
		snapshot.Settings.Mode = nil
	}
	if fallback != nil {
		switch fallback.axis {
		case agent.OptionIDModel:
			a.setZCodeModelLocked(fallback.value, false)
		case agent.OptionIDEffort:
			a.thoughtLevel = fallback.value
			a.thoughtLevelObserved = false
		case agent.OptionIDPermissionMode:
			if !modeChanged {
				a.recordPlanRequestLocked(fallback.value)
			}
		default:
			a.Mu.Unlock()
			return zcodeStateSnapshot{}, false, fmt.Errorf("unknown ZCode settings axis %q", fallback.axis)
		}
	}
	if observed {
		a.applyParsedStateSnapshotLocked(snapshot)
	}
	a.observationSequence++
	if fallback != nil {
		settled := false
		switch fallback.axis {
		case agent.OptionIDModel:
			settled = snapshot.Settings != nil && snapshot.Settings.Model != nil && a.modelObserved
		case agent.OptionIDEffort:
			settled = snapshot.Settings != nil && snapshot.Settings.ThoughtLevel != nil && a.thoughtLevelObserved
		case agent.OptionIDPermissionMode:
			settled = (modeChanged || snapshot.Settings != nil && snapshot.Settings.Mode != nil) && a.modeObserved && a.planObserved
		}
		if !settled {
			if a.unresolvedSettings == nil {
				a.unresolvedSettings = make(map[string]struct{})
			}
			a.unresolvedSettings[fallback.axis] = struct{}{}
		}
	}
	if runtime != nil && runtime.eventSeqKnown {
		a.replay.highWatermark = max(a.replay.highWatermark, runtime.EventSeq)
		needsReplay = a.lastSeq < a.replay.highWatermark
	}
	a.Mu.Unlock()
	a.captureZCodeSessionObservationLocked()
	return snapshot, observed, nil
}

type zcodeSessionPublicationView struct {
	refresh optionmap.Map
	info    map[string]interface{}
}

func (view zcodeSessionPublicationView) equal(other zcodeSessionPublicationView) bool {
	return maps.Equal(view.refresh, other.refresh) && reflect.DeepEqual(view.info, other.info)
}
func (a *Agent) zcodeSessionPublicationViewLocked() zcodeSessionPublicationView {
	view := zcodeSessionPublicationView{refresh: a.confirmedZCodeSettingsLocked(), info: make(map[string]interface{})}
	if len(a.latestContextUsage) > 0 {
		view.info[contracts.SessionInfoKeyContextUsage] = maps.Clone(a.latestContextUsage)
	}
	if a.sessionCostKnown {
		view.info[contracts.SessionInfoKeyTotalCostUsd] = a.sessionCostUsd
	}
	return view
}
