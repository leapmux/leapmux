package deepseekharness

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OptionGroups returns the live configuration axes. The effort group holds the
// effort that someone chose, and the effort of a selection that nobody chose as
// its observed value.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	catalog, selection, chosen, mode, permissions, autoReview := a.catalog, a.selection, a.effortChosen, a.mode, a.permissions, a.autoReview
	a.Mu.Unlock()
	effort, observed := selection.Effort, ""
	if !chosen {
		effort, observed = "", selection.Effort
	}
	groups := providerkit.ModelAndEffortGroups(catalog.models, selection.id(), effort, agent.EffortGroupLabel, nil)
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, observed)
	return append(groups, modeGroup(mode), permissionGroup(permissions, autoReview))
}

// SettingsSnapshot reports the current values only, so no readback stores the
// observed effort of a selection that nobody chose.
func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.opMu.Lock()
	defer func() { a.opMu.Unlock(); a.queuePermissionApprovals() }()
	a.Mu.Lock()
	catalog, current, chosen, mode, permissions, sessionID := a.catalog, a.selection, a.effortChosen, a.mode, a.permissions, a.sessionID
	a.Mu.Unlock()
	next, err := catalog.resolve(current, options[agent.OptionIDModel], options[agent.OptionIDEffort])
	if err != nil {
		slog.Warn("DeepSeek Harness refused the requested model settings", "error", err)
		return a.SettingsSnapshot()
	}
	if value := options[agent.OptionIDPermissionMode]; value != "" {
		mode = value
	}
	if value := options[contracts.DeepseekHarnessOptionPermissions]; value != "" {
		permissions = value
	}
	if err := a.applySessionSettings(sessionID, next, mode, permissions); err != nil {
		slog.Warn("DeepSeek Harness settings failed", "error", err)
		// Read the native values after a partial write. A snapshot must not claim rollback.
		var baseline struct {
			Values map[string]json.RawMessage `json:"values"`
		}
		if readErr := a.rpc.request(a.Context(), "session/projections", map[string]string{"sessionId": sessionID}, &baseline); readErr == nil {
			if projectionErr := a.applyProjections(&sessionStream{sessionID: sessionID}, baseline.Values, true); projectionErr != nil {
				slog.Warn("DeepSeek Harness could not restore native settings", "error", projectionErr)
			}
		}
		return a.SettingsSnapshot()
	}
	a.Mu.Lock()
	a.selection, a.effortChosen, a.mode, a.permissions = next, effortChosenAfter(chosen, current, next, options[agent.OptionIDEffort]), mode, permissions
	a.Mu.Unlock()
	a.sink.PersistSettingsRefresh(agent.CurrentOptions(a.OptionGroups()))
	return a.SettingsSnapshot()
}

// effortChosenAfter reports whether someone chose the effort of next. A stated
// effort is a choice. With no effort stated, a choice stays while the model
// stays, and a model switch leaves the effort unchosen: the Worker cleared a
// tier that the new model lacks (clearEffortUnsupportedByModel), or nobody had
// chosen one, and the route default of the new model runs.
func effortChosenAfter(chosen bool, current, next modelSelection, effort string) bool {
	if effort != "" {
		return true
	}
	return chosen && next.id() == current.id()
}

func (a *Agent) applySessionSettings(sessionID string, selection modelSelection, mode, permissions string) error {
	if mode != contracts.DeepseekHarnessModeAct && mode != contracts.DeepseekHarnessModePlan {
		return fmt.Errorf("DeepSeek Harness mode is unavailable")
	}
	a.Mu.Lock()
	autoReview := a.autoReview
	a.Mu.Unlock()
	if !permissionOffered(permissions, autoReview) {
		return fmt.Errorf("DeepSeek Harness permission preset is unavailable")
	}
	var result struct {
		Selected modelSelection `json:"selected"`
	}
	request := map[string]string{"sessionId": sessionID, "provider": selection.Provider, "model": selection.Model}
	if selection.Effort != "" {
		request["reasoningEffort"] = selection.Effort
	}
	if err := a.rpc.request(a.Context(), "session/selectModel", request, &result); err != nil {
		return err
	}
	if result.Selected != selection {
		return fmt.Errorf("DeepSeek Harness did not confirm the selected model settings")
	}
	if err := a.executeCommand(sessionID, "/permission "+permissions); err != nil {
		return err
	}
	line := "/plan off"
	if mode == contracts.DeepseekHarnessModePlan {
		line = "/plan"
	}
	return a.executeCommand(sessionID, line)
}
