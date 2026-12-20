package storetest

import (
	"testing"

	"github.com/leapmux/leapmux/internal/util/userid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *Suite) testWorkspaceSections(t *testing.T) {
	t.Run("create and get by id", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-user")

		secID := id.Generate()
		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          secID,
			UserID:      userid.MustNew(user.ID),
			Name:        "In Progress",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
		require.NoError(t, err)

		sec, err := st.WorkspaceSections().GetByID(ctx, secID)
		require.NoError(t, err)
		assert.Equal(t, secID, sec.ID)
		assert.Equal(t, user.ID, sec.UserID)
		assert.Equal(t, "In Progress", sec.Name)
		assert.Equal(t, "a0", sec.Position)
		assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, sec.SectionType)
		assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, sec.Sidebar)
		assert.False(t, sec.CreatedAt.IsZero())
	})

	// An unset Go field holds the UNSPECIFIED zero, and no section is of no
	// type or on no sidebar, so the column CHECKs refuse it.
	t.Run("create refuses SECTION_TYPE_UNSPECIFIED", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-no-type-user")

		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          id.Generate(),
			UserID:      userid.MustNew(user.ID),
			Name:        "Untyped",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_UNSPECIFIED,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
		assert.Error(t, err)
	})

	t.Run("create refuses SIDEBAR_UNSPECIFIED", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-no-sidebar-user")

		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          id.Generate(),
			UserID:      userid.MustNew(user.ID),
			Name:        "Nowhere",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_UNSPECIFIED,
		})
		assert.Error(t, err)
	})

	t.Run("get by id not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.WorkspaceSections().GetByID(ctx, "nonexistent")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list by user id", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-list-user")

		for i, sectionType := range []leapmuxv1.SectionType{leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED} {
			err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
				ID:          id.Generate(),
				UserID:      userid.MustNew(user.ID),
				Name:        sectionType.String(),
				Position:    string(rune('a'+i)) + "0",
				SectionType: sectionType,
				Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
			})
			require.NoError(t, err)
		}

		sections, err := st.WorkspaceSections().ListByUserID(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)
		assert.Len(t, sections, 2)
	})

	t.Run("update default name", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-default-name-user")
		owner := userid.MustNew(user.ID)

		builtInID := id.Generate()
		require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          builtInID,
			UserID:      owner,
			Name:        "To-dos",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_TODOS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_RIGHT,
		}))

		// Updates a built-in section's name.
		require.NoError(t, st.WorkspaceSections().UpdateDefaultName(ctx, store.UpdateDefaultWorkspaceSectionNameParams{
			ID:     builtInID,
			UserID: owner,
			Name:   "Goals & To-dos",
		}))
		sec, err := st.WorkspaceSections().GetByID(ctx, builtInID)
		require.NoError(t, err)
		assert.Equal(t, "Goals & To-dos", sec.Name)

		// Wrong user is a no-op.
		require.NoError(t, st.WorkspaceSections().UpdateDefaultName(ctx, store.UpdateDefaultWorkspaceSectionNameParams{
			ID:     builtInID,
			UserID: userid.MustNew("other-user"),
			Name:   "Hacked",
		}))
		sec, err = st.WorkspaceSections().GetByID(ctx, builtInID)
		require.NoError(t, err)
		assert.Equal(t, "Goals & To-dos", sec.Name)

		// Unminted user ID is rejected.
		err = st.WorkspaceSections().UpdateDefaultName(ctx, store.UpdateDefaultWorkspaceSectionNameParams{
			ID:     builtInID,
			UserID: userid.UserID{},
			Name:   "Rejected",
		})
		assert.ErrorIs(t, err, store.ErrInvalidArgument)
	})

	t.Run("update position", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-pos-user")

		secID := id.Generate()
		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          secID,
			UserID:      userid.MustNew(user.ID),
			Name:        "Movable",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
		require.NoError(t, err)

		err = st.WorkspaceSections().UpdatePosition(ctx, store.UpdateWorkspaceSectionPositionParams{
			ID:       secID,
			UserID:   userid.MustNew(user.ID),
			Position: "z0",
		})
		require.NoError(t, err)

		sec, err := st.WorkspaceSections().GetByID(ctx, secID)
		require.NoError(t, err)
		assert.Equal(t, "z0", sec.Position)
	})

	t.Run("update sidebar position", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-sidebar-user")

		secID := id.Generate()
		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          secID,
			UserID:      userid.MustNew(user.ID),
			Name:        "Sidebar Move",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
		require.NoError(t, err)

		err = st.WorkspaceSections().UpdateSidebarPosition(ctx, store.UpdateWorkspaceSectionSidebarPositionParams{
			ID:       secID,
			UserID:   userid.MustNew(user.ID),
			Sidebar:  leapmuxv1.Sidebar_SIDEBAR_RIGHT,
			Position: "m0",
		})
		require.NoError(t, err)

		sec, err := st.WorkspaceSections().GetByID(ctx, secID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, sec.Sidebar)
		assert.Equal(t, "m0", sec.Position)
	})

	t.Run("list by user id empty", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-listempty-user")

		sections, err := st.WorkspaceSections().ListByUserID(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)
		require.NotNil(t, sections)
		assert.Empty(t, sections)
	})

	t.Run("update sidebar position wrong user", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-sbwrong-user")

		secID := id.Generate()
		err := st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          secID,
			UserID:      userid.MustNew(user.ID),
			Name:        "SB Wrong",
			Position:    "a0",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
		require.NoError(t, err)

		// UpdateSidebarPosition with wrong user should be a no-op.
		err = st.WorkspaceSections().UpdateSidebarPosition(ctx, store.UpdateWorkspaceSectionSidebarPositionParams{
			ID:       secID,
			UserID:   userid.MustNew("other-user"),
			Sidebar:  leapmuxv1.Sidebar_SIDEBAR_RIGHT,
			Position: "z0",
		})
		require.NoError(t, err)

		// Verify it didn't change.
		sec, err := st.WorkspaceSections().GetByID(ctx, secID)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, sec.Sidebar)
		assert.Equal(t, "a0", sec.Position)
	})

	t.Run("a default section type cannot be duplicated for one user", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "wsec-dupe-user")
		owner := userid.MustNew(user.ID)

		create := func(id string, sectionType leapmuxv1.SectionType) error {
			return st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
				ID:          id,
				UserID:      owner,
				Name:        "In progress",
				Position:    "n",
				SectionType: sectionType,
				Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
			})
		}

		require.NoError(t, create("wsec-dupe-1", leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS))
		require.ErrorIs(t, create("wsec-dupe-2", leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS), store.ErrConflict,
			"a second section of the same default type must be rejected as ErrConflict")

		// A DIFFERENT default type is fine, and so is a second user's.
		require.NoError(t, create("wsec-dupe-3", leapmuxv1.SectionType_SECTION_TYPE_FILES))
		other := SeedUser(t, st, "wsec-dupe-other")
		require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID:          "wsec-dupe-4",
			UserID:      userid.MustNew(other.ID),
			Name:        "In progress",
			Position:    "n",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		}))
	})
}
