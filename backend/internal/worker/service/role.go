package service

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// A role gives an agent its instructions and its entries of the shared memory, as long as the agent has
// it. Its four choices count only at the start: the program, the model, the effort, and the permissions.

var errUnknownRole = &memory.Refusal{Code: codes.NotFound, Text: "This role does not exist."}

// memoryRole returns a role that is not deleted. The caller can know it from another machine, so a
// second look comes after the changes of the Hub.
func (svc *Service) memoryRole(ctx context.Context, roleID string) (*leapmuxv1.MemoryRole, error) {
	for refreshed := false; ; refreshed = true {
		view, err := svc.AccountStore.View(ctx)
		if err != nil {
			return nil, err
		}
		if v, ok := view.Object(seal.MemoryObjectPrefix + roleID); ok && !v.Object.GetDeleted() && v.Object.GetMemoryRole() != nil {
			return v.Object.GetMemoryRole(), nil
		}
		switch {
		case !refreshed:
			svc.refreshAccountStore(ctx)
		case view.NeverHadCopy():
			return nil, &memory.Refusal{Code: codes.FailedPrecondition, Text: "This machine waits for its first copy of the shared memory, so it does not know this role yet."}
		default:
			return nil, errUnknownRole
		}
	}
}

// roleChoices are the choices of a role that count for one launch. Each one is empty when the request
// states it already.
type roleChoices struct {
	provider leapmuxv1.AgentProvider
	options  map[string]string
	preset   leapmuxv1.PermissionPresetKind
}

// choicesOfRole returns what a role adds to a launch request. The model, the effort, and the permission
// mode of a role belong to its program, so they do not count for another one.
func (svc *Service) choicesOfRole(ctx context.Context, role *leapmuxv1.MemoryRole, r *leapmuxv1.OpenAgentRequest) (roleChoices, error) {
	choices := roleChoices{provider: r.GetAgentProvider(), options: map[string]string{}}
	if choices.provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		choices.provider = role.GetProvider()
	}
	provider := agent.ProviderOrDefault(choices.provider)
	if role.GetProvider() == provider {
		if err := svc.checkProviderOfRole(ctx, role); err != nil {
			return roleChoices{}, err
		}
	}
	ownProgram := role.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || role.GetProvider() == provider
	add := func(id, value string) bool {
		if value == "" || !ownProgram || r.GetOptions()[id] != "" {
			return false
		}
		choices.options[id] = value
		return true
	}
	if add(agent.OptionIDModel, role.GetModel()) {
		if err := svc.checkModelOfRole(ctx, provider, role); err != nil {
			return roleChoices{}, err
		}
	}
	add(agent.OptionIDEffort, role.GetEffort())

	const unspecified = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	if r.GetPermissionPreset() != unspecified || r.GetPreferredPermissionPreset() != unspecified || r.GetOptions()[agent.OptionIDPermissionMode] != "" {
		return choices, nil
	}
	add(agent.OptionIDPermissionMode, role.GetPermissionMode())
	// The request can set one of the options of the preset to another value. The preset is then not the
	// one that the user wants.
	registry := svc.Agents.Registry()
	if kind := role.GetPermissionPreset(); registry.PermissionPreset(provider, kind) == nil || registry.PreferredPermissionPreset(provider, kind, r.GetOptions()) != nil {
		choices.preset = kind
	}
	return choices, nil
}

func (svc *Service) checkProviderOfRole(ctx context.Context, role *leapmuxv1.MemoryRole) error {
	ctx, cancel := context.WithTimeout(ctx, svc.agentAPITimeout())
	defer cancel()
	installed, complete := svc.Agents.Registry().ListAvailable(ctx, svc.agentShell(), svc.agentLoginShell())
	// Without a complete answer, the start itself says what is missing.
	if !complete || slices.Contains(installed, role.GetProvider()) {
		return nil
	}
	return &memory.Refusal{Code: codes.NotFound, Text: fmt.Sprintf("The role %q needs %s, which this machine does not have.", role.GetName(), agentlabels.DisplayName(role.GetProvider()))}
}

// checkModelOfRole refuses a model that the program does not offer here. Only the program itself knows
// its models, so this compares with the list that it gave at its last start, and accepts every model
// before the first one.
func (svc *Service) checkModelOfRole(ctx context.Context, provider leapmuxv1.AgentProvider, role *leapmuxv1.MemoryRole) error {
	models := optionids.GroupByID(loadCachedProviderOptionCatalogs(ctx, svc.Queries)[provider], agent.OptionIDModel)
	if len(models.GetOptions()) == 0 || svc.Agents.Registry().ModelGroupContains(models, provider, role.GetModel()) {
		return nil
	}
	return &memory.Refusal{Code: codes.NotFound, Text: fmt.Sprintf("The role %q needs the model %s, which %s does not offer on this machine.", role.GetName(), role.GetModel(), agentlabels.DisplayName(provider))}
}

// changesRole reports whether settings give an agent another role, or none. A role that does not exist is
// an error. A running agent reads the difference with its next input. The four choices of the role change
// nothing then.
func (svc *Service) changesRole(ctx context.Context, row db.Agent, settings *leapmuxv1.AgentSettings) (bool, error) {
	if settings.RoleId == nil || settings.GetRoleId() == row.RoleID {
		return false, nil
	}
	if settings.GetRoleId() == "" {
		return true, nil
	}
	_, err := svc.memoryRole(ctx, settings.GetRoleId())
	return err == nil, err
}
