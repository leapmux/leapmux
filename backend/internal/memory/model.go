package memory

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// The IDs of the two objects that each account has at most once.
const (
	SettingsID  = "settings"
	ReadStateID = "read-state"
)

// Version is one version of an object in the account store.
type Version struct {
	Object *leapmuxv1.StoredObject
	// ChangeID identifies the version.
	ChangeID  string
	ChangedAt time.Time
}

// ID returns the ID of the object inside the memory, without the prefix of the account store.
func (v Version) ID() string {
	return strings.TrimPrefix(v.Object.GetObjectId(), seal.MemoryObjectPrefix)
}

// Entry returns the entry of the version. It is nil for another object.
func (v Version) Entry() *leapmuxv1.MemoryEntry { return v.Object.GetMemoryEntry() }

// WorkspaceState says whether something can move to the level of a workspace.
type WorkspaceState int

const (
	// WorkspacePresent also stands for a workspace that this machine does not know.
	WorkspacePresent WorkspaceState = iota
	WorkspaceArchived
	WorkspaceDeleted
)

// Options are what the model asks for. Each one can be nil, except NewID.
type Options struct {
	// Versions returns the present version of an object and its earlier ones, the newest first.
	Versions func(objectID string) ([]Version, error)
	// Workspace says in which state a workspace is.
	Workspace func(workspaceID string) WorkspaceState
	// WorkspaceTitle returns the title of a workspace, and an empty one when nobody knows it.
	WorkspaceTitle func(workspaceID string) string
	// StartedByUser reports whether the user started a task for an entry.
	StartedByUser func(taskID, entryID string) bool
	// NewID makes the ID of a new object.
	NewID func() string
	// Now is the time that new objects show.
	Now time.Time
}

// Model is the shared memory of one account at one moment.
type Model struct {
	opts Options
	// objects has every object with a content, by its ID, also a deleted one.
	objects map[string]Version
	// The objects that are not deleted, by their ID.
	entries, instructions, roles, requests, groups []Version
	// deleted has the deleted objects that somebody can still read, by their ID.
	deleted []Version
	// ids has the ID of each object, sorted.
	ids []string
}

// New builds the model. It leaves out each object that belongs to no kind of the memory, such as
// one of a newer version of LeapMux.
func New(objects []Version, opts Options) *Model {
	m := &Model{opts: opts, objects: make(map[string]Version, len(objects))}
	for _, v := range objects {
		if !strings.HasPrefix(v.Object.GetObjectId(), seal.MemoryObjectPrefix) {
			continue
		}
		var kind *[]Version
		switch v.Object.GetBody().(type) {
		case *leapmuxv1.StoredObject_MemoryEntry:
			kind = &m.entries
		case *leapmuxv1.StoredObject_MemoryInstructions:
			kind = &m.instructions
		case *leapmuxv1.StoredObject_MemoryRole:
			kind = &m.roles
		case *leapmuxv1.StoredObject_MemoryRequest:
			kind = &m.requests
		case *leapmuxv1.StoredObject_MemoryRepositoryGroup:
			kind = &m.groups
		case *leapmuxv1.StoredObject_MemorySettings, *leapmuxv1.StoredObject_MemoryReadState:
		default:
			continue
		}
		m.objects[v.ID()] = v
		if v.Object.GetDeleted() {
			kind = &m.deleted
		}
		if kind != nil {
			*kind = append(*kind, v)
		}
	}
	for _, versions := range []*[]Version{&m.entries, &m.instructions, &m.roles, &m.requests, &m.groups, &m.deleted} {
		slices.SortFunc(*versions, func(a, b Version) int { return cmp.Compare(a.ID(), b.ID()) })
	}
	m.ids = slices.Sorted(maps.Keys(m.objects))
	return m
}

// Object returns an object by its ID, also a deleted one.
func (m *Model) Object(id string) (Version, bool) {
	v, ok := m.objects[id]
	return v, ok
}

// Entries returns the entries that are not deleted, by their ID.
func (m *Model) Entries() []Version { return m.entries }

// Roles returns the roles, by their ID.
func (m *Model) Roles() []Version { return m.roles }

// RepositoryGroups returns the repositories that belong together, each group once. Two objects can have
// a repository in common, and they are then one group.
func (m *Model) RepositoryGroups() []*leapmuxv1.MemoryRepositoryGroup {
	var out []*leapmuxv1.MemoryRepositoryGroup
	seen := map[string]bool{}
	for _, group := range m.groups {
		keys := group.Object.GetMemoryRepositoryGroup().GetRepositoryKeys()
		if len(keys) == 0 || seen[keys[0]] {
			continue
		}
		linked := slices.Sorted(slices.Values(m.LinkedRepositories(keys[0])))
		for _, key := range linked {
			seen[key] = true
		}
		out = append(out, &leapmuxv1.MemoryRepositoryGroup{RepositoryKeys: linked})
	}
	return out
}

// Requests returns the questions that wait, by their ID.
func (m *Model) Requests() []Version { return m.requests }

// Deleted returns the deleted objects that still have their content, by their ID. A question that
// the user decided is one of them.
func (m *Model) Deleted() []Version { return m.deleted }

// Enabled reports whether the user turned the shared memory on.
func (m *Model) Enabled() bool { return m.settings().GetEnabled() }

// Mode returns who decides about the changes of an agent.
func (m *Model) Mode() leapmuxv1.MemoryMode {
	if mode := m.settings().GetMode(); mode != leapmuxv1.MemoryMode_MEMORY_MODE_UNSPECIFIED {
		return mode
	}
	return leapmuxv1.MemoryMode_MEMORY_MODE_SMART
}

func (m *Model) settings() *leapmuxv1.MemorySettings {
	v := m.objects[SettingsID]
	if v.Object.GetDeleted() {
		return nil
	}
	return v.Object.GetMemorySettings()
}

// role returns a role that is not deleted.
func (m *Model) role(id string) (Version, bool) {
	v, ok := m.objects[id]
	return v, ok && !v.Object.GetDeleted() && v.Object.GetMemoryRole() != nil
}

// Instructions are the instructions of the user, of a repository, or of a workspace. The ones of
// a role stand in the role.
type Instructions struct {
	Text string
	// ChangeID is the latest change of the text.
	ChangeID string
	Revision uint64
	// Objects are the stored parts, the oldest first. Two machines can create one at the same
	// moment, and a reader then joins them.
	Objects []Version
}

// LevelsWithInstructions returns each level that has instructions, once. A role holds its own.
func (m *Model) LevelsWithInstructions() []Level {
	var levels []Level
	for _, v := range m.instructions {
		if level, ok := LevelOf(v.Object.GetMemoryInstructions().GetLevel()); ok && !slices.Contains(levels, level) {
			levels = append(levels, level)
		}
	}
	return levels
}

// OnWorkspaces returns the ID of each entry and of each instructions on the level of a workspace,
// by the ID of the workspace.
func (m *Model) OnWorkspaces() map[string][]string {
	out := map[string][]string{}
	add := func(level *leapmuxv1.MemoryLevel, id string) {
		if l, ok := LevelOf(level); ok && l.Kind == LevelWorkspace {
			out[l.ID] = append(out[l.ID], id)
		}
	}
	for _, v := range m.entries {
		add(v.Entry().GetLevel(), v.ID())
	}
	for _, v := range m.instructions {
		add(v.Object.GetMemoryInstructions().GetLevel(), v.ID())
	}
	return out
}

// InstructionsOf returns the instructions of a level.
func (m *Model) InstructionsOf(level Level) Instructions {
	var out Instructions
	for _, v := range m.instructions {
		if l, ok := LevelOf(v.Object.GetMemoryInstructions().GetLevel()); ok && l == level {
			out.Objects = append(out.Objects, v)
		}
	}
	slices.SortFunc(out.Objects, func(a, b Version) int {
		return cmp.Or(a.ChangedAt.Compare(b.ChangedAt), cmp.Compare(a.ChangeID, b.ChangeID))
	})
	texts := make([]string, len(out.Objects))
	for i, v := range out.Objects {
		texts[i] = v.Object.GetMemoryInstructions().GetText()
		out.ChangeID, out.Revision = v.ChangeID, v.Object.GetRevision()
	}
	out.Text = strings.Join(texts, "\n\n")
	return out
}

// minShortID is the length of an ID that a person reads.
const minShortID = 8

// MinIDPrefix is the shortest start of an ID that can stand for the whole one.
const MinIDPrefix = 4

// ShortID returns the start of an ID that no other object of the memory has.
func (m *Model) ShortID(id string) string {
	i, _ := slices.BinarySearch(m.ids, id)
	size := minShortID
	for _, other := range m.ids[max(i-1, 0):min(i+2, len(m.ids))] {
		if other != id {
			size = max(size, commonPrefix(id, other)+1)
		}
	}
	return id[:min(size, len(id))]
}

func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// version returns one version of an object by its change. It is false when no copy of it is left.
func (m *Model) version(objectID, changeID string) (Version, bool, error) {
	if present, ok := m.objects[strings.TrimPrefix(objectID, seal.MemoryObjectPrefix)]; ok && present.ChangeID == changeID {
		return present, true, nil
	}
	versions, err := m.versions(objectID)
	if err != nil {
		return Version{}, false, err
	}
	i := slices.IndexFunc(versions, func(v Version) bool { return v.ChangeID == changeID })
	if i < 0 {
		return Version{}, false, nil
	}
	return versions[i], true, nil
}

func (m *Model) versions(objectID string) ([]Version, error) {
	if m.opts.Versions == nil {
		return nil, nil
	}
	return m.opts.Versions(objectID)
}
