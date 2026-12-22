package sections

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type fakeSectionsStore struct {
	store.Store
	ws *fakeWorkspaceSectionStore
}

func (f *fakeSectionsStore) WorkspaceSections() store.WorkspaceSectionStore {
	return f.ws
}

type fakeWorkspaceSectionStore struct {
	store.WorkspaceSectionStore
	created     []store.CreateWorkspaceSectionParams
	renamed     []store.UpdateDefaultWorkspaceSectionNameParams
	errFn       func(p store.CreateWorkspaceSectionParams) error
	renameErrFn func(p store.UpdateDefaultWorkspaceSectionNameParams) error
}

func (f *fakeWorkspaceSectionStore) Create(_ context.Context, p store.CreateWorkspaceSectionParams) error {
	if f.errFn != nil {
		if err := f.errFn(p); err != nil {
			return err
		}
	}
	f.created = append(f.created, p)
	return nil
}

func (f *fakeWorkspaceSectionStore) UpdateDefaultName(_ context.Context, p store.UpdateDefaultWorkspaceSectionNameParams) error {
	if f.renameErrFn != nil {
		if err := f.renameErrFn(p); err != nil {
			return err
		}
	}
	f.renamed = append(f.renamed, p)
	return nil
}

func newFakeSectionsStore(errFn func(p store.CreateWorkspaceSectionParams) error) (*fakeSectionsStore, *fakeWorkspaceSectionStore) {
	ws := &fakeWorkspaceSectionStore{errFn: errFn}
	return &fakeSectionsStore{ws: ws}, ws
}

func allSeededSections(userID string) []store.WorkspaceSection {
	lastPos := map[leapmuxv1.Sidebar]string{}
	out := make([]store.WorkspaceSection, 0, len(defaults))
	for i, def := range defaults {
		pos := lexorank.First()
		if prev, ok := lastPos[def.sidebar]; ok {
			pos = lexorank.After(prev)
		}
		lastPos[def.sidebar] = pos
		out = append(out, store.WorkspaceSection{
			ID:          string(rune('a' + i)),
			UserID:      userID,
			Name:        def.name,
			Position:    pos,
			SectionType: def.sectionType,
			Sidebar:     def.sidebar,
		})
	}
	return out
}

func TestEnsureDefaults_NoOpWhenAllDefaultsPresent(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-1")
	st, ws := newFakeSectionsStore(nil)

	changed, err := EnsureDefaults(t.Context(), st, owner, allSeededSections("user-1"))
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, ws.created, "must perform zero writes when every default section exists")
	assert.Empty(t, ws.renamed, "must perform zero renames when every default name matches")
}

func TestEnsureDefaults_EmptyUserMatchesInitDefaults(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-empty")
	stInit, wsInit := newFakeSectionsStore(nil)
	require.NoError(t, InitDefaults(t.Context(), stInit, owner))

	stEnsure, wsEnsure := newFakeSectionsStore(nil)
	changed, err := EnsureDefaults(t.Context(), stEnsure, owner, nil)
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, wsEnsure.created, Count)

	for i := range wsInit.created {
		assert.Equal(t, wsInit.created[i].Name, wsEnsure.created[i].Name)
		assert.Equal(t, wsInit.created[i].SectionType, wsEnsure.created[i].SectionType)
		assert.Equal(t, wsInit.created[i].Sidebar, wsEnsure.created[i].Sidebar)
		assert.Equal(t, wsInit.created[i].Position, wsEnsure.created[i].Position)
	}
}

func TestEnsureDefaults_BackfillsMissingArtifactsBetweenFilesAndTodos(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-legacy")
	existing := []store.WorkspaceSection{
		{ID: "l2", UserID: "user-legacy", Name: "Workspaces", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l3", UserID: "user-legacy", Name: "Archived", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l4", UserID: "user-legacy", Name: "Workers", Position: "nnnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKERS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l5", UserID: "user-legacy", Name: "Usage", Position: "nnnnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_USAGE, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "r1", UserID: "user-legacy", Name: "Files", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_FILES, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
		{ID: "r2", UserID: "user-legacy", Name: "Goals & To-dos", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_TODOS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
		{ID: "r3", UserID: "user-legacy", Name: "Background tasks", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	}

	st, ws := newFakeSectionsStore(nil)
	changed, err := EnsureDefaults(t.Context(), st, owner, existing)
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, ws.created, 1)

	art := ws.created[0]
	assert.Equal(t, "Artifacts", art.Name)
	assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS, art.SectionType)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.Sidebar)
	assert.Greater(t, art.Position, "n", "Artifacts must sort after Files")
	assert.Less(t, art.Position, "nn", "Artifacts must sort before Goals & To-dos")
}

func TestEnsureDefaults_AvoidsCollisionWithMovedSectionBetweenNeighbors(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-moved")
	movedPos := lexorank.Mid("n", "nnn")
	var existing []store.WorkspaceSection
	for _, sec := range allSeededSections(owner.String()) {
		if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS {
			continue
		}
		if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKERS {
			sec.Sidebar = leapmuxv1.Sidebar_SIDEBAR_RIGHT
			sec.Position = movedPos
		}
		existing = append(existing, sec)
	}

	st, ws := newFakeSectionsStore(nil)
	changed, err := EnsureDefaults(t.Context(), st, owner, existing)
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, ws.created, 1)

	art := ws.created[0]
	assert.Greater(t, art.Position, "n")
	assert.NotEqual(t, movedPos, art.Position, "backfilled rank must not collide with an existing moved panel")
	assert.Less(t, art.Position, movedPos)
}

func TestEnsureDefaults_BackfillsFirstSectionAndAdjacentMissingDefaults(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-partial")
	existing := []store.WorkspaceSection{
		{ID: "l3", UserID: "user-partial", Name: "Archived", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l4", UserID: "user-partial", Name: "Workers", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKERS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		// Files moved to Left sidebar; Right only holds Background tasks.
		{ID: "r1", UserID: "user-partial", Name: "Files", Position: "nnnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_FILES, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "r4", UserID: "user-partial", Name: "Background tasks", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	}

	st, ws := newFakeSectionsStore(nil)
	changed, err := EnsureDefaults(t.Context(), st, owner, existing)
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, ws.created, 4)

	byType := make(map[leapmuxv1.SectionType]store.CreateWorkspaceSectionParams, len(ws.created))
	for _, c := range ws.created {
		byType[c.SectionType] = c
	}

	workspaces := byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS]
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, workspaces.Sidebar)
	assert.Less(t, workspaces.Position, "nn", "Workspaces must sort before Archived")

	usage := byType[leapmuxv1.SectionType_SECTION_TYPE_USAGE]
	assert.Equal(t, "Usage", usage.Name)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, usage.Sidebar)
	assert.Greater(t, usage.Position, "nnn", "Usage must sort after Workers")
	assert.Less(t, usage.Position, "nnnn", "Usage must sort before moved Files without colliding")

	art := byType[leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS]
	todos := byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS]
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.Sidebar)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, todos.Sidebar)
	assert.Less(t, art.Position, todos.Position, "Artifacts must sort before Goals & To-dos")
	assert.Less(t, todos.Position, "n", "Goals & To-dos must sort before Background tasks")
}

func TestEnsureDefaults_BackfillAnchorsAvoidCollisionsWithMovedSections(t *testing.T) {
	t.Parallel()

	t.Run("inserts between a leading moved panel and nextPos without colliding", func(t *testing.T) {
		t.Parallel()
		owner := userid.MustNew("user-leading-workers")
		leadingPos := lexorank.Mid("", "n")
		var existing []store.WorkspaceSection
		for _, sec := range allSeededSections(owner.String()) {
			if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
				continue
			}
			if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKERS {
				sec.Position = leadingPos
			}
			existing = append(existing, sec)
		}

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		require.Len(t, ws.created, 1)

		workspaces := ws.created[0]
		assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, workspaces.SectionType)
		assert.Greater(t, workspaces.Position, leadingPos, "must not collide with leading moved panel")
		assert.Less(t, workspaces.Position, "nn", "must sort before Archived")
	})

	t.Run("appends after moved panels when no default anchor remains on that sidebar", func(t *testing.T) {
		t.Parallel()
		owner := userid.MustNew("user-moved-all-right")
		// Only Workers remains on the right, with no original neighbors for Artifacts.
		var existing []store.WorkspaceSection
		for _, sec := range allSeededSections(owner.String()) {
			switch sec.SectionType {
			case leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS:
				continue
			case leapmuxv1.SectionType_SECTION_TYPE_WORKERS:
				sec.Sidebar = leapmuxv1.Sidebar_SIDEBAR_RIGHT
				sec.Position = "p"
			default:
				sec.Sidebar = leapmuxv1.Sidebar_SIDEBAR_LEFT
			}
			existing = append(existing, sec)
		}

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		require.Len(t, ws.created, 1)

		art := ws.created[0]
		assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS, art.SectionType)
		assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.Sidebar)
		assert.Greater(t, art.Position, "p", "must append after the existing moved panel on that sidebar")
	})
}

func TestEnsureDefaults_IgnoresConflictAndPropagatesOtherErrors(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-race")

	t.Run("ignores ErrConflict from concurrent backfill", func(t *testing.T) {
		t.Parallel()
		st, ws := newFakeSectionsStore(func(p store.CreateWorkspaceSectionParams) error {
			if p.SectionType == leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS {
				return store.ErrConflict
			}
			return nil
		})
		changed, err := EnsureDefaults(t.Context(), st, owner, nil)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Len(t, ws.created, Count-1)
	})

	t.Run("propagates non-conflict errors", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("disk full")
		st, _ := newFakeSectionsStore(func(p store.CreateWorkspaceSectionParams) error {
			if p.SectionType == leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS {
				return boom
			}
			return nil
		})
		changed, err := EnsureDefaults(t.Context(), st, owner, nil)
		require.ErrorIs(t, err, boom)
		assert.False(t, changed)
	})
}

func TestEnsureDefaults_SyncsStaleBuiltInNames(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-stale-names")

	t.Run("renames only drifted built-in sections", func(t *testing.T) {
		t.Parallel()
		existing := allSeededSections("user-stale-names")
		for i := range existing {
			switch existing[i].SectionType {
			case leapmuxv1.SectionType_SECTION_TYPE_TODOS:
				existing[i].Name = "To-dos"
			case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS:
				existing[i].Name = "In progress"
			default:
			}
		}

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, ws.created)
		require.Len(t, ws.renamed, 2)
		assert.Equal(t, "Workspaces", ws.renamed[0].Name)
		assert.Equal(t, "Goals & To-dos", ws.renamed[1].Name)
	})

	t.Run("propagates UpdateDefaultName error", func(t *testing.T) {
		t.Parallel()
		existing := allSeededSections("user-stale-names")
		for i := range existing {
			if existing[i].SectionType == leapmuxv1.SectionType_SECTION_TYPE_TODOS {
				existing[i].Name = "To-dos"
			}
		}

		boom := errors.New("write failed")
		st, ws := newFakeSectionsStore(nil)
		ws.renameErrFn = func(store.UpdateDefaultWorkspaceSectionNameParams) error { return boom }
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.ErrorIs(t, err, boom)
		assert.False(t, changed)
	})
}

func TestNeedsDefaults(t *testing.T) {
	t.Parallel()

	assert.True(t, NeedsDefaults(nil), "empty slice needs backfill")

	canonical := allSeededSections("user-needs-defaults")
	assert.False(t, NeedsDefaults(canonical), "canonical defaults need no backfill")

	missingOne := canonical[1:]
	assert.True(t, NeedsDefaults(missingOne), "missing built-in default must trigger backfill")

	drifted := append([]store.WorkspaceSection(nil), canonical...)
	drifted[0].Name = "Old Name"
	assert.True(t, NeedsDefaults(drifted), "drifted built-in default name must trigger rename reconciliation")
}
