package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// sessionSettings is the state of the session's own settings. Agent.mu guards it.
type sessionSettings struct {
	model modelRef
	// effort is the level that someone chose in LeapMux, agent.EffortAuto for
	// Hermes's own default, or "" when nobody chose one. observed is the level that
	// Hermes reports.
	effort   string
	observed string
	// An unconfirmed switch must never authorize automatic approval.
	yolo        bool
	yoloUnknown bool
	fast        bool
	// modelDeferred and effortDeferred mark a change that LeapMux made during a
	// turn. Hermes applies it before the next prompt, and every session.info until
	// then states the old value.
	modelDeferred  bool
	confirmation   *modelConfirmation
	effortDeferred bool
	// revision and generation are the counters of the session. Every change of the
	// session states both, and Hermes refuses a change that states old ones.
	revision   int64
	generation int64
}

// noteCounters keeps the newest counters. The events can arrive after the
// response that states the same change.
func (s *sessionSettings) noteCounters(revision, generation *int64) {
	if revision != nil {
		s.revision = max(s.revision, *revision)
	}
	if generation != nil {
		s.generation = max(s.generation, *generation)
	}
}

// noteInfo takes the settings that a session.info states. An event can wait while
// LeapMux changes a setting, so it can state an older value:
//
//   - The model and the effort belong to a revision of the session. An event with
//     an older revision changes neither, and a deferred change holds until Hermes
//     states it.
//   - YOLO and the fast mode belong to no revision. Hermes also states YOLO for the
//     whole life of a session that was created with it, after a client turned it
//     off too. noteInfo reports a difference, and readSwitches settles it.
func (s *sessionSettings) noteInfo(info sessionInfo) (switchesDiffer bool) {
	current := info.Revision == nil || *info.Revision >= s.revision
	s.noteCounters(info.Revision, info.Generation)
	if current && info.Model != nil && info.Provider != nil && *info.Model != "" && *info.Provider != "" {
		if model := (modelRef{provider: *info.Provider, model: *info.Model}); !s.modelDeferred || model == s.model {
			s.model, s.modelDeferred = model, false
		}
	}
	if current && info.ReasoningEffort != nil && (!s.effortDeferred || *info.ReasoningEffort == s.effort) {
		s.effortDeferred = false
		level := *info.ReasoningEffort
		if level == "" && info.ReasoningWire != nil {
			level = *info.ReasoningWire
		}
		s.observed = level
		if s.effort != "" && s.effort != agent.EffortAuto && *info.ReasoningEffort != s.effort {
			// Another client changed the level, so the choice of LeapMux no longer holds.
			s.effort = ""
		}
	}
	return info.Yolo != nil && (s.yoloUnknown || *info.Yolo != s.yolo) || info.ServiceTier != nil && (*info.ServiceTier != "") != s.fast
}

func (s sessionSettings) permissionMode() string {
	if s.yoloUnknown {
		return ""
	}
	if s.yolo {
		return contracts.HermesPermissionModeYolo
	}
	return contracts.HermesPermissionModeAsk
}

func (s sessionSettings) fastMode() string {
	if s.fast {
		return fastModeOn
	}
	return fastModeOff
}

// OptionGroups returns the live options of the session. The fast mode appears
// only for a model whose service offers it.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.mu.Lock()
	settings, catalog := a.settings, a.catalog
	a.mu.Unlock()
	return optionGroups(settings, catalog)
}

func optionGroups(settings sessionSettings, catalog modelCatalog) []*leapmuxv1.AvailableOptionGroup {
	model := settings.model.id()
	groups := providerkit.ModelAndEffortGroups(catalog.models, model, settings.effort, agent.EffortGroupLabel, nil)
	if settings.effort == "" {
		groups = agent.WithObservedValue(groups, agent.OptionIDEffort, settings.observed)
	}
	if catalog.fast[model] {
		groups = append(groups, fastModeGroup(settings.fastMode()))
	}
	return append(groups, permissionModeGroup(settings.permissionMode()))
}

// SettingsSnapshot reports the current values. It omits an effort that nobody
// chose, so nothing stores it.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

// UpdateSettings applies the options in the running session. A change of the
// model or the effort during a turn applies after the turn, and Hermes then
// states it again.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if err := a.applyOptions(a.ctx, options); err != nil {
		slog.Warn("hermes refused a settings change", "agent_id", a.agentID, "error", err)
		a.reportError("Hermes did not apply the setting: " + err.Error())
	}
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	return a.SettingsSnapshot()
}

// applyOptions applies each stated option. The caller holds opMu. The first
// failure stops it, and the applied options stay.
func (a *Agent) applyOptions(ctx context.Context, options optionmap.Map) error {
	if value := options[agent.OptionIDModel]; value != "" && value != agent.DefaultModelSentinel {
		if err := a.applyModel(ctx, value); err != nil {
			return err
		}
	}
	if value := options[agent.OptionIDEffort]; value != "" {
		if err := a.applyEffort(ctx, value); err != nil {
			return err
		}
	}
	if value := options[agent.OptionIDPermissionMode]; value != "" {
		if err := a.applyPermissionMode(ctx, value); err != nil {
			return err
		}
	}
	if value := options[contracts.HermesOptionFastMode]; value != "" {
		if err := a.applyFastMode(ctx, value); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) applyModel(ctx context.Context, value string) error {
	next, err := parseModelRef(value)
	if err != nil {
		return err
	}
	a.mu.Lock()
	current := a.settings.model
	a.mu.Unlock()
	if next == current {
		return nil
	}
	payload := map[string]any{"model": next.model, "provider": next.provider}
	var answer modelChange
	if err := a.mutate(ctx, operationModel, payload, &answer); err != nil {
		return err
	}
	if answer.Confirm != "" {
		// Hermes warns about the cost, the data policy or the context of some
		// models. The user chose this model, so confirm it and show the warning.
		a.announceWarning(answer.ConfirmMessage)
		payload["confirm"] = answer.Confirm
		answer = modelChange{}
		if err := a.mutate(ctx, operationModel, payload, &answer); err != nil {
			return err
		}
		if answer.Confirm != "" {
			return errUnconfirmedModel
		}
	}
	a.mu.Lock()
	a.settings.model, a.settings.modelDeferred = next, answer.Status == mutationDeferred
	a.settings.confirmation = nil
	a.settings.fast = a.settings.fast && a.catalog.fast[next.id()]
	effort := a.settings.effort
	lost := effort != "" && !a.catalog.offersEffort(next, effort)
	if lost {
		a.settings.effort = ""
	}
	a.mu.Unlock()
	if lost && effort != agent.EffortAuto {
		// Hermes keeps the level of a session over a change of its model. The session
		// must not run a level that LeapMux no longer shows as the choice.
		return a.sendEffort(ctx, agent.EffortAuto)
	}
	return nil
}

var errUnconfirmedModel = errors.New("the model still needs a confirmation")

// modelChange is the result of a model change. Confirm holds a token when Hermes
// asks for a confirmation and changed nothing. Status tells a change that waits
// for the end of the turn from one that holds already.
type modelChange struct {
	Status         string `json:"status"`
	Confirm        string `json:"confirm"`
	ConfirmMessage string `json:"confirm_message"`
}

// announceWarning shows what Hermes states before it takes a model. It does not
// wait for the row, because some callers hold dispatchMu: the start of the session
// and the event handler.
func (a *Agent) announceWarning(message string) {
	a.work.Run("warning:"+message, func() { a.persistCommandOutput(message) })
}

// settleDeferredModel takes the result of a model change that waited for the end
// of a turn. Hermes asks for a confirmation only then.
func (a *Agent) settleDeferredModel(change sessionChange) {
	switch {
	case change.Confirm != "":
		a.announceWarning(change.ConfirmMessage)
		a.mu.Lock()
		if a.settings.modelDeferred {
			a.settings.confirmation = &modelConfirmation{model: a.settings.model, token: change.Confirm}
		}
		a.mu.Unlock()
		a.work.Run("model", a.confirmDeferredModel)
	case change.Status == mutationRefused:
		a.changeSettings(func(settings *sessionSettings) {
			settings.modelDeferred = false
			if change.Model != "" && change.Provider != "" {
				settings.model = modelRef{provider: change.Provider, model: change.Model}
			}
		})
		a.reportError("Hermes did not change the model to " + change.Target + ": " + change.Reason)
	default:
		a.mu.Lock()
		a.settings.modelDeferred = false
		a.mu.Unlock()
	}
}

type modelConfirmation struct {
	model modelRef
	token string
}

// The work queue can combine several requests. Read the latest selection
// under opMu so the token always confirms the model that requested it.
func (a *Agent) confirmDeferredModel() {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.mu.Lock()
	pending := a.settings.confirmation
	waits := pending != nil && a.settings.modelDeferred && a.settings.model == pending.model
	a.mu.Unlock()
	if !waits {
		return
	}
	var answer modelChange
	err := a.mutate(a.ctx, operationModel, map[string]any{"model": pending.model.model, "provider": pending.model.provider, "confirm": pending.token}, &answer)
	if err == nil && answer.Confirm != "" {
		err = errUnconfirmedModel
	}
	a.mu.Lock()
	current := a.settings.confirmation == pending && a.settings.modelDeferred && a.settings.model == pending.model
	if current {
		a.settings.confirmation = nil
		if err == nil {
			a.settings.modelDeferred = answer.Status == mutationDeferred
		}
	}
	a.mu.Unlock()
	if current && err != nil {
		a.reportError("Hermes did not change the model: " + err.Error())
	}
}

func (a *Agent) applyEffort(ctx context.Context, effort string) error {
	a.mu.Lock()
	offered, current := a.catalog.offersEffort(a.settings.model, effort), a.settings.effort
	a.mu.Unlock()
	if effort == current {
		return nil
	}
	if !offered {
		return fmt.Errorf("the model does not offer the effort %q", effort)
	}
	if err := a.sendEffort(ctx, effort); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings.effort = effort
	a.mu.Unlock()
	return nil
}

// sendEffort sets the level of the session. Auto gives the level back to the
// profile.
func (a *Agent) sendEffort(ctx context.Context, effort string) error {
	payload := map[string]any{"effort": effort}
	if effort == agent.EffortAuto {
		payload["effort"] = nil
	}
	var answer struct {
		Status string `json:"status"`
	}
	if err := a.mutate(ctx, operationReasoning, payload, &answer); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings.effortDeferred = answer.Status == mutationDeferred
	a.mu.Unlock()
	return nil
}

func (a *Agent) applyPermissionMode(ctx context.Context, mode string) error {
	var value string
	switch mode {
	case contracts.HermesPermissionModeAsk:
		value = "0"
	case contracts.HermesPermissionModeYolo:
		value = "1"
	default:
		return fmt.Errorf("there is no Hermes mode %q", mode)
	}
	yolo := value == "1"
	a.mu.Lock()
	unchanged, sessionID := !a.settings.yoloUnknown && a.settings.yolo == yolo, a.sessionID
	a.mu.Unlock()
	if unchanged {
		return nil
	}
	if err := a.gateway.call(ctx, methodConfigSet, map[string]any{"session_id": sessionID, "key": configKeyYolo, "value": value}, nil); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings.yolo, a.settings.yoloUnknown = yolo, false
	a.mu.Unlock()
	if yolo {
		a.approveWaitingCommands()
	}
	return nil
}

func (a *Agent) applyFastMode(ctx context.Context, value string) error {
	if value != fastModeOn && value != fastModeOff {
		return fmt.Errorf("the fast mode %q is neither on nor off", value)
	}
	fast := value == fastModeOn
	a.mu.Lock()
	unchanged, offered, sessionID := a.settings.fast == fast, a.catalog.fast[a.settings.model.id()], a.sessionID
	a.mu.Unlock()
	if unchanged {
		return nil
	}
	if fast && !offered {
		return errors.New("the model has no fast mode")
	}
	tier := serviceTierNormal
	if fast {
		tier = serviceTierFast
	}
	if err := a.gateway.call(ctx, methodConfigSet, map[string]any{"session_id": sessionID, "key": configKeyServiceTier, "value": tier}, nil); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings.fast = fast
	a.mu.Unlock()
	return nil
}

// mutate commits one change of the session. Hermes refuses a change whose
// counters are old, for example after a turn that ended at the same moment. The
// agent then reads the counters once and sends the change again.
func (a *Agent) mutate(ctx context.Context, operation string, payload map[string]any, out any) error {
	return a.mutateSession(ctx, a.session(), operation, payload, out)
}

func (a *Agent) mutateSession(ctx context.Context, sessionID, operation string, payload map[string]any, out any) error {
	var err error
	for attempt := range 2 {
		var counters sessionSnapshot
		if attempt > 0 || sessionID != a.session() {
			if err := a.readSnapshot(ctx, sessionID, &counters); err != nil {
				return err
			}
			if sessionID == a.session() {
				a.mu.Lock()
				a.settings.noteCounters(&counters.Revision, &counters.Generation)
				a.mu.Unlock()
			}
		} else {
			a.mu.Lock()
			counters.Revision, counters.Generation = a.settings.revision, a.settings.generation
			a.mu.Unlock()
		}
		var raw json.RawMessage
		err = a.gateway.call(ctx, methodSessionMutate, map[string]any{
			"session_id": sessionID, "request_id": id.Generate(), "operation": operation, "payload": payload,
			"expected_revision": counters.Revision, "expected_generation": counters.Generation,
		}, &raw)
		if err == nil {
			a.noteMutation(sessionID, raw)
			if out == nil {
				return nil
			}
			return json.Unmarshal(raw, out)
		}
		if reason, refused := refusalReason(err); !refused || reason != reasonRevisionConflict && reason != reasonStaleGeneration {
			return err
		}
	}
	return err
}

func (a *Agent) noteMutation(sessionID string, raw json.RawMessage) {
	var counters struct {
		Revision   *int64 `json:"revision"`
		Generation *int64 `json:"execution_generation"`
	}
	if json.Unmarshal(raw, &counters) != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if sessionID == a.sessionID {
		a.settings.noteCounters(counters.Revision, counters.Generation)
	}
}

// readSnapshot reads the state of a session without its messages.
func (a *Agent) readSnapshot(ctx context.Context, sessionID string, out *sessionSnapshot) error {
	return a.gateway.call(ctx, methodSessionResume, map[string]any{"session_id": sessionID, "omit_messages": true}, out)
}

// applySessionInfo takes the queue and the settings that the gateway announces.
// Another client of the session can change each of them.
func (a *Agent) applySessionInfo(payload json.RawMessage) {
	var info sessionInfo
	if err := json.Unmarshal(payload, &info); err != nil {
		slog.Debug("hermes sent session information that cannot be read", "agent_id", a.agentID, "error", err)
		return
	}
	if info.Pending != nil {
		a.mu.Lock()
		for _, prompt := range *info.Pending {
			a.prompts.Set(prompt.AdmissionID, prompt)
		}
		a.mu.Unlock()
	}
	differ := false
	a.changeSettings(func(settings *sessionSettings) { differ = settings.noteInfo(info) })
	if differ {
		a.work.Run("switches", a.confirmSwitches)
	}
	if info.Usage != nil {
		a.publishContext(*info.Usage)
	}
}

// confirmSwitches settles a session.info whose YOLO or fast mode differs. It waits
// for a change of the user, which can be the reason of the difference.
func (a *Agent) confirmSwitches() {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.changeSettings(a.readSwitches(a.ctx))
}

// readSwitches asks Hermes for the YOLO and the fast mode of the session, and
// returns the change that stores them. An unavailable switch has no confirmed value.
func (a *Agent) readSwitches(ctx context.Context) func(*sessionSettings) {
	yolo, yoloErr := a.readConfig(ctx, configKeyYolo)
	tier, tierErr := a.readConfig(ctx, configKeyFast)
	if err := errors.Join(yoloErr, tierErr); err != nil {
		slog.Warn("hermes did not state the settings of its session", "agent_id", a.agentID, "error", err)
	}
	return func(settings *sessionSettings) {
		settings.yolo = yoloErr == nil && yolo == "1"
		settings.yoloUnknown = yoloErr != nil || yolo != "0" && yolo != "1"
		if tierErr == nil {
			settings.fast = tier != serviceTierNormal
		}
	}
}

func (a *Agent) readConfig(ctx context.Context, key string) (string, error) {
	var answer struct {
		Value string `json:"value"`
	}
	err := a.gateway.call(ctx, methodConfigGet, map[string]any{"session_id": a.session(), "key": key}, &answer)
	return answer.Value, err
}

// changeSettings applies a change that LeapMux did not ask for, and publishes the
// settings when they differ.
func (a *Agent) changeSettings(change func(*sessionSettings)) {
	a.mu.Lock()
	before, modeBefore := optionGroups(a.settings, a.catalog), a.settings.permissionMode()
	change(&a.settings)
	after, mode := optionGroups(a.settings, a.catalog), a.settings.permissionMode()
	a.mu.Unlock()
	if agent.OptionGroupSetEqualExact(before, after) {
		return
	}
	if selected := agent.CurrentOptions(after); !maps.Equal(agent.CurrentOptions(before), selected) {
		a.sink.PersistSettingsRefresh(selected)
	}
	if mode != modeBefore {
		a.sink.UpdatePermissionMode(mode)
	}
	a.sink.BroadcastStatusActive(a.session())
}
