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
	renamed     []store.RenameWorkspaceSectionParams
	errFn       func(p store.CreateWorkspaceSectionParams) error
	renameErrFn func(p store.RenameWorkspaceSectionParams) error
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

func (f *fakeWorkspaceSectionStore) UpdateDefaultName(_ context.Context, p store.RenameWorkspaceSectionParams) error {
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
		{ID: "l1", UserID: "user-legacy", Name: "Needs attention", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l2", UserID: "user-legacy", Name: "In progress", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l3", UserID: "user-legacy", Name: "Archived", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "l4", UserID: "user-legacy", Name: "Workers", Position: "nnnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKERS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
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

func TestEnsureDefaults_AvoidsCollisionWithCustomSectionBetweenNeighbors(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-custom")
	var existing []store.WorkspaceSection
	for _, sec := range allSeededSections("user-custom") {
		if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS {
			continue
		}
		existing = append(existing, sec)
	}
	// Place a custom section on the right sidebar at the exact midpoint between
	// Files ("n") and Goals & To-dos ("nnn").
	customPos := lexorank.Mid("n", "nnn")
	existing = append(existing, store.WorkspaceSection{
		ID:          "custom-right",
		UserID:      "user-custom",
		Name:        "Custom",
		Position:    customPos,
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_RIGHT,
	})

	st, ws := newFakeSectionsStore(nil)
	changed, err := EnsureDefaults(t.Context(), st, owner, existing)
	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, ws.created, 1)

	art := ws.created[0]
	assert.Greater(t, art.Position, "n")
	assert.NotEqual(t, customPos, art.Position, "backfilled rank must not collide with an existing custom section")
	assert.Less(t, art.Position, customPos)
}

func TestEnsureDefaults_BackfillsFirstSectionAndAdjacentMissingDefaults(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-partial")
	existing := []store.WorkspaceSection{
		{ID: "l2", UserID: "user-partial", Name: "In progress", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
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
	require.Len(t, ws.created, 3)

	byType := make(map[leapmuxv1.SectionType]store.CreateWorkspaceSectionParams, len(ws.created))
	for _, c := range ws.created {
		byType[c.SectionType] = c
	}

	na := byType[leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION]
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, na.Sidebar)
	assert.Less(t, na.Position, "n", "Needs attention must sort before In progress")

	art := byType[leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS]
	todos := byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS]
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.Sidebar)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, todos.Sidebar)
	assert.Less(t, art.Position, todos.Position, "Artifacts must sort before Goals & To-dos")
	assert.Less(t, todos.Position, "n", "Goals & To-dos must sort before Background tasks")
}

func TestEnsureDefaults_BackfillAnchorsAvoidCollisionsWithCustomSections(t *testing.T) {
	t.Parallel()

	t.Run("inserts between a leading custom section and nextPos without colliding", func(t *testing.T) {
		t.Parallel()
		owner := userid.MustNew("user-leading-custom")
		// Drop Needs attention and place a custom section before In progress ("n").
		var existing []store.WorkspaceSection
		for _, sec := range allSeededSections("user-leading-custom") {
			if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION {
				continue
			}
			existing = append(existing, sec)
		}
		leadingPos := lexorank.Mid("", "n")
		existing = append(existing, store.WorkspaceSection{
			ID:          "custom-top",
			UserID:      "user-leading-custom",
			Name:        "Pinned",
			Position:    leadingPos,
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		require.Len(t, ws.created, 1)

		na := ws.created[0]
		assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION, na.SectionType)
		assert.Greater(t, na.Position, leadingPos, "must not collide with leading custom section")
		assert.Less(t, na.Position, "nn", "must sort before In progress")
	})

	t.Run("appends after custom sections when no default anchor remains on that sidebar", func(t *testing.T) {
		t.Parallel()
		owner := userid.MustNew("user-moved-all-right")
		// Move every existing right-sidebar default to LEFT and omit Artifacts;
		// leave only a custom section on RIGHT.
		var existing []store.WorkspaceSection
		for _, sec := range allSeededSections("user-moved-all-right") {
			if sec.SectionType == leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS {
				continue
			}
			sec.Sidebar = leapmuxv1.Sidebar_SIDEBAR_LEFT
			existing = append(existing, sec)
		}
		existing = append(existing, store.WorkspaceSection{
			ID:          "custom-right-only",
			UserID:      "user-moved-all-right",
			Name:        "Right Custom",
			Position:    "p",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_RIGHT,
		})

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		require.Len(t, ws.created, 1)

		art := ws.created[0]
		assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS, art.SectionType)
		assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.Sidebar)
		assert.Greater(t, art.Position, "p", "must append after the existing custom section on that sidebar")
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

	t.Run("renames only drifted built-in sections and leaves custom sections untouched", func(t *testing.T) {
		t.Parallel()
		existing := allSeededSections("user-stale-names")
		for i := range existing {
			switch existing[i].SectionType {
			case leapmuxv1.SectionType_SECTION_TYPE_TODOS:
				existing[i].Name = "To-dos"
			case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS:
				existing[i].Name = "In Progress"
			default:
			}
		}
		existing = append(existing, store.WorkspaceSection{
			ID:          "custom-1",
			UserID:      "user-stale-names",
			Name:        "To-dos",
			Position:    "z",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})

		st, ws := newFakeSectionsStore(nil)
		changed, err := EnsureDefaults(t.Context(), st, owner, existing)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, ws.created)
		require.Len(t, ws.renamed, 2)
		assert.Equal(t, "In progress", ws.renamed[0].Name)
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
		ws.renameErrFn = func(store.RenameWorkspaceSectionParams) error { return boom }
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

	withCustom := append(append([]store.WorkspaceSection(nil), canonical...), store.WorkspaceSection{
		ID:          "custom-1",
		UserID:      "user-needs-defaults",
		Name:        "Work",
		Position:    "z",
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
	})
	assert.False(t, NeedsDefaults(withCustom), "extra custom sections must not trigger backfill")

	missingOne := canonical[1:]
	assert.True(t, NeedsDefaults(missingOne), "missing built-in default must trigger backfill")

	drifted := append([]store.WorkspaceSection(nil), canonical...)
	drifted[0].Name = "Old Name"
	assert.True(t, NeedsDefaults(drifted), "drifted built-in default name must trigger rename reconciliation")
}
