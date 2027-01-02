package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

var (
	errAutomationID     = &rpcStatusError{code: codes.InvalidArgument, message: "automation_id must have letters, digits, \"-\", and \"_\" only."}
	errAutomationExists = &rpcStatusError{code: codes.AlreadyExists, message: "This machine has another Automation with this ID."}
	errNoHubForCreation = &rpcStatusError{code: codes.Unavailable, message: "This machine has no connection to the Hub, so it cannot create the workspace of an Automation. Try again when it is online."}
	errCreationGoesOn   = &rpcStatusError{code: codes.Unavailable, message: "LeapMux saved this Automation, but the Hub did not answer. LeapMux finishes the creation at the next connection."}
)

// errIDTaken says that this machine has a row with the ID of a new Automation.
var errIDTaken = errors.New("the ID of the new Automation is taken")

// saveResult is what a save did.
type saveResult struct {
	// row is the Automation after the save, or nil with faults.
	row *db.Automation
	// faults has everything that is wrong with the spec. Nothing was saved then.
	faults []automationfile.Fault
}

// saveAutomation creates an Automation, or stores a new version of one. It saves nothing when the spec has a fault, and it
// returns all of them. A repeated call after a lost answer changes nothing and returns the Automation as it is.
func (svc *Service) saveAutomation(ctx context.Context, author automationAuthor, r *leapmuxv1.SaveAutomationRequest) (result saveResult, err error) {
	automationID, expected := r.GetAutomationId(), int64(r.GetExpectedRevision())
	if !tabcreation.ValidTabID(automationID) {
		return result, errAutomationID
	}
	present, presentSpec, err := svc.automationOf(ctx, automationID)
	switch {
	case errors.Is(err, errAutomationGone) && expected == 0:
		if present = nil; !svc.hubConnected() {
			return result, errNoHubForCreation
		}
	case err != nil:
		return result, err
	case present.WorkspaceState == workspaceDeleting:
		return result, errAutomationGone
	}
	spec, faults, err := svc.prepareAutomationSpec(ctx, r.GetSpec(), presentSpec, expected == 0)
	if err != nil {
		return result, err
	}
	isRepeated := present != nil && proto.Equal(spec, presentSpec)
	switch {
	case isRepeated:
	case present != nil && expected == 0:
		return result, errAutomationExists
	case present != nil && present.Revision != expected:
		return result, errAutomationChanged
	case len(faults) > 0:
		return saveResult{faults: faults}, nil
	case present == nil:
		err = svc.insertAutomation(ctx, author, automationID, spec)
	default:
		err = svc.storeAutomationSpec(ctx, author, present, presentSpec, spec, nil)
	}
	if errors.Is(err, errIDTaken) {
		if _, _, err := svc.automationOf(ctx, automationID); err == nil {
			return svc.saveAutomation(ctx, author, r) // The same call came a moment before, and it can have the same spec.
		}
		// An earlier owner of this machine has it, or an agent deleted it and the user did not see that yet.
		return result, errAutomationExists
	}
	if err != nil {
		return result, err
	}
	return svc.savedAutomation(ctx, automationID, expected == 0)
}

// savedAutomation returns an Automation after a save or a restore. With isNew, it also creates the workspace.
func (svc *Service) savedAutomation(ctx context.Context, automationID string, isNew bool) (saveResult, error) {
	row, err := svc.Queries.GetAutomation(ctx, automationID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return saveResult{}, errAutomationGone // Somebody deleted it a moment later.
	case err != nil:
		return saveResult{}, fmt.Errorf("read the Automation: %w", err)
	case isNew && row.WorkspaceState == workspaceCreating:
		created, err := svc.finishCreation(ctx, &row)
		return saveResult{row: created}, err
	}
	return saveResult{row: &row}, nil
}

// insertAutomation stores a new Automation. Its workspace does not exist yet.
func (svc *Service) insertAutomation(ctx context.Context, author automationAuthor, automationID string, spec *leapmuxv1.AutomationSpec) error {
	ownerID, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return errNoHubForCreation
	}
	encoded, err := proto.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode an Automation: %w", err)
	}
	createdBy, err := encodeAgentActor(author.actor)
	if err != nil {
		return fmt.Errorf("encode the agent behind an Automation: %w", err)
	}
	var news *leapmuxv1.AutomationNews
	if author.isAgent() {
		news = new(newsCreated)
	}
	if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		switch _, err := q.GetAutomation(ctx, automationID); {
		case err == nil:
			return errIDTaken
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("look for the ID of an Automation: %w", err)
		}
		if err := q.InsertAutomation(ctx, db.InsertAutomationParams{
			ID: automationID, OwnerUserID: ownerID, HubUrl: svc.sshHubScopeURL(), WorkspaceID: id.Generate(), WorkspaceState: workspaceCreating,
			Spec: encoded, CreatedBy: createdBy, Ancestors: author.ancestors, Agents: author.agents,
			News: news, NewsBy: createdBy,
			CreatedAt: sqltime.NewSQLiteTime(svc.Clock.Now()),
		}); err != nil {
			return fmt.Errorf("store a new Automation: %w", err)
		}
		return svc.automations.applySpec(ctx, q, automationID, nil, spec)
	}); err != nil {
		return err
	}
	svc.automations.forgetRepository(spec.GetLaunch())
	svc.automations.automationChanged(automationID)
	svc.automations.notice(leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED, automationID, "", "")
	return nil
}

// finishCreation creates the workspace of a new Automation at the Hub. When the answer of the Hub is lost, the Automation
// keeps its state, and the pass over the workspaces does the rest.
func (svc *Service) finishCreation(ctx context.Context, row *db.Automation) (*db.Automation, error) {
	again, createErr := svc.createWorkspaceOf(ctx, row)
	now, err := svc.Queries.GetAutomation(ctx, row.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && (now.WorkspaceState == workspaceDeleting || now.WorkspaceState == workspaceDeleted):
		return nil, errAutomationGone
	case err != nil:
		return nil, fmt.Errorf("read the new Automation: %w", err)
	}
	if createErr != nil {
		slog.Warn("create the workspace of an Automation did not finish", "automation_id", row.ID, "error", createErr)
		svc.TriggerAutomationWorkspaces()
		if now.WorkspaceState == workspaceCreating {
			return nil, errCreationGoesOn
		}
	} else if again {
		svc.TriggerAutomationWorkspaces()
	}
	return &now, nil
}

// storeAutomationSpec stores a new version of an Automation, when nobody changed it since the caller read present. before is
// the spec of present, and after comes from prepareAutomationSpec. The second one of two callers that save at the same moment
// gets errAutomationChanged. also belongs to the same transaction, and it can be nil.
func (svc *Service) storeAutomationSpec(ctx context.Context, author automationAuthor, present *db.Automation, before, after *leapmuxv1.AutomationSpec, also func(q *db.Queries) error) error {
	encoded, err := proto.Marshal(after)
	if err != nil {
		return fmt.Errorf("encode an Automation: %w", err)
	}
	if err := svc.changeAutomation(ctx, author, present.ID, func(q *db.Queries, row *db.Automation) error {
		stored, err := q.SetAutomationSpec(ctx, db.SetAutomationSpecParams{
			ID: row.ID, ExpectedRevision: present.Revision, Spec: encoded, Agents: withIDs(row.Agents, author.agents),
			At: sqltime.NewSQLiteTime(svc.Clock.Now()),
		})
		if err != nil {
			return fmt.Errorf("store a new version of an Automation: %w", err)
		}
		if stored == 0 {
			return errAutomationChanged
		}
		if err := svc.automations.applySpec(ctx, q, row.ID, before, after); err != nil || also == nil {
			return err
		}
		return also(q)
	}); err != nil {
		return err
	}
	svc.automations.forgetRepository(after.GetLaunch())
	svc.automations.automationChanged(present.ID)
	if before.GetName() != after.GetName() {
		svc.TriggerAutomationWorkspaces() // The name is also the title of the workspace.
	}
	return nil
}

// prepareAutomationSpec returns the spec that a save stores, with every fault of it in the order of a file. present is the
// spec of the present version, or nil for a new Automation. A caller can prepare the same request again and gets the same
// spec.
//
// It fills in what only this machine knows: the zone of a time without one, the remote branch behind a local base, the ID of
// each event, and the launch defaults.
func (svc *Service) prepareAutomationSpec(ctx context.Context, requested, present *leapmuxv1.AutomationSpec, isNew bool) (*leapmuxv1.AutomationSpec, []automationfile.Fault, error) {
	spec, err := knownFieldsOf(requested)
	if err != nil {
		return nil, nil, err
	}
	if spec.Launch == nil {
		spec.Launch = &leapmuxv1.AgentLaunch{}
	}
	launch := spec.Launch
	// A pin belongs to one tab.
	launch.CheckoutPinId = ""
	maps.DeleteFunc(launch.Options, func(_, value string) bool { return value == "" })

	faults := svc.fillInZones(spec)
	faults = append(faults, shellFaults(spec)...)
	faults = append(faults, svc.checkFolders(ctx, launch, automationfile.LaunchKey(spec))...)
	if spec.GetTerminal() == nil {
		permissionFaults, err := svc.fillInLaunchDefaults(ctx, launch, present.GetLaunch(), isNew || present.GetTerminal() != nil)
		if err != nil {
			return nil, nil, err
		}
		faults = append(faults, permissionFaults...)
	}
	automationfile.KeepEventIDs(spec, present)
	for _, event := range spec.GetEvents() {
		if event.GetEventId() == "" {
			event.EventId = id.Generate()
		}
	}
	faults = append(automationfile.Check(spec), faults...)
	automationfile.SortFaults(faults)
	return spec, faults, nil
}

// knownFieldsOf copies a spec without the fields that this version of LeapMux does not know. Nobody could check them or
// show them to the user, and a later version would use them.
func knownFieldsOf(requested *leapmuxv1.AutomationSpec) (*leapmuxv1.AutomationSpec, error) {
	encoded, err := proto.Marshal(requested)
	if err != nil {
		return nil, fmt.Errorf("encode the spec of a request: %w", err)
	}
	spec := &leapmuxv1.AutomationSpec{}
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(encoded, spec); err != nil {
		return nil, fmt.Errorf("decode the spec of a request: %w", err)
	}
	return spec, nil
}

// fillInZones gives each time without a zone the one of this machine. The Automation keeps it when the machine moves.
func (svc *Service) fillInZones(spec *leapmuxv1.AutomationSpec) (faults []automationfile.Fault) {
	for i, event := range spec.GetEvents() {
		schedule := event.GetTime()
		if schedule == nil || schedule.GetTimeZone() != "" {
			continue
		}
		zone, err := svc.automations.machineZone()
		if err != nil {
			faults = append(faults, automationfile.Fault{Field: fmt.Sprintf("events[%d].zone", i), Text: err.Error() + ". Give the time a zone, such as Asia/Seoul."})
			continue
		}
		schedule.TimeZone = zone
	}
	return faults
}

// shellFaults says which commands cannot start on this machine.
func shellFaults(spec *leapmuxv1.AutomationSpec) (faults []automationfile.Fault) {
	add := func(field, kind, shell string) {
		if text := automation.ShellFault(kind, shell); text != "" {
			faults = append(faults, automationfile.Fault{Field: field, Text: text})
		}
	}
	for i, event := range spec.GetEvents() {
		if check := event.GetCheck(); check != nil {
			add(fmt.Sprintf("events[%d].shell", i), automation.KindCheck, check.GetShell())
		}
	}
	if condition := spec.GetOnlyIf(); condition != nil {
		add("only_if_shell", automation.KindCondition, condition.GetShell())
	}
	if term := spec.GetTerminal(); term != nil {
		add("terminal.shell", automation.KindTerminal, term.GetShell())
	}
	return faults
}

// checkFolders says which folders of a launch no run could use, and replaces a local base branch with the remote one that it
// tracks. The launch of each run checks everything again, because a folder can go later.
func (svc *Service) checkFolders(ctx context.Context, launch *leapmuxv1.AgentLaunch, block string) (faults []automationfile.Fault) {
	add := func(field, format string, args ...any) {
		faults = append(faults, automationfile.Fault{Field: block + "." + field, Text: fmt.Sprintf(format, args...)})
	}
	if launch.GetScratch() {
		return nil
	}
	dir, err := svc.commandFolder(launch)
	if err != nil {
		add("working_dir", "LeapMux cannot use this folder: %s.", reasonOf(err))
		return faults
	}
	folder, err := captureLaunchDirectory(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		add("working_dir", "The folder %s does not exist.", dir)
		return faults
	case err != nil && isFile(dir):
		add("working_dir", "%s is a file, and no folder.", dir)
		return faults
	case err != nil:
		add("working_dir", "LeapMux cannot open the folder %s: %s.", dir, reasonOf(err))
		return faults
	}
	if _, err := validateAdditionalDirs(folder, launch.GetAdditionalDirs()); err != nil {
		add("additional_dirs", "LeapMux cannot use these folders: %s.", reasonOf(err))
	}
	field := ""
	switch launch.GetGitSetup().GetMode().(type) {
	case *leapmuxv1.GitSetup_CreateWorktree:
		field = "worktree"
	case *leapmuxv1.GitSetup_CreateBranch:
		field = "new_branch"
	case *leapmuxv1.GitSetup_CheckoutBranch:
		field = "checkout"
	default:
		return faults
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	if _, err := preflightGitRepository(ctx, dir); errors.Is(err, errNotGitRepo) {
		add(field, "The folder %s is in no Git repository.", dir)
		return faults
	} else if err != nil {
		add(field, "Git cannot read the folder %s: %s.", dir, reasonOf(err))
		return faults
	}
	if _, err := automationfile.UseTrackedBase(launch, func(branch string) (string, error) { return trackedRemoteBranch(ctx, dir, branch) }); err != nil {
		add("base_branch", "Git cannot read this branch: %s.", reasonOf(err))
	}
	return faults
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// trackedRemoteBranch returns the remote branch that a local one tracks, in the form of the request, or "" for a remote
// branch, for a name that is no local branch, and for a branch that tracks another local one.
func trackedRemoteBranch(ctx context.Context, dir, branch string) (string, error) {
	prefix, name := splitBranchRef(branch)
	if prefix == remoteBranchPrefix {
		return "", nil
	}
	upstream, err := configuredUpstreamRef(ctx, dir, name)
	remote, tracks := strings.CutPrefix(upstream, remoteBranchPrefix)
	switch {
	case err != nil || !tracks:
		return "", err
	case prefix != "":
		return upstream, nil
	}
	return remote, nil
}

// fillInLaunchDefaults stores the program, permissions, and (for new Automations) default model
// and effort in the launch, so a later change of the role or of the account launch defaults changes
// none of them. The first one that says something decides: the request, the role, and then the
// user's launch defaults for new Automations. The other choices of the role count at each run, as
// the role is then.
func (svc *Service) fillInLaunchDefaults(ctx context.Context, launch, present *leapmuxv1.AgentLaunch, isNew bool) (faults []automationfile.Fault, err error) {
	const unspecified = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	registry := svc.Agents.Registry()
	if launch.GetDefaultPermissions() && launch.GetPermissionPreset() != unspecified {
		return []automationfile.Fault{{Field: "agent.permissions", Text: "Another option of the agent contradicts these permissions."}}, nil
	}
	def := svc.launchDefault(ctx, channel.Caller{}, launchDefaultNewAutomation)
	getHere := svc.lazyRoleWorker(ctx)
	var fallbackProvider leapmuxv1.AgentProvider
	if isNew && launch.GetAgentProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		fallbackProvider = resolveDefaultProvider(def, getHere)
	}
	provider := launch.GetAgentProvider()
	var (
		roleSetsPermissions bool
		roleOptions         map[string]string
		roleCatalog         *cachedProviderCatalog
	)
	if roleID := launch.GetRoleId(); roleID != "" {
		role, err := svc.memoryRole(ctx, roleID, svc.roleDirectoryForLaunch(ctx, userid.UserID{}, launch))
		ignoreRolePermissions := present != nil &&
			roleID == present.GetRoleId() &&
			provider == present.GetAgentProvider() &&
			hasPermissionOption(registry, agent.ProviderOrDefault(provider), launch.GetOptions())
		var choices roleChoices
		if err == nil {
			choices, err = svc.choicesOfRole(ctx, role, launch, nil, ignoreRolePermissions, fallbackProvider, getHere)
		}
		if refusal, refused := errors.AsType[*memory.Refusal](err); refused {
			return []automationfile.Fault{{Field: "agent.role", Text: refusal.Text}}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the role of an Automation: %w", err)
		}
		provider = agent.ProviderOrDefault(cmp.Or(choices.provider, fallbackProvider))
		if launch.GetDefaultPermissions() && hasPermissionOption(registry, provider, launch.GetOptions()) {
			return []automationfile.Fault{{Field: "agent.permissions", Text: "Another option of the agent contradicts these permissions."}}, nil
		}
		roleSetsPermissions = choices.setsPermissions
		roleOptions = choices.options
		roleCatalog = choices.catalog
		permOptions := map[string]string{}
		for id, value := range choices.options {
			if registry.BelongsToPermissions(provider, id) {
				permOptions[id] = value
			}
		}
		if len(permOptions) > 0 {
			launch.Options = mergeOptions(launch.Options, permOptions)
		}
		if choices.preset != unspecified {
			launch.PermissionPreset = choices.preset
		}
	} else {
		provider = agent.ProviderOrDefault(cmp.Or(provider, fallbackProvider))
		if launch.GetDefaultPermissions() && hasPermissionOption(registry, provider, launch.GetOptions()) {
			return []automationfile.Fault{{Field: "agent.permissions", Text: "Another option of the agent contradicts these permissions."}}, nil
		}
	}
	launch.AgentProvider = provider
	if isNew {
		if opts, changed := svc.applyDefaultModelAndEffort(ctx, def, provider, launch.Options, roleOptions, launch.GetDefaultOptions(), roleCatalog); changed {
			launch.Options = opts
		}
	}
	// default_options only suppresses launch-default fill-in on creation and is never stored on Automations.
	launch.DefaultOptions = nil
	if !launch.GetDefaultPermissions() && launch.GetPermissionPreset() == unspecified &&
		!hasPermissionOption(registry, provider, launch.GetOptions()) && !roleSetsPermissions {
		if preset := svc.permissionsOfNewAutomation(def, provider, launch.GetOptions()); preset != unspecified {
			launch.PermissionPreset = preset
		} else {
			launch.DefaultPermissions = true
		}
	}
	text := ""
	switch _, err := registry.ApplyPermissionPreset(provider, launch.GetPermissionPreset(), launch.GetOptions()); {
	case errors.Is(err, agent.ErrPermissionPresetUnavailable):
		text = fmt.Sprintf("%s has no permissions with the name %s.", agentlabels.DisplayName(provider), optionids.PermissionPresetName(launch.GetPermissionPreset()))
	case err != nil:
		text = "Another option of the agent contradicts these permissions."
	default:
		return nil, nil
	}
	return []automationfile.Fault{{Field: "agent.permissions", Text: text}}, nil
}

// permissionsOfNewAutomation returns the default preset for a new Automation when the user
// selected a preset, the program offers it, and no other option contradicts it. Otherwise it
// returns UNSPECIFIED so the Automation stores default_permissions.
func (svc *Service) permissionsOfNewAutomation(def *leapmuxv1.LaunchDefault, provider leapmuxv1.AgentProvider, options map[string]string) leapmuxv1.PermissionPresetKind {
	const unspecified = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	preferred := defaultPermissionToPreset(def.GetPermission())
	if preferred == unspecified || svc.Agents.Registry().PreferredPermissionPreset(provider, preferred, options) == nil {
		return unspecified
	}
	return preferred
}
