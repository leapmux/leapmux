package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/coder/quartz"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/rolefile"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// A role gives an agent instructions and entries of the shared memory, and it can hold an ordered list
// of agents that specify the provider, model, effort, permissions, options, and machine limits at launch.

const (
	roleFlag              = "role"
	roleAgentFlag         = "role-agent"
	noWorkspaceMemoryFlag = "no-workspace-memory"
	// noRole is the value of --role for an agent without a role.
	noRole = launchspec.NoRole

	roleHelp = `The name of the role, its id, or a unique prefix of its id with at least 4 characters. Write "id:<id>" for a role whose name looks like an id.`
)

// roleChoices are the parts of a role that `role edit --unset` clears.
var roleChoices = []string{"when", "instructions", "agents", "provider", "model", "effort", permissionsFlag}

// singleAgentRoleFlags modify the sole agent of a single-agent role and cannot combine with --agents
// or apply to a role whose list already holds more than one agent.
var singleAgentRoleFlags = []string{"provider", "model", "effort", "permission-mode", permissionsFlag}

// singleAgentUnsetChoices are the --unset values that target fields of a sole agent.
var singleAgentUnsetChoices = []string{"provider", "model", "effort", permissionsFlag}

func newRoleCommand() *cobra.Command {
	choiceFlags := func(fs *pflag.FlagSet) {
		addRoleChoiceFlags(fs)
		addMemoryWorkerFlag(fs)
	}
	choiceComplete := map[string]cobra.CompletionFunc{"provider": completeProviderFlag}
	cmd := cli.Group(
		"role", "Give agents a role with its own instructions and memory",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your roles",
			Long: `List your roles, including roles from .leapmux/conf/roles.yaml in the repository of
--dir (or the working folder). A role works also while the shared memory is off: its
agents get its instructions, but not its entries. An agent can also read the roles then.

Pass --deleted to include deleted user roles from the last 30 days that you can restore
with "leapmux role restore".`,
			Examples: []cli.Example{
				{Command: "leapmux role list"},
				{Command: "leapmux role list --dir /path/to/repo"},
				{Command: "leapmux role list --deleted"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("deleted", false, "also list deleted roles from the last 30 days that you can restore")
				addWorkingDirFlag(fs, "also read roles from .leapmux/conf/roles.yaml in this directory's repository")
				addMemoryWorkerFlag(fs)
			},
			Run: runRoleList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:   "get <role>",
			Short: "Show a role with its instructions",
			Args:  map[string]string{"role": roleHelp},
			Examples: []cli.Example{
				{Command: "leapmux role get Reviewer"},
				{Command: "leapmux role get Reviewer --agents"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("agents", false, "print only the agent list in YAML")
				addWorkingDirFlag(fs, "also read roles from .leapmux/conf/roles.yaml in this directory's repository")
				addMemoryWorkerFlag(fs)
			},
			Complete: completeRoleArgument,
			Run:      runRoleGet,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create <name>",
			Aliases: []string{"new"},
			Short:   "Create a role",
			Mutates: true,
			Long: `Create a role. The provider, model, effort, permissions, and agent list are optional.
They count at the start of an agent, and only when the start does not state them.
Pass --agents to give an ordered list of agents in YAML or JSON.
When an agent runs this command, the role is created at once and appears in Needs Attention
for review and restore.`,
			Args: map[string]string{"name": "The name of the role."},
			Examples: []cli.Example{
				{Command: `leapmux role create Reviewer --when "Second opinion on a diff." --instructions "Look for race conditions first." --provider codex`},
				{Command: "leapmux role create Tester --file tester.md --permissions smart"},
				{Command: "leapmux role create Reviewer --agents reviewers.yaml"},
			},
			Flags:        choiceFlags,
			FlagComplete: choiceComplete,
			Run:          runRoleCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "edit <role>",
			Short:   "Change a role",
			Mutates: true,
			Long: `Change a role. Without a flag, the command opens your editor with the instructions.

A running agent with this role gets the new instructions with its next input. The
other parts of a role count only at the start of an agent. For a role with more than
one agent, use --agents to replace the list or --unset agents to clear it. When an agent
runs this command, the change applies at once and appears in Needs Attention for review
and restore.`,
			Args: map[string]string{"role": roleHelp},
			Examples: []cli.Example{
				{Command: "leapmux role edit Reviewer"},
				{Command: `leapmux role edit Reviewer --name "Code reviewer" --unset model`},
				{Command: "leapmux role edit Reviewer --agents reviewers.yaml"},
			},
			Flags: func(fs *pflag.FlagSet) {
				choiceFlags(fs)
				addRoleNameAndUnsetFlags(fs)
			},
			FlagComplete: choiceComplete,
			Complete:     completeRoleArgument,
			Run:          runRoleEdit,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "delete <role>",
			Aliases: []string{"rm"},
			Short:   "Delete a role with its entries",
			Mutates: true,
			Long: `Delete a role with its entries. LeapMux keeps the role and its entries for 30 days, and
"leapmux role restore" brings both back. A running agent with this role loses its memory
with its next input. When an agent runs this command, the change applies at once and
appears in Needs Attention for review and restore.`,
			Args:     map[string]string{"role": roleHelp},
			Examples: []cli.Example{{Command: "leapmux role delete Tester"}},
			Flags:    addMemoryWorkerFlag,
			Next:     []string{"leapmux role restore <role>"},
			Complete: completeRoleArgument,
			Run:      runRoleDelete,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "restore <role>",
			Short:   "Bring back a deleted role or restore an earlier version",
			Mutates: true,
			Long: `Bring back a deleted role (along with the entries deleted with it) or restore an earlier
version of a role from the last 30 days. Pass --version to pick a specific version shown
by "leapmux memory notices <notice>".`,
			Args: map[string]string{"role": roleHelp},
			Examples: []cli.Example{
				{Command: "leapmux role restore Tester"},
				{Command: "leapmux role restore Reviewer --version 2"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Uint32("version", 0, `the version number to restore, as "leapmux memory notices <notice>" prints it`)
				addMemoryWorkerFlag(fs)
			},
			Complete: completeRoleArgument,
			Run:      runRoleRestore,
		}),
	)
	// See newMemoryCommand.
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}

// roleAgentView is one agent of a role in JSON and text output.
type roleAgentView struct {
	Number         int               `json:"number"`
	Provider       string            `json:"provider,omitempty"`
	Model          string            `json:"model,omitempty"`
	Effort         string            `json:"effort,omitempty"`
	Permissions    string            `json:"permissions,omitempty"`
	PermissionMode string            `json:"permission_mode,omitempty"`
	Options        map[string]string `json:"options,omitempty"`
	Workers        []string          `json:"workers,omitempty"`
	Systems        []string          `json:"systems,omitempty"`
	CanStart       bool              `json:"can_start"`
	Reason         string            `json:"reason,omitempty"`
}

// roleAgentViews is the list of agents on a role. In JSON it is the array of agents;
// in a table it renders the comma-separated providers ("codex, claude, antigravity").
type roleAgentViews []roleAgentView

var _ cli.TextValuer = roleAgentViews(nil)

func (a roleAgentViews) TextValue() string {
	if len(a) == 0 {
		return ""
	}
	parts := make([]string, 0, len(a))
	for _, item := range a {
		parts = append(parts, cmp.Or(item.Provider, "any"))
	}
	return strings.Join(parts, ", ")
}

// roleIDText prints repository role IDs in full and shortens user role IDs in tables.
type roleIDText string

var _ cli.TextValuer = roleIDText("")

func (id roleIDText) TextValue() string {
	if memory.RepositoryRoleName(string(id)) != "" {
		return string(id)
	}
	return cli.ShortID(string(id))
}

func roleOriginOf(roleID string) string {
	if memory.RepositoryRoleName(roleID) != "" {
		return "repository"
	}
	return "user"
}

// roleRow is one role in a result.
type roleRow struct {
	ID           roleIDText     `json:"id" table:"ID"`
	Name         string         `json:"name" table:"NAME"`
	Agents       roleAgentViews `json:"agents" table:"AGENTS"`
	When         string         `json:"when,omitempty" table:"WHEN TO USE"`
	Entries      uint32         `json:"entries" table:"ENTRIES"`
	Origin       string         `json:"origin" table:"ORIGIN"`
	State        string         `json:"state,omitempty" table:"STATE,state"`
	Deleted      bool           `json:"deleted,omitempty"`
	Instructions string         `json:"instructions,omitempty"`
	ChangeID     string         `json:"change_id"`
}

func firstRoleAgent(role *leapmuxv1.MemoryRole) *leapmuxv1.RoleAgent {
	if agents := role.GetAgents(); len(agents) > 0 {
		return agents[0]
	}
	return nil
}

func ensureFirstRoleAgent(role *leapmuxv1.MemoryRole) *leapmuxv1.RoleAgent {
	if len(role.Agents) == 0 {
		role.Agents = []*leapmuxv1.RoleAgent{{}}
	}
	return role.Agents[0]
}

func roleHasProvider(role *leapmuxv1.MemoryRole) bool {
	for _, a := range role.GetAgents() {
		if a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			return true
		}
	}
	return false
}

type roleAvailability struct {
	workerName    string
	haveProviders bool
	installed     map[leapmuxv1.AgentProvider]bool
}

func (m *memoryCall) roleAvailability() roleAvailability {
	avail := roleAvailability{workerName: m.ownName()}
	providers, err := listAvailableProviders(m.s.ctx, m.machine.channel.Call)
	if err == nil {
		avail.haveProviders = true
		avail.installed = make(map[leapmuxv1.AgentProvider]bool, len(providers))
		for _, p := range providers {
			avail.installed[p.GetProvider()] = true
		}
	}
	return avail
}

func roleAgentsOf(view *leapmuxv1.MemoryRoleView, avail roleAvailability) roleAgentViews {
	agents := view.GetRole().GetAgents()
	out := make(roleAgentViews, 0, len(agents))
	allowedList := view.GetAllowedHere()
	workerName := cmp.Or(avail.workerName, "this machine")
	for i, a := range agents {
		row := roleAgentView{
			Number:  i + 1,
			Model:   a.GetModel(),
			Effort:  a.GetEffort(),
			Workers: slices.Clone(a.GetWorkers()),
			Systems: slices.Clone(a.GetSystems()),
		}
		if p := a.GetProvider(); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			row.Provider = cmp.Or(agentlabels.CLIAlias(p), p.String())
		}
		if preset := a.GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
			row.Permissions = optionids.PermissionPresetName(preset)
		} else if a.GetPermissionMode() != "" {
			row.PermissionMode = a.GetPermissionMode()
		}
		if len(a.GetOptions()) > 0 {
			row.Options = maps.Clone(a.GetOptions())
		}
		allowed := len(allowedList) <= i || allowedList[i]
		providerMissing := avail.haveProviders && a.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !avail.installed[a.GetProvider()]
		switch {
		case !allowed:
			row.CanStart = false
			row.Reason = fmt.Sprintf("not allowed on %s", workerName)
		case providerMissing:
			row.CanStart = false
			row.Reason = fmt.Sprintf("%s is not installed on %s", agentlabels.DisplayName(a.GetProvider()), workerName)
		default:
			row.CanStart = true
		}
		out = append(out, row)
	}
	return out
}

func roleRowOf(view *leapmuxv1.MemoryRoleView, avail roleAvailability) roleRow {
	role := view.GetRole()
	state := ""
	if view.GetDeleted() {
		state = "deleted"
	}
	return roleRow{
		ID:           roleIDText(view.GetRoleId()),
		Name:         role.GetName(),
		Agents:       roleAgentsOf(view, avail),
		When:         role.GetWhenToUse(),
		Entries:      view.GetEntries(),
		Origin:       roleOriginOf(view.GetRoleId()),
		State:        state,
		Deleted:      view.GetDeleted(),
		Instructions: role.GetInstructions(),
		ChangeID:     view.GetChangeId(),
	}
}

type roleList struct {
	Roles     []roleRow `json:"roles"`
	FileFault string    `json:"file_fault,omitempty"`
}

func (l roleList) DefaultHiddenColumns() []string {
	if !slices.ContainsFunc(l.Roles, func(r roleRow) bool { return r.Deleted }) {
		return []string{"state"}
	}
	return nil
}

func (l roleList) QuietLines() []string {
	lines := make([]string, len(l.Roles))
	for i, r := range l.Roles {
		lines[i] = string(r.ID)
	}
	return lines
}

func readRoleDirFlag(inv *cli.Invocation) (string, bool, error) {
	if inv.Command.Flag("dir") == nil || !inv.Changed("dir") {
		return "", false, nil
	}
	dir := stringFlag(inv, "dir")
	if strings.TrimSpace(dir) == "" {
		return "", false, cli.Usagef("--dir is empty")
	}
	return dir, true, nil
}

func runRoleList(inv *cli.Invocation) (any, error) {
	explicitDir, hasDir, err := readRoleDirFlag(inv)
	if err != nil {
		return nil, err
	}
	includeDeleted := boolFlag(inv, "deleted")
	result := roleList{Roles: []roleRow{}}
	err = withMemory(inv, func(m *memoryCall) error {
		dir := explicitDir
		if !hasDir {
			dir = m.defaultRoleDir()
		}
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{
			Directory:      dir,
			IncludeDeleted: includeDeleted,
		}, resp)
		m.noteOldCopy()
		if err != nil {
			return err
		}
		if fault := resp.GetFile().GetFault(); fault != "" {
			result.FileFault = fault
			_ = inv.Printer.Notice("%s: %s", resp.GetFile().GetPath(), fault)
		}
		avail := m.roleAvailability()
		for _, role := range resp.GetRoles() {
			result.Roles = append(result.Roles, roleRowOf(role, avail))
		}
		return nil
	})
	return result, err
}

// roleDetail is the result of a command about one role.
type roleDetail struct {
	roleRow
	RunningAgents uint32 `json:"running_agents,omitempty"`
}

func formatRoleAgentLineWith(a roleAgentView, clean func(string) string) string {
	name := cmp.Or(a.Provider, "any")
	var details []string
	if a.Model != "" {
		details = append(details, a.Model)
	}
	if a.Effort != "" {
		details = append(details, "effort "+a.Effort)
	}
	if perms := cmp.Or(a.Permissions, a.PermissionMode); perms != "" {
		details = append(details, "permissions "+perms)
	}
	if len(a.Options) > 0 {
		optParts := make([]string, 0, len(a.Options))
		for _, k := range slices.Sorted(maps.Keys(a.Options)) {
			optParts = append(optParts, k+"="+a.Options[k])
		}
		details = append(details, "options "+strings.Join(optParts, ", "))
	}
	if len(a.Workers) > 0 {
		details = append(details, "workers "+strings.Join(a.Workers, ", "))
	}
	if len(a.Systems) > 0 {
		details = append(details, "systems "+strings.Join(a.Systems, ", "))
	}
	line := fmt.Sprintf("  %d. %s", a.Number, clean(name))
	if len(details) > 0 {
		line += " (" + clean(strings.Join(details, ", ")) + ")"
	}
	if !a.CanStart && a.Reason != "" {
		line += " — cannot start: " + clean(a.Reason)
	}
	return line
}

func (r roleDetail) RenderText(w io.Writer) error {
	var b strings.Builder
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, termsanitize.SingleLine(value))
		}
	}
	fmt.Fprintln(&b, termsanitize.SingleLine(r.Name))
	line("id", string(r.ID))
	line("origin", r.Origin)
	line("when", r.When)
	line("entries", fmt.Sprint(r.Entries))
	line("running agents", fmt.Sprint(r.RunningAgents))
	if len(r.Agents) > 0 {
		fmt.Fprintln(&b, "agents:")
		for _, a := range r.Agents {
			fmt.Fprintln(&b, formatRoleAgentLineWith(a, termsanitize.SingleLine))
		}
	}
	if r.Instructions != "" {
		fmt.Fprintf(&b, "\n%s\n", termsanitize.Text(r.Instructions))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// roleAgentsOutput is the result of `role get <role> --agents`.
type roleAgentsOutput struct {
	Agents []roleAgentView `json:"agents"`
	yaml   string
}

func (r roleAgentsOutput) RenderText(w io.Writer) error {
	_, err := io.WriteString(w, r.yaml)
	return err
}

// roleDetail counts the running agents with the role on every online machine.
func (m *memoryCall) roleDetail(view *leapmuxv1.MemoryRoleView, avail roleAvailability) roleDetail {
	if memory.RepositoryRoleName(view.GetRoleId()) != "" {
		return roleDetail{roleRow: roleRowOf(view, avail)}
	}
	return roleDetail{roleRow: roleRowOf(view, avail), RunningAgents: view.GetRunningAgents() + m.sumOfOtherMachines(func(ctx context.Context, channel *persistentWorkerChannel) (uint32, error) {
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		err := channel.Call(ctx, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
		for _, role := range resp.GetRoles() {
			if role.GetRoleId() == view.GetRoleId() {
				return role.GetRunningAgents(), nil
			}
		}
		return 0, err
	})}
}

func (m *memoryCall) role(handle string) (*leapmuxv1.MemoryRoleView, error) {
	return m.roleInDir(m.defaultRoleDir(), handle)
}

func (m *memoryCall) roleInDir(dir, handle string) (*leapmuxv1.MemoryRoleView, error) {
	roles, file, err := m.rolesInDir(dir)
	if err != nil {
		return nil, err
	}
	return findMemoryRole(roles, file, handle)
}

func runRoleGet(inv *cli.Invocation) (any, error) {
	explicitDir, hasDir, err := readRoleDirFlag(inv)
	if err != nil {
		return nil, err
	}
	onlyAgents := boolFlag(inv, "agents")
	var (
		detail roleDetail
		raw    []byte
	)
	err = withMemory(inv, func(m *memoryCall) error {
		dir := explicitDir
		if !hasDir {
			dir = m.defaultRoleDir()
		}
		view, err := m.roleInDir(dir, inv.Arg("role"))
		if err != nil {
			return err
		}
		avail := m.roleAvailability()
		if onlyAgents {
			raw, err = rolefile.WriteAgents(view.GetRole().GetAgents())
			if err != nil {
				return err
			}
			detail = roleDetail{roleRow: roleRowOf(view, avail)}
			return nil
		}
		detail = m.roleDetail(view, avail)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if onlyAgents {
		return roleAgentsOutput{Agents: detail.Agents, yaml: string(raw)}, nil
	}
	return detail, nil
}

func hasSingleAgentRoleFlag(inv *cli.Invocation) bool {
	return slices.ContainsFunc(singleAgentRoleFlags, inv.Changed)
}

// rolePatch holds pre-parsed role edit flags for `role edit`.
type rolePatch struct {
	name           string
	stated         *leapmuxv1.MemoryRole
	unset          []string
	hasSingleUnset bool
	changed        bool
}

// readRolePatch parses role edit flags before connecting (reading stdin/files once).
func readRolePatch(inv *cli.Invocation) (rolePatch, error) {
	p := rolePatch{
		name:   strings.TrimSpace(stringFlag(inv, "name")),
		stated: &leapmuxv1.MemoryRole{},
		unset:  inv.StringArray("unset"),
	}
	if inv.Changed("name") && p.name == "" {
		return rolePatch{}, cli.Usagef("--name is empty")
	}
	var err error
	if p.changed, err = readRoleChoices(inv, p.stated); err != nil {
		return rolePatch{}, err
	}
	if p.hasSingleUnset, err = validateRoleUnsetFlags(inv, p.unset); err != nil {
		return rolePatch{}, err
	}
	if p.name != "" || len(p.unset) > 0 {
		p.changed = true
	}
	return p, nil
}

// apply mutates a cloned role in place and returns its cleaned form.
func (p rolePatch) apply(inv *cli.Invocation, base *leapmuxv1.MemoryRole, multiAgentHint string) (*leapmuxv1.MemoryRole, error) {
	role := proto.CloneOf(base)
	if role == nil {
		role = &leapmuxv1.MemoryRole{}
	}
	if len(role.GetAgents()) > 1 && (hasSingleAgentRoleFlag(inv) || p.hasSingleUnset) {
		e := cli.Usagef("this role has %d agents; single-agent flags work only on a role with at most one agent", len(role.GetAgents()))
		if multiAgentHint != "" {
			e = e.WithHint("%s", multiAgentHint)
		}
		return nil, e
	}
	if p.name != "" {
		role.Name = p.name
	}
	copyRoleChoices(inv, role, p.stated)
	applyRoleUnsets(role, p.unset)
	return memory.CleanRole(role), nil
}

// readRoleChoices puts the flags into a role. changed is false when no flag states a part of the role.
func readRoleChoices(inv *cli.Invocation, role *leapmuxv1.MemoryRole) (changed bool, err error) {
	for _, name := range []string{"when", "instructions", "file", "agents", "provider", "model", "effort", "permission-mode"} {
		if inv.Changed(name) && strings.TrimSpace(stringFlag(inv, name)) == "" {
			return false, cli.Usagef("--%s is empty", name)
		}
	}
	if inv.Changed("instructions") && inv.Changed("file") {
		return false, cli.Usagef("give the instructions with --instructions or with --file, not with both")
	}
	if inv.Changed("permission-mode") && inv.Changed(permissionsFlag) {
		return false, cli.Usagef("give --permission-mode or --%s, not both", permissionsFlag)
	}
	if inv.Changed("agents") && hasSingleAgentRoleFlag(inv) {
		return false, cli.Usagef("cannot combine --agents with --provider, --model, --effort, --permissions, or --permission-mode")
	}
	if inv.Changed("file") && inv.Changed("agents") && stringFlag(inv, "file") == "-" && stringFlag(inv, "agents") == "-" {
		return false, cli.Usagef("cannot read both --file and --agents from stdin")
	}
	if inv.Changed("when") {
		role.WhenToUse, changed = strings.TrimSpace(stringFlag(inv, "when")), true
	}
	if inv.Changed("instructions") {
		role.Instructions, changed = stringFlag(inv, "instructions"), true
	}
	if inv.Changed("provider") {
		p, err := parseProviderFlag(stringFlag(inv, "provider"))
		if err != nil {
			return false, err
		}
		ensureFirstRoleAgent(role).Provider, changed = p, true
	}
	if inv.Changed("model") {
		ensureFirstRoleAgent(role).Model, changed = strings.TrimSpace(stringFlag(inv, "model")), true
	}
	if inv.Changed("effort") {
		ensureFirstRoleAgent(role).Effort, changed = strings.TrimSpace(stringFlag(inv, "effort")), true
	}
	if inv.Changed("permission-mode") {
		ensureFirstRoleAgent(role).Permissions, changed = &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: strings.TrimSpace(stringFlag(inv, "permission-mode"))}, true
	}
	if inv.Changed(permissionsFlag) {
		kind, err := permissionPresetFlag(inv)
		if err != nil {
			return false, err
		}
		ensureFirstRoleAgent(role).Permissions, changed = &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: kind}, true
	}
	if inv.Changed("file") {
		data, err := readFileOrStdin(inv.Stdin, stringFlag(inv, "file"), "--file")
		if err != nil {
			return false, err
		}
		if role.Instructions, err = nonEmptyText(string(data)); err != nil {
			return false, err
		}
		changed = true
	}
	if inv.Changed("agents") {
		data, err := readFileOrStdin(inv.Stdin, stringFlag(inv, "agents"), "--agents")
		if err != nil {
			return false, err
		}
		agents, err := rolefile.ReadAgents(data)
		if errors.Is(err, yamlfile.ErrEmpty) {
			return false, cli.Usagef("--agents is empty")
		}
		if err != nil {
			return false, specError(err)
		}
		role.Agents = agents
		changed = true
	}
	return changed, nil
}

// copyRoleChoices puts what the flags stated into a role. The flags were read before the connection,
// because one of them can read stdin.
func copyRoleChoices(inv *cli.Invocation, role, stated *leapmuxv1.MemoryRole) {
	if inv.Changed("when") {
		role.WhenToUse = stated.GetWhenToUse()
	}
	if inv.Changed("instructions") || inv.Changed("file") {
		role.Instructions = stated.GetInstructions()
	}
	if inv.Changed("agents") {
		role.Agents = stated.GetAgents()
		return
	}
	first := firstRoleAgent(stated)
	if inv.Changed("provider") {
		ensureFirstRoleAgent(role).Provider = first.GetProvider()
	}
	if inv.Changed("model") {
		ensureFirstRoleAgent(role).Model = first.GetModel()
	}
	if inv.Changed("effort") {
		ensureFirstRoleAgent(role).Effort = first.GetEffort()
	}
	if first.GetPermissions() != nil {
		ensureFirstRoleAgent(role).Permissions = first.GetPermissions()
	}
}

func addRoleChoiceFlags(fs *pflag.FlagSet) {
	fs.String("when", "", "when an agent should choose this role")
	fs.String("instructions", "", "what an agent with this role must do")
	fs.String("file", "", `read the instructions from this file, or from stdin with "-"`)
	fs.String("agents", "", `read the agent list from this YAML or JSON file, or from stdin with "-"`)
	fs.String("provider", "", `the agent provider. Run "leapmux agent providers" to list providers`)
	fs.String("model", "", "the model")
	fs.String("effort", "", "the reasoning effort")
	fs.String("permission-mode", "", "the permission mode; it needs a provider")
	addPermissionsFlag(fs)
	for _, name := range append([]string{"agents"}, singleAgentRoleFlags...) {
		cli.SetFlagGroup(fs, name, "Agent")
	}
}

func addRoleNameAndUnsetFlags(fs *pflag.FlagSet) {
	fs.String("name", "", "the new name")
	fs.StringArray("unset", nil, "clear this part of the role; repeat it for several")
	cli.SetEnum(fs, "unset", roleChoices...)
}

func validateRoleUnsetFlags(inv *cli.Invocation, unset []string) (hasSingleUnset bool, err error) {
	for _, choice := range unset {
		if !slices.Contains(roleChoices, choice) {
			return false, cli.Usagef("--unset must be one of %s; got %q", strings.Join(roleChoices, ", "), choice)
		}
		if slices.Contains(singleAgentUnsetChoices, choice) {
			hasSingleUnset = true
		}
		flags := []string{choice}
		switch choice {
		case "instructions":
			flags = append(flags, "file")
		case permissionsFlag:
			flags = append(flags, "permission-mode", "agents")
		case "provider", "model", "effort":
			flags = append(flags, "agents")
		case "agents":
			flags = append(flags, singleAgentRoleFlags...)
		}
		for _, flag := range flags {
			if inv.Changed(flag) {
				return false, cli.Usagef("--%s and --unset %s contradict each other", flag, choice)
			}
		}
	}
	return hasSingleUnset, nil
}

func applyRoleUnsets(role *leapmuxv1.MemoryRole, unset []string) {
	for _, choice := range unset {
		switch choice {
		case "when":
			role.WhenToUse = ""
		case "instructions":
			role.Instructions = ""
		case "agents":
			role.Agents = nil
		case "provider":
			if first := firstRoleAgent(role); first != nil {
				first.Provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
			}
		case "model":
			if first := firstRoleAgent(role); first != nil {
				first.Model = ""
			}
		case "effort":
			if first := firstRoleAgent(role); first != nil {
				first.Effort = ""
			}
		case permissionsFlag:
			if first := firstRoleAgent(role); first != nil {
				first.Permissions = nil
			}
		}
	}
}

// saveRole saves a role. expected is the change that the command read, or "" for a new role.
func (m *memoryCall) saveRole(roleID, expected string, role *leapmuxv1.MemoryRole) (any, error) {
	resp := &leapmuxv1.SaveMemoryRoleResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: roleID, ExpectedChangeId: expected, Role: role, ChangeId: newChangeID(),
	}, resp); err != nil {
		return nil, err
	}
	return m.roleDetail(resp.GetRole(), m.roleAvailability()), nil
}

func runRoleCreate(inv *cli.Invocation) (any, error) {
	role := &leapmuxv1.MemoryRole{Name: strings.TrimSpace(inv.Arg("name"))}
	if role.Name == "" {
		return nil, cli.Usagef("the name is empty")
	}
	if _, err := readRoleChoices(inv, role); err != nil {
		return nil, err
	}
	var result any
	err := withMemory(inv, func(m *memoryCall) (err error) {
		result, err = m.saveRole(newChangeID(), "", role)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func runRoleEdit(inv *cli.Invocation) (any, error) {
	if raw := strings.TrimSpace(inv.Arg("role")); strings.HasPrefix(raw, "id:") {
		if id, err := normalizeIDHandle(raw, "role"); err == nil && memory.RepositoryRoleName(id) != "" {
			return nil, cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
	}
	patch, err := readRolePatch(inv)
	if err != nil {
		return nil, err
	}
	var editor *cli.Editor
	if !patch.changed {
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("nothing to change").WithHint("give --when, --instructions, --file, --name, --agents, --provider, --model, --effort, --permissions, --permission-mode, or --unset")
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result any
	err = withMemory(inv, func(m *memoryCall) error {
		view, err := m.role(inv.Arg("role"))
		if err != nil {
			return err
		}
		if memory.RepositoryRoleName(view.GetRoleId()) != "" {
			return cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
		base := proto.CloneOf(view.GetRole())
		if editor != nil {
			text, err := m.editText(editor, "leapmux-role.md", strings.TrimRight(base.GetInstructions(), "\n")+"\n")
			if err != nil {
				return err
			}
			if strings.TrimSpace(text) == strings.TrimSpace(base.GetInstructions()) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = m.roleDetail(view, m.roleAvailability())
				return nil
			}
			base.Instructions = strings.TrimSpace(text)
		}
		hint := fmt.Sprintf(`export the list with "leapmux role get %s --agents", edit it, and pass --agents`, inv.Arg("role"))
		role, err := patch.apply(inv, base, hint)
		if err != nil {
			return err
		}
		if result, err = m.saveRole(view.GetRoleId(), view.GetChangeId(), role); err != nil && editor != nil {
			showUnsavedText(inv, role.GetInstructions())
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// roleDeletion is the result of `role delete`.
type roleDeletion struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	DeletedEntries uint32 `json:"deleted_entries"`
	RunningAgents  uint32 `json:"running_agents"`
}

func (d roleDeletion) RenderText(w io.Writer) error {
	text := fmt.Sprintf("Deleted the role %s.", d.Name)
	switch d.DeletedEntries {
	case 0:
	case 1:
		text += " LeapMux keeps its entry for 30 days."
	default:
		text += fmt.Sprintf(" LeapMux keeps its %d entries for 30 days.", d.DeletedEntries)
	}
	if agents := countedAgents(d.RunningAgents, "1 running agent has this role, and it loses its memory with its next input.",
		"%d running agents have this role, and they lose its memory with their next input."); agents != "" {
		text += "\n" + agents
	}
	_, err := fmt.Fprintln(w, termsanitize.Text(text))
	return err
}

func runRoleDelete(inv *cli.Invocation) (any, error) {
	if raw := strings.TrimSpace(inv.Arg("role")); strings.HasPrefix(raw, "id:") {
		if id, err := normalizeIDHandle(raw, "role"); err == nil && memory.RepositoryRoleName(id) != "" {
			return nil, cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
	}
	var result roleDeletion
	err := withMemory(inv, func(m *memoryCall) error {
		view, err := m.role(inv.Arg("role"))
		if err != nil {
			return err
		}
		if memory.RepositoryRoleName(view.GetRoleId()) != "" {
			return cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
		// Count running agents across other online machines before committing the deletion so
		// fast replication cannot remove the role from another machine's ListMemoryRoles first.
		var runningAgents uint32
		if !isAgentTab() && !m.machine.store.GetCallerIsAgent() {
			runningAgents = m.roleDetail(view, roleAvailability{}).RunningAgents
		}
		resp := &leapmuxv1.DeleteMemoryRoleResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: view.GetRoleId(), ExpectedChangeId: view.GetChangeId(), ChangeId: newChangeID(),
		}, resp); err != nil {
			return err
		}
		result = roleDeletion{
			ID:             view.GetRoleId(),
			Name:           view.GetRole().GetName(),
			DeletedEntries: resp.GetDeletedEntries(),
			RunningAgents:  runningAgents,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// roleRestored is the result of `role restore`.
type roleRestored struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	RestoredEntries uint32 `json:"restored_entries,omitempty"`
	SkippedEntries  uint32 `json:"skipped_entries,omitempty"`
	Deleted         bool   `json:"deleted,omitempty"`
	ChangeID        string `json:"change_id,omitempty"`
}

func (r roleRestored) QuietLines() []string { return []string{r.ID} }

func (r roleRestored) RenderText(w io.Writer) error {
	name := termsanitize.SingleLine(r.Name)
	var line string
	switch {
	case r.Deleted:
		line = fmt.Sprintf("Restored role “%s” to deleted.", name)
	case r.RestoredEntries > 0:
		line = fmt.Sprintf("Restored role “%s” and %s.", name, pluralize(int(r.RestoredEntries), "entry", "entries"))
	default:
		line = fmt.Sprintf("Restored role “%s”.", name)
	}
	line += skippedEntriesSentence(r.SkippedEntries)
	_, err := fmt.Fprintln(w, line)
	return err
}

func runRoleRestore(inv *cli.Invocation) (any, error) {
	if raw := strings.TrimSpace(inv.Arg("role")); strings.HasPrefix(raw, "id:") {
		if id, err := normalizeIDHandle(raw, "role"); err == nil && memory.RepositoryRoleName(id) != "" {
			return nil, cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
	}
	version, err := inv.Command.Flags().GetUint32("version")
	if err != nil {
		return nil, err
	}
	if inv.Changed("version") && version == 0 {
		return nil, cli.Usagef("--version must be 1 or more")
	}
	var result roleRestored
	err = withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{IncludeDeleted: true}, resp); err != nil {
			return err
		}
		view, err := findMemoryRole(resp.GetRoles(), resp.GetFile(), inv.Arg("role"))
		if err != nil {
			return err
		}
		if memory.RepositoryRoleName(view.GetRoleId()) != "" {
			return cli.Newf(cli.CodeInvalidArgument, "%s", memory.ErrRepositoryRoleReadOnly.Text)
		}
		restored := &leapmuxv1.RestoreMemoryRoleResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, &leapmuxv1.RestoreMemoryRoleRequest{
			RoleId:           view.GetRoleId(),
			ExpectedChangeId: view.GetChangeId(),
			Version:          version,
			ChangeId:         newChangeID(),
		}, restored); err != nil {
			return err
		}
		roleName := restored.GetRole().GetRole().GetName()
		if roleName == "" {
			roleName = view.GetRole().GetName()
		}
		result = roleRestored{
			ID:              view.GetRoleId(),
			Name:            roleName,
			RestoredEntries: restored.GetRestoredEntries(),
			SkippedEntries:  restored.GetSkippedEntries(),
			Deleted:         restored.GetRole().GetDeleted(),
			ChangeID:        restored.GetRole().GetChangeId(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// The role of an agent
// ---------------------------------------------------------------------------

func addRoleFlags(fs *pflag.FlagSet) {
	fs.String(roleFlag, "", `the role of the agent: its name, its id, or a unique prefix of its id. "none" means no role, also for a fork of an agent with one. The role fills each choice that no flag states. Run "leapmux role list" to list the roles`)
	fs.Bool(noWorkspaceMemoryFlag, false, "start without the instructions and the entries of the workspace. A fork does what its source does, unless you state the flag, also with =false")
	for _, name := range []string{roleFlag, noWorkspaceMemoryFlag} {
		cli.SetFlagGroup(fs, name, "Agent")
	}
}

// readRoleFlag returns --role, or "" without the flag.
func readRoleFlag(inv *cli.Invocation) (string, error) {
	role := strings.TrimSpace(stringFlag(inv, roleFlag))
	if inv.Changed(roleFlag) && role == "" {
		return "", cli.Usagef("--%s is empty", roleFlag)
	}
	return role, nil
}

// roleDirForLaunch returns the directory whose repository supplies roles for a launch.
func roleDirForLaunch(dir string, launch *leapmuxv1.AgentLaunch) string {
	if launch.GetScratch() {
		return ""
	}
	if strings.TrimSpace(dir) != "" {
		return dir
	}
	if strings.TrimSpace(launch.GetWorkingDir()) != "" {
		return launch.GetWorkingDir()
	}
	return strings.TrimSpace(launch.GetGitSetup().GetUseWorktree().GetPath())
}

// roleOnWorker finds a role on the Worker that uses it, including repository roles in directory.
// Another machine can have created a user role. Also returns the refreshed GetAccountStoreResponse
// so callers can reuse launch defaults without a second RPC.
func (s *session) roleOnWorker(call workerCaller, directory, handle string) (*leapmuxv1.MemoryRoleView, *leapmuxv1.GetAccountStoreResponse, error) {
	roles, file, store, err := s.rolesOnWorker(call, directory)
	if err != nil {
		return nil, nil, err
	}
	rv, err := findMemoryRole(roles, file, handle)
	return rv, store, err
}

// rolesOnWorker returns the roles of a Worker (including repository roles in directory), after it
// asked for the ones of the other machines.
func (s *session) rolesOnWorker(call workerCaller, directory string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile, *leapmuxv1.GetAccountStoreResponse, error) {
	_, inTab := s.c.(*control.WorkerIPCClient)
	store := &leapmuxv1.GetAccountStoreResponse{}
	if err := call(leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: !inTab}, store); err != nil {
		return nil, nil, nil, err
	}
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	err := call(leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{Directory: directory}, resp)
	return resp.GetRoles(), resp.GetFile(), store, err
}

// roleOnlyWorker looks up handle on the memory machine to see whether the role restricts every agent to a single
// Worker name. A missing role or unreachable memory machine returns "", "" so the normal launch path handles it.
func (s *session) roleOnlyWorker(handle string) (roleName, onlyWorker string) {
	machine, err := s.findMemoryMachine(quartz.NewReal())
	if err != nil {
		return "", ""
	}
	defer machine.close()
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	if err := machine.channel.Call(s.ctx, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp); err != nil {
		return "", ""
	}
	view, err := findMemoryRole(resp.GetRoles(), resp.GetFile(), handle)
	if err != nil {
		return "", ""
	}
	return view.GetRole().GetName(), view.GetOnlyWorker()
}

// roleOfFork returns the role and optional role_agent that the request of a fork states. The Worker gives the role
// of the source to a copy of its conversation. A copy of its settings (--fresh) without --role states the role with
// an empty role_agent so the source's settings stay intact.
func (s *session) roleOfFork(w workerCall, dir string, source *leapmuxv1.AgentInfo, options map[string]string, flags *agentLaunchFlags, fresh bool) (*string, *leapmuxv1.RoleAgent, error) {
	call := func(method string, in, out proto.Message) error { return w.Call(s.ctx, method, in, out) }
	roleDir := roleDirForLaunch(dir, flags.launch)
	switch {
	case flags.spec.Role.Set:
		launch, err := flags.spec.Build(launchFlagName, func(handle string) (string, error) {
			role, _, err := s.roleOnWorker(call, roleDir, handle)
			if err != nil {
				return "", err
			}
			withoutChoicesOfRole(role, source, options, flags)
			return role.GetRoleId(), nil
		})
		if err != nil {
			return nil, nil, specError(err)
		}
		return launch.RoleId, nil, nil
	case fresh && source.GetRoleId() != "":
		role, _, err := s.roleOnWorker(call, roleDir, "id:"+source.GetRoleId())
		if err != nil && cli.FromError(err).Code == cli.CodeNotFound {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
		return new(role.GetRoleId()), &leapmuxv1.RoleAgent{}, nil
	default:
		return nil, nil, nil
	}
}

func isPermissionOptionID(presets []*leapmuxv1.PermissionPreset, optionID string) bool {
	if optionID == optionids.PermissionMode {
		return true
	}
	for _, preset := range presets {
		if _, ok := preset.GetOptions()[optionID]; ok {
			return true
		}
	}
	return false
}

// withoutChoicesOfRole removes from the options of a source agent what a role states for a fork. The
// Worker then fills these options from the role. A flag stays, because it wins over the role.
func withoutChoicesOfRole(view *leapmuxv1.MemoryRoleView, source *leapmuxv1.AgentInfo, options map[string]string, flags *agentLaunchFlags) {
	remove := func(id string) {
		if _, stated := flags.launch.GetOptions()[id]; !stated {
			delete(options, id)
		}
	}
	allowedList := view.GetAllowedHere()
	var picked *leapmuxv1.RoleAgent
	for i, a := range view.GetRole().GetAgents() {
		if len(allowedList) > i && !allowedList[i] {
			continue
		}
		if a.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || a.GetProvider() == source.GetAgentProvider() {
			picked = a
			break
		}
	}
	if picked == nil {
		return
	}
	if picked.GetModel() != "" {
		remove(optionids.Model)
	}
	if picked.GetEffort() != "" {
		remove(optionids.Effort)
	}
	givesPermissions := picked.GetPermissionPreset() != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED || picked.GetPermissionMode() != ""
	for id, value := range picked.GetOptions() {
		if value == "" {
			continue
		}
		remove(id)
		if isPermissionOptionID(source.GetPermissionPresets(), id) {
			givesPermissions = true
		}
	}
	if givesPermissions {
		remove(optionids.PermissionMode)
		for _, preset := range source.GetPermissionPresets() {
			for id := range preset.GetOptions() {
				remove(id)
			}
		}
	}
}

// openedTabRole holds the resolved role summary reported in JSON and rendered on stderr after `agent open --role`.
type openedTabRole struct {
	Name        string   `json:"name"`
	Origin      string   `json:"origin,omitempty"`
	Provider    string   `json:"provider,omitempty"`
	Model       string   `json:"model,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Permissions string   `json:"permissions,omitempty"`
	Options     []string `json:"options,omitempty"`
	Worker      string   `json:"worker,omitempty"`
}

func buildOpenedTabRole(ctx context.Context, c control.Peer, workerID string, roleView *leapmuxv1.MemoryRoleView, result *openAgentResult) *openedTabRole {
	agent := result.Agent
	workerName := fetchWorkerNames(ctx, c, []string{workerID})[workerID]
	if workerName == "" {
		workerName = cli.ShortID(workerID)
	}
	info := &openedTabRole{
		Name:   roleView.GetRole().GetName(),
		Origin: roleOriginOf(roleView.GetRoleId()),
		Worker: workerName,
	}
	if p := agent.GetAgentProvider(); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		info.Provider = cmp.Or(agentlabels.CLIAlias(p), p.String())
	}
	var permMode string
	appliedPresetOpts := presetOptions(agent.GetPermissionPresets(), result.PermissionPreset)
	var extraOpts []string
	for _, g := range agent.GetOptionGroups() {
		if g == nil || g.GetId() == "" {
			continue
		}
		val := cmp.Or(g.GetCurrentValue(), g.GetObservedValue())
		switch g.GetId() {
		case optionids.Model:
			info.Model = val
		case optionids.Effort:
			info.Effort = val
		case optionids.PermissionMode:
			permMode = val
		default:
			cur := g.GetCurrentValue()
			if cur == "" || (g.GetDefaultValue() != "" && cur == g.GetDefaultValue()) {
				continue
			}
			if presetVal, ok := appliedPresetOpts[g.GetId()]; ok && presetVal == cur {
				continue
			}
			if isPermissionOptionID(agent.GetPermissionPresets(), g.GetId()) {
				extraOpts = append(extraOpts, g.GetId()+"="+cur)
			} else {
				extraOpts = append(extraOpts, g.GetId())
			}
		}
	}
	if result.PermissionPreset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		info.Permissions = optionids.PermissionPresetName(result.PermissionPreset)
	} else if permMode != "" {
		info.Permissions = permMode
	}
	if len(extraOpts) > 0 {
		slices.Sort(extraOpts)
		info.Options = extraOpts
	}
	return info
}

func formatStartedRoleNote(info *openedTabRole, provider leapmuxv1.AgentProvider) string {
	providerName := cmp.Or(agentlabels.DisplayName(provider), info.Provider)
	header := fmt.Sprintf("Started %q as %s on %s", termsanitize.SingleLine(info.Name), termsanitize.SingleLine(providerName), termsanitize.SingleLine(info.Worker))
	var details []string
	if info.Model != "" {
		details = append(details, termsanitize.SingleLine(info.Model))
	}
	if info.Effort != "" {
		details = append(details, "effort "+termsanitize.SingleLine(info.Effort))
	}
	if info.Permissions != "" {
		details = append(details, "permissions "+termsanitize.SingleLine(info.Permissions))
	}
	if len(info.Options) > 0 {
		details = append(details, "options "+termsanitize.SingleLine(strings.Join(info.Options, ", ")))
	}
	if len(details) == 0 {
		return header
	}
	return header + ": " + strings.Join(details, ", ")
}

// nameRoles puts the name of its role into each agent. Repository roles carry their name in
// their ID, so they work even when the file is gone. User roles come from one Worker.
func (s *session) nameRoles(rows []agentRow) {
	workerID := ""
	for i := range rows {
		if rows[i].RoleID == "" {
			continue
		}
		if name := memory.RepositoryRoleName(rows[i].RoleID); name != "" {
			rows[i].Role = name
			continue
		}
		if workerID == "" {
			workerID = rows[i].WorkerID
		}
	}
	if workerID == "" {
		return
	}
	names := s.roleNames(workerID)
	for i := range rows {
		if rows[i].Role == "" && rows[i].RoleID != "" {
			rows[i].Role = names[rows[i].RoleID]
		}
	}
}

// roleNames returns the names of the roles by their ID. It returns nil when the Worker does not answer.
func (s *session) roleNames(workerID string) map[string]string {
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp); err != nil {
		return nil
	}
	names := map[string]string{}
	for _, role := range resp.GetRoles() {
		names[role.GetRoleId()] = role.GetRole().GetName()
	}
	return names
}

func completeRoleArgument(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "role" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeRoleFlag(cmd, nil, word)
}

func completionRoleDir(cmd *cobra.Command, c control.Peer, workerID string) string {
	if cmd != nil {
		if flag := cmd.Flags().Lookup("scratch"); flag != nil && flag.Changed && flag.Value.String() == "true" {
			return ""
		}
		if flag := cmd.Flags().Lookup("dir"); flag != nil && flag.Changed {
			if dir := strings.TrimSpace(flag.Value.String()); dir != "" {
				return dir
			}
		}
		if flag := cmd.Flags().Lookup("use-worktree"); flag != nil && flag.Changed {
			raw := strings.TrimSpace(flag.Value.String())
			if path, ok := strings.CutPrefix(raw, "path:"); ok {
				return strings.TrimSpace(path)
			}
			if !strings.HasPrefix(raw, "branch:") && raw != "" {
				return raw
			}
		}
	}
	return completionGitDir(cmd, c, workerID)
}

// completeRoleFlag completes the names of the roles, because a user knows a role by its name.
func completeRoleFlag(cmd *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	return withCompletionWorker(cmd, func(ctx context.Context, c control.Peer, workerID string) []string {
		dir := completionRoleDir(cmd, c, workerID)
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		includeDeleted := cmd != nil && cmd.Name() == "restore"
		if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{Directory: dir, IncludeDeleted: includeDeleted}, resp) != nil {
			return nil
		}
		var names []string
		for _, role := range resp.GetRoles() {
			if name := role.GetRole().GetName(); strings.HasPrefix(strings.ToLower(name), strings.ToLower(word)) {
				names = append(names, formatCompletionCandidate(name, ""))
			}
		}
		return names
	})
}

// completeRoleAgentFlag completes 1-based agent numbers when --role is already provided on the command line.
func completeRoleAgentFlag(cmd *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	flag := cmd.Flags().Lookup(roleFlag)
	if flag == nil || !flag.Changed {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	handle := strings.TrimSpace(flag.Value.String())
	if handle == "" || handle == noRole {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return withCompletionWorker(cmd, func(ctx context.Context, c control.Peer, workerID string) []string {
		dir := completionRoleDir(cmd, c, workerID)
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		includeDeleted := cmd != nil && cmd.Name() == "restore"
		if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{Directory: dir, IncludeDeleted: includeDeleted}, resp) != nil {
			return nil
		}
		view, err := findMemoryRole(resp.GetRoles(), resp.GetFile(), handle)
		if err != nil {
			return nil
		}
		var out []string
		for i, a := range view.GetRole().GetAgents() {
			num := strconv.Itoa(i + 1)
			if !strings.HasPrefix(num, word) {
				continue
			}
			desc := cmp.Or(agentlabels.CLIAlias(a.GetProvider()), "any")
			if a.GetModel() != "" {
				desc += " (" + a.GetModel() + ")"
			}
			out = append(out, formatCompletionCandidate(num, desc))
		}
		return out
	})
}
