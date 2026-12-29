package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
)

// The levels of the shared memory: the user, a repository, a workspace, and a role.
const (
	levelUser       = "user"
	levelRepository = "repository"
	levelWorkspace  = "workspace"
	levelRole       = "role"
)

const memoryLevelHelp = `"user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:<path or key>", "workspace:<workspace>", or "role:<role>"`

// statedMemoryLevel is a level as the user wrote it. value is empty for the one of the calling tab.
type statedMemoryLevel struct {
	kind, value string
}

// readMemoryLevel reads the form of a level, before the command connects to anything.
func readMemoryLevel(raw string) (statedMemoryLevel, error) {
	kind, value, hasValue := strings.Cut(strings.TrimSpace(raw), ":")
	level := statedMemoryLevel{kind: kind, value: strings.TrimSpace(value)}
	known := slices.Contains([]string{levelUser, levelRepository, levelWorkspace, levelRole}, kind)
	if !known || (hasValue && (level.value == "" || kind == levelUser)) {
		return statedMemoryLevel{}, cli.Usagef("%q is no level of the memory", raw).WithHint("give %s", memoryLevelHelp)
	}
	return level, nil
}

func readMemoryLevels(raw []string) ([]statedMemoryLevel, error) {
	levels := make([]statedMemoryLevel, len(raw))
	for i, one := range raw {
		var err error
		if levels[i], err = readMemoryLevel(one); err != nil {
			return nil, err
		}
	}
	return levels, nil
}

// level finds what a stated level means. store is true for a level that gets something new: a
// repository without a remote gets its ID only then, and an archived workspace takes nothing new.
func (m *memoryCall) level(stated statedMemoryLevel, store bool) (*leapmuxv1.MemoryLevel, error) {
	switch stated.kind {
	case levelRepository:
		return m.repositoryLevel(stated.value, store)
	case levelWorkspace:
		if stated.value == "" && isAgentTab() && m.s.isTargetingTabEnvWorker(m.ownWorkerID()) {
			// The Worker of an agent fills the ID in, so a new entry can wait there while the Hub is away.
			return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{}}, nil
		}
		workspace, err := m.s.resolveWorkspaceOrDefault(stated.value)
		if err != nil {
			return nil, err
		}
		level := &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{WorkspaceId: workspace.ID}}
		if store {
			err = m.checkTarget(level)
		}
		return level, err
	case levelRole:
		roleID, err := m.roleOfLevel(stated.value)
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RoleId{RoleId: roleID}}, nil
	default:
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_User{User: &emptypb.Empty{}}}, nil
	}
}

func (m *memoryCall) levels(stated []statedMemoryLevel) ([]*leapmuxv1.MemoryLevel, error) {
	levels := make([]*leapmuxv1.MemoryLevel, len(stated))
	for i, one := range stated {
		var err error
		if levels[i], err = m.level(one, false); err != nil {
			return nil, err
		}
	}
	return levels, nil
}

// checkTarget refuses an archived workspace as the level that gets something new. A machine knows
// only the archived workspaces of its own open agents, so the command asks the Hub. An entry in an
// archived workspace does no harm, so a failure of this question stops nobody.
func (m *memoryCall) checkTarget(level *leapmuxv1.MemoryLevel) error {
	workspaceID := level.GetWorkspaceId()
	if workspaceID == "" || m.openWorkspaces[workspaceID] {
		return nil
	}
	var current leapmuxv1.GetWorkspaceResponse
	if err := hubCallUnary(m.s.ctx, m.s.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: workspaceID}, &current); err != nil {
		slog.Debug("cannot read whether a workspace is archived", "workspace_id", workspaceID, "error", err)
	}
	if isArchivedWorkspace(current.GetWorkspace()) {
		return cli.Newf(cli.CodeConflict, "This workspace is archived.").WithHint("restore it first: leapmux workspace unarchive %s", workspaceID)
	}
	if m.openWorkspaces == nil {
		m.openWorkspaces = map[string]bool{}
	}
	m.openWorkspaces[workspaceID] = true
	return nil
}

// checkArrival is checkTarget for a change that states no level. next is the level that the entry
// has after it. An entry that stands there already can change.
func (m *memoryCall) checkArrival(present *leapmuxv1.MemoryEntryView, next *leapmuxv1.MemoryLevel) error {
	if present != nil && !present.GetDeleted() && proto.Equal(present.GetEntry().GetLevel(), next) {
		return nil
	}
	return m.checkTarget(next)
}

func repositoryKeyLevel(key string) *leapmuxv1.MemoryLevel {
	return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryKey{RepositoryKey: key}}
}

// repositoryLevel returns the level of a repository. A path belongs to the machine that answers when
// the command runs in a tab or states --worker, and otherwise to this computer. This computer then
// finds the key itself, so every machine can answer.
func (m *memoryCall) repositoryLevel(value string, store bool) (*leapmuxv1.MemoryLevel, error) {
	if value != "" && !isRepositoryPath(value) {
		key, err := m.statedRepository(value)
		if err != nil {
			return nil, err
		}
		return repositoryKeyLevel(key), nil
	}
	_, inTab := m.s.c.(*control.WorkerIPCClient)
	if inTab || m.inv.Changed("worker") {
		folder, err := m.folderOnMachine(value, inTab)
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryPath{RepositoryPath: folder}}, nil
	}
	folder, err := localFolder(value)
	if err != nil {
		return nil, err
	}
	find := repoidentity.MainKey
	if store {
		find = repoidentity.EnsureKey
	}
	switch key, err := find(m.s.ctx, gitutil.RepositorySource, folder); {
	case errors.Is(err, repoidentity.ErrNoRepository), err == nil && key == "":
		return nil, cli.Newf(cli.CodeNotFound, "%s is in no repository that the shared memory knows", folder).WithCause(repoidentity.ErrNoRepository)
	case err != nil:
		return nil, cli.Wrap(cli.CodeInternal, err, "read the repository of "+folder)
	default:
		return repositoryKeyLevel(key), nil
	}
}

// statedRepository returns the key of a repository that the user wrote as a key or as a URL. An agent gets
// only what stands on the key of its clone, so the command never sends another spelling. It also sends no
// password of a URL.
func (m *memoryCall) statedRepository(value string) (string, error) {
	key, sure := repoidentity.StatedKey(m.s.ctx, value)
	if key != "" && !sure {
		known, err := m.knowsRepository(key)
		if err != nil {
			return "", err
		}
		if !known {
			key = ""
		}
	}
	if key == "" {
		return "", cli.Usagef("%q is neither a path nor the key of a repository", repoidentity.WithoutCredentials(value)).
			WithHint(`give a path, such as "repository:.", a key, such as "repository:github.com/acme/app", or the URL of the repository`)
	}
	if key != value {
		_ = m.inv.Printer.Notice("Uses the repository %s.", key)
	}
	return key, nil
}

// knowsRepository reports whether something in the memory has a key. The key of a repository on a host with a
// short name looks like "acme/app", so only this tells the two apart.
func (m *memoryCall) knowsRepository(key string) (bool, error) {
	level := repositoryKeyLevel(key)
	resp := &leapmuxv1.ListMemoryResponse{}
	if err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{level}, IncludeDeleted: true}, resp); err != nil {
		return false, err
	}
	return slices.ContainsFunc(resp.GetEntries(), func(v *leapmuxv1.MemoryEntryView) bool { return proto.Equal(v.GetEntry().GetLevel(), level) }) ||
		slices.ContainsFunc(resp.GetInstructions(), func(v *leapmuxv1.MemoryInstructionsView) bool {
			return proto.Equal(v.GetInstructions().GetLevel(), level)
		}) ||
		slices.ContainsFunc(resp.GetRepositoryGroups(), func(g *leapmuxv1.MemoryRepositoryGroup) bool { return slices.Contains(g.GetRepositoryKeys(), key) }), nil
}

// folderOnMachine returns a path for the machine that answers. Without a value, it is the folder of
// the tab.
func (m *memoryCall) folderOnMachine(value string, inTab bool) (string, error) {
	workerID := m.ownWorkerID()
	sameMachine := inTab && m.s.isTargetingTabEnvWorker(workerID)
	switch {
	case isAbsoluteWorkerPath(value):
		return value, nil
	case !sameMachine:
		return "", cli.Usagef("give an absolute path or the key of the repository, because the Worker is another machine")
	case value != "":
		return localFolder(value)
	}
	if folder := m.s.defaultWorkerDir(workerID); folder != "" {
		return folder, nil
	}
	return localFolder("")
}

// presentFolder returns the folder in which the command runs, for a command in a tab that asks the machine
// of this tab. No other machine can use the path.
func (m *memoryCall) presentFolder() string {
	if _, inTab := m.s.c.(*control.WorkerIPCClient); !inTab || !m.s.isTargetingTabEnvWorker(m.ownWorkerID()) {
		return ""
	}
	folder, err := os.Getwd()
	if err != nil {
		slog.Debug("cannot read the present folder, so the Worker uses the one of the agent", "error", err)
	}
	return folder
}

// localFolder returns the absolute path of a folder on this computer.
func localFolder(value string) (string, error) {
	if rest, ok := strings.CutPrefix(value, "~"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", cli.Wrap(cli.CodeInternal, err, "find your home folder")
		}
		value = home + rest
	}
	folder, err := filepath.Abs(value)
	if err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "find the present folder")
	}
	return folder, nil
}

// isRepositoryPath tells a path from a key. A key starts with the name of a host.
func isRepositoryPath(value string) bool {
	return isAbsoluteWorkerPath(value) || strings.HasPrefix(value, ".")
}

func (m *memoryCall) roleOfLevel(value string) (string, error) {
	if value == "" {
		return m.roleOfTab()
	}
	role, err := m.role(value)
	return role.GetRoleId(), err
}

// roleOfTab returns the role of the agent in the calling tab.
func (m *memoryCall) roleOfTab() (string, error) {
	if m.s.selfTabID() != "" && isAgentEnvironment() {
		self, err := m.s.resolveTab(resolve.KindAgent, resolve.SelfTarget, resolve.Need{WorkerID: true})
		if err != nil {
			return "", err
		}
		info, err := m.s.agentInfo(self)
		if err != nil {
			return "", err
		}
		if info.GetRoleId() != "" {
			return info.GetRoleId(), nil
		}
	}
	return "", cli.Usagef("the calling tab has no role").WithHint(`give the role, such as "role:Reviewer"`)
}

func (m *memoryCall) roles() ([]*leapmuxv1.MemoryRoleView, error) {
	roles, _, err := m.rolesInDir("")
	return roles, err
}

func (m *memoryCall) rolesInDir(directory string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile, error) {
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{Directory: directory}, resp)
	return resp.GetRoles(), resp.GetFile(), err
}

func (m *memoryCall) defaultRoleDir() string {
	return m.s.defaultWorkerDir(m.ownWorkerID())
}

// findMemoryRole finds a role by its name, by its ID, or by a prefix of its ID.
// User roles appear before repository roles, so a user role with the same name wins.
// Only the full ID selects a repository role, never a prefix.
// When no role matches and file has a fault, the error is that fault.
func findMemoryRole(roles []*leapmuxv1.MemoryRoleView, file *leapmuxv1.RoleFile, handle string) (*leapmuxv1.MemoryRoleView, error) {
	var (
		userNameMatches []*leapmuxv1.MemoryRoleView
		repoNameMatch   *leapmuxv1.MemoryRoleView
	)
	for _, role := range roles {
		if !strings.EqualFold(role.GetRole().GetName(), handle) {
			continue
		}
		if memory.RepositoryRoleName(role.GetRoleId()) == "" {
			userNameMatches = append(userNameMatches, role)
		} else if repoNameMatch == nil {
			repoNameMatch = role
		}
	}
	if len(userNameMatches) == 1 {
		return userNameMatches[0], nil
	}
	if len(userNameMatches) > 1 {
		e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d roles", handle, len(userNameMatches)).WithHint("give the role id instead")
		for _, match := range userNameMatches {
			title := match.GetRole().GetName()
			if match.GetDeleted() {
				title += " (deleted)"
			}
			e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRoleId(), Kind: "role", Title: title})
		}
		return nil, e
	}
	if repoNameMatch != nil {
		return repoNameMatch, nil
	}
	idHandle, err := normalizeIDHandle(handle, "role")
	if err != nil {
		return nil, err
	}
	for _, role := range roles {
		if role.GetRoleId() == idHandle {
			return role, nil
		}
	}
	var userRoles []*leapmuxv1.MemoryRoleView
	for _, role := range roles {
		if memory.RepositoryRoleName(role.GetRoleId()) == "" {
			userRoles = append(userRoles, role)
		}
	}
	role, matches, found := lookupByIDPrefixMin(userRoles, idHandle, minMemoryPrefix, (*leapmuxv1.MemoryRoleView).GetRoleId)
	if found {
		return role, nil
	}
	if len(matches) == 0 {
		if fault := file.GetFault(); fault != "" {
			return nil, cli.Newf(cli.CodeInvalidArgument, "%s", fault)
		}
		return nil, cli.Newf(cli.CodeNotFound, "there is no role %q", idHandle).WithHint(`list the roles with "leapmux role list"`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d roles", idHandle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetRoleId(), Kind: "role", Title: match.GetRole().GetName()})
	}
	return nil, e
}

// memoryLevelRef is a level in a result. In JSON, it is the text that --level takes. The text form
// shows the title of a workspace and the name of a role.
type memoryLevelRef struct {
	ref, shown string
}

var _ cli.TextValuer = memoryLevelRef{}

func (l memoryLevelRef) MarshalJSON() ([]byte, error) { return json.Marshal(l.ref) }

func (l memoryLevelRef) TextValue() string { return l.shown }

// memoryNames holds the titles of the workspaces and the names of the roles, for the results of one
// command.
type memoryNames struct {
	read              bool
	workspaces, roles map[string]string
	// gone has the deleted workspaces and roles of a list.
	gone []*leapmuxv1.MemoryGoneLevel
}

// levelRef shows a level. It reads the names once, and only for a level that has one.
func (m *memoryCall) levelRef(level *leapmuxv1.MemoryLevel) memoryLevelRef {
	var kind, value string
	switch l := level.GetLevel().(type) {
	case *leapmuxv1.MemoryLevel_RepositoryKey:
		kind, value = levelRepository, l.RepositoryKey
	case *leapmuxv1.MemoryLevel_RepositoryPath:
		kind, value = levelRepository, l.RepositoryPath
	case *leapmuxv1.MemoryLevel_WorkspaceId:
		kind, value = levelWorkspace, l.WorkspaceId
	case *leapmuxv1.MemoryLevel_RoleId:
		kind, value = levelRole, l.RoleId
	default:
		return memoryLevelRef{ref: levelUser, shown: levelUser}
	}
	if value == "" {
		return memoryLevelRef{ref: kind, shown: "this " + kind} // The one of the agent. See level.
	}
	out := memoryLevelRef{ref: kind + ":" + value, shown: kind + " " + value}
	if kind == levelRepository {
		return out
	}
	for _, gone := range m.names.gone {
		if proto.Equal(gone.GetLevel(), level) {
			out.shown = "deleted " + kind + " " + cmp.Or(gone.GetName(), cli.ShortID(value))
			return out
		}
	}
	if kind == levelRole {
		if name := memory.RepositoryRoleName(value); name != "" {
			out.shown = kind + " " + name
			return out
		}
	}
	m.readNames()
	names := m.names.workspaces
	if kind == levelRole {
		names = m.names.roles
	}
	out.shown = kind + " " + cmp.Or(names[value], cli.ShortID(value))
	return out
}

func (m *memoryCall) readNames() {
	if m.names.read {
		return
	}
	m.names.read = true
	// The result is right without a name, so a failure costs nothing but the name.
	if titles, err := readTitles(m.s.ctx, m.machine.channel, false); err == nil {
		m.names.workspaces = titles.titles
	}
	if roles, err := m.roles(); err == nil {
		m.names.roles = make(map[string]string, len(roles))
		for _, role := range roles {
			m.names.roles[role.GetRoleId()] = role.GetRole().GetName()
		}
	}
}
