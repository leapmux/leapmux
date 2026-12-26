package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// A role gives an agent instructions and entries of the shared memory, and it can select the program, the
// model, the effort, and the permissions of a new agent.

const (
	roleFlag              = "role"
	noWorkspaceMemoryFlag = "no-workspace-memory"
	// noRole is the value of --role for an agent without a role.
	noRole = "none"

	roleHelp = `The name of the role, its id, or a unique prefix of its id with at least 4 characters. Write "id:<id>" for a role whose name looks like an id.`
)

// roleChoices are the parts of a role that `role edit --unset` clears.
var roleChoices = []string{"instructions", "provider", "model", "effort", permissionsFlag}

func newRoleCommand() *cobra.Command {
	choiceFlags := func(fs *pflag.FlagSet) {
		fs.String("instructions", "", "what an agent with this role must do")
		fs.String("file", "", `read the instructions from this file, or from stdin with "-"`)
		fs.String("provider", "", `the agent provider. Run "leapmux agent providers" to list providers`)
		fs.String("model", "", "the model")
		fs.String("effort", "", "the reasoning effort")
		fs.String("permission-mode", "", "the permission mode; it needs a provider")
		addPermissionsFlag(fs)
		addMemoryWorkerFlag(fs)
		for _, name := range []string{"provider", "model", "effort", "permission-mode", permissionsFlag} {
			cli.SetFlagGroup(fs, name, "Agent")
		}
	}
	choiceComplete := map[string]cobra.CompletionFunc{"provider": completeProviderFlag}
	cmd := cli.Group(
		"role", "Give agents a role with its own instructions and memory",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List your roles",
			Long: `List your roles. A role works also while the shared memory is off: its agents get its
instructions, but not its entries. An agent can also read the roles then.`,
			Examples: []cli.Example{{Command: "leapmux role list"}},
			Flags:    func(fs *pflag.FlagSet) { addMemoryWorkerFlag(fs) },
			Run:      runRoleList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:      "get <role>",
			Short:    "Show a role with its instructions",
			Args:     map[string]string{"role": roleHelp},
			Examples: []cli.Example{{Command: "leapmux role get Reviewer"}},
			Flags:    func(fs *pflag.FlagSet) { addMemoryWorkerFlag(fs) },
			Complete: completeRoleArgument,
			Run:      runRoleGet,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create <name>",
			Aliases: []string{"new"},
			Short:   "Create a role",
			Mutates: true,
			Long: `Create a role. The provider, the model, the effort, and the permissions are optional.
They count at the start of an agent, and only when the start does not state them.
An agent cannot use this command.`,
			Args: map[string]string{"name": "The name of the role."},
			Examples: []cli.Example{
				{Command: `leapmux role create Reviewer --instructions "Look for race conditions first." --provider codex`},
				{Command: "leapmux role create Tester --file tester.md --permissions smart"},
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
other parts of a role count only at the start of an agent. An agent cannot use this
command.`,
			Args: map[string]string{"role": roleHelp},
			Examples: []cli.Example{
				{Command: "leapmux role edit Reviewer"},
				{Command: "leapmux role edit Reviewer --name \"Code reviewer\" --unset model"},
			},
			Flags: func(fs *pflag.FlagSet) {
				choiceFlags(fs)
				fs.String("name", "", "the new name")
				fs.StringArray("unset", nil, "clear this part of the role; repeat it for several")
				cli.SetEnum(fs, "unset", roleChoices...)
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
			Long: `Delete a role with its entries. LeapMux keeps the entries for 30 days, and nobody can
bring the role itself back. A running agent with this role loses its memory with its
next input. An agent cannot use this command.`,
			Args:     map[string]string{"role": roleHelp},
			Examples: []cli.Example{{Command: "leapmux role delete Tester"}},
			Flags:    func(fs *pflag.FlagSet) { addMemoryWorkerFlag(fs) },
			Complete: completeRoleArgument,
			Run:      runRoleDelete,
		}),
	)
	// See newMemoryCommand.
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}

// roleRow is one role in a result.
type roleRow struct {
	ID             string `json:"id" table:"ID,short"`
	Name           string `json:"name" table:"NAME"`
	Provider       string `json:"provider,omitempty" table:"PROVIDER"`
	Model          string `json:"model,omitempty" table:"MODEL"`
	Effort         string `json:"effort,omitempty" table:"EFFORT"`
	Permissions    string `json:"permissions,omitempty" table:"PERMISSIONS"`
	PermissionMode string `json:"permission_mode,omitempty" table:"PERMISSION MODE"`
	Entries        uint32 `json:"entries" table:"ENTRIES"`
	Instructions   string `json:"instructions,omitempty"`
	ChangeID       string `json:"change_id"`
}

func roleRowOf(view *leapmuxv1.MemoryRoleView) roleRow {
	role := view.GetRole()
	row := roleRow{
		ID: view.GetRoleId(), Name: role.GetName(), Model: role.GetModel(), Effort: role.GetEffort(), PermissionMode: role.GetPermissionMode(),
		Entries: view.GetEntries(), Instructions: role.GetInstructions(), ChangeID: view.GetChangeId(),
	}
	if preset := role.GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		row.Permissions = optionids.PermissionPresetName(preset)
	}
	if role.GetProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		row.Provider = agentlabels.CLIAlias(role.GetProvider())
	}
	return row
}

type roleList struct {
	Roles []roleRow `json:"roles"`
}

func (l roleList) DefaultHiddenColumns() []string {
	var hidden []string
	for column, value := range map[string]func(roleRow) string{
		"effort": func(r roleRow) string { return r.Effort }, "permissions": func(r roleRow) string { return r.Permissions },
		"permission_mode": func(r roleRow) string { return r.PermissionMode },
	} {
		if !slices.ContainsFunc(l.Roles, func(r roleRow) bool { return value(r) != "" }) {
			hidden = append(hidden, column)
		}
	}
	return hidden
}

func runRoleList(inv *cli.Invocation) (any, error) {
	result := roleList{Roles: []roleRow{}}
	err := withMemory(inv, func(m *memoryCall) error {
		roles, err := m.roles()
		m.noteOldCopy()
		for _, role := range roles {
			result.Roles = append(result.Roles, roleRowOf(role))
		}
		return err
	})
	return result, err
}

// roleDetail is the result of a command about one role.
type roleDetail struct {
	roleRow
	RunningAgents uint32 `json:"running_agents,omitempty"`
}

func (r roleDetail) RenderText(w io.Writer) error {
	var b strings.Builder
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, termsanitize.SingleLine(value))
		}
	}
	fmt.Fprintln(&b, termsanitize.SingleLine(r.Name))
	line("id", r.ID)
	line("provider", r.Provider)
	line("model", r.Model)
	line("effort", r.Effort)
	line("permissions", cmp.Or(r.Permissions, r.PermissionMode))
	line("entries", fmt.Sprint(r.Entries))
	line("running agents", fmt.Sprint(r.RunningAgents))
	if r.Instructions != "" {
		fmt.Fprintf(&b, "\n%s\n", termsanitize.Text(r.Instructions))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// roleDetail counts the running agents with the role on every online machine.
func (m *memoryCall) roleDetail(view *leapmuxv1.MemoryRoleView) roleDetail {
	return roleDetail{roleRow: roleRowOf(view), RunningAgents: view.GetRunningAgents() + m.sumOfOtherMachines(func(ctx context.Context, channel *persistentWorkerChannel) (uint32, error) {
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
	roles, err := m.roles()
	if err != nil {
		return nil, err
	}
	return findMemoryRole(roles, handle)
}

func runRoleGet(inv *cli.Invocation) (any, error) {
	var result roleDetail
	err := withMemory(inv, func(m *memoryCall) error {
		view, err := m.role(inv.Arg("role"))
		if err != nil {
			return err
		}
		result = m.roleDetail(view)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// readRoleChoices puts the flags into a role. changed is false when no flag states a part of the role.
func readRoleChoices(inv *cli.Invocation, role *leapmuxv1.MemoryRole) (changed bool, err error) {
	for _, name := range []string{"instructions", "file", "provider", "model", "effort", "permission-mode"} {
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
	if inv.Changed("instructions") {
		role.Instructions, changed = stringFlag(inv, "instructions"), true
	}
	if inv.Changed("provider") {
		if role.Provider, err = parseProviderFlag(stringFlag(inv, "provider")); err != nil {
			return false, err
		}
		changed = true
	}
	for name, field := range map[string]*string{"model": &role.Model, "effort": &role.Effort} {
		if inv.Changed(name) {
			*field, changed = strings.TrimSpace(stringFlag(inv, name)), true
		}
	}
	if inv.Changed("permission-mode") {
		role.Permissions, changed = &leapmuxv1.MemoryRole_PermissionMode{PermissionMode: strings.TrimSpace(stringFlag(inv, "permission-mode"))}, true
	}
	if inv.Changed(permissionsFlag) {
		kind, err := permissionPresetFlag(inv)
		if err != nil {
			return false, err
		}
		role.Permissions, changed = &leapmuxv1.MemoryRole_PermissionPreset{PermissionPreset: kind}, true
	}
	if inv.Changed("file") { // The last one, because it can read stdin.
		data, err := readFileOrStdin(inv.Stdin, stringFlag(inv, "file"), "--file")
		if err != nil {
			return false, err
		}
		if role.Instructions, err = nonEmptyText(string(data)); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// copyRoleChoices puts what the flags stated into a role. The flags were read before the connection,
// because one of them can read stdin.
func copyRoleChoices(inv *cli.Invocation, role, stated *leapmuxv1.MemoryRole) {
	if inv.Changed("instructions") || inv.Changed("file") {
		role.Instructions = stated.GetInstructions()
	}
	if inv.Changed("provider") {
		role.Provider = stated.GetProvider()
	}
	if inv.Changed("model") {
		role.Model = stated.GetModel()
	}
	if inv.Changed("effort") {
		role.Effort = stated.GetEffort()
	}
	if stated.GetPermissions() != nil {
		role.Permissions = stated.GetPermissions()
	}
}

// saveRole saves a role. expected is the change that the command read, or "" for a new role.
func (m *memoryCall) saveRole(roleID, expected string, role *leapmuxv1.MemoryRole) (roleDetail, error) {
	resp := &leapmuxv1.SaveMemoryRoleResponse{}
	if err := m.decide(leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{
		RoleId: roleID, ExpectedChangeId: expected, Role: role, ChangeId: newChangeID(),
	}, resp); err != nil {
		return roleDetail{}, err
	}
	return roleDetail{roleRow: roleRowOf(resp.GetRole()), RunningAgents: resp.GetRole().GetRunningAgents()}, nil
}

func runRoleCreate(inv *cli.Invocation) (any, error) {
	role := &leapmuxv1.MemoryRole{Name: strings.TrimSpace(inv.Arg("name"))}
	if role.Name == "" {
		return nil, cli.Usagef("the name is empty")
	}
	if _, err := readRoleChoices(inv, role); err != nil {
		return nil, err
	}
	var result roleDetail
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
	name := strings.TrimSpace(stringFlag(inv, "name"))
	if inv.Changed("name") && name == "" {
		return nil, cli.Usagef("--name is empty")
	}
	unset := inv.StringArray("unset")
	stated := &leapmuxv1.MemoryRole{}
	changed, err := readRoleChoices(inv, stated)
	if err != nil {
		return nil, err
	}
	for _, choice := range unset {
		if !slices.Contains(roleChoices, choice) {
			return nil, cli.Usagef("--unset must be one of %s; got %q", strings.Join(roleChoices, ", "), choice)
		}
		flags := []string{choice}
		switch choice {
		case "instructions":
			flags = append(flags, "file")
		case permissionsFlag:
			flags = append(flags, "permission-mode")
		}
		for _, flag := range flags {
			if inv.Changed(flag) {
				return nil, cli.Usagef("--%s and --unset %s contradict each other", flag, choice)
			}
		}
	}
	var editor *cli.Editor
	if !changed && name == "" && len(unset) == 0 {
		if !cli.Interactive(inv) {
			return nil, cli.Usagef("nothing to change").WithHint("give --instructions, --file, --name, --provider, --model, --effort, --permissions, --permission-mode, or --unset")
		}
		if editor, err = cli.FindEditor(); err != nil {
			return nil, err
		}
	}
	var result roleDetail
	err = withMemory(inv, func(m *memoryCall) error {
		view, err := m.role(inv.Arg("role"))
		if err != nil {
			return err
		}
		role := view.GetRole()
		if editor != nil {
			text, err := m.editText(editor, "leapmux-role.md", strings.TrimRight(role.GetInstructions(), "\n")+"\n")
			if err != nil {
				return err
			}
			if strings.TrimSpace(text) == strings.TrimSpace(role.GetInstructions()) {
				_ = inv.Printer.Notice("The text is the same, so nothing changed.")
				result = m.roleDetail(view)
				return nil
			}
			role.Instructions = strings.TrimSpace(text)
		}
		if name != "" {
			role.Name = name
		}
		copyRoleChoices(inv, role, stated)
		for _, choice := range unset {
			switch choice {
			case "instructions":
				role.Instructions = ""
			case "provider":
				role.Provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED
			case "model":
				role.Model = ""
			case "effort":
				role.Effort = ""
			case permissionsFlag:
				role.Permissions = nil
			}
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
	var result roleDeletion
	err := withMemory(inv, func(m *memoryCall) error {
		view, err := m.role(inv.Arg("role"))
		if err != nil {
			return err
		}
		result = roleDeletion{ID: view.GetRoleId(), Name: view.GetRole().GetName(), RunningAgents: m.roleDetail(view).RunningAgents}
		resp := &leapmuxv1.DeleteMemoryRoleResponse{}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{
			RoleId: view.GetRoleId(), ExpectedChangeId: view.GetChangeId(), ChangeId: newChangeID(),
		}, resp); err != nil {
			return err
		}
		result.DeletedEntries = resp.GetDeletedEntries()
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

// roleOnWorker finds a role on the Worker that uses it. Another machine can have created the role.
func (s *session) roleOnWorker(call workerCaller, handle string) (*leapmuxv1.MemoryRoleView, error) {
	_, inTab := s.c.(*control.WorkerIPCClient)
	if err := call(leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, &leapmuxv1.GetAccountStoreRequest{Refresh: !inTab}, &leapmuxv1.GetAccountStoreResponse{}); err != nil {
		return nil, err
	}
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	if err := call(leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp); err != nil {
		return nil, err
	}
	return findMemoryRole(resp.GetRoles(), handle)
}

// roleOfFork returns the role that the request of a fork states, or nil. The Worker then gives the role of the
// source to a copy of its conversation. A copy of its settings states the role, unless somebody deleted it.
func (s *session) roleOfFork(w workerCall, source *leapmuxv1.AgentInfo, options map[string]string, flags *agentLaunchFlags, fresh bool) (*string, error) {
	call := func(method string, in, out proto.Message) error { return w.Call(s.ctx, method, in, out) }
	switch {
	case flags.role == noRole:
		return new(""), nil
	case flags.role != "":
		role, err := s.roleOnWorker(call, flags.role)
		if err != nil {
			return nil, err
		}
		withoutChoicesOfRole(role.GetRole(), source, options, flags)
		return new(role.GetRoleId()), nil
	case fresh && source.GetRoleId() != "":
		role, err := s.roleOnWorker(call, "id:"+source.GetRoleId())
		if err != nil && cli.FromError(err).Code == cli.CodeNotFound {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return new(role.GetRoleId()), nil
	default:
		return nil, nil
	}
}

// withoutChoicesOfRole removes from the options of a source agent what a role states for a fork. The
// Worker then fills these options from the role. A flag stays, because it wins over the role.
func withoutChoicesOfRole(role *leapmuxv1.MemoryRole, source *leapmuxv1.AgentInfo, options map[string]string, flags *agentLaunchFlags) {
	remove := func(id string) {
		if _, stated := flags.opts[id]; !stated {
			delete(options, id)
		}
	}
	if role.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || role.GetProvider() == source.GetAgentProvider() {
		for id, value := range map[string]string{optionids.Model: role.GetModel(), optionids.Effort: role.GetEffort(), optionids.PermissionMode: role.GetPermissionMode()} {
			if value != "" {
				remove(id)
			}
		}
	}
	for id := range presetOptions(source.GetPermissionPresets(), role.GetPermissionPreset()) {
		remove(id)
	}
}

// nameRoles puts the name of its role into each agent. Every machine has all roles, so one of them can
// answer. A row without a name still has the ID.
func (s *session) nameRoles(rows []agentRow) {
	workerID := ""
	for _, row := range rows {
		if row.RoleID != "" {
			workerID = row.WorkerID
			break
		}
	}
	if workerID == "" {
		return
	}
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp); err != nil {
		return
	}
	names := map[string]string{}
	for _, role := range resp.GetRoles() {
		names[role.GetRoleId()] = role.GetRole().GetName()
	}
	for i := range rows {
		rows[i].Role = names[rows[i].RoleID]
	}
}

func completeRoleArgument(cmd *cobra.Command, spec cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
	if spec.Name != "role" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeRoleFlag(cmd, nil, word)
}

// completeRoleFlag completes the names of the roles, because a user knows a role by its name.
func completeRoleFlag(cmd *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
	return withCompletionWorker(cmd, func(ctx context.Context, c control.Peer, workerID string) []string {
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		if callInnerRPC(ctx, c, workerID, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp) != nil {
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
