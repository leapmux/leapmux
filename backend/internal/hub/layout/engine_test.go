package layout_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type stubAuthChecker struct {
	allowWS     func(wsID, principal string) (bool, error)
	allowWorker func(workerID, principal string) (bool, error)
}

func (s stubAuthChecker) CanAccessWorkspace(_ context.Context, _ store.Store, wsID, principal string) (bool, error) {
	if s.allowWS != nil {
		return s.allowWS(wsID, principal)
	}
	return true, nil
}

func (s stubAuthChecker) CanUseWorker(_ context.Context, _ store.Store, workerID, principal string) (bool, error) {
	if s.allowWorker != nil {
		return s.allowWorker(workerID, principal)
	}
	return workerID != "", nil
}

type layoutFixture struct {
	st          store.Store
	broadcaster *syncbus.MemoryBroadcaster
	engine      *layout.Engine
	owner       userid.UserID
	ws1         string
	ws1Root     string
	ws2         string
	ws2Root     string
	worker1     string
	worker2     string
	now         time.Time
}

func newLayoutFixture(t *testing.T, auth layout.AuthChecker) *layoutFixture {
	t.Helper()
	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(t.Context()))

	u := storetest.SeedUser(t, st, "layout-owner")
	owner := userid.MustNew(u.ID)
	ws1 := id.Generate()
	ws1Root := id.Generate()
	ws2 := id.Generate()
	ws2Root := id.Generate()

	for _, ws := range []struct{ id, root, title string }{
		{ws1, ws1Root, "Workspace 1"},
		{ws2, ws2Root, "Workspace 2"},
	} {
		require.NoError(t, st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
			ID:          ws.id,
			OwnerUserID: owner,
			Title:       ws.title,
			RootNodeID:  ws.root,
		}))
		require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      ws.root,
			WorkspaceID: ws.id,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
	}

	if auth == nil {
		auth = stubAuthChecker{}
	}
	f := &layoutFixture{
		st:          st,
		broadcaster: syncbus.NewMemoryBroadcaster(),
		owner:       owner,
		ws1:         ws1,
		ws1Root:     ws1Root,
		ws2:         ws2,
		ws2Root:     ws2Root,
		worker1:     id.Generate(),
		worker2:     id.Generate(),
		now:         time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
	}
	t.Cleanup(f.broadcaster.Close)
	f.engine = layout.NewEngine(st, f.broadcaster, auth, layout.WithClock(func() time.Time { return f.now }))
	t.Cleanup(f.engine.Close)
	return f
}

func (f *layoutFixture) seedTab(t *testing.T, wsID, tileID, workerID string, tabType leapmuxv1.TabType, tabID, pos, parentID string) {
	t.Helper()
	require.NoError(t, f.st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID:      f.owner,
		TabID:       tabID,
		WorkspaceID: wsID,
		TileID:      tileID,
		TabType:     tabType,
		WorkerID:    workerID,
		Position:    pos,
		ParentTabID: parentID,
		UpdatedRev:  1,
	}))
	if tabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
		require.NoError(t, f.st.RunInTransaction(t.Context(), func(tx store.Store) error {
			return tx.ArtifactViewerLifetimes().Create(t.Context(), f.owner, store.ArtifactViewerLifetime{
				TabID:       tabID,
				WorkerID:    workerID,
				WorkspaceID: wsID,
			})
		}))
	}
}

func (f *layoutFixture) exec(t *testing.T, clientID string, cmds ...*leapmuxv1.LayoutCommandEnvelope) *leapmuxv1.ExecuteLayoutCommandsResponse {
	t.Helper()
	resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner:               f.owner,
		PrincipalID:         f.owner.String(),
		ClientID:            clientID,
		Commands:            cmds,
		CanEditCheckoutPins: true,
		ArtifactViewers:     layout.DirectArtifactViewerAdapter(true),
	})
	require.NoError(t, err)
	return resp
}

func env(seq uint64, key string, cmd *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandEnvelope {
	return &leapmuxv1.LayoutCommandEnvelope{
		ClientSeq:      seq,
		IdempotencyKey: key,
		Command:        cmd,
	}
}

func TestEngine_CommandsAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("boundary validation", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		_, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    strings.Repeat("x", 256),
		})
		require.ErrorIs(t, err, layout.ErrInvalidArgument)

		_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    "bad\x00client",
		})
		require.ErrorIs(t, err, layout.ErrInvalidArgument)

		split := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{
			SplitTile: &leapmuxv1.SplitTileCommand{
				TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
				ChildAId: "a", ChildBId: "b",
			},
		}}
		_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands:    []*leapmuxv1.LayoutCommandEnvelope{env(1, "dup", split), env(2, "dup", split)},
		})
		require.ErrorIs(t, err, layout.ErrInvalidArgument)

		_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands:    []*leapmuxv1.LayoutCommandEnvelope{env(math.MaxInt64+1, "big-seq", split)},
		})
		require.ErrorIs(t, err, layout.ErrInvalidArgument)
	})

	t.Run("split inverse collapse with migrate to sibling preserves tabs", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-a", "a", "")

		// Split root into left/right; tab-a moves onto left.
		resp := f.exec(t, "c1:layout", env(1, "k-split", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId:    f.ws1Root,
					Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId:  "left",
					ChildBId:  "right",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "right", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-b", "a", "")

		// Update split ratios.
		resp = f.exec(t, "c1:layout", env(2, "k-ratio", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
					NodeId: f.ws1Root,
					Ratios: []float64{0.3, 0.7},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Close "right" migrating its tabs onto sibling "left".
		// Inverse-split collapse flips ws1Root back to LEAF and MUST repoint BOTH
		// "left"'s tabs and "right"'s migrated tabs onto ws1Root BEFORE deleting left/right!
		sib := "left"
		resp = f.exec(t, "c1:layout", env(3, "k-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              "right",
					MigrateTabsToTileId: &sib,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetNodes(), 1)
		assert.Equal(t, f.ws1Root, snap.GetNodes()[0].GetNodeId())
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap.GetNodes()[0].GetKind())
		require.Len(t, snap.GetTabs(), 2)
		for _, tab := range snap.GetTabs() {
			assert.Equal(t, f.ws1Root, tab.GetTileId())
		}
	})

	t.Run("recursive root close LEAF/SPLIT/GRID and migrate to root", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "t1", "a", "")

		// Non-recursive close on root is rejected.
		resp := f.exec(t, "c1:layout", env(1, "k-root-deny", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{TileId: f.ws1Root},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, resp.GetResults()[0].GetRejected().GetReason())

		// Recursive close on root LEAF migrating to itself succeeds and keeps tab.
		selfID := f.ws1Root
		resp = f.exec(t, "c1:layout", env(2, "k-root-leaf-self", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              f.ws1Root,
					Recursive:           true,
					MigrateTabsToTileId: &selfID,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Split root, add tab to child B, then recursive close root migrating to root.
		resp = f.exec(t, "c1:layout", env(3, "k-split2", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
					ChildAId: "top", ChildBId: "bot",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "bot", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "t2", "a", "")

		resp = f.exec(t, "c1:layout", env(4, "k-root-split-migrate", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              f.ws1Root,
					Recursive:           true,
					MigrateTabsToTileId: &selfID,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetNodes(), 1)
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap.GetNodes()[0].GetKind())
		require.Len(t, snap.GetTabs(), 2)
	})

	t.Run("grid make update ratios swap tiles and replace grid with leaf", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "gt1", "a", "")

		resp := f.exec(t, "c1:layout",
			env(1, "k-grid", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MakeGrid{
					MakeGrid: &leapmuxv1.MakeGridCommand{
						TileId: f.ws1Root,
						Rows:   2,
						Cols:   2,
						Cells: []*leapmuxv1.GridCellSeed{
							{NodeId: "c00", Position: "0,0"},
							{NodeId: "c01", Position: "0,1"},
							{NodeId: "c10", Position: "1,0"},
							{NodeId: "c11", Position: "1,1"},
						},
					},
				},
			}),
			env(2, "k-gratios", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_UpdateGridRatios{
					UpdateGridRatios: &leapmuxv1.UpdateGridRatiosCommand{
						NodeId:    f.ws1Root,
						RowRatios: []float64{0.4, 0.6},
						ColRatios: []float64{0.25, 0.75},
					},
				},
			}),
			env(3, "k-swap", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SwapTiles{
					SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "c00", TileBId: "c11"},
				},
			}),
		)
		for i := range 3 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "command %d", i)
		}
		// Swap with root fails with ROOT_NODE_PROTECTED.
		resp = f.exec(t, "c1:layout", env(4, "k-swap-root", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SwapTiles{
				SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: f.ws1Root, TileBId: "c00"},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, resp.GetResults()[0].GetRejected().GetReason())

		// Root ReplaceGridWithLeaf with non-empty replacement_leaf_id is rejected.
		resp = f.exec(t, "c1:layout", env(5, "k-rgrid-bad", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:        f.ws1Root,
					ReplacementLeafId: "extra",
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())

		// Root ReplaceGridWithLeaf in-place migrating tabs onto root succeeds.
		resp = f.exec(t, "c1:layout", env(6, "k-rgrid-ok", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:          f.ws1Root,
					MigrateTabsToLeafId: f.ws1Root,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetNodes(), 1)
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap.GetNodes()[0].GetKind())
		require.Len(t, snap.GetTabs(), 1)
		assert.Equal(t, f.ws1Root, snap.GetTabs()[0].GetTileId())
	})

	t.Run("floating window move with descendants rejected and rewrite preserves floating windows", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "main-tab", "a", "")

		// Add floating window on ws1.
		resp := f.exec(t, "c1:layout", env(1, "k-addfw", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
				AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
					WindowId: "fw1", WorkspaceId: f.ws1, RootNodeId: "fw1-root",
					X: 10, Y: 20, Width: 400, Height: 300, Opacity: 0.9,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Empty floating window CAN move across workspaces.
		resp = f.exec(t, "c1:layout", env(2, "k-movefw-empty", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateFloatingWindow{
				UpdateFloatingWindow: &leapmuxv1.UpdateFloatingWindowCommand{
					WindowId: "fw1", WorkspaceId: &f.ws2,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Move back to ws1, add a tab to fw1-root, then cross-workspace move MUST reject!
		resp = f.exec(t, "c1:layout", env(3, "k-movefw-back", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateFloatingWindow{
				UpdateFloatingWindow: &leapmuxv1.UpdateFloatingWindowCommand{
					WindowId: "fw1", WorkspaceId: &f.ws1,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "fw1-root", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "fw-tab", "a", "")

		resp = f.exec(t, "c1:layout", env(4, "k-movefw-blocked", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateFloatingWindow{
				UpdateFloatingWindow: &leapmuxv1.UpdateFloatingWindowCommand{
					WindowId: "fw1", WorkspaceId: &f.ws2,
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FLOATING_MOVE_WITH_DESCENDANTS, resp.GetResults()[0].GetRejected().GetReason())

		// RewriteWorkspaceLayout with replace_floating_windows=false preserves fw1 and fw-tab!
		resp = f.exec(t, "c1:layout", env(5, "k-rewrite", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId:            f.ws1,
					ReplaceFloatingWindows: false,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, Ratios: []float64{0.5, 0.5}},
						{NodeId: "rw-a", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "a"},
						{NodeId: "rw-b", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "b"},
					},
					TabPlacements: []*leapmuxv1.TabPlacementTarget{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "main-tab"}, TileId: "rw-b", Position: "a"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetFloatingWindows(), 1)
		require.Len(t, snap.GetTabs(), 2)

		// Close floating window removes fw1, fw1-root, and fw-tab.
		resp = f.exec(t, "c1:layout", env(6, "k-closefw", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{
				CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{WindowId: "fw1"},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap, err = f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		assert.Empty(t, snap.GetFloatingWindows())
		require.Len(t, snap.GetTabs(), 1)
		assert.Equal(t, "main-tab", snap.GetTabs()[0].GetTab().GetTabId())
	})

	t.Run("move tab reorder parent presentation close guards idempotency and all-rejected skip broadcast", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p1", "a", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "c1", "b", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art1", "c", "")

		// Set parent, presentation, reorder.
		dm := leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SOURCE
		fvm := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNIFIED_DIFF
		diffBase := "HEAD"
		avm := leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_DATA
		resp := f.exec(t, "cli:layout",
			env(1, "k-parent", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabParent{
					SetTabParent: &leapmuxv1.SetTabParentCommand{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"},
						ParentTabId: "p1",
					},
				},
			}),
			env(2, "k-pres", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabPresentation{
					SetTabPresentation: &leapmuxv1.SetTabPresentationCommand{
						Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"},
						DisplayMode:  &dm,
						FileViewMode: &fvm,
						FileDiffBase: &diffBase,
					},
				},
			}),
			env(3, "k-pres-art", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabPresentation{
					SetTabPresentation: &leapmuxv1.SetTabPresentationCommand{
						Tab:              &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art1"},
						ArtifactViewMode: &avm,
					},
				},
			}),
			env(4, "k-reorder", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_ReorderTabs{
					ReorderTabs: &leapmuxv1.ReorderTabsCommand{
						TileId: f.ws1Root,
						Placements: []*leapmuxv1.TabPlacementTarget{
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"}, Position: "a"},
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p1"}, Position: "b"},
						},
					},
				},
			}),
		)
		for i := range 4 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "cmd %d", i)
		}

		// Move artifact tab across workspaces updates artifact_viewer_lifetimes.workspace_id.
		resp = f.exec(t, "cli:layout", env(5, "k-move-art", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MoveTab{
				MoveTab: &leapmuxv1.MoveTabCommand{
					Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art1"},
					TargetTileId: f.ws2Root,
					Position:     "a",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		viewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art1")
		require.NoError(t, err)
		assert.Equal(t, f.ws2, viewer.WorkspaceID)

		// Closing p1 without guard or reparent rejects with TAB_SUBTREE_CHANGED.
		resp = f.exec(t, "cli:layout", env(6, "k-close-p1-noguard", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{
				CloseTabs: &leapmuxv1.CloseTabsCommand{
					Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p1"}},
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, resp.GetResults()[0].GetRejected().GetReason())

		// Guarded close of p1 + c1 succeeds (parent_rev of c1 is 1).
		closeSubtree := &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{
				CloseTabs: &leapmuxv1.CloseTabsCommand{
					Tabs: []*leapmuxv1.TabIdent{
						{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p1"},
						{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"},
						{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art1"},
					},
					Guards: []*leapmuxv1.TabCloseGuard{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p1"}, ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1, ExpectedParentRev: 0},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"}, ExpectedParentTabId: "p1", ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1, ExpectedParentRev: 1},
					},
				},
			},
		}
		resp = f.exec(t, "cli:layout", env(7, "k-close-all", closeSubtree))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		require.Contains(t, resp.GetResults()[0].GetCommitted().GetClosedArtifactPlacements(), "art1")

		// Idempotency replay by a credential WITHOUT CanCloseArtifactViewers strips closed_artifact_placements.
		replayResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:           f.owner,
			PrincipalID:     f.owner.String(),
			ClientID:        "cli:layout",
			Commands:        []*leapmuxv1.LayoutCommandEnvelope{env(7, "k-close-all", closeSubtree)},
			ArtifactViewers: layout.DirectArtifactViewerAdapter(false),
		})
		require.NoError(t, err)
		require.NotNil(t, replayResp.GetResults()[0].GetCommitted())
		assert.Empty(t, replayResp.GetResults()[0].GetCommitted().GetClosedArtifactPlacements())

		// Same idempotency key with different command -> IDEMPOTENCY_CONFLICT.
		conflictResp := f.exec(t, "cli:layout", env(8, "k-close-all", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{NodeId: "missing", Ratios: []float64{0.5, 0.5}},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_IDEMPOTENCY_CONFLICT, conflictResp.GetResults()[0].GetRejected().GetReason())

		// All-rejected batch advances acked_client_seq AND does NOT broadcast.
		sub, unsub := f.broadcaster.Subscribe(ctx, f.owner, false)
		defer unsub()
		allRej := f.exec(t, "cli:layout", env(9, "k-stale-missing", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{NodeId: "nonexistent", Ratios: []float64{0.5, 0.5}},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, allRej.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, uint64(9), allRej.GetAckedClientSeq())
		select {
		case note := <-sub:
			t.Fatalf("unexpected broadcast on all-rejected batch: %+v", note)
		default:
		}
	})

	t.Run("checkout pins consume reservation and archived workspace rejects mutations", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		pinID := id.Generate()
		require.NoError(t, f.st.Workspaces().ReservePin(ctx, store.PinReservation{
			OwnerUserID: f.owner,
			WorkerID:    f.worker1,
			PinID:       pinID,
			ExpiresMS:   f.now.Add(10 * time.Minute).UnixMilli(),
		}))
		resp := f.exec(t, "c1:layout", env(1, "k-addpin", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_AddCheckoutPin{
				AddCheckoutPin: &leapmuxv1.AddCheckoutPinCommand{
					WorkspaceId: f.ws1, WorkerId: f.worker1, PinId: pinID,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// CheckPinRetirement reports pin live while attached, retired after removal.
		retired, err := f.engine.CheckPinRetirement(ctx, f.owner, f.worker1, []string{pinID})
		require.NoError(t, err)
		assert.Empty(t, retired)

		resp = f.exec(t, "c1:layout", env(2, "k-rmpin", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RemoveCheckoutPin{
				RemoveCheckoutPin: &leapmuxv1.RemoveCheckoutPinCommand{WorkspaceId: f.ws1, PinId: pinID},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		retired, err = f.engine.CheckPinRetirement(ctx, f.owner, f.worker1, []string{pinID})
		require.NoError(t, err)
		assert.Equal(t, []string{pinID}, retired)

		// Archive ws1 -> mutations reject with WORKSPACE_ARCHIVED.
		secID := id.Generate()
		require.NoError(t, f.st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID: secID, UserID: f.owner, Name: "Archived", Position: "z",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		}))
		require.NoError(t, f.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: f.owner, WorkspaceID: f.ws1, SectionID: secID, Position: "a",
		}))
		resp = f.exec(t, "c1:layout", env(3, "k-arch", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "xa", ChildBId: "xb",
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, resp.GetResults()[0].GetRejected().GetReason())
	})
}

func TestEngine_SecurityChecks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("lost worker recovery rules and structural/standalone denials", func(t *testing.T) {
		t.Parallel()
		retiredWorker := id.Generate()
		deregisteringWorker := id.Generate()
		var f *layoutFixture
		auth := stubAuthChecker{
			allowWorker: func(workerID, _ string) (bool, error) {
				return workerID == f.worker1, nil
			},
		}
		f = newLayoutFixture(t, auth)
		f.seedTab(t, f.ws1, f.ws1Root, retiredWorker, leapmuxv1.TabType_TAB_TYPE_AGENT, "stale-parent", "a", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "live-child", "b", "stale-parent")
		f.seedTab(t, f.ws1, f.ws1Root, deregisteringWorker, leapmuxv1.TabType_TAB_TYPE_AGENT, "dereg-child", "c", "stale-parent")

		workerRetiredFn := func(_ context.Context, _ store.Store, wid string) (bool, error) {
			return wid == retiredWorker, nil
		}

		// Standalone SetTabParent NEVER admits WorkerRetired.
		resp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "k-standalone-ret", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabParent{
					SetTabParent: &leapmuxv1.SetTabParentCommand{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"},
						ParentTabId: "",
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, resp.GetResults()[0].GetRejected().GetReason())

		// Structural close NEVER admits WorkerRetired.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(2, "k-struct-ret", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTile{
					CloseTile: &leapmuxv1.CloseTileCommand{TileId: f.ws1Root, Recursive: true},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[0].GetRejected().GetReason())

		// CloseTabs lost-Worker recovery rejects surviving child on DEREGISTERING worker.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(3, "k-lost-dereg", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"}},
						Reparents: []*leapmuxv1.SetTabParentCommand{
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-child"}, ParentTabId: ""},
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "dereg-child"}, ParentTabId: ""},
						},
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, resp.GetResults()[0].GetRejected().GetReason())

		// Remove dereg-child so only live-child survives, then pure lost-Worker recovery succeeds!
		require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{"dereg-child"}))
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(4, "k-lost-ok", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"}},
						Reparents: []*leapmuxv1.SetTabParentCommand{
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-child"}, ParentTabId: ""},
						},
					},
				},
			})},
		})
		require.NoError(t, err)
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		liveChild, err := f.st.Layout().GetTab(ctx, f.owner, "live-child")
		require.NoError(t, err)
		assert.Empty(t, liveChild.ParentTabID)
	})

	t.Run("delegation worker scope, pin edit gate, and transient auth error abort", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("transient store failure")
		failAuth := false
		auth := stubAuthChecker{
			allowWorker: func(_, _ string) (bool, error) {
				if failAuth {
					return false, boom
				}
				return true, nil
			},
		}
		f := newLayoutFixture(t, auth)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker2, leapmuxv1.TabType_TAB_TYPE_AGENT, "w2-tab", "a", "")

		// WorkerScope narrowing blocks closing tab on worker2.
		resp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			WorkerScope: func(wid string) bool { return wid == f.worker1 },
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "k-scope", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "w2-tab"}},
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[0].GetRejected().GetReason())

		// CanEditCheckoutPins=false blocks AddCheckoutPin.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:               f.owner,
			PrincipalID:         f.owner.String(),
			CanEditCheckoutPins: false,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(2, "k-nopin", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_AddCheckoutPin{
					AddCheckoutPin: &leapmuxv1.AddCheckoutPinCommand{
						WorkspaceId: f.ws1, WorkerId: f.worker1, PinId: id.Generate(),
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[0].GetRejected().GetReason())

		// Transient authChecker error aborts the transaction cleanly (not a permanent rejection).
		failAuth = true
		_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(3, "k-err", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "w2-tab"}},
					},
				},
			})},
		})
		require.ErrorIs(t, err, boom)
	})
}

func TestEngine_PublicationAndInventory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newLayoutFixture(t, nil)
	allowAll := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }

	// Publish ordinary root agent + native subagent + cross-worker child + artifact viewer.
	pubRoot := &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "root-agent",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
	res, err := f.engine.PublishTab(ctx, f.owner, f.worker1, pubRoot, allowAll)
	require.NoError(t, err)
	require.NotNil(t, res.GetPublished())

	// Place native subagent under root-agent.
	nativePub, err := f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, &leapmuxv1.PlaceNativeAgentTabRequest{
		RootAgentId:         "root-agent",
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "native-1",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}, allowAll)
	require.NoError(t, err)
	assert.Equal(t, "native-1", nativePub.GetTab().GetTabId())

	// Publish a cross-worker child on worker2 whose parent is root-agent (worker1).
	pubChild := &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "cross-child",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				ParentTabId: "root-agent",
			},
		},
	}
	resChild, err := f.engine.PublishTab(ctx, f.owner, f.worker2, pubChild, allowAll)
	require.NoError(t, err)
	require.NotNil(t, resChild.GetPublished())

	// Publish an artifact viewer on worker1.
	pubArt := &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "art-inv",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
	resArt, err := f.engine.PublishTab(ctx, f.owner, f.worker1, pubArt, allowAll)
	require.NoError(t, err)
	require.NotNil(t, resArt.GetPublished())

	// Begin inventory on worker1 (captures root-agent, native-1, art-inv).
	inv, err := f.engine.BeginWorkerTabInventory(ctx, f.owner, f.worker1)
	require.NoError(t, err)

	// Report ZERO hosted tabs -> retires root-agent, native-1, art-inv:
	// - cross-child (on worker2) MUST be detached (parent_tab_id == ""),
	// - native_agent_tab_lineages for native-1 MUST survive permanently,
	// - artifact_viewer_lifetimes for art-inv MUST NOT be revoked!
	require.NoError(t, f.engine.FinishWorkerTabInventory(ctx, inv))

	childAfter, err := f.st.Layout().GetTab(ctx, f.owner, "cross-child")
	require.NoError(t, err)
	assert.Empty(t, childAfter.ParentTabID, "cross-worker ordinary child must be detached")

	lineage, err := f.st.Layout().GetNativeAgentLineage(ctx, f.owner, "native-1")
	require.NoError(t, err)
	assert.Equal(t, "root-agent", lineage.RootAgentID, "native lineage must survive retirement")

	viewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-inv")
	require.NoError(t, err)
	assert.False(t, viewer.Revoked, "inventory absence must never revoke artifact_viewer_lifetimes")

	// CloseArtifactViewer now completes receipt-only revocation cleanly.
	require.NoError(t, f.engine.CloseArtifactViewer(ctx, f.owner, f.worker1, "art-inv"))
	viewer, err = f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-inv")
	require.NoError(t, err)
	assert.True(t, viewer.Revoked)

	// CheckTabRetirement confirms root-agent is retired.
	retired, err := f.engine.CheckTabRetirement(ctx, f.owner, f.worker1, []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "root-agent"},
	})
	require.NoError(t, err)
	require.Len(t, retired, 1)
	assert.Equal(t, "root-agent", retired[0].GetTabId())
}

func TestEngine_MultiHubSharedSQLNoRAMDrift(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newLayoutFixture(t, nil)

	// Second independent Hub Engine sharing ONLY the SQL store and SyncBroadcaster.
	hub2 := layout.NewEngine(f.st, f.broadcaster, stubAuthChecker{}, layout.WithClock(func() time.Time { return f.now }))
	t.Cleanup(hub2.Close)

	sub, unsub := f.broadcaster.Subscribe(ctx, f.owner, false)
	defer unsub()

	// Write via Hub 1.
	resp1, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "c1:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "mh-1", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "mh-a", ChildBId: "mh-b",
				},
			},
		})},
	})
	require.NoError(t, err)
	require.NotNil(t, resp1.GetResults()[0].GetCommitted())

	// Immediately mutate the node created by Hub 1 via Hub 2 — zero RAM sync required!
	resp2, err := hub2.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "c2:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "mh-2", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
					NodeId: f.ws1Root, Ratios: []float64{0.2, 0.8},
				},
			},
		})},
	})
	require.NoError(t, err)
	require.NotNil(t, resp2.GetResults()[0].GetCommitted())
	assert.Greater(t, resp2.GetRev(), resp1.GetRev())

	// Hub 1's snapshot immediately sees Hub 2's ratio update from SQL.
	snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
	require.NoError(t, err)
	assert.Equal(t, resp2.GetRev(), snap.GetRev())
	var rootNode *leapmuxv1.LayoutNodeRecord
	for _, n := range snap.GetNodes() {
		if n.GetNodeId() == f.ws1Root {
			rootNode = n
		}
	}
	require.NotNil(t, rootNode)
	assert.Equal(t, []float64{0.2, 0.8}, rootNode.GetRatios())

	note := <-sub
	assert.Equal(t, resp2.GetRev(), note.Rev)
	assert.NotZero(t, note.Domains&syncbus.DomainLayout)
}

func TestPresenceTracker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	broadcaster := syncbus.NewMemoryBroadcaster()
	defer broadcaster.Close()

	owner := userid.MustNew("u-presence")
	tracker := layout.NewPresenceTracker(broadcaster, func() time.Time { return now }, layout.WithPresenceClearGrace(25*time.Millisecond))
	defer tracker.Close()

	sub, unsub := broadcaster.Subscribe(ctx, owner, false)
	defer unsub()

	tracker.OnConnect(owner, "c1")
	active, changed := tracker.Heartbeat(owner, "ws1", "c1")
	assert.Equal(t, "c1", active)
	assert.True(t, changed)

	note := <-sub
	assert.Equal(t, "c1", note.PresenceUpdates["ws1"].ActiveClientID)

	// Disconnect triggers deferred clear after grace.
	tracker.OnDisconnect(owner, "c1")
	select {
	case note = <-sub:
		assert.Equal(t, "", note.PresenceUpdates["ws1"].ActiveClientID)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for presence clear notification")
	}
	assert.Equal(t, "", tracker.Active(owner, "ws1"))
}
