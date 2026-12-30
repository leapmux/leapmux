package storetest

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testLayout(t *testing.T) {
	t.Run("workspace ranks and leaf revisions", func(t *testing.T) {
		st := s.NewStore(t)
		owner := userid.MustNew(SeedUser(t, st, "rank-owner").ID)
		other := userid.MustNew(SeedUser(t, st, "other-owner").ID)
		worker := SeedWorker(t, st, owner.String())
		a, b := SeedWorkspace(t, st, owner.String()), SeedWorkspace(t, st, owner.String())
		ls := st.Layout()
		for _, tile := range []string{"left", "right"} {
			for _, rev := range []uint64{1, 3} {
				require.NoError(t, ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{UserID: owner, NodeID: tile, WorkspaceID: a, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, LeafRev: rev}))
				node, err := ls.GetNode(ctx, owner, tile)
				require.NoError(t, err)
				assert.Equal(t, rev, node.LeafRev)
			}
			tab := store.UpsertLayoutTabParams{UserID: owner, TabID: tile, WorkspaceID: a, TileID: tile, WorkerID: worker.ID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, CreatedRev: 4, UpdatedRev: 4, Position: "n"}
			require.NoError(t, ls.UpsertTab(ctx, tab))
			tab.CreatedRev = 6
			require.NoError(t, ls.UpsertTab(ctx, tab))
			rank := store.UpdateTabRankParams{UserID: owner, WorkspaceID: a, TabID: tile, Position: "z", UpdatedRev: 7}
			n, err := ls.UpdateTabRank(ctx, rank)
			require.NoError(t, err)
			assert.Equal(t, int64(1), n)
			rank.WorkspaceID = b
			n, err = ls.UpdateTabRank(ctx, rank)
			require.NoError(t, err)
			assert.Zero(t, n)
			rank.WorkspaceID, rank.TabID = a, "missing"
			n, err = ls.UpdateTabRank(ctx, rank)
			require.NoError(t, err)
			assert.Zero(t, n)
			got, err := ls.GetTab(ctx, owner, tile)
			require.NoError(t, err)
			assert.Equal(t, tile, got.TileID)
			assert.Equal(t, "z", got.Position)
			assert.Equal(t, uint64(4), got.CreatedRev)
			assert.Equal(t, uint64(7), got.UpdatedRev)
		}
		rank := func(ws string, ordinal int32, token byte) store.LocationRank {
			location := make([]byte, 32)
			location[0] = token
			return store.LocationRank{UserID: owner, WorkspaceID: ws, WorkerID: worker.ID, Ordinal: ordinal, LocationID: location}
		}
		err := st.RunInTransaction(ctx, func(tx store.Store) error {
			if err := tx.Layout().MarkLocationsArranged(ctx, owner, a); err != nil {
				return err
			}
			if err := tx.Layout().InsertLocationRank(ctx, rank(a, 0, 1)); err != nil {
				return err
			}
			return tx.Layout().InsertLocationRank(ctx, rank(a, 0, 2))
		})
		require.Error(t, err)
		for _, ws := range []string{a, b} {
			initial, err := st.Workspaces().GetByID(ctx, ws)
			require.NoError(t, err)
			assert.False(t, initial.LocationsArranged)
			require.NoError(t, ls.MarkLocationsArranged(ctx, owner, ws))
			require.NoError(t, ls.InsertLocationRank(ctx, rank(ws, 1, 2)))
			require.NoError(t, ls.InsertLocationRank(ctx, rank(ws, 0, 1)))
			require.Error(t, ls.InsertLocationRank(ctx, rank(ws, 2, 1)))
			bad := rank(ws, 2, 3)
			bad.LocationID = bad.LocationID[:31]
			require.Error(t, ls.InsertLocationRank(ctx, bad))
		}
		ids := []string{a, b}
		both, err := ls.ListLocationRanksByWorkspaces(ctx, owner, ids)
		require.NoError(t, err)
		require.Len(t, both, 4)
		for i, row := range both {
			assert.True(t, row.UserID.MatchesUser(owner))
			assert.Equal(t, worker.ID, row.WorkerID)
			assert.Equal(t, int32(i%2), row.Ordinal)
			assert.Equal(t, byte(i%2+1), row.LocationID[0])
		}
		assert.NotEqual(t, both[0].WorkspaceID, both[2].WorkspaceID)
		none, err := ls.ListLocationRanksByWorkspaces(ctx, other, ids)
		require.NoError(t, err)
		require.Empty(t, none)
		// Bulk InsertLocationRanks: empty slice no-op, invalid row rejected without partial writes,
		// and multi-row replacement returns rows ordered by ordinal.
		require.NoError(t, ls.InsertLocationRanks(ctx, nil))
		invalidBulk := []store.LocationRank{rank(a, 5, 10), {UserID: owner, WorkspaceID: a, WorkerID: "", LocationID: make([]byte, 32), Ordinal: 6}}
		require.ErrorIs(t, ls.InsertLocationRanks(ctx, invalidBulk), store.ErrInvalidArgument)
		require.NoError(t, ls.DeleteLocationRanksByWorkspace(ctx, owner, a))
		require.NoError(t, ls.InsertLocationRanks(ctx, []store.LocationRank{rank(a, 2, 13), rank(a, 0, 11), rank(a, 1, 12)}))
		bulkGot, err := ls.ListLocationRanksByWorkspaces(ctx, owner, []string{a})
		require.NoError(t, err)
		require.Len(t, bulkGot, 3)
		assert.Equal(t, []byte{11, 12, 13}, []byte{bulkGot[0].LocationID[0], bulkGot[1].LocationID[0], bulkGot[2].LocationID[0]})
		assert.Equal(t, []int32{0, 1, 2}, []int32{bulkGot[0].Ordinal, bulkGot[1].Ordinal, bulkGot[2].Ordinal})
		require.NoError(t, ls.DeleteLocationRanksByWorkspace(ctx, owner, a))
		require.NoError(t, ls.InsertLocationRanks(ctx, []store.LocationRank{rank(a, 0, 1), rank(a, 1, 2)}))
		// Cross-chunk rollback: exceed both the SQLite (190) and Postgres/MySQL (4096)
		// chunk limits so a real UNIQUE(user_id, workspace_id, location_id) violation
		// occurs in a later chunk inside the replacement transaction, and confirm
		// rollback restores the prior saved order verbatim.
		const crossChunkRows = 4097
		failingBulk := make([]store.LocationRank, crossChunkRows)
		for i := range failingBulk {
			loc := make([]byte, 32)
			loc[0] = byte(i >> 8)
			loc[1] = byte(i)
			loc[2] = 0x7f
			failingBulk[i] = store.LocationRank{
				UserID:      owner,
				WorkspaceID: a,
				WorkerID:    worker.ID,
				LocationID:  loc,
				Ordinal:     int32(i),
			}
		}
		// Duplicate index 0's location_id in the second chunk (row 4096) to trigger a real DB constraint violation.
		copy(failingBulk[crossChunkRows-1].LocationID, failingBulk[0].LocationID)
		err = st.RunInTransaction(ctx, func(tx store.Store) error {
			if err := tx.Layout().DeleteLocationRanksByWorkspace(ctx, owner, a); err != nil {
				return err
			}
			return tx.Layout().InsertLocationRanks(ctx, failingBulk)
		})
		require.Error(t, err)
		restored, err := ls.ListLocationRanksByWorkspaces(ctx, owner, []string{a})
		require.NoError(t, err)
		require.Len(t, restored, 2)
		assert.Equal(t, []byte{1, 2}, []byte{restored[0].LocationID[0], restored[1].LocationID[0]})
		assert.Equal(t, []int32{0, 1}, []int32{restored[0].Ordinal, restored[1].Ordinal})
		none, err = ls.ListLocationRanksByWorkspaces(ctx, owner, nil)
		require.NoError(t, err)
		require.Empty(t, none)
		require.NoError(t, ls.DeleteLocationRanksByWorkspace(ctx, owner, a))
		remaining, err := ls.ListLocationRanksByWorkspaces(ctx, owner, ids)
		require.NoError(t, err)
		require.Len(t, remaining, 2)
		assert.Equal(t, b, remaining[0].WorkspaceID)
		empty, err := st.Workspaces().GetByID(ctx, a)
		require.NoError(t, err)
		assert.True(t, empty.LocationsArranged)
	})
	t.Run("rejects invalid enum ordinals on layout_nodes and layout_tabs", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-enum-user")
		uid := userid.MustNew(user.ID)
		wsID := SeedWorkspace(t, st, user.ID)
		worker := SeedWorker(t, st, user.ID)

		// Invalid NodeKind (0 and 99).
		for _, badKind := range []leapmuxv1.NodeKind{0, 99} {
			require.Error(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
				UserID: uid, NodeID: id.Generate(), WorkspaceID: wsID, Kind: badKind,
			}), "layout_nodes.kind must reject %d", badKind)
		}

		// Invalid SplitDirection (0 and 99).
		for _, badDir := range []leapmuxv1.SplitDirection{0, 99} {
			d := badDir
			require.Error(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
				UserID: uid, NodeID: id.Generate(), WorkspaceID: wsID,
				Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, Direction: &d,
			}), "layout_nodes.direction must reject %d", badDir)
		}

		// Seed a valid leaf tile for layout_tabs FK.
		tileID := id.Generate()
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: tileID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))

		// Invalid TabType (0 and 99).
		for _, badType := range []leapmuxv1.TabType{0, 99} {
			require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
				TabType: badType, WorkerID: worker.ID, Position: "a0", UpdatedRev: 1,
			}), "layout_tabs.tab_type must reject %d", badType)
		}

		// Invalid DisplayMode, FileViewMode, FileDiffBase, ArtifactViewMode.
		for _, bad := range []int32{0, 99} {
			dm := leapmuxv1.TabDisplayMode(bad)
			require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
				TabType: leapmuxv1.TabType_TAB_TYPE_FILE, WorkerID: worker.ID, Position: "a0",
				DisplayMode: &dm, UpdatedRev: 1,
			}))
			fvm := leapmuxv1.TabFileViewMode(bad)
			require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
				TabType: leapmuxv1.TabType_TAB_TYPE_FILE, WorkerID: worker.ID, Position: "a0",
				FileViewMode: &fvm, UpdatedRev: 1,
			}))
			fdb := leapmuxv1.TabFileDiffBase(bad)
			require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
				TabType: leapmuxv1.TabType_TAB_TYPE_FILE, WorkerID: worker.ID, Position: "a0",
				FileDiffBase: &fdb, UpdatedRev: 1,
			}))
			avm := leapmuxv1.TabArtifactViewMode(bad)
			require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
				TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: worker.ID, Position: "a0",
				ArtifactViewMode: &avm, UpdatedRev: 1,
			}))
		}
	})

	t.Run("floating window geometry, pixel dimensions, opacity 0, and cross-workspace move", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-fw-user")
		uid := userid.MustNew(user.ID)
		wsA := SeedWorkspace(t, st, user.ID)
		wsB := SeedWorkspace(t, st, user.ID)

		fwRoot := id.Generate()
		winID := id.Generate()
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: fwRoot, WorkspaceID: wsA, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))

		// Pixel dimensions (width = 640, height = 420) and opacity = 0.0 must be accepted.
		require.NoError(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: uid, WindowID: winID, WorkspaceID: wsA, RootNodeID: fwRoot,
			X: 100, Y: 200, Width: 640, Height: 420, Opacity: 0.0,
		}))

		got, err := st.Layout().GetFloatingWindow(ctx, uid, winID)
		require.NoError(t, err)
		assert.Equal(t, wsA, got.WorkspaceID)
		assert.Equal(t, 640.0, got.Width)
		assert.Equal(t, 420.0, got.Height)
		assert.Equal(t, 0.0, got.Opacity)

		// Invalid width/height/opacity must be rejected by CHECK constraints.
		require.Error(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: uid, WindowID: id.Generate(), WorkspaceID: wsA, RootNodeID: fwRoot,
			X: 0, Y: 0, Width: 0, Height: 100, Opacity: 1.0,
		}))
		require.Error(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: uid, WindowID: id.Generate(), WorkspaceID: wsA, RootNodeID: fwRoot,
			X: 0, Y: 0, Width: 100, Height: 100, Opacity: 1.5,
		}))

		// Non-finite geometry values (NaN / +Inf / -Inf) must be rejected across all dialects.
		for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			require.ErrorIs(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
				UserID: uid, WindowID: id.Generate(), WorkspaceID: wsA, RootNodeID: fwRoot,
				X: 0, Y: 0, Width: bad, Height: 100, Opacity: 1.0,
			}), store.ErrInvalidArgument)
			require.ErrorIs(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
				UserID: uid, WindowID: id.Generate(), WorkspaceID: wsA, RootNodeID: fwRoot,
				X: bad, Y: 0, Width: 100, Height: 100, Opacity: 1.0,
			}), store.ErrInvalidArgument)
		}

		// Inserting a distinct window_id that collides on (user_id, root_node_id)
		// must fail without overwriting the existing window row.
		collidingWinID := id.Generate()
		require.Error(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: uid, WindowID: collidingWinID, WorkspaceID: wsA, RootNodeID: fwRoot,
			X: 999, Y: 999, Width: 300, Height: 200, Opacity: 0.5,
		}))
		unchangedWin, err := st.Layout().GetFloatingWindow(ctx, uid, winID)
		require.NoError(t, err)
		assert.Equal(t, 100.0, unchangedWin.X)
		assert.Equal(t, 640.0, unchangedWin.Width)
		assert.Equal(t, 0.0, unchangedWin.Opacity)

		// Invalid ratio JSON on layout_nodes must be rejected across all dialects.
		badJSON := "not-json"
		require.ErrorIs(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: id.Generate(), WorkspaceID: wsA,
			Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, RatiosJSON: &badJSON,
		}), store.ErrInvalidArgument)
		require.ErrorIs(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: id.Generate(), WorkspaceID: wsA,
			Kind: leapmuxv1.NodeKind_NODE_KIND_GRID, RowRatiosJSON: &badJSON,
		}), store.ErrInvalidArgument)
		require.ErrorIs(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: id.Generate(), WorkspaceID: wsA,
			Kind: leapmuxv1.NodeKind_NODE_KIND_GRID, ColRatiosJSON: &badJSON,
		}), store.ErrInvalidArgument)

		// ListNodesByIDs fetches multiple nodes in a single query.
		batchNodes, err := st.Layout().ListNodesByIDs(ctx, uid, []string{fwRoot, "missing-node"})
		require.NoError(t, err)
		require.Len(t, batchNodes, 1)
		assert.Equal(t, fwRoot, batchNodes[0].NodeID)

		// Cross-workspace move succeeds in SQL because FK targets layout_nodes(user_id, node_id).
		require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
			if err := tx.Layout().UpdateNodesWorkspace(ctx, uid, []string{fwRoot}, wsB); err != nil {
				return err
			}
			return tx.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
				UserID: uid, WindowID: winID, WorkspaceID: wsB, RootNodeID: fwRoot,
				X: 120, Y: 240, Width: 640, Height: 420, Opacity: 0.85,
			})
		}))

		movedWin, err := st.Layout().GetFloatingWindow(ctx, uid, winID)
		require.NoError(t, err)
		assert.Equal(t, wsB, movedWin.WorkspaceID)
		assert.Equal(t, 0.85, movedWin.Opacity)

		movedNode, err := st.Layout().GetNode(ctx, uid, fwRoot)
		require.NoError(t, err)
		assert.Equal(t, wsB, movedNode.WorkspaceID)
	})

	t.Run("updated_rev, presentation, parent detach, native lineage LEFT JOIN, and archive state", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-tab-user")
		uid := userid.MustNew(user.ID)
		wsActive := SeedWorkspace(t, st, user.ID)
		wsArchived := SeedWorkspace(t, st, user.ID)
		workerA := SeedWorker(t, st, user.ID)
		workerB := SeedWorker(t, st, user.ID)

		// Put wsArchived in an ARCHIVED section.
		archSecID := id.Generate()
		require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID: archSecID, UserID: uid, Name: "Archived", Position: "z",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		}))
		require.NoError(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: uid, WorkspaceID: wsArchived, SectionID: archSecID, Position: "a",
		}))

		tile1 := id.Generate()
		tile2 := id.Generate()
		tileArch := id.Generate()
		for _, n := range []store.UpsertLayoutNodeParams{
			{UserID: uid, NodeID: tile1, WorkspaceID: wsActive, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
			{UserID: uid, NodeID: tile2, WorkspaceID: wsActive, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
			{UserID: uid, NodeID: tileArch, WorkspaceID: wsArchived, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
		} {
			require.NoError(t, st.Layout().UpsertNode(ctx, n))
		}

		parentTab := id.Generate()
		childCrossWorker := id.Generate()
		nativeSubTab := id.Generate()
		archTab := id.Generate()

		dm := leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_RENDER
		fvm := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNIFIED_DIFF
		diffBase := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_WORKING
		avm := leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_DATA

		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: parentTab, WorkspaceID: wsActive, TileID: tile1,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: workerA.ID,
			Position: "a0", UpdatedRev: 10,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: childCrossWorker, WorkspaceID: wsActive, TileID: tile1,
			TabType: leapmuxv1.TabType_TAB_TYPE_FILE, WorkerID: workerB.ID,
			Position: "a1", ParentTabID: parentTab, ParentRev: 1, UpdatedRev: 11,
			DisplayMode: &dm, FileViewMode: &fvm, FileDiffBase: &diffBase,
		}))
		require.NoError(t, st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: uid, TabID: nativeSubTab, WorkerID: workerA.ID, RootAgentID: parentTab,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: nativeSubTab, WorkspaceID: wsActive, TileID: tile1,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: workerA.ID,
			Position: "a2", UpdatedRev: 12,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: archTab, WorkspaceID: wsArchived, TileID: tileArch,
			TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: workerA.ID,
			Position: "a0", UpdatedRev: 13, ArtifactViewMode: &avm,
		}))

		// Verify LEFT JOIN native_agent_tab_lineages and UpdatedRev.
		gotNative, err := st.Layout().GetTab(ctx, uid, nativeSubTab)
		require.NoError(t, err)
		assert.Equal(t, parentTab, gotNative.NativeRootAgentID)
		assert.Equal(t, uint64(12), gotNative.UpdatedRev)

		gotPlain, err := st.Layout().GetTab(ctx, uid, parentTab)
		require.NoError(t, err)
		assert.Empty(t, gotPlain.NativeRootAgentID)
		assert.Equal(t, uint64(10), gotPlain.UpdatedRev)

		gotChild, err := st.Layout().GetTab(ctx, uid, childCrossWorker)
		require.NoError(t, err)
		require.NotNil(t, gotChild.FileDiffBase)
		assert.Equal(t, diffBase, *gotChild.FileDiffBase)

		// Verify presentation update.
		newBase := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED
		newFvm := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF
		require.NoError(t, st.Layout().UpdateTabPresentation(ctx, store.UpdateTabPresentationParams{
			UserID: uid, TabID: childCrossWorker, DisplayMode: &dm,
			FileViewMode: &newFvm, FileDiffBase: &newBase, UpdatedRev: 20,
		}))
		gotChild, err = st.Layout().GetTab(ctx, uid, childCrossWorker)
		require.NoError(t, err)
		require.NotNil(t, gotChild.FileDiffBase)
		assert.Equal(t, newBase, *gotChild.FileDiffBase)
		assert.Equal(t, uint64(20), gotChild.UpdatedRev)

		// DetachTabsByParentIDs clears parent_tab_id across ALL workers and bumps parent_rev + updated_rev.
		detached, err := st.Layout().DetachTabsByParentIDs(ctx, store.DetachTabsByParentIDsParams{
			UserID: uid, ParentTabIDs: []string{parentTab}, UpdatedRev: 25,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), detached)
		gotChild, err = st.Layout().GetTab(ctx, uid, childCrossWorker)
		require.NoError(t, err)
		assert.Empty(t, gotChild.ParentTabID)
		assert.Equal(t, uint64(2), gotChild.ParentRev)
		assert.Equal(t, uint64(25), gotChild.UpdatedRev)

		// RepointTabsTileBulk moves tabs and bumps updated_rev.
		require.NoError(t, st.Layout().RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
			UserID: uid, FromTileIDs: []string{tile1}, ToWorkspaceID: wsActive, ToTileID: tile2, UpdatedRev: 30,
		}))
		gotParentMoved, err := st.Layout().GetTab(ctx, uid, parentTab)
		require.NoError(t, err)
		assert.Equal(t, tile2, gotParentMoved.TileID)
		assert.Equal(t, uint64(30), gotParentMoved.UpdatedRev)

		// ListOwnedTabsByWorker derives ArchiveState accurately.
		ownedA, err := st.Layout().ListOwnedTabsByWorker(ctx, uid, workerA.ID)
		require.NoError(t, err)
		archiveByTab := map[string]leapmuxv1.WorkspaceArchiveState{}
		for _, o := range ownedA {
			archiveByTab[o.TabID] = o.ArchiveState
		}
		assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, archiveByTab[parentTab])
		assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, archiveByTab[archTab])

		// ListNativeViewsByRoots joins the live tabs of one Worker to their roots.
		require.NoError(t, st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: uid, TabID: "retired-view", WorkerID: workerA.ID, RootAgentID: parentTab,
		}))
		nativeViews := func(workerID string, rootIDs ...string) []store.LayoutTab {
			t.Helper()
			views, err := st.Layout().ListNativeViewsByRoots(ctx, uid, workerID, rootIDs)
			require.NoError(t, err)
			return views
		}
		views := nativeViews(workerA.ID, "other-root", parentTab)
		require.Len(t, views, 1, "a lineage without a live tab gives no row")
		assert.Equal(t, nativeSubTab, views[0].TabID)
		assert.Equal(t, parentTab, views[0].NativeRootAgentID)
		assert.Empty(t, nativeViews(workerB.ID, parentTab), "the view is on another Worker")
		assert.Empty(t, nativeViews(workerA.ID, "other-root"))
		assert.Empty(t, nativeViews(workerA.ID))

		// Deleting nativeSubTab from layout_tabs keeps native_agent_tab_lineages permanently.
		require.NoError(t, st.Layout().DeleteTabsByIDs(ctx, uid, []string{nativeSubTab}))
		_, err = st.Layout().GetTab(ctx, uid, nativeSubTab)
		assert.ErrorIs(t, err, store.ErrNotFound)
		lin, err := st.Layout().GetNativeAgentLineage(ctx, uid, nativeSubTab)
		require.NoError(t, err)
		assert.Equal(t, parentTab, lin.RootAgentID)
	})

	t.Run("checkout pins and cascade on hard workspace delete", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-pin-user")
		uid := userid.MustNew(user.ID)
		wsID := SeedWorkspace(t, st, user.ID)
		worker := SeedWorker(t, st, user.ID)
		now := time.Now().UTC().Truncate(time.Millisecond)

		pin1 := id.Generate()
		pin2 := id.Generate()
		require.NoError(t, st.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
			UserID: uid, WorkspaceID: wsID, PinID: pin1, WorkerID: worker.ID, CreatedAt: now,
		}))
		require.NoError(t, st.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
			UserID: uid, WorkspaceID: wsID, PinID: pin2, WorkerID: worker.ID, CreatedAt: now,
		}))

		matched, err := st.Layout().ListCheckoutPinsByWorkerAndIDs(ctx, uid, worker.ID, []string{pin1, "absent"})
		require.NoError(t, err)
		require.Len(t, matched, 1)
		assert.Equal(t, pin1, matched[0].PinID)

		delCount, err := st.Layout().DeleteCheckoutPin(ctx, uid, wsID, pin1)
		require.NoError(t, err)
		assert.Equal(t, int64(1), delCount)

		// Also attach a floating window to wsID so hard-delete verifies its
		// cascade path on both workspaces and layout_nodes foreign keys.
		fwRoot := id.Generate()
		fwID := id.Generate()
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: fwRoot, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
		require.NoError(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: uid, WindowID: fwID, WorkspaceID: wsID, RootNodeID: fwRoot,
			X: 10, Y: 20, Width: 400, Height: 300, Opacity: 1.0,
		}))

		// Soft-delete + hard-delete workspace cascades remaining checkout pin
		// and floating window rows without FK violations.
		_, err = st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: wsID, OwnerUserID: uid})
		require.NoError(t, err)
		require.NoError(t, st.TestHelper().SetDeletedAt(ctx, store.EntityWorkspaces, wsID, now.Add(-48*time.Hour)))
		n, err := st.Cleanup().HardDeleteWorkspacesBefore(ctx, now.Add(-24*time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		remaining, err := st.Layout().ListCheckoutPinsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		assert.Empty(t, remaining)

		remainingFW, err := st.Layout().ListFloatingWindowsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		assert.Empty(t, remainingFW)
	})

	t.Run("attention_mode CRUD, constraints, and atomic detach reset", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-attention-user")
		uid := userid.MustNew(user.ID)
		wsID := SeedWorkspace(t, st, user.ID)
		worker := SeedWorker(t, st, user.ID)

		tileID := id.Generate()
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: tileID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))

		parentA := id.Generate()
		parentB := id.Generate()
		// UpsertTab coerces UNSPECIFIED -> NORMAL.
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: parentA, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "a0", UpdatedRev: 1,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: parentB, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "a1", UpdatedRev: 2,
		}))
		gotParentA, err := st.Layout().GetTab(ctx, uid, parentA)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotParentA.AttentionMode)

		// Invalid ordinal 99 and (DELEGATED, "") are rejected by CHECK.
		require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "b0", AttentionMode: leapmuxv1.TabAttentionMode(99), UpdatedRev: 3,
		}))
		require.Error(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: id.Generate(), WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "b1", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 3,
		}))

		// UpdateTabAttentionMode rejects 0, 99, and DELEGATED on a top-level tab; accepts MUTED and NORMAL.
		require.Error(t, st.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
			UserID: uid, TabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED, UpdatedRev: 4,
		}))
		require.Error(t, st.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
			UserID: uid, TabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode(99), UpdatedRev: 4,
		}))
		require.Error(t, st.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
			UserID: uid, TabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 4,
		}))
		require.NoError(t, st.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
			UserID: uid, TabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, UpdatedRev: 5,
		}))
		gotParentA, err = st.Layout().GetTab(ctx, uid, parentA)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotParentA.AttentionMode)
		assert.Equal(t, uint64(5), gotParentA.UpdatedRev)

		// Seed three children under parentA: DELEGATED, MUTED, NORMAL.
		childDelegated := id.Generate()
		childMuted := id.Generate()
		childNormal := id.Generate()
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: childDelegated, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "c0", ParentTabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 6,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: childMuted, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "c1", ParentTabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, UpdatedRev: 7,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: childNormal, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker.ID,
			Position: "c2", ParentTabID: parentA, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, UpdatedRev: 8,
		}))

		// Reparenting DELEGATED child to another non-empty parent preserves DELEGATED.
		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childDelegated, ParentTabID: parentB, UpdatedRev: 9,
		}))
		gotDel, err := st.Layout().GetTab(ctx, uid, childDelegated)
		require.NoError(t, err)
		assert.Equal(t, parentB, gotDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, gotDel.AttentionMode)

		// UpdateTabParent(..., "") atomically resets DELEGATED -> NORMAL and preserves MUTED / NORMAL.
		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childDelegated, ParentTabID: "", UpdatedRev: 10,
		}))
		gotDel, err = st.Layout().GetTab(ctx, uid, childDelegated)
		require.NoError(t, err)
		assert.Empty(t, gotDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotDel.AttentionMode)

		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childMuted, ParentTabID: "", UpdatedRev: 11,
		}))
		gotMuted, err := st.Layout().GetTab(ctx, uid, childMuted)
		require.NoError(t, err)
		assert.Empty(t, gotMuted.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotMuted.AttentionMode)

		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childNormal, ParentTabID: "", UpdatedRev: 12,
		}))
		gotNormal, err := st.Layout().GetTab(ctx, uid, childNormal)
		require.NoError(t, err)
		assert.Empty(t, gotNormal.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotNormal.AttentionMode)

		// Re-attach all three under parentB (with childDelegated set back to DELEGATED),
		// then verify DetachTabsByParentIDs resets DELEGATED -> NORMAL and keeps MUTED/NORMAL.
		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childDelegated, ParentTabID: parentB, UpdatedRev: 13,
		}))
		require.NoError(t, st.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
			UserID: uid, TabID: childDelegated, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 14,
		}))
		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childMuted, ParentTabID: parentB, UpdatedRev: 15,
		}))
		require.NoError(t, st.Layout().UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID: uid, TabID: childNormal, ParentTabID: parentB, UpdatedRev: 16,
		}))

		detached, err := st.Layout().DetachTabsByParentIDs(ctx, store.DetachTabsByParentIDsParams{
			UserID: uid, ParentTabIDs: []string{parentB}, UpdatedRev: 17,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(3), detached)

		gotDel, err = st.Layout().GetTab(ctx, uid, childDelegated)
		require.NoError(t, err)
		assert.Empty(t, gotDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotDel.AttentionMode)

		gotMuted, err = st.Layout().GetTab(ctx, uid, childMuted)
		require.NoError(t, err)
		assert.Empty(t, gotMuted.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotMuted.AttentionMode)

		gotNormal, err = st.Layout().GetTab(ctx, uid, childNormal)
		require.NoError(t, err)
		assert.Empty(t, gotNormal.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotNormal.AttentionMode)
	})

	t.Run("tab pinning round-trip, SQL ordering, and UpdateTabPinned validation", func(t *testing.T) {
		st := s.NewStore(t)
		user := SeedUser(t, st, "layout-tab-pin-user")
		uid := userid.MustNew(user.ID)
		wsID := SeedWorkspace(t, st, user.ID)
		worker := SeedWorker(t, st, user.ID)

		tileSuffix := id.Generate()[1:]
		tileID, laterTileID := "a"+tileSuffix, "b"+tileSuffix
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: tileID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))

		t1 := id.Generate()
		t2 := id.Generate()
		t3 := id.Generate()

		// t1 omits Pinned (defaults to false); t2 and t3 are pinned with z > a.
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: t1, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker.ID,
			Position: "b", UpdatedRev: 1,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: t2, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker.ID,
			Position: "z", UpdatedRev: 2, Pinned: true,
		}))
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: t3, WorkspaceID: wsID, TileID: tileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker.ID,
			Position: "a", UpdatedRev: 3, Pinned: true,
		}))

		got1, err := st.Layout().GetTab(ctx, uid, t1)
		require.NoError(t, err)
		assert.False(t, got1.Pinned)

		got2, err := st.Layout().GetTab(ctx, uid, t2)
		require.NoError(t, err)
		assert.True(t, got2.Pinned)

		tabIDsOf := func(tabs []store.LayoutTab) []string {
			out := make([]string, len(tabs))
			for i, tab := range tabs {
				out[i] = tab.TabID
			}
			return out
		}

		expectedInitial := []string{t3, t2, t1}
		byWS, err := st.Layout().ListTabsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		assert.Equal(t, expectedInitial, tabIDsOf(byWS))

		byWSs, err := st.Layout().ListTabsByWorkspaces(ctx, uid, []string{wsID})
		require.NoError(t, err)
		assert.Equal(t, expectedInitial, tabIDsOf(byWSs))

		// Pin t1 at "zz" and unpin t2 at "a0".
		require.NoError(t, st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: uid, TabID: t1, Pinned: true, Position: "zz", UpdatedRev: 10,
		}))
		require.NoError(t, st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: uid, TabID: t2, Pinned: false, Position: "a0", UpdatedRev: 11,
		}))

		got1, err = st.Layout().GetTab(ctx, uid, t1)
		require.NoError(t, err)
		assert.True(t, got1.Pinned)
		assert.Equal(t, "zz", got1.Position)
		assert.Equal(t, uint64(10), got1.UpdatedRev)

		got2, err = st.Layout().GetTab(ctx, uid, t2)
		require.NoError(t, err)
		assert.False(t, got2.Pinned)
		assert.Equal(t, "a0", got2.Position)
		assert.Equal(t, uint64(11), got2.UpdatedRev)

		expectedAfter := []string{t3, t1, t2}
		byWS, err = st.Layout().ListTabsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		assert.Equal(t, expectedAfter, tabIDsOf(byWS))

		byWSs, err = st.Layout().ListTabsByWorkspaces(ctx, uid, []string{wsID})
		require.NoError(t, err)
		assert.Equal(t, expectedAfter, tabIDsOf(byWSs))

		// A pin orders a tab inside its tile only, so a pinned tab of a later tile
		// stays after every tab of the first one.
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: laterTileID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
		t4 := id.Generate()
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: uid, TabID: t4, WorkspaceID: wsID, TileID: laterTileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker.ID,
			Position: "a", UpdatedRev: 12, Pinned: true,
		}))
		byWS, err = st.Layout().ListTabsByWorkspace(ctx, uid, wsID)
		require.NoError(t, err)
		assert.Equal(t, []string{t3, t1, t2, t4}, tabIDsOf(byWS))
		byWSs, err = st.Layout().ListTabsByWorkspaces(ctx, uid, []string{wsID})
		require.NoError(t, err)
		assert.Equal(t, []string{t3, t1, t2, t4}, tabIDsOf(byWSs))

		// Argument validation matches UpdateTabPresentation.
		require.ErrorIs(t, st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: userid.UserID{}, TabID: t1, Pinned: true, Position: "a0", UpdatedRev: 12,
		}), store.ErrInvalidArgument)
		require.ErrorIs(t, st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: uid, TabID: "", Pinned: true, Position: "a0", UpdatedRev: 12,
		}), store.ErrInvalidArgument)
		require.ErrorIs(t, st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: uid, TabID: t1, Pinned: true, Position: "a0", UpdatedRev: uint64(math.MaxInt64) + 1,
		}), store.ErrInvalidArgument)
	})
}
