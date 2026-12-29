package storetest

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// seedWorkspaceSection returns the ID of the one section of sectionType that userID has.
func seedWorkspaceSection(t *testing.T, st store.Store, userID string, sectionType leapmuxv1.SectionType) string {
	t.Helper()
	sectionID := id.Generate()
	require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: userid.MustNew(userID), Name: sectionType.String(), Position: "a",
		SectionType: sectionType, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	return sectionID
}

func (s *Suite) testWorkspaces(t *testing.T) {
	t.Run("an ID belongs to one workspace, whoever asks", func(t *testing.T) {
		st := s.NewStore(t)
		owner, other := SeedUser(t, st, "workspace-id-owner"), SeedUser(t, st, "workspace-id-other")
		workspaceID := SeedWorkspace(t, st, owner.ID)
		create := func(ownerID string) error {
			return st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
				ID: workspaceID, OwnerUserID: userid.MustNew(ownerID), RootNodeID: id.Generate(),
			})
		}
		require.ErrorIs(t, create(owner.ID), store.ErrConflict)
		require.ErrorIs(t, create(other.ID), store.ErrConflict)

		workspace, err := st.Workspaces().GetByID(ctx, workspaceID)
		require.NoError(t, err)
		assert.Equal(t, owner.ID, workspace.OwnerUserID)

		_, err = st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: workspaceID, OwnerUserID: userid.MustNew(owner.ID)})
		require.NoError(t, err)
		require.ErrorIs(t, create(owner.ID), store.ErrConflict, "a deleted workspace keeps its ID")
	})

	t.Run("a pin persists and needs the owner", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "workspace-pin-owner")
		workspaceID := SeedWorkspace(t, st, owner.ID)
		pin := func(ownerID string, pinned bool) {
			t.Helper()
			_, err := st.Workspaces().SetPinned(ctx, store.SetWorkspacePinnedParams{ID: workspaceID, OwnerUserID: userid.MustNew(ownerID), Pinned: pinned})
			require.NoError(t, err)
		}
		pinned := func() bool {
			t.Helper()
			workspace, err := st.Workspaces().GetByID(ctx, workspaceID)
			require.NoError(t, err)
			return workspace.Pinned
		}
		require.False(t, pinned())
		pin(owner.ID, true)
		require.True(t, pinned())
		pin("another-user", false)
		require.True(t, pinned())
		pin(owner.ID, false)
		require.False(t, pinned())
		n, err := st.Workspaces().SetPinned(ctx, store.SetWorkspacePinnedParams{ID: workspaceID, OwnerUserID: userid.UserID{}, Pinned: true})
		require.NoError(t, err)
		require.Zero(t, n, "a zero caller id reaches nothing")

		createdPinned := id.Generate()
		require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID: createdPinned, OwnerUserID: userid.MustNew(owner.ID), Pinned: true, RootNodeID: id.Generate(),
		}))
		workspace, err := st.Workspaces().GetByID(ctx, createdPinned)
		require.NoError(t, err)
		require.True(t, workspace.Pinned)
	})

	t.Run("a workspace says whether it is for an Automation", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "automation-owner").ID)
		for _, forAutomation := range []bool{false, true} {
			workspaceID := id.Generate()
			require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
				ID: workspaceID, OwnerUserID: owner, ForAutomation: forAutomation, RootNodeID: id.Generate(),
			}))
			workspace, err := st.Workspaces().GetByID(ctx, workspaceID)
			require.NoError(t, err)
			assert.Equal(t, forAutomation, workspace.ForAutomation)
		}
	})

	t.Run("the archived workspaces have their own list, in the order of the sidebar", func(t *testing.T) {
		st := s.NewStore(t)
		owner, other := SeedUser(t, st, "workspace-archive-owner"), SeedUser(t, st, "workspace-archive-other")
		uid := userid.MustNew(owner.ID)
		active := seedWorkspaceSection(t, st, owner.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
		archive := seedWorkspaceSection(t, st, owner.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
		otherArchive := seedWorkspaceSection(t, st, other.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
		place := func(ownerID, workspaceID, sectionID, position string) {
			t.Helper()
			require.NoError(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
				UserID: userid.MustNew(ownerID), WorkspaceID: workspaceID, SectionID: sectionID, Position: position,
			}))
		}

		// 50 archived workspaces. Several of them share a position, as two clients can
		// give.
		var want []string
		byPosition := map[string][]string{}
		for i := range 50 {
			workspaceID := SeedWorkspace(t, st, owner.ID)
			position := fmt.Sprintf("b%02d", i/4)
			place(owner.ID, workspaceID, archive, position)
			byPosition[position] = append(byPosition[position], workspaceID)
		}
		for _, position := range slices.Sorted(maps.Keys(byPosition)) {
			want = append(want, slices.Sorted(slices.Values(byPosition[position]))...)
		}
		inSection := SeedWorkspace(t, st, owner.ID)
		place(owner.ID, inSection, active, "a")
		unplaced := SeedWorkspace(t, st, owner.ID)
		foreign := SeedWorkspace(t, st, other.ID)
		place(other.ID, foreign, otherArchive, "a")
		deleted := SeedWorkspace(t, st, owner.ID)
		place(owner.ID, deleted, archive, "a")
		_, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: deleted, OwnerUserID: uid})
		require.NoError(t, err)

		ids := func(workspaces []store.Workspace) []string {
			return store.MapSlice(workspaces, func(workspace store.Workspace) string { return workspace.ID })
		}
		rows, err := st.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{UserID: uid})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{inSection, unplaced}, ids(rows))
		rows, err = st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{UserID: uid})
		require.NoError(t, err)
		assert.ElementsMatch(t, append(slices.Clone(want), inSection, unplaced), ids(rows))

		for _, limit := range []int64{1, 7, 25, 49, 50, 51} {
			var got []string
			params := store.ListArchivedWorkspacesParams{UserID: uid, Limit: limit}
			for {
				page, err := st.Workspaces().ListArchived(ctx, params)
				require.NoError(t, err)
				require.LessOrEqual(t, int64(len(page.Rows)), limit)
				got = append(got, ids(page.Rows)...)
				if page.NextCursor == "" {
					break
				}
				require.Len(t, page.Rows, int(limit), "only the last page is short")
				params.Cursor = page.NextCursor
			}
			assert.Equal(t, want, got, "limit %d", limit)
		}

		// An ID prefix and a whole ID narrow both lists.
		page, err := st.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{UserID: uid, IDPrefix: want[3], Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, want[3:4], ids(page.Rows))
		page, err = st.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{UserID: uid, IDPrefix: want[3][:20], Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, want[3:4], ids(page.Rows))
		page, err = st.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{UserID: uid, IDPrefix: inSection, Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, page.Rows, "an active workspace is not in the archive")
		rows, err = st.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{UserID: uid, IDPrefix: inSection[:20]})
		require.NoError(t, err)
		assert.Equal(t, []string{inSection}, ids(rows))
		rows, err = st.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{UserID: uid, IDPrefix: want[3]})
		require.NoError(t, err)
		assert.Empty(t, rows)

		// A prefix lists by ID, whatever order the workspaces were created in.
		prefix := id.Generate()[:id.GeneratedLength-1]
		for _, last := range []string{"b", "c", "a"} {
			require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
				ID: prefix + last, OwnerUserID: uid, RootNodeID: id.Generate(),
			}))
		}
		rows, err = st.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{UserID: uid, IDPrefix: prefix})
		require.NoError(t, err)
		assert.Equal(t, []string{prefix + "a", prefix + "b", prefix + "c"}, ids(rows))

		// A zero caller id lists nothing, and a malformed cursor is an error.
		page, err = st.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, page.Rows)
		rows, err = st.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{})
		require.NoError(t, err)
		assert.Empty(t, rows)
		for _, cursor := range []string{"b01", "b01_"} {
			_, err = st.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{UserID: uid, Limit: 10, Cursor: cursor})
			require.ErrorIs(t, err, store.ErrInvalidCursor, cursor)
		}
	})

	t.Run("reservations expire and can be consumed once", func(t *testing.T) {
		st := s.NewStore(t)
		ws := st.Workspaces()
		uid := userid.MustNew(SeedUser(t, st, "pin-owner").ID)
		other := userid.MustNew(SeedUser(t, st, "other-owner").ID)
		live := store.PinReservation{OwnerUserID: uid, WorkerID: "worker", PinID: "live", ExpiresMS: 1 << 40}
		expired := store.PinReservation{OwnerUserID: uid, WorkerID: "worker", PinID: "expired", ExpiresMS: 100}
		require.NoError(t, ws.ReservePin(ctx, live))
		require.ErrorIs(t, ws.ReservePin(ctx, live), store.ErrConflict)
		require.NoError(t, ws.ReservePin(ctx, expired))
		pins, err := ws.LivePinReservations(ctx, uid, "worker", nil, 100)
		require.NoError(t, err)
		require.Empty(t, pins)
		ids := []string{"expired", "live", "unknown"}
		pins, err = ws.LivePinReservations(ctx, uid, "worker", ids, 100)
		require.NoError(t, err)
		assert.Equal(t, []string{"live"}, pins)
		pins, err = ws.LivePinReservations(ctx, other, "worker", ids, 100)
		require.NoError(t, err)
		require.Empty(t, pins)
		pins, err = ws.LivePinReservations(ctx, uid, "other", ids, 100)
		require.NoError(t, err)
		require.Empty(t, pins)
		consume := func(p store.PinReservation, want bool) {
			t.Helper()
			got, err := ws.ConsumePin(ctx, p)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		}
		consume(expired, false)
		consume(live, false)
		live.ExpiresMS = 100
		wrong := live
		wrong.OwnerUserID = other
		consume(wrong, false)
		wrong = live
		wrong.WorkerID = "other"
		consume(wrong, false)
		otherExpired := store.PinReservation{OwnerUserID: other, WorkerID: "worker", PinID: "other-expired", ExpiresMS: 100}
		require.NoError(t, ws.ReservePin(ctx, otherExpired))
		// ExpirePinReservationsByIDs expires only matching (owner, worker, pinIDs).
		scopedCount, err := ws.ExpirePinReservationsByIDs(ctx, uid, "worker", []string{"expired", "live", "other-expired"}, 100)
		require.NoError(t, err)
		assert.EqualValues(t, 1, scopedCount)
		// Global Cleanup().ExpirePinReservations reaps the remaining expired pin.
		expiredCount, err := st.Cleanup().ExpirePinReservations(ctx, 100)
		require.NoError(t, err)
		assert.EqualValues(t, 1, expiredCount)
		_, err = ws.ExpirePinReservationsByIDs(ctx, userid.UserID{}, "worker", ids, 100)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		expired.ExpiresMS = 0
		consume(expired, false)
		consume(live, true)
		consume(live, false)
		require.ErrorIs(t, ws.ReservePin(ctx, store.PinReservation{}), store.ErrInvalidArgument)
		_, err = ws.ConsumePin(ctx, store.PinReservation{})
		require.ErrorIs(t, err, store.ErrInvalidArgument)
		_, err = ws.LivePinReservations(ctx, userid.UserID{}, "worker", ids, 100)
		require.ErrorIs(t, err, store.ErrInvalidArgument)
	})
	// Every ownership predicate here is a `WHERE owner_user_id = ?` bind, and a
	// zero caller id unwraps to "" -- which does NOT fail to match, it matches
	// every blank-owner row. TWO independent things stop that, and this pins
	// both so neither can be dropped on the assumption the other still holds:
	//
	//  1. No blank-owner row can exist to be matched. owner_user_id is
	//     `NOT NULL REFERENCES users(id)`, and CreateUserParams.Validate now
	//     refuses the blank users.id that is the only parent such a row could
	//     hang off. (The database still permits the shape via raw SQL, which is
	//     why 2 remains load-bearing rather than belt-and-braces.)
	//  2. The gates refuse the zero bind before the query runs, so a zero
	//     caller reaches nothing -- including rows owned by someone real.
	t.Run("a blank workspace owner is unrepresentable and a zero caller reaches nothing", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "ws-zeroid-owner")
		realWS := SeedWorkspace(t, st, owner.ID)

		// The seam, closed at its source.
		require.ErrorIs(t, st.Users().Create(ctx, store.CreateUserParams{
			ID: "", Username: "ws-blank-id-user",
			PasswordHash: "h", DisplayName: "Blank", FirstCredentialExempt: true,
		}), store.ErrInvalidArgument,
			"a blank users.id is the parent key every blank-owner row needs")

		// And therefore closed for the child row too: with no blank-id parent,
		// the FK has nothing to point at.
		require.Error(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID: "ws-blank-owner-gate", OwnerUserID: userid.UserID{}, RootNodeID: "root-blank",
		}), "a blank-owner workspace has no parent user row to reference")
		// Empty workspace IDs must be rejected by the schema CHECK constraint
		// so child tables (layout_nodes, layout_tabs, etc.) cannot hold empty
		// workspace_id values via foreign keys.
		require.Error(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID: "", OwnerUserID: userid.MustNew(owner.ID), RootNodeID: "root-blank",
		}), "a blank workspace id must be rejected by the schema")

		// The gate assertions below target the REAL owner's workspace, not a
		// blank-owner one. That is what keeps them non-vacuous now that no
		// blank-owner row can exist: if a gate stopped binding the owner at all,
		// the zero caller would reach realWS and each assertion would fail.
		list, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.UserID{},
		})
		require.NoError(t, err)
		assert.Empty(t, list, "a zero caller id must list nothing, not every workspace")

		n, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID: realWS, OwnerUserID: userid.UserID{},
		})
		require.NoError(t, err)
		assert.Zero(t, n, "a zero caller id must not delete someone else's workspace")

		_, err = st.Workspaces().GetByID(ctx, realWS)
		require.NoError(t, err, "the refused deletion must not have landed")

		// Control: the gate still WORKS for a real owner, so the refusals above
		// are not the gate simply denying everything.
		list, err = st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(owner.ID),
		})
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, realWS, list[0].ID)
	})

	t.Run("create and get by id", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-user")
		wsID := SeedWorkspace(t, st, user.ID)

		ws, err := st.Workspaces().GetByID(ctx, wsID)
		require.NoError(t, err)
		assert.Equal(t, wsID, ws.ID)
		assert.Equal(t, user.ID, ws.OwnerUserID)
		assert.False(t, ws.CreatedAt.IsZero())
		assert.Nil(t, ws.DeletedAt)
	})

	t.Run("get by id not found", func(t *testing.T) {
		st := s.NewStore(t)
		_, err := st.Workspaces().GetByID(ctx, "nonexistent")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("list by ids", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-byid-user")
		wsA := SeedWorkspace(t, st, user.ID)
		wsB := SeedWorkspace(t, st, user.ID)
		wsDeleted := SeedWorkspace(t, st, user.ID)
		_, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          wsDeleted,
			OwnerUserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)

		got, err := st.Workspaces().ListByIDs(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, got)

		got, err = st.Workspaces().ListByIDs(ctx, []string{wsA, wsB, wsDeleted, "missing-ws"})
		require.NoError(t, err)
		ids := make(map[string]struct{}, len(got))
		for _, ws := range got {
			ids[ws.ID] = struct{}{}
		}
		assert.Contains(t, ids, wsA)
		assert.Contains(t, ids, wsB)
		assert.NotContains(t, ids, wsDeleted, "soft-deleted workspaces should be excluded")
		assert.NotContains(t, ids, "missing-ws")
	})

	t.Run("list accessible", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-list-user")
		SeedWorkspace(t, st, user.ID)
		SeedWorkspace(t, st, user.ID)

		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		assert.Len(t, workspaces, 2)
	})

	// Tiebreaker: workspaces with identical created_at must come back in
	// a deterministic order across refreshes. ListAccessible orders by
	// (created_at DESC, id DESC) — created_at is only millisecond-
	// precision and rapid-fire seeding (or batch ops) easily ties two
	// rows in the same ms. Without the `id` tiebreaker the planner picks
	// its own order, so the sidebar shuffled workspaces on every page
	// refresh.
	t.Run("list accessible stable order on created_at ties", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-order-user")
		// Seed in a tight loop so at least some pairs share a millisecond.
		// We don't rely on hitting the tie path on every iteration —
		// instead we assert the result matches the explicit
		// (created_at DESC, id DESC) sort the SQL promises.
		const N = 8
		seeded := make([]string, 0, N)
		for range N {
			seeded = append(seeded, SeedWorkspace(t, st, user.ID))
		}

		first, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		require.Len(t, first, N)

		// Pin the SQL contract: ORDER BY created_at DESC, id DESC.
		for i := 0; i+1 < len(first); i++ {
			a, b := first[i], first[i+1]
			switch {
			case a.CreatedAt.Equal(b.CreatedAt):
				assert.Greaterf(t, a.ID, b.ID,
					"tie on created_at must break by id DESC (got %q then %q at %v)",
					a.ID, b.ID, a.CreatedAt)
			default:
				assert.Truef(t, a.CreatedAt.After(b.CreatedAt),
					"created_at must be non-increasing (got %v then %v)", a.CreatedAt, b.CreatedAt)
			}
		}

		// Multiple calls return the same order regardless of any planner
		// caching, ANALYZE state, or repeated DISTINCT evaluation.
		for trial := range 3 {
			got, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
				UserID: userid.MustNew(user.ID),
			})
			require.NoError(t, err)
			require.Len(t, got, N)
			for i := range got {
				assert.Equalf(t, first[i].ID, got[i].ID,
					"trial %d position %d: ListAccessible order changed across calls", trial, i)
			}
		}

		// Every seeded id is in the result (sanity, distinct from order).
		gotIDs := make(map[string]struct{}, len(first))
		for _, ws := range first {
			gotIDs[ws.ID] = struct{}{}
		}
		for _, want := range seeded {
			assert.Contains(t, gotIDs, want)
		}
	})

	t.Run("soft delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-del-user")
		wsID := SeedWorkspace(t, st, user.ID)

		n, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          wsID,
			OwnerUserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		// GetByID should not return soft-deleted workspaces.
		_, err = st.Workspaces().GetByID(ctx, wsID)
		assert.ErrorIs(t, err, store.ErrNotFound)

		// GetByIDIncludeDeleted should still return it.
		ws, err := st.Workspaces().GetByIDIncludeDeleted(ctx, wsID)
		require.NoError(t, err)
		assert.NotNil(t, ws.DeletedAt)
	})

	t.Run("soft delete all by user", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-delall-user")
		ws1 := SeedWorkspace(t, st, user.ID)
		ws2 := SeedWorkspace(t, st, user.ID)

		err := st.Workspaces().SoftDeleteAllByUser(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)

		for _, wsID := range []string{ws1, ws2} {
			ws, err := st.Workspaces().GetByIDIncludeDeleted(ctx, wsID)
			require.NoError(t, err)
			assert.NotNil(t, ws.DeletedAt)
		}
	})

	t.Run("non-owner sees nothing in accessible list", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "ws-own-owner")
		other := SeedUser(t, st, "ws-own-other")
		wsID := SeedWorkspace(t, st, owner.ID)

		// Workspace access is owner-only: another user
		// never sees someone else's workspace.
		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(other.ID),
		})
		require.NoError(t, err)
		assert.Empty(t, workspaces)

		// The owner does.
		workspaces, err = st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(owner.ID),
		})
		require.NoError(t, err)
		require.Len(t, workspaces, 1)
		assert.Equal(t, wsID, workspaces[0].ID)
	})

	t.Run("soft deleted not in accessible list", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-acclist-user")
		aliveID := SeedWorkspace(t, st, user.ID)
		delID := SeedWorkspace(t, st, user.ID)

		_, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          delID,
			OwnerUserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)

		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		require.Len(t, workspaces, 1)
		assert.Equal(t, aliveID, workspaces[0].ID)
	})

	t.Run("list accessible empty", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-empty-user")

		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		require.NotNil(t, workspaces)
		assert.Empty(t, workspaces)
	})

	t.Run("soft delete already deleted", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-deldel-user")
		wsID := SeedWorkspace(t, st, user.ID)

		n, err := st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          wsID,
			OwnerUserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		// The deleted_at IS NULL guard makes the second soft-delete match zero rows on
		// EVERY dialect (MySQL is configured with ClientFoundRows=true, so it too
		// reports matched -- not changed -- rows). A concurrent delete that lost
		// the race therefore sees rows-affected == 0, which the service maps to
		// NotFound instead of reporting success for a workspace the winner
		// already deleted.
		n, err = st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          wsID,
			OwnerUserID: userid.MustNew(user.ID),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(0), n, "second soft-delete must match zero rows on every dialect")

		// The workspace should still be soft-deleted.
		_, err = st.Workspaces().GetByID(ctx, wsID)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("soft delete all by user empty", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-delall-empty-user")

		// Should be a no-op when user has no workspaces.
		err := st.Workspaces().SoftDeleteAllByUser(ctx, userid.MustNew(user.ID))
		require.NoError(t, err)
	})

	t.Run("get by id include deleted returns non-deleted workspace", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "ws-incl-nondel-user")
		wsID := SeedWorkspace(t, st, user.ID)

		ws, err := st.Workspaces().GetByIDIncludeDeleted(ctx, wsID)
		require.NoError(t, err)
		assert.Equal(t, wsID, ws.ID)
		assert.Nil(t, ws.DeletedAt)
	})

	t.Run("soft delete all by user does not affect other users", func(t *testing.T) {
		st := s.NewStore(t)
		userA := SeedUser(t, st, "ws-sdabu-userA")
		userB := SeedUser(t, st, "ws-sdabu-userB")
		SeedWorkspace(t, st, userA.ID)
		bWS := SeedWorkspace(t, st, userB.ID)

		err := st.Workspaces().SoftDeleteAllByUser(ctx, userid.MustNew(userA.ID))
		require.NoError(t, err)

		// B's workspace should be untouched.
		ws, err := st.Workspaces().GetByID(ctx, bWS)
		require.NoError(t, err)
		assert.Nil(t, ws.DeletedAt)
	})

	t.Run("list accessible returns owned workspaces", func(t *testing.T) {
		st := s.NewStore(t)
		owner := SeedUser(t, st, "iso-owner")
		other := SeedUser(t, st, "iso-other")
		wsOwned := SeedWorkspace(t, st, owner.ID)
		SeedWorkspace(t, st, other.ID)

		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userid.MustNew(owner.ID),
		})
		require.NoError(t, err)
		require.Len(t, workspaces, 1)
		assert.Equal(t, wsOwned, workspaces[0].ID)
	})

	t.Run("ExpirePinReservationsByIDs scopes by owner, worker, ids, and exact cutoff boundary", func(t *testing.T) {
		st := s.NewStore(t)
		alice := SeedUser(t, st, "pin-scope-alice")
		bob := SeedUser(t, st, "pin-scope-bob")
		aliceUID := userid.MustNew(alice.ID)
		bobUID := userid.MustNew(bob.ID)

		const cutoffMS int64 = 10_000
		require.NoError(t, st.Workspaces().ReservePin(ctx, store.PinReservation{
			OwnerUserID: aliceUID, WorkerID: "w1", PinID: "expired-before", ExpiresMS: cutoffMS - 1,
		}))
		require.NoError(t, st.Workspaces().ReservePin(ctx, store.PinReservation{
			OwnerUserID: aliceUID, WorkerID: "w1", PinID: "expired-at-cutoff", ExpiresMS: cutoffMS,
		}))
		require.NoError(t, st.Workspaces().ReservePin(ctx, store.PinReservation{
			OwnerUserID: aliceUID, WorkerID: "w1", PinID: "live-after", ExpiresMS: cutoffMS + 1,
		}))
		require.NoError(t, st.Workspaces().ReservePin(ctx, store.PinReservation{
			OwnerUserID: bobUID, WorkerID: "w1", PinID: "bob-expired", ExpiresMS: cutoffMS - 1,
		}))

		// Empty pinIDs is a no-op.
		n, err := st.Workspaces().ExpirePinReservationsByIDs(ctx, aliceUID, "w1", nil, cutoffMS)
		require.NoError(t, err)
		assert.Zero(t, n)

		// Only Alice's requested expired rows (<= cutoffMS) are deleted; live row
		// and Bob's expired row survive.
		n, err = st.Workspaces().ExpirePinReservationsByIDs(ctx, aliceUID, "w1",
			[]string{"expired-before", "expired-at-cutoff", "live-after", "bob-expired"}, cutoffMS)
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)

		// Alice's live row still exists.
		live, err := st.Workspaces().LivePinReservations(ctx, aliceUID, "w1",
			[]string{"expired-before", "expired-at-cutoff", "live-after"}, cutoffMS)
		require.NoError(t, err)
		assert.Equal(t, []string{"live-after"}, live)

		// Bob's expired row is untouched (verifiable via ConsumePin with cutoff 0).
		consumed, err := st.Workspaces().ConsumePin(ctx, store.PinReservation{
			OwnerUserID: bobUID, WorkerID: "w1", PinID: "bob-expired", ExpiresMS: 0,
		})
		require.NoError(t, err)
		assert.True(t, consumed, "ExpirePinReservationsByIDs must never delete another user's expired pin")
	})

}
