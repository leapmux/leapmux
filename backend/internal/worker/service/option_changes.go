package service

import (
	"errors"
	"fmt"
	"maps"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// persistOptionChanges changes only the supplied keys. Concurrent provider updates retain their other keys.
// The caller decides whether values are preferences or confirmed live settings.
func (svc *Service) persistOptionChanges(current db.Agent, previous, values OptionMap, notifyFirstSet bool) (db.Agent, error) {
	delta := make(OptionMap, len(previous))
	for key := range previous {
		delta[key] = values[key]
	}
	if len(delta) == 0 {
		return current, nil
	}
	pending := pendingPresetAfterOptionEdit(svc.Agents.Registry(), current, delta)
	var settled optionsCASResult
	var err error
	if pending != current.PendingPermissionPreset {
		settled, err = writeAgentOptionsAndPendingPreset(bgCtx(), svc.Queries, current, pending, delta)
	} else {
		settled, err = casPersistAgentOptions(bgCtx(), svc.Queries, current.ID, current.Options, delta)
	}
	settled.report(current.ID)
	if err != nil {
		return current, fmt.Errorf("persist agent settings: %w", err)
	}
	current.Options = settled.options
	current.PendingPermissionPreset = pending
	svc.broadcastSettingsStatusChange(current)
	changes := svc.buildSettingsChanges(&current, previous, values, sortedOptionKeys(delta), notifyFirstSet)
	if len(changes) > 0 {
		svc.Output.PersistLeapMuxNotification(current.ID, current.AgentProvider, map[string]interface{}{
			contracts.NotificationFieldType:    contracts.NotificationTypeSettingsChanged,
			contracts.NotificationFieldChanges: changes,
		})
	}
	return current, nil
}

// planSettingsRefusal is the reason why the running agent does not run the settings of an
// approved plan. Its text uses the labels that the user sees in the app.
type planSettingsRefusal struct{ reason error }

func (r *planSettingsRefusal) Error() string { return r.reason.Error() }
func (r *planSettingsRefusal) Unwrap() error { return r.reason }

// planStillWaits adds what the user can do to a refusal that kept an approval back. It
// returns any other error unchanged.
func planStillWaits(err error) error {
	var refusal *planSettingsRefusal
	if !errors.As(err, &refusal) {
		return err
	}
	return fmt.Errorf("%w. The plan still waits for your approval. Select another choice beside Approve, and approve the plan again", err)
}

// applyPlanOptionsLocked requires exact confirmations from a running provider. It returns a
// planSettingsRefusal when the provider does not give them, and then stores nothing.
// A stopped provider receives stored preferences that its next launch must confirm.
// The caller holds the agent's lifecycle lock and validates its session before this call.
func (svc *Service) applyPlanOptionsLocked(current db.Agent, wanted OptionMap) (db.Agent, error) {
	if len(wanted) == 0 {
		return current, nil
	}
	if svc.Agents.HasAgent(current.ID) {
		if err := svc.confirmPlanOptions(current, wanted); err != nil {
			return current, &planSettingsRefusal{reason: err}
		}
	}
	values := loadOptions(svc.Agents.Registry(), current.Options, current.AgentProvider)
	previous := make(OptionMap, len(wanted))
	for key, value := range wanted {
		previous[key] = values[key]
		values[key] = value
	}
	return svc.persistOptionChanges(current, previous, values, true)
}

// confirmPlanOptions sends wanted to the running agent, and fails unless the agent confirms
// each exact value. An axis that the agent did not confirm is an axis that it may still hold
// at its old value, and the plan would then execute under settings nobody chose. Codex's
// collaboration_mode is the plan-mode axis itself, so an unconfirmed one leaves the agent
// planning instead of executing.
func (svc *Service) confirmPlanOptions(current db.Agent, wanted OptionMap) error {
	for _, preset := range svc.Agents.Registry().PermissionPresets(current.AgentProvider) {
		if !agent.PermissionPresetMatches(preset.GetOptions(), wanted.Get) {
			continue
		}
		catalog := svc.editCatalog(&current, wanted.Get(agent.OptionIDModel))
		if err := agent.ValidatePermissionPresetSelection(preset, catalog); err != nil {
			return err
		}
		break
	}
	unconfirmed := svc.updateAgentSettingsFn(current.ID, maps.Clone(wanted)).UnconfirmedOptions(wanted)
	if len(unconfirmed) == 0 {
		return nil
	}
	key, groups := unconfirmed[0], svc.optionGroupsForAgent(&current)
	return fmt.Errorf("%s did not confirm the change of %s to %s", agentlabels.DisplayName(current.AgentProvider),
		optionGroupLabelInGroups(groups, key), optionLabelInGroups(groups, key, wanted[key]))
}
