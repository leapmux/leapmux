// Package memory holds the rules of the shared memory: who may change what, what an agent gets,
// and how the memory reads for it. It has no I/O. It knows no Hub and no Worker: the Worker gives
// it the objects of the account store, and it returns the objects to write.
package memory

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// RepositoryRolePrefix starts the ID of every role defined in .leapmux/conf/roles.yaml.
const RepositoryRolePrefix = "repository:"

// RepositoryRoleID returns the role ID for a repository role with the given name.
func RepositoryRoleID(name string) string {
	return RepositoryRolePrefix + name
}

// RepositoryRoleName returns the role name from a repository role ID ("repository:<name>"),
// or "" for any other ID.
func RepositoryRoleName(id string) string {
	name, ok := strings.CutPrefix(id, RepositoryRolePrefix)
	if !ok {
		return ""
	}
	return name
}

// LevelKind says what a level belongs to. A greater one is more specific, so its entries count
// more when two entries contradict each other.
type LevelKind int

const (
	LevelUser LevelKind = iota + 1
	LevelRepository
	LevelRole
	LevelWorkspace
)

// Level is the place of an entry or of instructions. Two equal values are the same level.
type Level struct {
	Kind LevelKind
	// ID is the key of the repository, or the ID of the workspace or of the role. The level of
	// the user has none.
	ID string
}

// LevelOf reads a level of a message. It is false without a level, without its ID, and for a
// path, which the Worker must replace by the key of the repository first.
func LevelOf(level *leapmuxv1.MemoryLevel) (Level, bool) {
	var l Level
	switch level.GetLevel().(type) {
	case *leapmuxv1.MemoryLevel_User:
		return Level{Kind: LevelUser}, true
	case *leapmuxv1.MemoryLevel_RepositoryKey:
		l = Level{Kind: LevelRepository, ID: level.GetRepositoryKey()}
	case *leapmuxv1.MemoryLevel_WorkspaceId:
		l = Level{Kind: LevelWorkspace, ID: level.GetWorkspaceId()}
	case *leapmuxv1.MemoryLevel_RoleId:
		l = Level{Kind: LevelRole, ID: level.GetRoleId()}
	default:
		return Level{}, false
	}
	return l, l.ID != ""
}

// Proto returns the message of a level. It is nil for the zero value.
func (l Level) Proto() *leapmuxv1.MemoryLevel {
	switch l.Kind {
	case LevelUser:
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_User{User: &emptypb.Empty{}}}
	case LevelRepository:
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RepositoryKey{RepositoryKey: l.ID}}
	case LevelWorkspace:
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_WorkspaceId{WorkspaceId: l.ID}}
	case LevelRole:
		return &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_RoleId{RoleId: l.ID}}
	default:
		return nil
	}
}

// AgentLevels says which levels an agent gets besides the one of the user.
type AgentLevels struct {
	// Repositories has the key of each repository of its folders. The first one belongs to its
	// working folder.
	Repositories []string
	// RepositoriesUnknown: Git failed, so Repositories can lack some.
	RepositoriesUnknown bool
	// WorkspaceID is empty for an agent that gets no memory of a workspace.
	WorkspaceID string
	// RoleID is empty for an agent without a role.
	RoleID string
	// RoleInstructions holds the stored instructions for a role from .leapmux/conf/roles.yaml.
	RoleInstructions string
}

// Gets reports whether an agent with these levels gets a level. A linked repository counts as
// the same one.
func (m *Model) Gets(levels AgentLevels, level Level) bool {
	switch level.Kind {
	case LevelUser:
		return true
	case LevelRepository:
		return slices.Contains(m.repositoriesOf(levels), level.ID)
	case LevelWorkspace:
		return level.ID != "" && level.ID == levels.WorkspaceID
	case LevelRole:
		return level.ID != "" && level.ID == levels.RoleID
	default:
		return false
	}
}

// repositoriesOf returns the keys of the repositories of an agent and the ones that are linked to
// them, in this order and each one once.
func (m *Model) repositoriesOf(levels AgentLevels) []string {
	var keys []string
	for _, own := range levels.Repositories {
		for _, key := range m.LinkedRepositories(own) {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// LinkedRepositories returns a key and every key that the user declared to be the same
// repository, also over several links. The key itself is the first one.
func (m *Model) LinkedRepositories(key string) []string {
	keys := []string{key}
	for i := 0; i < len(keys); i++ {
		for _, group := range m.groups {
			members := group.Object.GetMemoryRepositoryGroup().GetRepositoryKeys()
			if !slices.Contains(members, keys[i]) {
				continue
			}
			for _, member := range members {
				if !slices.Contains(keys, member) {
					keys = append(keys, member)
				}
			}
		}
	}
	return keys
}
