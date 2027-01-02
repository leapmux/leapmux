package service

import (
	"cmp"
	"context"
	"database/sql"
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
// it. Its list of agents counts only at the start: the program, the model, the effort, the permissions,
// and any extra program options.

var errUnknownRole = &memory.Refusal{Code: codes.NotFound, Text: "This role does not exist."}

// memoryRole returns a role that is not deleted. For a repository role ("repository:<name>"),
// it reads .leapmux/conf/roles.yaml from directory after checking that this Worker has its first
// copy of the account store. For a user role, a second look comes after the changes of the Hub.
func (svc *Service) memoryRole(ctx context.Context, roleID, directory string) (*leapmuxv1.MemoryRole, error) {
	if repoName := memory.RepositoryRoleName(roleID); repoName != "" {
		for refreshed := false; ; refreshed = true {
			view, err := svc.AccountStore.View(ctx)
			if err != nil {
				return nil, err
			}
			if !view.NeverHadCopy() {
				break
			}
			if !refreshed {
				svc.refreshAccountStore(ctx)
				continue
			}
			return nil, errFirstCopyForRole
		}
		repoRoles, file := svc.readRepositoryRoles(ctx, directory)
		if file != nil && file.GetFault() != "" {
			return nil, &memory.Refusal{Code: codes.FailedPrecondition, Text: file.GetFault()}
		}
		for _, r := range repoRoles {
			if r.GetName() == repoName {
				return r, nil
			}
		}
		return nil, errUnknownRepositoryRole(repoName)
	}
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
			return nil, errFirstCopyForRole
		default:
			return nil, errUnknownRole
		}
	}
}

// roleChoices are the choices of a role that count for one launch. Each one is empty when the request
// states it already.
type roleChoices struct {
	provider        leapmuxv1.AgentProvider
	options         map[string]string
	preset          leapmuxv1.PermissionPresetKind
	setsPermissions bool
	catalog         *cachedProviderCatalog
}

// hasPermissionOption reports whether options contains any non-empty option belonging to provider's permissions.
func hasPermissionOption(registry *agent.Registry, provider leapmuxv1.AgentProvider, options map[string]string) bool {
	for id, value := range options {
		if value != "" && registry.BelongsToPermissions(provider, id) {
			return true
		}
	}
	return false
}

// choicesOfRole returns what a role adds to a launch. When selectedAgent is non-nil, the Worker uses
// that agent (or nothing if empty) instead of picking from role.Agents. When ignoreRolePermissions
// is true, the role supplies only the program, model, effort, and non-permission options; its
// permissions never apply (used when an Automation run starts or when an existing Automation keeps
// its stored permissions on an unrelated edit). fallbackProvider is the account default provider
// (used only to evaluate provider-less roles without influencing pickRoleAgent).
func (svc *Service) choicesOfRole(
	ctx context.Context,
	role *leapmuxv1.MemoryRole,
	launch *leapmuxv1.AgentLaunch,
	selectedAgent *leapmuxv1.RoleAgent,
	ignoreRolePermissions bool,
	fallbackProvider leapmuxv1.AgentProvider,
	getHere func() roleWorker,
) (roleChoices, error) {
	if getHere == nil {
		getHere = svc.lazyRoleWorker(ctx)
	}
	// Only an agent that names a program asks which ones are installed, and this lookup starts a shell.
	machineFor := func(agents ...*leapmuxv1.RoleAgent) roleWorker {
		if slices.ContainsFunc(agents, func(a *leapmuxv1.RoleAgent) bool {
			return a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
		}) {
			return getHere()
		}
		return svc.roleMachine()
	}
	choices := roleChoices{provider: launch.GetAgentProvider(), options: map[string]string{}}
	var picked *leapmuxv1.RoleAgent
	if selectedAgent != nil {
		if isRoleAgentEmpty(selectedAgent) {
			return choices, nil
		}
		if err := checkRoleAgentHere(role.GetName(), selectedAgent, machineFor(selectedAgent)); err != nil {
			return roleChoices{}, err
		}
		picked = selectedAgent
	} else {
		if len(role.GetAgents()) == 0 {
			return choices, nil
		}
		var err error
		picked, err = pickRoleAgent(role, launch.GetAgentProvider(), machineFor(role.GetAgents()...))
		if err != nil {
			return roleChoices{}, err
		}
		if picked == nil {
			return choices, nil
		}
	}

	if choices.provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		choices.provider = picked.GetProvider()
	}
	provider := agent.ProviderOrDefault(cmp.Or(choices.provider, fallbackProvider))
	ownProgram := picked.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || picked.GetProvider() == provider
	add := func(id, value string) bool {
		if value == "" || !ownProgram || launch.GetOptions()[id] != "" {
			return false
		}
		choices.options[id] = value
		return true
	}
	if add(agent.OptionIDModel, picked.GetModel()) {
		catalog, err := svc.checkModelOfRole(ctx, provider, role.GetName(), picked.GetModel())
		if err != nil {
			return roleChoices{}, err
		}
		choices.catalog = &catalog
	}
	add(agent.OptionIDEffort, picked.GetEffort())

	registry := svc.Agents.Registry()
	for id, value := range picked.GetOptions() {
		if id == "" || value == "" || id == agent.OptionIDModel || id == agent.OptionIDEffort || registry.BelongsToPermissions(provider, id) {
			continue
		}
		add(id, value)
	}

	if ignoreRolePermissions {
		return choices, nil
	}
	const unspecified = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	if launch.GetDefaultPermissions() || launch.GetPermissionPreset() != unspecified || launch.GetOptions()[registry.PrimaryPermissionOption(provider)] != "" {
		return choices, nil
	}
	if kind := picked.GetPermissionPreset(); kind != unspecified {
		choices.setsPermissions = ownProgram
		// Beside a preset, permission options of the same agent do not count.
		// The launch can set one of the options of the preset to another value. The preset is then not the
		// one that the user wants.
		if ownProgram && (registry.PermissionPreset(provider, kind) == nil || registry.PreferredPermissionPreset(provider, kind, launch.GetOptions()) != nil) {
			choices.preset = kind
		}
		return choices, nil
	}
	if picked.GetPermissionMode() != "" && ownProgram {
		choices.setsPermissions = true
		add(agent.OptionIDPermissionMode, picked.GetPermissionMode())
	}
	if ownProgram {
		for id, value := range picked.GetOptions() {
			if value != "" && registry.BelongsToPermissions(provider, id) {
				choices.setsPermissions = true
				add(id, value)
			}
		}
	}
	return choices, nil
}

// checkModelOfRole refuses a model that the program does not offer here. Only the program itself knows
// its models, so this compares with the list that it gave at its last start, and accepts every model
// before the first one.
func (svc *Service) checkModelOfRole(ctx context.Context, provider leapmuxv1.AgentProvider, roleName, model string) (cachedProviderCatalog, error) {
	catalog := loadCachedProviderOptionCatalog(ctx, svc.Queries, provider)
	models := optionids.GroupByID(catalog.groups, agent.OptionIDModel)
	if len(models.GetOptions()) == 0 || svc.Agents.Registry().ModelGroupContains(models, provider, model) {
		return catalog, nil
	}
	return cachedProviderCatalog{}, &memory.Refusal{Code: codes.NotFound, Text: fmt.Sprintf("The role %q needs the model %s, which %s does not offer on this machine.", roleName, model, agentlabels.DisplayName(provider))}
}

// changesRole reports whether settings give an agent another role, updated repository-role
// instructions, or no role. A role that does not exist is an error. A running agent reads the
// difference with its next input. The agent list of the role changes nothing then.
func (svc *Service) changesRole(ctx context.Context, row db.Agent, settings *leapmuxv1.AgentSettings) (bool, sql.NullString, error) {
	if settings.RoleId == nil {
		return false, sql.NullString{}, nil
	}
	nextID := settings.GetRoleId()
	if nextID == "" {
		return row.RoleID != "", sql.NullString{}, nil
	}
	if memory.RepositoryRoleName(nextID) != "" {
		dir := row.WorkingDir
		if row.ScratchID != "" {
			dir = ""
		}
		role, err := svc.memoryRole(ctx, nextID, dir)
		if err != nil {
			return false, sql.NullString{}, err
		}
		instructions := sql.NullString{String: role.GetInstructions(), Valid: true}
		if nextID == row.RoleID && row.RepositoryRoleInstructions == instructions {
			return false, instructions, nil
		}
		return true, instructions, nil
	}
	if nextID == row.RoleID {
		return false, sql.NullString{}, nil
	}
	_, err := svc.memoryRole(ctx, nextID, "")
	return err == nil, sql.NullString{}, err
}
