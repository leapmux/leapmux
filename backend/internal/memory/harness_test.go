package memory

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

const (
	saved    = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_SAVED
	conflict = leapmuxv1.MemoryChangeOutcome_MEMORY_CHANGE_OUTCOME_CONFLICT
)

var (
	userLevel  = Level{Kind: LevelUser}
	repoLevel  = Level{Kind: LevelRepository, ID: "github.com/acme/payments-api"}
	otherRepo  = Level{Kind: LevelRepository, ID: "github.com/acme/telemetry"}
	workLevel  = Level{Kind: LevelWorkspace, ID: "ws1"}
	otherWork  = Level{Kind: LevelWorkspace, ID: "ws2"}
	roleLevel  = Level{Kind: LevelRole, ID: "oncall"}
	theUser    = Actor{}
	codexAgent = Actor{
		Agent:  &leapmuxv1.AgentActor{AgentId: "agent-1", WorkspaceId: "ws1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Title: "Codex"},
		Levels: AgentLevels{Repositories: []string{repoLevel.ID}, WorkspaceID: workLevel.ID, RoleID: roleLevel.ID},
	}
)

// store is a stand-in for the account store: it gives each object its revision and its change,
// and it keeps the earlier versions.
type store struct {
	t        *testing.T
	present  map[string]Version
	history  map[string][]Version
	changes  int
	ids      int
	now      time.Time
	archived map[string]WorkspaceState
	tasks    map[string]string
	titles   map[string]string // Of the workspaces.
	machines []string
}

// newStore has the shared memory on, and one role.
func newStore(t *testing.T) *store {
	t.Helper()
	s := &store{
		t: t, present: map[string]Version{}, history: map[string][]Version{},
		now: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC), archived: map[string]WorkspaceState{}, tasks: map[string]string{}, titles: map[string]string{},
	}
	s.setEnabled(true)
	s.write(SaveRole(s.model(), theUser, roleLevel.ID, "", &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Find the cause first."}))
	return s
}

func (s *store) model() *Model {
	objects := make([]Version, 0, len(s.present))
	for _, v := range s.present {
		objects = append(objects, v)
	}
	return New(objects, Options{
		Versions: func(objectID string) ([]Version, error) {
			return s.versionsByObjectID(objectID), nil
		},
		Workspace:      func(id string) WorkspaceState { return s.archived[id] },
		WorkspaceTitle: func(id string) string { return s.titles[id] },
		Machines:       func() []string { return s.machines },
		StartedByUser:  func(taskID, entryID string) bool { return s.tasks[taskID] == entryID && entryID != "" },
		NewID: func() string {
			s.ids++
			return fmt.Sprintf("new%d", s.ids)
		},
		Now: s.now,
	})
}

// commit stores objects as one change.
func (s *store) commit(objects []*leapmuxv1.StoredObject) {
	s.t.Helper()
	s.now = s.now.Add(time.Minute)
	s.changes++
	changeID := fmt.Sprintf("c%d", s.changes)
	for _, o := range objects {
		require.NoError(s.t, seal.ValidateObjectID(o.GetObjectId()))
		require.NotNil(s.t, o.GetChangedBy())
		before, known := s.present[o.GetObjectId()]
		if known {
			s.history[o.GetObjectId()] = append([]Version{before}, s.history[o.GetObjectId()]...)
		}
		next := proto.CloneOf(o)
		if next.GetDeleted() && next.GetBody() == nil {
			require.True(s.t, known, "the deletion of an object that is not there")
			next.Body = proto.CloneOf(before.Object).GetBody()
		}
		next.Revision, next.ReplacesChangeId = before.Object.GetRevision()+1, before.ChangeID
		s.present[o.GetObjectId()] = Version{Object: next, ChangeID: changeID, ChangedAt: s.now}
	}
}

func (s *store) write(objects []*leapmuxv1.StoredObject, err error) {
	s.t.Helper()
	require.NoError(s.t, err)
	s.commit(objects)
}

func (s *store) setEnabled(on bool) {
	s.t.Helper()
	objects, err := SetSettings(s.model(), theUser, &on)
	s.write(objects, err)
}

// apply runs a call and stores its result.
func (s *store) apply(actor Actor, changes ...*leapmuxv1.MemoryEntryChange) (Applied, error) {
	s.t.Helper()
	applied, err := Apply(s.model(), actor, changes)
	if err != nil {
		require.Empty(s.t, applied.Objects)
		return applied, err
	}
	require.Len(s.t, applied.Results, len(changes))
	if slices.ContainsFunc(applied.Results, func(r ChangeResult) bool { return r.Outcome == conflict }) {
		require.Empty(s.t, applied.Objects, "a conflict saves nothing")
	}
	if len(applied.Objects) > 0 {
		s.commit(applied.Objects)
	}
	return applied, nil
}

// must runs a call of one change that is saved.
func (s *store) must(actor Actor, change *leapmuxv1.MemoryEntryChange) {
	s.t.Helper()
	applied, err := s.apply(actor, change)
	require.NoError(s.t, err)
	require.Equal(s.t, saved, applied.Results[0].Outcome)
}

// entry adds an entry. A confirmed one comes from the user.
func (s *store) entry(id string, level Level, confirmed bool) {
	s.t.Helper()
	actor := Actor{Agent: codexAgent.Agent, Levels: AgentLevels{Repositories: []string{level.ID}, WorkspaceID: level.ID, RoleID: level.ID}}
	if confirmed {
		actor = theUser
	}
	s.must(actor, add(id, level, "Title of "+id, "Text of "+id))
}

func (s *store) get(id string) Version { return s.present[seal.MemoryObjectPrefix+id] }

func (s *store) changeID(id string) string { return s.get(id).ChangeID }

// versions returns every version of a memory object, the newest first.
func (s *store) versions(id string) []Version {
	return s.versionsByObjectID(seal.MemoryObjectPrefix + id)
}

func (s *store) versionsByObjectID(objectID string) []Version {
	return append([]Version{s.present[objectID]}, s.history[objectID]...)
}

func (s *store) firstChangeID(id string) string {
	versions := s.versions(id)
	return versions[len(versions)-1].ChangeID
}

func add(id string, level Level, title, text string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Add{
		Add: &leapmuxv1.MemoryEntryDraft{Title: title, Text: text, Level: level.Proto()},
	}}
}

func edit(id string, change *leapmuxv1.MemoryTextEdit) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Edit{Edit: change}}
}

func newTitle(id, title string) *leapmuxv1.MemoryEntryChange {
	return edit(id, &leapmuxv1.MemoryTextEdit{Title: &title})
}

func newText(id, text string) *leapmuxv1.MemoryEntryChange {
	return edit(id, &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_FullText{FullText: text}})
}

func replace(id, oldText, with string) *leapmuxv1.MemoryEntryChange {
	return edit(id, &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_Replacement{
		Replacement: &leapmuxv1.MemoryTextReplacement{OldText: oldText, NewText: with},
	}})
}

func appendText(id, text string) *leapmuxv1.MemoryEntryChange {
	return edit(id, &leapmuxv1.MemoryTextEdit{Text: &leapmuxv1.MemoryTextEdit_Append{Append: text}})
}

func move(id string, to Level) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: to.Proto()}}
}

func remove(id string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Delete{Delete: &emptypb.Empty{}}}
}

func undo(id string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}}}
}

func restore(id, changeID string) *leapmuxv1.MemoryEntryChange {
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_RestoreChangeId{RestoreChangeId: changeID}}
}

const longPassage = "Retry tests use a fake clock from quartz.NewMock, and they never sleep."

func passage(id, taskID string, change func(*leapmuxv1.MemoryFilePassage)) *leapmuxv1.MemoryEntryChange {
	p := &leapmuxv1.MemoryFilePassage{RepositoryKey: repoLevel.ID, Path: "AGENTS.md", Passage: longPassage, Branch: "docs"}
	if change != nil {
		change(p)
	}
	return &leapmuxv1.MemoryEntryChange{EntryId: id, Change: &leapmuxv1.MemoryEntryChange_SetPassage{
		SetPassage: &leapmuxv1.MemoryPassageReport{Passage: p, TaskId: taskID},
	}}
}

// seen states the version that the caller read.
func seen(change *leapmuxv1.MemoryEntryChange, changeID string) *leapmuxv1.MemoryEntryChange {
	change.ExpectedChangeId = changeID
	return change
}

// branchOrigin is an open branch of the repository of the agent.
func branchOrigin(branch, commit string) *leapmuxv1.MemoryOrigin {
	return &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID, Branch: branch, Commit: commit}
}

func mainOrigin(commit string) *leapmuxv1.MemoryOrigin {
	return &leapmuxv1.MemoryOrigin{RepositoryKey: repoLevel.ID, Branch: "main", Commit: commit, DefaultBranch: true}
}

// agentAt is the agent that changes an entry from a checkout.
func agentAt(id string, origin *leapmuxv1.MemoryOrigin) Actor {
	actor := codexAgent
	actor.Origins = map[string]*leapmuxv1.MemoryOrigin{id: origin}
	return actor
}

func (s *store) origin(id string) *leapmuxv1.MemoryOrigin { return s.get(id).Entry().GetOrigin() }

func (s *store) statedAt(id string) time.Time { return s.get(id).Entry().GetStatedAt().AsTime() }
