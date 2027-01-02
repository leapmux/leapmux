package layout_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/postgres"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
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
	return newLayoutFixtureAt(t, ":memory:", auth)
}

// newLayoutFixtureAt is newLayoutFixture with a chosen database path and extra
// engine options, for a test that reads the database file or the log.
func newLayoutFixtureAt(t *testing.T, dbPath string, auth layout.AuthChecker, opts ...layout.EngineOption) *layoutFixture {
	t.Helper()
	st, err := sqlite.Open(dbPath, sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(t.Context()))
	return newLayoutFixtureWithStore(t, st, auth, opts...)
}

func newLayoutFixtureWithStore(t *testing.T, st store.Store, auth layout.AuthChecker, opts ...layout.EngineOption) *layoutFixture {
	t.Helper()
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
		worker1:     storetest.SeedWorker(t, st, u.ID).ID,
		worker2:     storetest.SeedWorker(t, st, u.ID).ID,
		now:         time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
	}
	t.Cleanup(f.broadcaster.Close)
	opts = append([]layout.EngineOption{layout.WithClock(func() time.Time { return f.now })}, opts...)
	f.engine = layout.NewEngine(st, f.broadcaster, auth, opts...)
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

func (f *layoutFixture) seedPinnedTab(t *testing.T, wsID, tileID, workerID string, tabType leapmuxv1.TabType, tabID, pos, parentID string) {
	t.Helper()
	f.seedTab(t, wsID, tileID, workerID, tabType, tabID, pos, parentID)
	require.NoError(t, f.st.Layout().UpdateTabPinned(t.Context(), store.UpdateTabPinnedParams{
		UserID: f.owner, TabID: tabID, Pinned: true, Position: pos, UpdatedRev: 1,
	}))
}

// archiveWorkspace puts wsID in a new archived section.
func (f *layoutFixture) archiveWorkspace(t *testing.T, wsID string) {
	t.Helper()
	sectionID := id.Generate()
	require.NoError(t, f.st.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: f.owner, Name: "Archived", Position: "z",
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	require.NoError(t, f.st.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
		UserID: f.owner, WorkspaceID: wsID, SectionID: sectionID, Position: "a",
	}))
}

func (f *layoutFixture) exec(t *testing.T, clientID string, cmds ...*leapmuxv1.LayoutCommandEnvelope) *leapmuxv1.ExecuteLayoutCommandsResponse {
	t.Helper()
	resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner:                   f.owner,
		PrincipalID:             f.owner.String(),
		ClientID:                clientID,
		Commands:                cmds,
		CanEditCheckoutPins:     true,
		CanArrangeSidebar:       true,
		CanCloseArtifactViewers: true,
	})
	require.NoError(t, err)
	return resp
}

// nativeViewQueryCounter counts the queries for native views.
type nativeViewQueryCounter struct {
	store.Store
	queries *atomic.Int32
}

func (s nativeViewQueryCounter) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		return fn(nativeViewQueryCounter{tx, s.queries})
	})
}

func (s nativeViewQueryCounter) Layout() store.LayoutStore {
	return nativeViewQueryCounterLayout{s.Store.Layout(), s.queries}
}

type nativeViewQueryCounterLayout struct {
	store.LayoutStore
	queries *atomic.Int32
}

func (l nativeViewQueryCounterLayout) ListNativeViewsByRoots(ctx context.Context, userID userid.UserID, workerID string, rootAgentIDs []string) ([]store.LayoutTab, error) {
	l.queries.Add(1)
	return l.LayoutStore.ListNativeViewsByRoots(ctx, userID, workerID, rootAgentIDs)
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

	for _, scenario := range []string{"split before sweep", "late reorder", "stale detach", "transferred attach"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
			ident := func(id string) *leapmuxv1.TabIdent { return &leapmuxv1.TabIdent{TabId: id, TabType: agent} }
			snapshot := func() *leapmuxv1.LayoutStateSnapshot {
				t.Helper()
				s, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1, f.ws2})
				require.NoError(t, err)
				return s
			}
			initial := ""
			parent := func(id string) *leapmuxv1.LayoutCommand {
				return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabParent{SetTabParent: &leapmuxv1.SetTabParentCommand{Tab: ident("subject"), ParentTabId: id, ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: f.ws1, ParentTabId: initial}}}}
			}
			reorder := func(after bool) *leapmuxv1.LayoutCommand {
				return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_ReorderTabs{ReorderTabs: &leapmuxv1.ReorderTabsCommand{WorkspaceId: f.ws1, Source: &leapmuxv1.SidebarTabRef{Tab: ident("subject")}, Anchor: &leapmuxv1.SidebarTabRef{Tab: ident("peer")}, After: after}}}
			}
			var stale *leapmuxv1.LayoutCommand
			var newer []*leapmuxv1.LayoutCommandEnvelope
			if scenario == "split before sweep" {
				added := f.exec(t, "setup", env(1, "add", &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{WorkspaceId: f.ws1, WindowId: "float", RootNodeId: "window", Width: 400, Height: 300, Opacity: 1}}}))
				require.NotNil(t, added.GetResults()[0].GetCommitted())
				stale = &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{
					WindowId: "float",
					Mode: &leapmuxv1.CloseFloatingWindowCommand_EmptySweep{EmptySweep: &leapmuxv1.EmptyFloatingWindowSweep{
						ExpectedWorkspaceId: f.ws1,
						ExpectedRootTileId:  "window",
					}},
				}}}
				newer = append(newer, env(2, "split", &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{SplitTile: &leapmuxv1.SplitTileCommand{TileId: "window", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, ChildAId: "left", ChildBId: "right", Ratios: []float64{.5, .5}}}}))
			} else {
				if scenario == "stale detach" {
					initial = "old"
				}
				f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "old", "b", "")
				f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "peer", "n", "")
				f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "subject", "s", initial)
				switch scenario {
				case "late reorder":
					stale = reorder(true)
					newer = append(newer, env(2, "early", reorder(false)))
				case "stale detach":
					stale = parent("")
					newer = append(newer, env(2, "replace", parent("peer")))
				case "transferred attach":
					stale = parent("peer")
					for n, id := range []string{"subject", "peer"} {
						newer = append(newer, env(uint64(n+2), "move-"+id, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{Tab: ident(id), TargetTileId: f.ws2Root, SourceTileId: f.ws1Root, SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws2}}}))
					}
				}
			}
			lane := "test:layout"
			current := f.exec(t, lane, newer...)
			for _, r := range current.GetResults() {
				require.NotNil(t, r.GetCommitted(), r.GetRejected().GetMessage())
			}
			before := snapshot()
			if scenario != "late reorder" {
				lane = "other:layout"
			}
			result := f.exec(t, lane, env(1, "delayed", stale))
			assert.NotNil(t, result.GetResults()[0].GetRejected())
			if scenario == "late reorder" {
				assert.Equal(t, current.GetAckedClientSeq(), result.GetAckedClientSeq())
			}
			assert.True(t, proto.Equal(before, snapshot()), "the stale command changed the layout or revision")
		})
	}

	t.Run("native placement and retirement invalidate only their archive", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		allow := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }
		creation := func(tabID, workspaceID string) *leapmuxv1.TabCreation {
			return &leapmuxv1.TabCreation{TabId: tabID, Placement: &leapmuxv1.TabPlacement{WorkspaceId: workspaceID, Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}}, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST}}
		}
		publication := &leapmuxv1.TabPublication{Creation: creation("root", f.ws1), TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}}
		root, err := f.engine.PublishTab(ctx, f.owner, f.worker1, publication, allow)
		require.NoError(t, err)
		require.NotNil(t, root.GetPublished())
		f.archiveWorkspace(t, f.ws2)
		stamp := func() uint64 {
			item, err := f.st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: f.owner, WorkspaceID: f.ws2})
			require.NoError(t, err)
			return item.ArchivedLayoutRev
		}
		native := &leapmuxv1.PlaceNativeAgentTabRequest{RootAgentId: "root", Creation: creation("view", f.ws2), InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}}}
		faulty := layout.NewEngine(failingLayoutWrite{Store: f.st, failure: "stamp"}, f.broadcaster, stubAuthChecker{})
		t.Cleanup(faulty.Close)
		checkRollback := func(mutate func() error) {
			t.Helper()
			before := f.graph(t)
			previousStamp := stamp()
			head, err := f.st.UserSync().GetLastLayoutRev(ctx, f.owner)
			require.NoError(t, err)
			views, err := f.st.Layout().ListNativeViewsByRoots(ctx, f.owner, f.worker1, []string{"root"})
			require.NoError(t, err)
			require.ErrorIs(t, mutate(), errLayoutWrite)
			assert.True(t, proto.Equal(before, f.graph(t)))
			assert.Equal(t, previousStamp, stamp())
			afterHead, err := f.st.UserSync().GetLastLayoutRev(ctx, f.owner)
			require.NoError(t, err)
			assert.Equal(t, head, afterHead)
			afterViews, err := f.st.Layout().ListNativeViewsByRoots(ctx, f.owner, f.worker1, []string{"root"})
			require.NoError(t, err)
			assert.Equal(t, views, afterViews)
		}
		checkRollback(func() error {
			_, err := faulty.PlaceNativeAgentTab(ctx, f.owner, f.worker1, native, allow)
			return err
		})
		_, err = f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, native, allow)
		require.NoError(t, err)
		placed := stamp()
		assert.Equal(t, uint64(2), placed)
		_, err = f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, native, allow)
		require.NoError(t, err)
		assert.Equal(t, placed, stamp())
		require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{"root"}))
		checkRollback(func() error {
			return faulty.RetireNativeAgentTabs(ctx, f.owner, f.worker1, root.GetPublished().GetTab())
		})
		require.NoError(t, f.engine.RetireNativeAgentTabs(ctx, f.owner, f.worker1, root.GetPublished().GetTab()))
		assert.Equal(t, placed+1, stamp())
		require.NoError(t, f.engine.RetireNativeAgentTabs(ctx, f.owner, f.worker1, root.GetPublished().GetTab()))
		assert.Equal(t, placed+1, stamp())
		head, err := f.st.UserSync().GetLastLayoutRev(ctx, f.owner)
		require.NoError(t, err)
		assert.Equal(t, stamp(), head)
	})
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

		// Empty, oversized, and NUL idempotency keys reject with ErrInvalidArgument.
		for _, badKey := range []string{"", strings.Repeat("k", 256), "bad\x00key"} {
			_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner:       f.owner,
				PrincipalID: f.owner.String(),
				Commands:    []*leapmuxv1.LayoutCommandEnvelope{env(1, badKey, split)},
			})
			require.ErrorIs(t, err, layout.ErrInvalidArgument)
		}

		// Empty batch returns current rev/acked_client_seq without mutating or broadcasting.
		sub, unsub := f.broadcaster.Subscribe(ctx, f.owner, false)
		defer unsub()

		revBefore, err := f.st.UserSync().GetRev(ctx, f.owner)
		require.NoError(t, err)
		emptyResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    "",
		})
		require.NoError(t, err)
		assert.Equal(t, revBefore, emptyResp.GetRev())
		assert.Equal(t, uint64(0), emptyResp.GetAckedClientSeq())
		assert.Empty(t, emptyResp.GetResults())

		// Empty client_id commits cleanly and skips UpsertClientAck.
		noClientResp := f.exec(t, "", env(5, "k-empty-client", split))
		require.NotNil(t, noClientResp.GetResults()[0].GetCommitted())
		assert.Equal(t, uint64(0), noClientResp.GetAckedClientSeq())
		storedEmptyAck, err := f.st.UserSync().GetClientAck(ctx, f.owner, "")
		require.NoError(t, err)
		assert.Equal(t, uint64(0), storedEmptyAck)
		<-sub // drain mutation broadcast from noClientResp

		// client_seq = 0 commits cleanly and skips UpsertClientAck.
		zeroSeqResp := f.exec(t, "c-zero:layout", env(0, "k-zero-seq-1", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{NodeId: f.ws1Root, Ratios: []float64{0.4, 0.6}},
			},
		}))
		require.NotNil(t, zeroSeqResp.GetResults()[0].GetCommitted())
		assert.Equal(t, uint64(0), zeroSeqResp.GetAckedClientSeq())
		storedZeroAck, err := f.st.UserSync().GetClientAck(ctx, f.owner, "c-zero:layout")
		require.NoError(t, err)
		assert.Equal(t, uint64(0), storedZeroAck)
		<-sub

		// Advance ack to 3, then run client_seq = 0 and empty batch: both preserve ack = 3.
		advResp := f.exec(t, "c-zero:layout", env(3, "k-adv-seq", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{NodeId: f.ws1Root, Ratios: []float64{0.5, 0.5}},
			},
		}))
		require.NotNil(t, advResp.GetResults()[0].GetCommitted())
		assert.Equal(t, uint64(3), advResp.GetAckedClientSeq())
		<-sub

		zeroAfterAdv := f.exec(t, "c-zero:layout", env(0, "k-zero-seq-2", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{NodeId: f.ws1Root, Ratios: []float64{0.6, 0.4}},
			},
		}))
		require.NotNil(t, zeroAfterAdv.GetResults()[0].GetCommitted())
		assert.Equal(t, uint64(3), zeroAfterAdv.GetAckedClientSeq())
		<-sub

		emptyWithClient, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    "c-zero:layout",
		})
		require.NoError(t, err)
		assert.Equal(t, zeroAfterAdv.GetRev(), emptyWithClient.GetRev())
		assert.Equal(t, uint64(3), emptyWithClient.GetAckedClientSeq())
		select {
		case note := <-sub:
			t.Fatalf("unexpected broadcast on empty batch: %+v", note)
		default:
		}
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

	t.Run("close tile non-leaf sibling skips collapse, non-root recursive collapse, and guarded additional close/reparent", func(t *testing.T) {
		t.Parallel()

		// 1. Non-leaf sibling skips inverse-split collapse.
		f1 := newLayoutFixture(t, nil)
		resp := f1.exec(t, "c1:layout",
			env(1, "k-nl-s1", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f1.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "left", ChildBId: "right",
					},
				},
			}),
			env(2, "k-nl-s2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: "left", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
						ChildAId: "left-a", ChildBId: "left-b",
					},
				},
			}),
		)
		for i := range 2 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "setup cmd %d", i)
		}
		f1.seedTab(t, f1.ws1, "left-a", f1.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-la", "a", "")
		f1.seedTab(t, f1.ws1, "right", f1.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-r", "a", "")

		destLeaf := "left-a"
		resp = f1.exec(t, "c1:layout", env(3, "k-nl-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              "right",
					MigrateTabsToTileId: &destLeaf,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		snap1, err := f1.engine.GetSnapshot(ctx, f1.owner, []string{f1.ws1})
		require.NoError(t, err)
		nodes1 := make(map[string]*leapmuxv1.LayoutNodeRecord, len(snap1.GetNodes()))
		for _, n := range snap1.GetNodes() {
			nodes1[n.GetNodeId()] = n
		}
		assert.Len(t, nodes1, 4, "ws1Root, left, left-a, left-b remain without collapsing non-leaf sibling")
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, nodes1[f1.ws1Root].GetKind())
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, nodes1["left"].GetKind())
		assert.NotContains(t, nodes1, "right")
		require.Len(t, snap1.GetTabs(), 2)
		for _, tab := range snap1.GetTabs() {
			assert.Equal(t, "left-a", tab.GetTileId())
		}

		// 2. Non-root recursive close of a SPLIT migrating descendant tabs onto a
		// collapsing LEAF sibling preserves every tab on ws1Root (destId).
		f2 := newLayoutFixture(t, nil)
		resp = f2.exec(t, "c2:layout",
			env(1, "k-nr-s1", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f2.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "left", ChildBId: "right",
					},
				},
			}),
			env(2, "k-nr-s2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: "right", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
						ChildAId: "r1", ChildBId: "r2",
					},
				},
			}),
		)
		for i := range 2 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "setup cmd %d", i)
		}
		f2.seedTab(t, f2.ws1, "left", f2.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-l", "a", "")
		f2.seedTab(t, f2.ws1, "r1", f2.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-r1", "a", "")
		f2.seedTab(t, f2.ws1, "r2", f2.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-r2", "a", "")

		sibLeaf := "left"
		resp = f2.exec(t, "c2:layout", env(3, "k-nr-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              "right",
					Recursive:           true,
					MigrateTabsToTileId: &sibLeaf,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap2, err := f2.engine.GetSnapshot(ctx, f2.owner, []string{f2.ws1})
		require.NoError(t, err)
		require.Len(t, snap2.GetNodes(), 1)
		assert.Equal(t, f2.ws1Root, snap2.GetNodes()[0].GetNodeId())
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap2.GetNodes()[0].GetKind())
		require.Len(t, snap2.GetTabs(), 3)
		for _, tab := range snap2.GetTabs() {
			assert.Equal(t, f2.ws1Root, tab.GetTileId())
		}

		// 3. Guarded CloseTile with additional_close_tabs and reparents.
		f3 := newLayoutFixture(t, nil)
		resp = f3.exec(t, "c3:layout", env(1, "k-gc-split", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f3.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "left", ChildBId: "right",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f3.seedTab(t, f3.ws1, "right", f3.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "parent-r", "a", "")
		f3.seedTab(t, f3.ws1, "left", f3.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "other-parent", "a", "")
		f3.seedTab(t, f3.ws1, "left", f3.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "child-close", "b", "parent-r")
		f3.seedTab(t, f3.ws1, "left", f3.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "child-keep", "c", "parent-r")

		resp = f3.exec(t, "c3:layout", env(2, "k-gc-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:                      "right",
					EnforceExpectedPhysicalTabs: true,
					ExpectedPhysicalTabs:        []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "parent-r"}},
					AdditionalCloseTabs:         []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "child-close"}},
					Reparents: []*leapmuxv1.SetTabParentCommand{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "child-keep"}, ParentTabId: "other-parent"},
					},
					TabGuards: []*leapmuxv1.TabCloseGuard{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "parent-r"}, ExpectedWorkspaceId: f3.ws1, ExpectedWorkerId: f3.worker1, ExpectedParentRev: 0},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "child-close"}, ExpectedParentTabId: "parent-r", ExpectedWorkspaceId: f3.ws1, ExpectedWorkerId: f3.worker1, ExpectedParentRev: 0},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		keptChild, err := f3.st.Layout().GetTab(ctx, f3.owner, "child-keep")
		require.NoError(t, err)
		assert.Equal(t, "other-parent", keptChild.ParentTabID)
		assert.Equal(t, uint64(1), keptChild.ParentRev)
		assert.Equal(t, f3.ws1Root, keptChild.TileID)
		_, err = f3.st.Layout().GetTab(ctx, f3.owner, "child-close")
		assert.ErrorIs(t, err, store.ErrNotFound)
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
		f.submit(t, splitLeaf(f.ws2Root, "left", "right"))
		before, err := f.st.Layout().GetTab(ctx, f.owner, "t1")
		require.NoError(t, err)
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

		after, err := f.st.Layout().GetTab(ctx, f.owner, "t1")
		require.NoError(t, err)
		assert.Equal(t, before, after, "self-migration must preserve the inventory revision")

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

		// Make root a GRID, add a tab to cell 1,1, then recursive close root migrating to root.
		resp = f.exec(t, "c1:layout", env(5, "k-root-grid", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MakeGrid{
				MakeGrid: &leapmuxv1.MakeGridCommand{
					TileId: f.ws1Root, Rows: 2, Cols: 1,
					Cells: []*leapmuxv1.GridCellSeed{
						{NodeId: "rg0", Position: "0,0"},
						{NodeId: "rg1", Position: "1,0"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "rg1", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "t3", "a", "")

		resp = f.exec(t, "c1:layout", env(6, "k-root-grid-migrate", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              f.ws1Root,
					Recursive:           true,
					MigrateTabsToTileId: &selfID,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap, err = f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetNodes(), 1)
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, snap.GetNodes()[0].GetKind())
		require.Len(t, snap.GetTabs(), 3)
		for _, tab := range snap.GetTabs() {
			assert.Equal(t, f.ws1Root, tab.GetTileId())
		}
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

		// Swap self, ancestor/descendant (both directions), and cross-workspace reject with VALUE_DOMAIN.
		resp = f.exec(t, "c1:layout",
			env(5, "k-swap-self", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SwapTiles{
					SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "c00", TileBId: "c00"},
				},
			}),
			env(6, "k-split-c00", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: "c00", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "c00-a", ChildBId: "c00-b",
					},
				},
			}),
			env(7, "k-swap-anc-1", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SwapTiles{
					SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "c00", TileBId: "c00-a"},
				},
			}),
			env(8, "k-swap-anc-2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SwapTiles{
					SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "c00-a", TileBId: "c00"},
				},
			}),
			env(9, "k-split-ws2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f.ws2Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "w2-a", ChildBId: "w2-b",
					},
				},
			}),
			env(10, "k-swap-xws", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SwapTiles{
					SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "c01", TileBId: "w2-a"},
				},
			}),
		)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
		require.NotNil(t, resp.GetResults()[1].GetCommitted())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[2].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[3].GetRejected().GetReason())
		require.NotNil(t, resp.GetResults()[4].GetCommitted())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[5].GetRejected().GetReason())

		// Root ReplaceGridWithLeaf with non-empty replacement_leaf_id is rejected.
		resp = f.exec(t, "c1:layout", env(11, "k-rgrid-bad", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:        f.ws1Root,
					ReplacementLeafId: "extra",
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())

		// Root ReplaceGridWithLeaf in-place migrating tabs onto root succeeds.
		resp = f.exec(t, "c1:layout", env(12, "k-rgrid-ok", &leapmuxv1.LayoutCommand{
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

		// Non-root ReplaceGridWithLeaf: empty replacement_leaf_id rejected; fresh
		// replacement_leaf_id succeeds with migration, and guarded close supports
		// additional_close_tabs + reparents.
		resp = f.exec(t, "c1:layout",
			env(13, "k-nr-split", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "nr-left", ChildBId: "nr-right",
					},
				},
			}),
			env(14, "k-nr-grid", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MakeGrid{
					MakeGrid: &leapmuxv1.MakeGridCommand{
						TileId: "nr-right", Rows: 1, Cols: 2,
						Cells: []*leapmuxv1.GridCellSeed{
							{NodeId: "ng0", Position: "0,0"},
							{NodeId: "ng1", Position: "0,1"},
						},
					},
				},
			}),
		)
		for i := range 2 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "non-root grid setup %d", i)
		}
		f.seedTab(t, f.ws1, "ng0", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "ng-tab-1", "a", "")
		f.seedTab(t, f.ws1, "ng1", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "ng-tab-2", "a", "")

		resp = f.exec(t, "c1:layout", env(15, "k-nr-rgrid-empty", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId: "nr-right",
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())

		resp = f.exec(t, "c1:layout", env(16, "k-nr-rgrid-mig", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:          "nr-right",
					ReplacementLeafId:   "rep-leaf-1",
					MigrateTabsToLeafId: "rep-leaf-1",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		repNode, err := f.st.Layout().GetNode(ctx, f.owner, "rep-leaf-1")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, repNode.Kind)
		assert.Equal(t, f.ws1Root, repNode.ParentID)
		assert.Equal(t, "b", repNode.Position)
		_, err = f.st.Layout().GetNode(ctx, f.owner, "nr-right")
		assert.ErrorIs(t, err, store.ErrNotFound)
		for _, tid := range []string{"ng-tab-1", "ng-tab-2"} {
			tab, gErr := f.st.Layout().GetTab(ctx, f.owner, tid)
			require.NoError(t, gErr)
			assert.Equal(t, "rep-leaf-1", tab.TileID)
		}

		// Turn rep-leaf-1 back into a grid and close its physical tabs atomically
		// with additional_close_tabs, reparents, and guards.
		resp = f.exec(t, "c1:layout", env(17, "k-nr-grid2", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MakeGrid{
				MakeGrid: &leapmuxv1.MakeGridCommand{
					TileId: "rep-leaf-1", Rows: 1, Cols: 2,
					Cells: []*leapmuxv1.GridCellSeed{
						{NodeId: "ng2-0", Position: "0,0"},
						{NodeId: "ng2-1", Position: "0,1"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "nr-left", f.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "off-close", "b", "ng-tab-1")
		f.seedTab(t, f.ws1, "nr-left", f.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "off-reparent", "c", "ng-tab-1")

		resp = f.exec(t, "c1:layout", env(18, "k-nr-rgrid-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:                  "rep-leaf-1",
					ReplacementLeafId:           "rep-leaf-2",
					EnforceExpectedPhysicalTabs: true,
					ExpectedPhysicalTabs: []*leapmuxv1.TabIdent{
						{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ng-tab-1"},
						{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "ng-tab-2"},
					},
					AdditionalCloseTabs: []*leapmuxv1.TabIdent{
						{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "off-close"},
					},
					Reparents: []*leapmuxv1.SetTabParentCommand{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "off-reparent"}, ParentTabId: "gt1"},
					},
					TabGuards: []*leapmuxv1.TabCloseGuard{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "ng-tab-1"}, ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1, ExpectedParentRev: 0},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "ng-tab-2"}, ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1, ExpectedParentRev: 0},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "off-close"}, ExpectedParentTabId: "ng-tab-1", ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1, ExpectedParentRev: 0},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		_, err = f.st.Layout().GetNode(ctx, f.owner, "rep-leaf-2")
		require.NoError(t, err)
		_, err = f.st.Layout().GetTab(ctx, f.owner, "off-close")
		assert.ErrorIs(t, err, store.ErrNotFound)
		reparented, err := f.st.Layout().GetTab(ctx, f.owner, "off-reparent")
		require.NoError(t, err)
		assert.Equal(t, "gt1", reparented.ParentTabID)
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

		// RewriteWorkspaceLayout with replace_floating_windows=false and non-empty
		// floating_windows rejects with VALUE_DOMAIN; omitting a live main-tree tab
		// rejects with TAB_PLACEMENT_INVALID.
		resp = f.exec(t, "c1:layout",
			env(5, "k-rewrite-bad-fw", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
					RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
						WorkspaceId:            f.ws1,
						ReplaceFloatingWindows: false,
						Nodes:                  []*leapmuxv1.LayoutNodeRecord{{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}},
						FloatingWindows:        []*leapmuxv1.LayoutFloatingWindowRecord{{WindowId: "fw-x", WorkspaceId: f.ws1, RootNodeId: "fw-x-root", Width: 200, Height: 200, Opacity: 1}},
					},
				},
			}),
			env(6, "k-rewrite-unmapped", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
					RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
						WorkspaceId:            f.ws1,
						ReplaceFloatingWindows: false,
						Nodes:                  []*leapmuxv1.LayoutNodeRecord{{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF}},
						TabPlacements:          nil,
					},
				},
			}),
		)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, resp.GetResults()[1].GetRejected().GetReason())

		// RewriteWorkspaceLayout with replace_floating_windows=false preserves fw1 and fw-tab!
		resp = f.exec(t, "c1:layout", env(7, "k-rewrite", &leapmuxv1.LayoutCommand{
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
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "main-tab"}, TileId: "rw-b"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetFloatingWindows(), 1)
		require.Len(t, snap.GetTabs(), 2)

		// RewriteWorkspaceLayout with replace_floating_windows=true requires mapping
		// floating-window tabs too; omitting fw-tab rejects with TAB_PLACEMENT_INVALID.
		resp = f.exec(t, "c1:layout", env(8, "k-rewrite-fw-unmapped", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId:            f.ws1,
					ReplaceFloatingWindows: true,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
						{NodeId: "fw2-root", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
					},
					FloatingWindows: []*leapmuxv1.LayoutFloatingWindowRecord{
						{WindowId: "fw2", WorkspaceId: f.ws1, RootNodeId: "fw2-root", X: 5, Y: 5, Width: 320, Height: 240, Opacity: 1.0},
					},
					TabPlacements: []*leapmuxv1.TabPlacementTarget{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "main-tab"}, TileId: f.ws1Root},
					},
				},
			},
		}))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, resp.GetResults()[0].GetRejected().GetReason())

		// RewriteWorkspaceLayout with replace_floating_windows=true mapping ALL live
		// tabs replaces fw1 with fw2 and preserves both main-tab and fw-tab.
		resp = f.exec(t, "c1:layout", env(9, "k-rewrite-replace-fw", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId:            f.ws1,
					ReplaceFloatingWindows: true,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
						{NodeId: "fw2-root", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
					},
					FloatingWindows: []*leapmuxv1.LayoutFloatingWindowRecord{
						{WindowId: "fw2", WorkspaceId: f.ws1, RootNodeId: "fw2-root", X: 5, Y: 5, Width: 320, Height: 240, Opacity: 1.0},
					},
					TabPlacements: []*leapmuxv1.TabPlacementTarget{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "main-tab"}, TileId: f.ws1Root},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "fw-tab"}, TileId: "fw2-root"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		snap, err = f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		require.Len(t, snap.GetFloatingWindows(), 1)
		assert.Equal(t, "fw2", snap.GetFloatingWindows()[0].GetWindowId())
		assert.Equal(t, "fw2-root", snap.GetFloatingWindows()[0].GetRootNodeId())
		require.Len(t, snap.GetTabs(), 2)

		// Close floating window removes fw2, fw2-root, and fw-tab.
		resp = f.exec(t, "c1:layout", env(10, "k-closefw", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{
				CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{WindowId: "fw2"},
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
		diffBase := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED
		avm := leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_DATA
		resp := f.exec(t, "cli:layout",
			env(1, "k-parent", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabParent{
					SetTabParent: &leapmuxv1.SetTabParentCommand{
						ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: f.ws1},
						Tab:            &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "c1"},
						ParentTabId:    "p1",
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
						WorkspaceId: f.ws1,
						Source:      &leapmuxv1.SidebarTabRef{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art1"}},
						Anchor:      &leapmuxv1.SidebarTabRef{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p1"}},
					},
				},
			}),
		)
		for i := range 4 {
			require.NotNil(t, resp.GetResults()[i].GetCommitted(), "cmd %d", i)
		}
		fileRow, err := f.st.Layout().GetTab(ctx, f.owner, "c1")
		require.NoError(t, err)
		require.NotNil(t, fileRow.FileDiffBase)
		assert.Equal(t, diffBase, *fileRow.FileDiffBase)

		// Move artifact tab across workspaces updates artifact_viewer_lifetimes.workspace_id.
		resp = f.exec(t, "cli:layout", env(5, "k-move-art", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MoveTab{
				MoveTab: &leapmuxv1.MoveTabCommand{
					Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art1"},
					TargetTileId: f.ws2Root, SourceTileId: f.ws1Root, SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws2,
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
			Owner:                   f.owner,
			PrincipalID:             f.owner.String(),
			ClientID:                "cli:layout",
			Commands:                []*leapmuxv1.LayoutCommandEnvelope{env(7, "k-close-all", closeSubtree)},
			CanCloseArtifactViewers: false,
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
		f.archiveWorkspace(t, f.ws1)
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
						ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: f.ws1},
						Tab:            &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"},
						ParentTabId:    "",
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

		// Mixed live+retired CloseTabs rejects with TAB_SUBTREE_CHANGED.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "live-other", "d", "")
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(4, "k-lost-mixed", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{
							{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"},
							{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-other"},
						},
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, resp.GetResults()[0].GetRejected().GetReason())

		// Remove dereg-child and add a retired surviving child so pure lost-Worker
		// recovery detaches both live and retired surviving children cleanly!
		require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{"dereg-child"}))
		f.seedTab(t, f.ws1, f.ws1Root, retiredWorker, leapmuxv1.TabType_TAB_TYPE_AGENT, "retired-child", "e", "stale-parent")
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:         f.owner,
			PrincipalID:   f.owner.String(),
			WorkerRetired: workerRetiredFn,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(5, "k-lost-ok", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "stale-parent"}},
						Reparents: []*leapmuxv1.SetTabParentCommand{
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "live-child"}, ParentTabId: ""},
							{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "retired-child"}, ParentTabId: ""},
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
		retiredChild, err := f.st.Layout().GetTab(ctx, f.owner, "retired-child")
		require.NoError(t, err)
		assert.Empty(t, retiredChild.ParentTabID)

		// Session caller (WorkerScope == nil) targeting unauthorized worker on AddCheckoutPin
		// still enforces authChecker.CanUseWorker.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:               f.owner,
			PrincipalID:         f.owner.String(),
			CanEditCheckoutPins: true,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(6, "k-pin-dereg", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_AddCheckoutPin{
					AddCheckoutPin: &leapmuxv1.AddCheckoutPinCommand{
						WorkspaceId: f.ws1, WorkerId: deregisteringWorker, PinId: id.Generate(),
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[0].GetRejected().GetReason())
	})

	t.Run("workspace ACL, principal mismatch replay, tab close scope, and pin edit gates", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("transient store failure")
		failAuth := false
		var f *layoutFixture
		auth := stubAuthChecker{
			allowWS: func(wsID, _ string) (bool, error) {
				return wsID == f.ws1, nil
			},
			allowWorker: func(_, _ string) (bool, error) {
				if failAuth {
					return false, boom
				}
				return true, nil
			},
		}
		f = newLayoutFixture(t, auth)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker2, leapmuxv1.TabType_TAB_TYPE_AGENT, "w2-tab", "a", "")

		// Forbidden workspace (CanAccessWorkspace=false) and unknown workspace.
		resp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				env(1, "k-ws-forbid", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_SplitTile{
						SplitTile: &leapmuxv1.SplitTileCommand{
							TileId: f.ws2Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
							ChildAId: "fa", ChildBId: "fb",
						},
					},
				}),
				env(2, "k-ws-unknown", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
						AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
							WindowId: "fw-unk", WorkspaceId: id.Generate(), RootNodeId: "fw-unk-root",
							X: 0, Y: 0, Width: 200, Height: 200, Opacity: 1.0,
						},
					},
				}),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, resp.GetResults()[1].GetRejected().GetReason())

		// Mismatched principal_id on idempotency replay rejects with IDEMPOTENCY_CONFLICT.
		splitCmd := &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "p-a", ChildBId: "p-b",
				},
			},
		}
		origResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands:    []*leapmuxv1.LayoutCommandEnvelope{env(3, "k-principal-replay", splitCmd)},
		})
		require.NoError(t, err)
		require.NotNil(t, origResp.GetResults()[0].GetCommitted())

		mismatchResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: "other-principal",
			Commands:    []*leapmuxv1.LayoutCommandEnvelope{env(3, "k-principal-replay", splitCmd)},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_IDEMPOTENCY_CONFLICT, mismatchResp.GetResults()[0].GetRejected().GetReason())

		// Missing TabCloseScopeAllowed blocks both CloseTabs and CloseTile.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:                f.owner,
			PrincipalID:          f.owner.String(),
			TabCloseScopeAllowed: func(leapmuxv1.TabType) bool { return false },
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				env(4, "k-noscope-tab", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "w2-tab"}},
						},
					},
				}),
				env(5, "k-noscope-tile", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTile{
						CloseTile: &leapmuxv1.CloseTileCommand{TileId: "p-a"},
					},
				}),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[1].GetRejected().GetReason())

		// WorkerScope narrowing blocks closing tab on worker2.
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			WorkerScope: func(wid string) bool { return wid == f.worker1 },
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(6, "k-scope", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseTabsCommand{
						Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "w2-tab"}},
					},
				},
			})},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, resp.GetResults()[0].GetRejected().GetReason())

		// CanEditCheckoutPins=false blocks both AddCheckoutPin and RemoveCheckoutPin.
		pinID := id.Generate()
		resp, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:               f.owner,
			PrincipalID:         f.owner.String(),
			CanEditCheckoutPins: false,
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				env(7, "k-nopin-add", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_AddCheckoutPin{
						AddCheckoutPin: &leapmuxv1.AddCheckoutPinCommand{
							WorkspaceId: f.ws1, WorkerId: f.worker1, PinId: pinID,
						},
					},
				}),
				env(8, "k-nopin-rm", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_RemoveCheckoutPin{
						RemoveCheckoutPin: &leapmuxv1.RemoveCheckoutPinCommand{
							WorkspaceId: f.ws1, PinId: pinID,
						},
					},
				}),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[1].GetRejected().GetReason())

		// Transient authChecker error aborts the transaction cleanly (not a permanent rejection).
		failAuth = true
		_, err = f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(9, "k-err", &leapmuxv1.LayoutCommand{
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

// publishReceiptTab opens a tab on a Worker, and returns its publication and its
// identity.
func (f *layoutFixture) publishReceiptTab(t *testing.T, workerID, tabID string) (*leapmuxv1.TabPublication, *leapmuxv1.TabIdent) {
	t.Helper()
	publication := agentPublication(f.ws1, tabID)
	response, err := f.engine.PublishTab(t.Context(), f.owner, workerID, publication, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished(), response)
	return publication, response.GetPublished().GetTab()
}

// closeReceiptTab closes tab the way a user does, without its Worker.
func (f *layoutFixture) closeReceiptTab(t *testing.T, tab *leapmuxv1.TabIdent) {
	t.Helper()
	response, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner: f.owner, PrincipalID: f.owner.String(),
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "close-"+tab.GetTabId(), &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{tab}}},
		})},
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetResults()[0].GetCommitted(), response.GetResults()[0])
}

func (f *layoutFixture) receiptExists(t *testing.T, workerID, tabID string) bool {
	t.Helper()
	_, err := f.st.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: f.owner, WorkerID: workerID, TabID: tabID})
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	require.NoError(t, err)
	return true
}

func (f *layoutFixture) beginInventory(t *testing.T) *layout.WorkerTabInventorySnapshot {
	t.Helper()
	snapshot, err := f.engine.BeginWorkerTabInventory(t.Context(), f.owner, f.worker1)
	require.NoError(t, err)
	return snapshot
}

type nudgeRecorder struct{ workers []string }

func (r *nudgeRecorder) NudgeReconcile(workerID string) { r.workers = append(r.workers, workerID) }

// The user closes a tab at the Hub first and on its Worker second. When the second call
// fails, only the nudge tells the Worker before its hourly pass, and the agent keeps
// running until then.
func TestEngine_AClosedTabNudgesItsWorker(t *testing.T) {
	t.Parallel()
	nudges := &nudgeRecorder{}
	f := newLayoutFixtureAt(t, ":memory:", nil, layout.WithReconcileNudger(nudges))
	_, first := f.publishReceiptTab(t, f.worker1, "first")
	_, second := f.publishReceiptTab(t, f.worker1, "second")
	_, elsewhere := f.publishReceiptTab(t, f.worker2, "elsewhere")
	require.Empty(t, nudges.workers, "precondition: an open tab needs no nudge")

	closeTabs := func(clientSeq uint64, tabs ...*leapmuxv1.TabIdent) *leapmuxv1.LayoutCommandResult {
		response, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
			Owner: f.owner, PrincipalID: f.owner.String(),
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(clientSeq, "close-"+tabs[0].GetTabId(), &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: tabs}},
			})},
		})
		require.NoError(t, err)
		return response.GetResults()[0]
	}
	require.NotNil(t, closeTabs(1, first, second).GetCommitted())
	assert.Equal(t, []string{f.worker1}, nudges.workers, "one nudge for each Worker of the closed tabs")

	require.NotNil(t, closeTabs(1, first, second).GetCommitted(), "precondition: the receipt answers the repeated command")
	require.NotNil(t, closeTabs(2, &leapmuxv1.TabIdent{TabType: elsewhere.GetTabType(), TabId: "missing"}))
	assert.Len(t, nudges.workers, 1, "a command that closes nothing sends no nudge")
}

// The Worker gives an agent the shared memory of its workspace, and a move has no call to it.
func TestEngine_ATabThatMovesToAnotherWorkspaceNudgesItsWorker(t *testing.T) {
	t.Parallel()
	nudges := &nudgeRecorder{}
	f := newLayoutFixtureAt(t, ":memory:", nil, layout.WithReconcileNudger(nudges))
	_, tab := f.publishReceiptTab(t, f.worker1, "moved")
	move := func(seq uint64, target, workspace string) *leapmuxv1.LayoutCommandResult {
		response := f.exec(t, "client", env(seq, fmt.Sprintf("move-%d", seq), &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{Tab: tab, TargetTileId: target, SourceWorkspaceId: f.ws1, SourceTileId: f.ws1Root, TargetWorkspaceId: workspace}},
		}))
		require.NotNil(t, response.GetResults()[0].GetCommitted(), response.GetResults()[0])
		return response.Results[0]
	}
	move(1, f.ws1Root, f.ws1)
	assert.Empty(t, nudges.workers, "a move inside a workspace changes nothing for the Worker")
	first := move(2, f.ws2Root, f.ws2)
	assert.Equal(t, f.ws2Root, first.GetCommitted().GetEffects().GetDestinationTileId())
	row, err := f.st.Layout().GetTab(t.Context(), f.owner, tab.TabId)
	require.NoError(t, err)
	assert.Equal(t, f.ws2, row.WorkspaceID)
	assert.Equal(t, f.ws2Root, row.TileID)
	state := f.layoutState(t)
	replayed := move(2, f.ws2Root, f.ws2)
	assert.True(t, proto.Equal(first, replayed))
	assert.Equal(t, state, f.layoutState(t))
	assert.Equal(t, []string{f.worker1}, nudges.workers)
}

// The receipt of a closed tab is the only retirement proof of its Worker, and it
// answers a repeated publication. It stays until a complete inventory states
// that the Worker neither hosts the tab nor still closes it.
func TestEngine_InventoryDeletesTheReceiptsOfFinishedCloses(t *testing.T) {
	t.Parallel()

	t.Run("a hosted and a closing tab keep their receipts", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		_, hosted := f.publishReceiptTab(t, f.worker1, "hosted")
		repeated, closing := f.publishReceiptTab(t, f.worker1, "closing")
		_, finished := f.publishReceiptTab(t, f.worker1, "finished")
		_, elsewhere := f.publishReceiptTab(t, f.worker2, "elsewhere")
		for _, tab := range []*leapmuxv1.TabIdent{hosted, closing, finished, elsewhere} {
			f.closeReceiptTab(t, tab)
		}
		revision, err := f.st.UserSync().GetRev(t.Context(), f.owner)
		require.NoError(t, err)

		snapshot := f.beginInventory(t)
		snapshot.RecordHostedTabs([]*leapmuxv1.TabIdent{hosted})
		snapshot.RecordClosingTabs([]*leapmuxv1.TabIdent{closing})
		assert.True(t, f.receiptExists(t, f.worker1, "finished"), "an inventory that is not complete deletes nothing")
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), snapshot))
		assert.True(t, f.receiptExists(t, f.worker1, "hosted"))
		assert.True(t, f.receiptExists(t, f.worker1, "closing"))
		assert.False(t, f.receiptExists(t, f.worker1, "finished"))
		assert.True(t, f.receiptExists(t, f.worker2, "elsewhere"), "the inventory states nothing about another Worker")

		proofs, err := f.engine.CheckTabRetirement(t.Context(), f.owner, f.worker1, []*leapmuxv1.TabIdent{hosted, closing})
		require.NoError(t, err)
		assert.Len(t, proofs, 2, "the Worker can still prove both retirements")
		_, err = f.engine.PublishTab(t.Context(), f.owner, f.worker1, repeated, nil)
		require.NoError(t, err)
		_, err = f.st.Layout().GetTab(t.Context(), f.owner, "closing")
		require.ErrorIs(t, err, store.ErrNotFound, "a repeated publication does not open the closed tab again")

		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), f.beginInventory(t)))
		assert.False(t, f.receiptExists(t, f.worker1, "hosted"))
		assert.False(t, f.receiptExists(t, f.worker1, "closing"))
		after, err := f.st.UserSync().GetRev(t.Context(), f.owner)
		require.NoError(t, err)
		assert.Equal(t, revision, after, "a deleted receipt changes no layout")
	})

	t.Run("an open tab keeps its receipt until the next inventory after its close", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.publishReceiptTab(t, f.worker1, "lost")
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), f.beginInventory(t)))
		_, err := f.st.Layout().GetTab(t.Context(), f.owner, "lost")
		require.ErrorIs(t, err, store.ErrNotFound, "precondition: the inventory retired the tab that the Worker lost")
		assert.True(t, f.receiptExists(t, f.worker1, "lost"))
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), f.beginInventory(t)))
		assert.False(t, f.receiptExists(t, f.worker1, "lost"))
	})

	t.Run("the inventory retires a pinned tab that the Worker lost", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		_, tab := f.publishReceiptTab(t, f.worker1, "lost-pinned")
		require.NoError(t, f.st.Layout().UpdateTabPinned(t.Context(), store.UpdateTabPinnedParams{
			UserID: f.owner, TabID: tab.GetTabId(), Pinned: true, Position: "n",
		}))
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), f.beginInventory(t)))
		_, err := f.st.Layout().GetTab(t.Context(), f.owner, tab.GetTabId())
		require.ErrorIs(t, err, store.ErrNotFound, "a pin refuses a close command, not the loss of the resource")
	})

	t.Run("a tab that opens and closes during the inventory keeps its receipt", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		_, open := f.publishReceiptTab(t, f.worker1, "open")
		snapshot := f.beginInventory(t)
		f.publishReceiptTab(t, f.worker1, "new-open")
		_, brief := f.publishReceiptTab(t, f.worker1, "new-closed")
		f.closeReceiptTab(t, brief)
		f.closeReceiptTab(t, open)
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), snapshot))
		for _, tabID := range []string{"open", "new-open", "new-closed"} {
			assert.True(t, f.receiptExists(t, f.worker1, tabID), tabID)
		}
	})

	t.Run("the fence of a canceled creation goes away", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		publication, tab := f.publishReceiptTab(t, f.worker1, "template")
		fenced := proto.CloneOf(publication)
		fenced.Creation.TabId = "fenced"
		_, err := f.engine.CancelTabPublication(t.Context(), f.owner, f.worker1, fenced,
			leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY)
		require.NoError(t, err)
		require.True(t, f.receiptExists(t, f.worker1, "fenced"))

		snapshot := f.beginInventory(t)
		snapshot.RecordHostedTabs([]*leapmuxv1.TabIdent{tab})
		snapshot.RecordClosingTabs([]*leapmuxv1.TabIdent{{TabType: fenced.GetTabType(), TabId: "fenced"}})
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), snapshot))
		assert.True(t, f.receiptExists(t, f.worker1, "fenced"), "the Worker has not finished the cancellation")

		snapshot = f.beginInventory(t)
		snapshot.RecordHostedTabs([]*leapmuxv1.TabIdent{tab})
		require.NoError(t, f.engine.FinishWorkerTabInventory(t.Context(), snapshot))
		assert.False(t, f.receiptExists(t, f.worker1, "fenced"))
		assert.True(t, f.receiptExists(t, f.worker1, "template"))
	})

	t.Run("the inventory of an ended connection deletes nothing", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		_, tab := f.publishReceiptTab(t, f.worker1, "closed")
		f.closeReceiptTab(t, tab)
		snapshot := f.beginInventory(t)
		ended, end := context.WithCancel(t.Context())
		end()
		require.Error(t, f.engine.FinishWorkerTabInventory(ended, snapshot))
		assert.True(t, f.receiptExists(t, f.worker1, "closed"))
	})
}

func TestEngine_PublishTabPresentationValidationAndPersistence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	allowAll := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }

	t.Run("persists artifact_view_mode and file presentation fields", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		artMode := leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_DATA
		resArt, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
			TabType:             leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
			InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			Creation: &leapmuxv1.TabCreation{
				TabId: "art-pres",
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: f.ws1,
					Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
				Presentation: &leapmuxv1.TabPresentation{
					ArtifactViewMode: &artMode,
				},
			},
		}, allowAll)
		require.NoError(t, err)
		require.NotNil(t, resArt.GetPublished())

		artRow, err := f.st.Layout().GetTab(ctx, f.owner, "art-pres")
		require.NoError(t, err)
		require.NotNil(t, artRow.ArtifactViewMode, "PublishTab must persist artifact_view_mode")
		assert.Equal(t, artMode, *artRow.ArtifactViewMode)

		dispMode := leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SPLIT
		fileMode := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF
		diffBase := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED
		resFile, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
			TabType:             leapmuxv1.TabType_TAB_TYPE_FILE,
			InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			Creation: &leapmuxv1.TabCreation{
				TabId: "file-pres",
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: f.ws1,
					Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
				Presentation: &leapmuxv1.TabPresentation{
					DisplayMode:  &dispMode,
					FileViewMode: &fileMode,
					FileDiffBase: &diffBase,
				},
			},
		}, allowAll)
		require.NoError(t, err)
		require.NotNil(t, resFile.GetPublished())

		fileRow, err := f.st.Layout().GetTab(ctx, f.owner, "file-pres")
		require.NoError(t, err)
		require.NotNil(t, fileRow.DisplayMode)
		assert.Equal(t, dispMode, *fileRow.DisplayMode)
		require.NotNil(t, fileRow.FileViewMode)
		assert.Equal(t, fileMode, *fileRow.FileViewMode)
		require.NotNil(t, fileRow.FileDiffBase)
		assert.Equal(t, diffBase, *fileRow.FileDiffBase)

		// Unspecified enum values are stored as unset (nil).
		unspecDM := leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_UNSPECIFIED
		unspecFVM := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNSPECIFIED
		unspecAVM := leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_UNSPECIFIED
		unspecFDB := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_UNSPECIFIED
		resUnspec, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
			TabType:             leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
			InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
			Creation: &leapmuxv1.TabCreation{
				TabId: "art-unspec",
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: f.ws1,
					Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
				Presentation: &leapmuxv1.TabPresentation{
					DisplayMode:      &unspecDM,
					FileViewMode:     &unspecFVM,
					ArtifactViewMode: &unspecAVM,
					FileDiffBase:     &unspecFDB,
				},
			},
		}, allowAll)
		require.NoError(t, err)
		require.NotNil(t, resUnspec.GetPublished())
		unspecRow, err := f.st.Layout().GetTab(ctx, f.owner, "art-unspec")
		require.NoError(t, err)
		assert.Nil(t, unspecRow.DisplayMode)
		assert.Nil(t, unspecRow.FileViewMode)
		assert.Nil(t, unspecRow.ArtifactViewMode)
		assert.Nil(t, unspecRow.FileDiffBase)

		// Snapshot exposes persisted presentation fields including artifact_view_mode.
		snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
		require.NoError(t, err)
		var snapArt *leapmuxv1.LayoutTabRecord
		for _, tab := range snap.GetTabs() {
			if tab.GetTab().GetTabId() == "art-pres" {
				snapArt = tab
			}
		}
		require.NotNil(t, snapArt)
		assert.Equal(t, artMode, snapArt.GetArtifactViewMode())
	})

	t.Run("each window changes only the presentation registers that it sets", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_FILE, "file", "a", "")
		set := func(clientID, key string, cmd *leapmuxv1.SetTabPresentationCommand) *leapmuxv1.LayoutCommandResult {
			t.Helper()
			cmd.Tab = &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file"}
			return f.exec(t, clientID, env(1, key, &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabPresentation{SetTabPresentation: cmd},
			})).GetResults()[0]
		}
		stored := func() (*leapmuxv1.TabFileViewMode, *leapmuxv1.TabFileDiffBase) {
			t.Helper()
			row, err := f.st.Layout().GetTab(ctx, f.owner, "file")
			require.NoError(t, err)
			return row.FileViewMode, row.FileDiffBase
		}
		working := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_WORKING
		staged := leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED
		unified := leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNIFIED_DIFF

		require.NotNil(t, set("one:layout", "base", &leapmuxv1.SetTabPresentationCommand{FileDiffBase: &staged}).GetCommitted())
		require.NotNil(t, set("two:layout", "view", &leapmuxv1.SetTabPresentationCommand{FileViewMode: &unified}).GetCommitted())
		view, base := stored()
		assert.Equal(t, &unified, view)
		assert.Equal(t, &staged, base, "the view mode of another window must keep the diff base")

		// The last command wins for one register.
		require.NotNil(t, set("three:layout", "base-2", &leapmuxv1.SetTabPresentationCommand{FileDiffBase: &working}).GetCommitted())
		view, base = stored()
		assert.Equal(t, &unified, view)
		assert.Equal(t, &working, base)

		// The first unknown ordinal of each register changes nothing, also not the other register.
		for key, cmd := range map[string]*leapmuxv1.SetTabPresentationCommand{
			"base-3": {
				FileViewMode: leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_HEAD.Enum(),
				FileDiffBase: leapmuxv1.TabFileDiffBase(5).Enum(),
			},
			"view-3": {
				FileViewMode: leapmuxv1.TabFileViewMode(7).Enum(),
				FileDiffBase: leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED.Enum(),
			},
		} {
			rejected := set(key+":layout", key, cmd).GetRejected()
			require.NotNil(t, rejected, key)
			assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, rejected.GetReason(), key)
			view, base = stored()
			assert.Equal(t, &unified, view, key)
			assert.Equal(t, &working, base, key)
		}

		// Every declared value round-trips.
		for ordinal := range leapmuxv1.TabFileDiffBase_name {
			if ordinal == 0 {
				continue
			}
			want := leapmuxv1.TabFileDiffBase(ordinal)
			require.NotNil(t, set(fmt.Sprintf("diff-%d:layout", ordinal), "each-"+want.String(), &leapmuxv1.SetTabPresentationCommand{FileDiffBase: &want}).GetCommitted(), want)
			_, base = stored()
			assert.Equal(t, &want, base)
		}
		for ordinal := range leapmuxv1.TabFileViewMode_name {
			if ordinal == 0 {
				continue
			}
			want := leapmuxv1.TabFileViewMode(ordinal)
			require.NotNil(t, set(fmt.Sprintf("view-%d:layout", ordinal), "each-"+want.String(), &leapmuxv1.SetTabPresentationCommand{FileViewMode: &want}).GetCommitted(), want)
			view, _ = stored()
			assert.Equal(t, &want, view)
		}
		require.NotNil(t, set("restore:layout", "restore", &leapmuxv1.SetTabPresentationCommand{FileViewMode: &unified}).GetCommitted())

		// UNSPECIFIED clears the register.
		require.NotNil(t, set("five:layout", "base-4", &leapmuxv1.SetTabPresentationCommand{
			FileDiffBase: leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_UNSPECIFIED.Enum(),
		}).GetCommitted())
		view, base = stored()
		assert.Equal(t, &unified, view)
		assert.Nil(t, base)
	})

	t.Run("rejects out-of-range presentation enums with VALUE_DOMAIN", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		badDisplay := leapmuxv1.TabDisplayMode(99)
		negDisplay := leapmuxv1.TabDisplayMode(-1)
		badFileView := leapmuxv1.TabFileViewMode(99)
		negFileView := leapmuxv1.TabFileViewMode(-1)
		badArtView := leapmuxv1.TabArtifactViewMode(99)
		negArtView := leapmuxv1.TabArtifactViewMode(-1)
		badDiffBase := leapmuxv1.TabFileDiffBase(99)
		negDiffBase := leapmuxv1.TabFileDiffBase(-1)

		invalidCases := []struct {
			name    string
			tabID   string
			tabType leapmuxv1.TabType
			pres    *leapmuxv1.TabPresentation
		}{
			{
				name:    "display_mode above range",
				tabID:   "bad-dm-hi",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{DisplayMode: &badDisplay},
			},
			{
				name:    "display_mode negative",
				tabID:   "bad-dm-neg",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{DisplayMode: &negDisplay},
			},
			{
				name:    "file_view_mode above range",
				tabID:   "bad-fvm-hi",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{FileViewMode: &badFileView},
			},
			{
				name:    "file_view_mode negative",
				tabID:   "bad-fvm-neg",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{FileViewMode: &negFileView},
			},
			{
				name:    "artifact_view_mode above range",
				tabID:   "bad-avm-hi",
				tabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
				pres:    &leapmuxv1.TabPresentation{ArtifactViewMode: &badArtView},
			},
			{
				name:    "artifact_view_mode negative",
				tabID:   "bad-avm-neg",
				tabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
				pres:    &leapmuxv1.TabPresentation{ArtifactViewMode: &negArtView},
			},
			{
				name:    "file_diff_base above range",
				tabID:   "bad-fdb-hi",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{FileDiffBase: &badDiffBase},
			},
			{
				name:    "file_diff_base negative",
				tabID:   "bad-fdb-neg",
				tabType: leapmuxv1.TabType_TAB_TYPE_FILE,
				pres:    &leapmuxv1.TabPresentation{FileDiffBase: &negDiffBase},
			},
		}

		for _, tc := range invalidCases {
			req := &leapmuxv1.TabPublication{
				TabType:             tc.tabType,
				InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
				Creation: &leapmuxv1.TabCreation{
					TabId: tc.tabID,
					Placement: &leapmuxv1.TabPlacement{
						WorkspaceId: f.ws1,
						Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
						Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
					},
					Presentation: tc.pres,
				},
			}
			resp, pubErr := f.engine.PublishTab(ctx, f.owner, f.worker1, req, allowAll)
			require.NoError(t, pubErr, tc.name)
			require.NotNil(t, resp.GetRejected(), tc.name)
			assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetRejected().GetReason(), tc.name)

			_, getErr := f.st.Layout().GetTab(ctx, f.owner, tc.tabID)
			assert.ErrorIs(t, getErr, store.ErrNotFound, tc.name)

			// Replaying the same invalid publication returns the stored rejection receipt.
			replayResp, replayErr := f.engine.PublishTab(ctx, f.owner, f.worker1, req, allowAll)
			require.NoError(t, replayErr, tc.name)
			require.NotNil(t, replayResp.GetRejected(), tc.name)
			assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, replayResp.GetRejected().GetReason(), tc.name)
		}
	})
}

func TestEngine_MultiHubSharedSQLNoRAMDrift(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Use a file-backed WAL SQLite store (MaxConns > 1) so two independent
	// layout.Engine instances truly contend across concurrent connections.
	dbPath := filepath.Join(t.TempDir(), "multihub.db")
	st, err := sqlite.Open(dbPath, sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	u := storetest.SeedUser(t, st, "multihub-owner")
	owner := userid.MustNew(u.ID)
	ws1, ws1Root := id.Generate(), id.Generate()
	ws2, ws2Root := id.Generate(), id.Generate()
	worker1 := id.Generate()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	for _, ws := range []struct{ id, root, title string }{
		{ws1, ws1Root, "Workspace 1"},
		{ws2, ws2Root, "Workspace 2"},
	} {
		require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID:          ws.id,
			OwnerUserID: owner,
			RootNodeID:  ws.root,
		}))
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      ws.root,
			WorkspaceID: ws.id,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
	}

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)

	hub1 := layout.NewEngine(st, broadcaster, stubAuthChecker{}, layout.WithClock(func() time.Time { return now }))
	t.Cleanup(hub1.Close)
	hub2 := layout.NewEngine(st, broadcaster, stubAuthChecker{}, layout.WithClock(func() time.Time { return now }))
	t.Cleanup(hub2.Close)

	sub, unsub := broadcaster.Subscribe(ctx, owner, false)
	defer unsub()

	// Sequential smoke check: Hub 1 splits ws1 and ws2, Hub 2 immediately mutates ws1.
	resp1, err := hub1.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner: owner, PrincipalID: owner.String(), ClientID: "c1:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{
			env(1, "mh-split-ws1", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "mh-a", ChildBId: "mh-b",
					},
				},
			}),
			env(2, "mh-split-ws2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: ws2Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "w2-a", ChildBId: "w2-b",
					},
				},
			}),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp1.GetResults()[0].GetCommitted())
	require.NotNil(t, resp1.GetResults()[1].GetCommitted())

	resp2, err := hub2.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner: owner, PrincipalID: owner.String(), ClientID: "c2:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "mh-ratio-init", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
					NodeId: ws1Root, Ratios: []float64{0.2, 0.8},
				},
			},
		})},
	})
	require.NoError(t, err)
	require.NotNil(t, resp2.GetResults()[0].GetCommitted())
	assert.Greater(t, resp2.GetRev(), resp1.GetRev())

	note := <-sub
	assert.Equal(t, resp2.GetRev(), note.Rev)
	assert.NotZero(t, note.Domains&syncbus.DomainLayout)

	// Seed ordinary and artifact tabs on both workspaces.
	seedTab := func(wsID, tileID, tabID, pos string, tabType leapmuxv1.TabType) {
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:      owner,
			TabID:       tabID,
			WorkspaceID: wsID,
			TileID:      tileID,
			TabType:     tabType,
			WorkerID:    worker1,
			Position:    pos,
			UpdatedRev:  resp2.GetRev(),
		}))
		if tabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
				return tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
					TabID:       tabID,
					WorkerID:    worker1,
					WorkspaceID: wsID,
				})
			}))
		}
	}
	seedTab(ws1, "mh-a", "t-ws1-1", "a", leapmuxv1.TabType_TAB_TYPE_AGENT)
	seedTab(ws1, "mh-a", "t-ws1-2", "b", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	seedTab(ws1, "mh-a", "art-1", "c", leapmuxv1.TabType_TAB_TYPE_ARTIFACT)
	seedTab(ws2, "w2-a", "t-ws2-1", "a", leapmuxv1.TabType_TAB_TYPE_AGENT)
	seedTab(ws2, "w2-a", "t-ws2-2", "b", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	seedTab(ws2, "w2-a", "art-2", "c", leapmuxv1.TabType_TAB_TYPE_ARTIFACT)

	// Run concurrent conflicting single-workspace mutations and opposite-direction
	// cross-workspace moves (including artifact tabs) across Hub 1 and Hub 2.
	const iterations = 12
	start := make(chan struct{})
	errCh := make(chan error, 4*iterations*2)
	var splitCommits atomic.Int32
	var wg sync.WaitGroup

	// Worker A (Hub 1): conflicting ratio updates + competing split on ws1.
	wg.Go(func() {
		<-start
		for i := range iterations {
			r := 0.25 + float64(i%5)*0.1
			resp, execErr := hub1.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner:                   owner,
				PrincipalID:             owner.String(),
				ClientID:                "h1-ws1:layout",
				CanCloseArtifactViewers: true,
				Commands: []*leapmuxv1.LayoutCommandEnvelope{
					env(uint64(i*2+1), fmt.Sprintf("h1-ratio-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
							UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
								NodeId: ws1Root, Ratios: []float64{r, 1 - r},
							},
						},
					}),
					env(uint64(i*2+2), fmt.Sprintf("compete-split-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_SplitTile{
							SplitTile: &leapmuxv1.SplitTileCommand{
								TileId: "mh-b", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
								ChildAId: fmt.Sprintf("h1-sub-a-%d", i), ChildBId: fmt.Sprintf("h1-sub-b-%d", i),
							},
						},
					}),
				},
			})
			if execErr != nil {
				errCh <- fmt.Errorf("hub1 ws1 iter %d: %w", i, execErr)
				return
			}
			if resp.GetResults()[0].GetCommitted() == nil {
				errCh <- fmt.Errorf("hub1 ws1 ratio iter %d unexpectedly rejected: %v", i, resp.GetResults()[0].GetRejected())
				return
			}
			if resp.GetResults()[1].GetCommitted() != nil {
				splitCommits.Add(1)
			} else if reason := resp.GetResults()[1].GetRejected().GetReason(); reason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN {
				errCh <- fmt.Errorf("hub1 ws1 split iter %d unexpected rejection reason: %v", i, reason)
				return
			}
		}
	})

	// Worker B (Hub 2): conflicting ratio updates + competing split on ws1.
	wg.Go(func() {
		<-start
		for i := range iterations {
			r := 0.30 + float64(i%4)*0.1
			resp, execErr := hub2.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner:                   owner,
				PrincipalID:             owner.String(),
				ClientID:                "h2-ws1:layout",
				CanCloseArtifactViewers: true,
				Commands: []*leapmuxv1.LayoutCommandEnvelope{
					env(uint64(i*2+1), fmt.Sprintf("h2-ratio-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
							UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
								NodeId: ws1Root, Ratios: []float64{r, 1 - r},
							},
						},
					}),
					env(uint64(i*2+2), fmt.Sprintf("h2-split-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_SplitTile{
							SplitTile: &leapmuxv1.SplitTileCommand{
								TileId: "mh-b", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
								ChildAId: fmt.Sprintf("h2-sub-a-%d", i), ChildBId: fmt.Sprintf("h2-sub-b-%d", i),
							},
						},
					}),
				},
			})
			if execErr != nil {
				errCh <- fmt.Errorf("hub2 ws1 iter %d: %w", i, execErr)
				return
			}
			if resp.GetResults()[0].GetCommitted() == nil {
				errCh <- fmt.Errorf("hub2 ws1 ratio iter %d unexpectedly rejected: %v", i, resp.GetResults()[0].GetRejected())
				return
			}
			if resp.GetResults()[1].GetCommitted() != nil {
				splitCommits.Add(1)
			} else if reason := resp.GetResults()[1].GetRejected().GetReason(); reason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN {
				errCh <- fmt.Errorf("hub2 ws1 split iter %d unexpected rejection reason: %v", i, reason)
				return
			}
		}
	})

	sourceFor := func(target string) (string, string, string) {
		if target == "mh-a" {
			return "w2-a", ws2, ws1
		}
		return "mh-a", ws1, ws2
	}
	// Worker C (Hub 1): moves t-ws1-1 and art-1 across ws1 <-> ws2.
	wg.Go(func() {
		<-start
		for i := range iterations {
			targetTile := "w2-a"
			if i%2 == 1 {
				targetTile = "mh-a"
			}
			sourceTile, sourceWS, targetWS := sourceFor(targetTile)
			resp, execErr := hub1.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner:                   owner,
				PrincipalID:             owner.String(),
				ClientID:                "h1-xws:layout",
				CanCloseArtifactViewers: true,
				Commands: []*leapmuxv1.LayoutCommandEnvelope{
					env(uint64(i*2+1), fmt.Sprintf("h1-mv-tab-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_MoveTab{
							MoveTab: &leapmuxv1.MoveTabCommand{
								Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "t-ws1-1"},
								TargetTileId: targetTile, SourceTileId: sourceTile, SourceWorkspaceId: sourceWS, TargetWorkspaceId: targetWS,
							},
						},
					}),
					env(uint64(i*2+2), fmt.Sprintf("h1-mv-art-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_MoveTab{
							MoveTab: &leapmuxv1.MoveTabCommand{
								Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art-1"},
								TargetTileId: targetTile, SourceTileId: sourceTile, SourceWorkspaceId: sourceWS, TargetWorkspaceId: targetWS,
							},
						},
					}),
				},
			})
			if execErr != nil {
				errCh <- fmt.Errorf("hub1 xws iter %d: %w", i, execErr)
				return
			}
			for j, res := range resp.GetResults() {
				if res.GetCommitted() == nil {
					errCh <- fmt.Errorf("hub1 xws iter %d cmd %d rejected: %v", i, j, res.GetRejected())
					return
				}
			}
		}
	})

	// Worker D (Hub 2): moves t-ws2-1 and art-2 across ws2 <-> ws1 (opposite direction).
	wg.Go(func() {
		<-start
		for i := range iterations {
			targetTile := "mh-a"
			if i%2 == 1 {
				targetTile = "w2-a"
			}
			sourceTile, sourceWS, targetWS := sourceFor(targetTile)
			resp, execErr := hub2.ExecuteCommands(ctx, layout.ExecuteInput{
				Owner:                   owner,
				PrincipalID:             owner.String(),
				ClientID:                "h2-xws:layout",
				CanCloseArtifactViewers: true,
				Commands: []*leapmuxv1.LayoutCommandEnvelope{
					env(uint64(i*2+1), fmt.Sprintf("h2-mv-tab-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_MoveTab{
							MoveTab: &leapmuxv1.MoveTabCommand{
								Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "t-ws2-1"},
								TargetTileId: targetTile, SourceTileId: sourceTile, SourceWorkspaceId: sourceWS, TargetWorkspaceId: targetWS,
							},
						},
					}),
					env(uint64(i*2+2), fmt.Sprintf("h2-mv-art-%d", i), &leapmuxv1.LayoutCommand{
						Kind: &leapmuxv1.LayoutCommand_MoveTab{
							MoveTab: &leapmuxv1.MoveTabCommand{
								Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art-2"},
								TargetTileId: targetTile, SourceTileId: sourceTile, SourceWorkspaceId: sourceWS, TargetWorkspaceId: targetWS,
							},
						},
					}),
				},
			})
			if execErr != nil {
				errCh <- fmt.Errorf("hub2 xws iter %d: %w", i, execErr)
				return
			}
			for j, res := range resp.GetResults() {
				if res.GetCommitted() == nil {
					errCh <- fmt.Errorf("hub2 xws iter %d cmd %d rejected: %v", i, j, res.GetRejected())
					return
				}
			}
		}
	})

	close(start)
	wg.Wait()
	close(errCh)
	for gErr := range errCh {
		require.NoError(t, gErr)
	}

	assert.Equal(t, int32(1), splitCommits.Load(), "exactly one competing split on mh-b may commit")

	// Both independent engines must observe identical SQL snapshots with zero RAM drift.
	snap1, err := hub1.GetSnapshot(ctx, owner, []string{ws1, ws2})
	require.NoError(t, err)
	snap2, err := hub2.GetSnapshot(ctx, owner, []string{ws1, ws2})
	require.NoError(t, err)
	assert.True(t, proto.Equal(snap1, snap2), "hub1 and hub2 snapshots must match identically")
	assert.Greater(t, snap1.GetRev(), resp2.GetRev())

	// Verify node-tab workspace consistency, competing split integrity, and artifact_viewer_lifetimes parity.
	nodesByID := make(map[string]*leapmuxv1.LayoutNodeRecord, len(snap1.GetNodes()))
	mhBChildren := 0
	for _, n := range snap1.GetNodes() {
		nodesByID[n.GetNodeId()] = n
		if n.GetParentId() == "mh-b" {
			mhBChildren++
		}
	}
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, nodesByID["mh-b"].GetKind())
	assert.Equal(t, 2, mhBChildren)
	require.Len(t, snap1.GetTabs(), 6)
	tabsByID := make(map[string]*leapmuxv1.LayoutTabRecord, len(snap1.GetTabs()))
	for _, tab := range snap1.GetTabs() {
		tabsByID[tab.GetTab().GetTabId()] = tab
		tileNode, ok := nodesByID[tab.GetTileId()]
		require.True(t, ok, "tab %s points to missing tile %s", tab.GetTab().GetTabId(), tab.GetTileId())
		assert.Equal(t, tileNode.GetWorkspaceId(), tab.GetWorkspaceId(), "tab %s workspace mismatch", tab.GetTab().GetTabId())
	}
	for _, artID := range []string{"art-1", "art-2"} {
		viewer, vErr := st.ArtifactViewerLifetimes().Get(ctx, owner, artID)
		require.NoError(t, vErr)
		assert.Equal(t, tabsByID[artID].GetWorkspaceId(), viewer.WorkspaceID, "artifact viewer %s workspace mismatch", artID)
	}
}

func TestEngine_RejectedArtifactCloseLeavesNoPartialSQLMutations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("CloseTabs with missing artifact viewer row leaves reparents and sibling viewer untouched", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		// Seed a valid artifact tab (art-ok) with a child tab that will be reparented,
		// and a second artifact tab (art-missing) whose artifact_viewer_lifetimes row does not exist.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-ok", "a0", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "child-1", "a1", "art-ok")
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:      f.owner,
			TabID:       "art-missing",
			WorkspaceID: f.ws1,
			TileID:      f.ws1Root,
			TabType:     leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
			WorkerID:    f.worker1,
			Position:    "a2",
			UpdatedRev:  1,
		}))

		beforeChild, err := f.st.Layout().GetTab(ctx, f.owner, "child-1")
		require.NoError(t, err)
		require.Equal(t, "art-ok", beforeChild.ParentTabID)
		require.Equal(t, uint64(0), beforeChild.ParentRev)

		resp := f.exec(t, "c1:layout", env(1, "close-partial-missing", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{
				CloseTabs: &leapmuxv1.CloseTabsCommand{
					Tabs: []*leapmuxv1.TabIdent{
						{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art-ok"},
						{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art-missing"},
					},
					Reparents: []*leapmuxv1.SetTabParentCommand{
						{
							Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "child-1"},
							ParentTabId: "",
						},
					},
				},
			},
		}))
		require.Len(t, resp.GetResults(), 1)
		require.NotNil(t, resp.GetResults()[0].GetRejected())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[0].GetRejected().GetReason())

		// Zero SQL mutations: child still parented to art-ok with unchanged parent_rev,
		// sibling art-ok viewer is NOT revoked, and all tabs still exist.
		afterChild, err := f.st.Layout().GetTab(ctx, f.owner, "child-1")
		require.NoError(t, err)
		assert.Equal(t, "art-ok", afterChild.ParentTabID)
		assert.Equal(t, beforeChild.ParentRev, afterChild.ParentRev)

		okViewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-ok")
		require.NoError(t, err)
		assert.False(t, okViewer.Revoked, "sibling artifact viewer must not be revoked on rejected close")

		_, err = f.st.Layout().GetTab(ctx, f.owner, "art-ok")
		require.NoError(t, err)
		_, err = f.st.Layout().GetTab(ctx, f.owner, "art-missing")
		require.NoError(t, err)
	})

	t.Run("CloseTile with mismatched artifact viewer worker leaves reparents, sibling viewer, and tile untouched", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		// Split root so tile-close is a non-root leaf and tile-keep holds the surviving child.
		splitResp := f.exec(t, "c1:layout", env(1, "split-for-art-close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId:    f.ws1Root,
					Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId:  "tile-keep",
					ChildBId:  "tile-close",
				},
			},
		}))
		require.NotNil(t, splitResp.GetResults()[0].GetCommitted())

		f.seedTab(t, f.ws1, "tile-close", f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-good", "a0", "")
		f.seedTab(t, f.ws1, "tile-keep", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "child-keep", "a0", "art-good")
		// Seed art-mismatch with layout_tabs.worker_id = worker1, but artifact_viewer_lifetimes.worker_id = worker2.
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:      f.owner,
			TabID:       "art-mismatch",
			WorkspaceID: f.ws1,
			TileID:      "tile-close",
			TabType:     leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
			WorkerID:    f.worker1,
			Position:    "a1",
			UpdatedRev:  1,
		}))
		require.NoError(t, f.st.RunInTransaction(ctx, func(tx store.Store) error {
			return tx.ArtifactViewerLifetimes().Create(ctx, f.owner, store.ArtifactViewerLifetime{
				TabID:       "art-mismatch",
				WorkerID:    f.worker2,
				WorkspaceID: f.ws1,
			})
		}))

		beforeChild, err := f.st.Layout().GetTab(ctx, f.owner, "child-keep")
		require.NoError(t, err)

		resp := f.exec(t, "c1:layout", env(2, "close-tile-mismatch", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId: "tile-close",
					Reparents: []*leapmuxv1.SetTabParentCommand{
						{
							Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "child-keep"},
							ParentTabId: "",
						},
					},
				},
			},
		}))
		require.Len(t, resp.GetResults(), 1)
		require.NotNil(t, resp.GetResults()[0].GetRejected())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, resp.GetResults()[0].GetRejected().GetReason())

		afterChild, err := f.st.Layout().GetTab(ctx, f.owner, "child-keep")
		require.NoError(t, err)
		assert.Equal(t, "art-good", afterChild.ParentTabID)
		assert.Equal(t, beforeChild.ParentRev, afterChild.ParentRev)

		goodViewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-good")
		require.NoError(t, err)
		assert.False(t, goodViewer.Revoked, "sibling artifact viewer must not be revoked on rejected CloseTile")

		_, err = f.st.Layout().GetNode(ctx, f.owner, "tile-close")
		require.NoError(t, err)
	})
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

	// First connected client auto-elects as leader immediately.
	tracker.OnConnect(owner, "c1")
	note := <-sub
	require.NotNil(t, note.Presence)
	assert.Equal(t, "c1", note.Presence.ActiveClientID)
	assert.Equal(t, "c1", tracker.Active(owner))

	// A second background connection does not steal leadership from c1.
	tracker.OnConnect(owner, "c2")
	assert.Equal(t, "c1", tracker.Active(owner))

	// Explicit heartbeat from c2 promotes c2 even at the exact same timestamp (no ties).
	active, changed := tracker.Heartbeat(owner, "c2")
	assert.Equal(t, "c2", active)
	assert.True(t, changed)
	note = <-sub
	require.NotNil(t, note.Presence)
	assert.Equal(t, "c2", note.Presence.ActiveClientID)

	// Clean disconnect (immediate=true) evicts c2 immediately and falls back to c1.
	tracker.OnDisconnect(owner, "c2", true)
	note = <-sub
	require.NotNil(t, note.Presence)
	assert.Equal(t, "c1", note.Presence.ActiveClientID)
	assert.Equal(t, "c1", tracker.Active(owner))

	// Abnormal disconnect (immediate=false) triggers deferred clear after grace.
	tracker.OnDisconnect(owner, "c1", false)
	select {
	case note = <-sub:
		require.NotNil(t, note.Presence)
		assert.Equal(t, "", note.Presence.ActiveClientID)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for presence clear notification")
	}
	assert.Equal(t, "", tracker.Active(owner))
}

func TestPresenceTracker_EdgeCases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("reconnect cancels deferred clear and multi-connection client stays active until last disconnect", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		broadcaster := syncbus.NewMemoryBroadcaster()
		defer broadcaster.Close()

		owner := userid.MustNew("u-presence-reconnect")
		tracker := layout.NewPresenceTracker(broadcaster, func() time.Time { return now }, layout.WithPresenceClearGrace(40*time.Millisecond))
		defer tracker.Close()

		sub, unsub := broadcaster.Subscribe(ctx, owner, false)
		defer unsub()

		// Two simultaneous streams for the same client ID.
		tracker.OnConnect(owner, "c1")
		note := <-sub
		require.NotNil(t, note.Presence)
		assert.Equal(t, "c1", note.Presence.ActiveClientID)

		tracker.OnConnect(owner, "c1")
		// Closing one of two streams keeps c1 active even with immediate=true.
		tracker.OnDisconnect(owner, "c1", true)
		assert.Equal(t, "c1", tracker.Active(owner))

		// Abnormal disconnect starts the grace timer; reconnecting before grace expires cancels it.
		tracker.OnDisconnect(owner, "c1", false)
		tracker.OnConnect(owner, "c1")
		select {
		case unexpected := <-sub:
			t.Fatalf("unexpected presence update after timely reconnect: %+v", unexpected.Presence)
		case <-time.After(80 * time.Millisecond):
		}
		assert.Equal(t, "c1", tracker.Active(owner))
	})

	t.Run("fallback to unclaimed connected subscriber and SweepInactive keeps connected subscribers", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		broadcaster := syncbus.NewMemoryBroadcaster()
		defer broadcaster.Close()

		owner := userid.MustNew("u-presence-fallback")
		tracker := layout.NewPresenceTracker(broadcaster, func() time.Time { return now }, layout.WithPresenceClearGrace(25*time.Millisecond))
		defer tracker.Close()

		sub, unsub := broadcaster.Subscribe(ctx, owner, false)
		defer unsub()

		tracker.OnConnect(owner, "c1")
		<-sub
		// c2 and c3 connect without claiming leadership (c3 connects most recently).
		tracker.OnConnect(owner, "c2")
		tracker.OnConnect(owner, "c3")
		assert.Equal(t, "c1", tracker.Active(owner))

		// When the only claimed leader disconnects cleanly, fallback picks the most recently connected subscriber (c3).
		tracker.OnDisconnect(owner, "c1", true)
		note := <-sub
		require.NotNil(t, note.Presence)
		assert.Equal(t, "c3", note.Presence.ActiveClientID)
		assert.Equal(t, "c3", tracker.Active(owner))

		// Claim c3 and a disconnected client c-orphan; SweepInactive drops c-orphan but keeps connected c3.
		tracker.Heartbeat(owner, "c3")
		tracker.Heartbeat(owner, "c-orphan")
		note = <-sub
		assert.Equal(t, "c-orphan", note.Presence.ActiveClientID)

		tracker.SweepInactive(now.Add(time.Minute))
		note = <-sub
		require.NotNil(t, note.Presence)
		assert.Equal(t, "c3", note.Presence.ActiveClientID)
		assert.Equal(t, "c3", tracker.Active(owner))
	})
}

func TestEngine_Wave4BugReproductions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("UpdateSplitRatios rejects ratio count mismatch with split children", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		// Split root into 2 children.
		resp := f.exec(t, "tab1:layout", env(1, "split-1", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId:    f.ws1Root,
					Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId:  "child-a",
					ChildBId:  "child-b",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// 3 ratios on a 2-child split must be rejected.
		resp = f.exec(t, "tab1:layout", env(2, "bad-ratios", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
				UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
					NodeId: f.ws1Root,
					Ratios: []float64{0.2, 0.3, 0.5},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetRejected(), "mismatched split ratios count must be rejected")
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
	})

	t.Run("RewriteWorkspaceLayout rejects split ratio count mismatch and duplicate grid cells", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		// Split with 2 children but 3 ratios.
		resp := f.exec(t, "tab1:layout", env(1, "rw-bad-split", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId: f.ws1,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, Ratios: []float64{0.2, 0.3, 0.5}},
						{NodeId: "s-a", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "a"},
						{NodeId: "s-b", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "b"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetRejected(), "rewrite with mismatched split ratios must be rejected")
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())

		// Grid with duplicate cell position "0,0".
		resp = f.exec(t, "tab1:layout", env(2, "rw-dup-grid", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId: f.ws1,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws1Root, WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_GRID, GridRows: 1, GridCols: 2, RowRatios: []float64{1}, ColRatios: []float64{0.5, 0.5}},
						{NodeId: "g-a", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "0,0"},
						{NodeId: "g-b", WorkspaceId: f.ws1, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentId: f.ws1Root, Position: "0,0"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetRejected(), "rewrite with duplicate grid cell position must be rejected")
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
	})

	t.Run("CloseTile rejects deleting a direct leaf child of a grid", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		resp := f.exec(t, "tab1:layout", env(1, "make-grid", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MakeGrid{
				MakeGrid: &leapmuxv1.MakeGridCommand{
					TileId: f.ws1Root,
					Rows:   1,
					Cols:   2,
					Cells: []*leapmuxv1.GridCellSeed{
						{NodeId: "cell-0", Position: "0,0"},
						{NodeId: "cell-1", Position: "0,1"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		resp = f.exec(t, "tab1:layout", env(2, "close-grid-cell", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId: "cell-0",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetRejected(), "closing a direct child of NODE_KIND_GRID must be rejected")
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
		_, err := f.st.Layout().GetNode(ctx, f.owner, "cell-0")
		require.NoError(t, err)
	})

	t.Run("structural close rejects unrelated AdditionalCloseTabs outside physical subtree", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		resp := f.exec(t, "tab1:layout", env(1, "split", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId:    f.ws1Root,
					Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId:  "tile-a",
					ChildBId:  "tile-b",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		f.seedTab(t, f.ws1, "tile-a", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-a", "a", "")
		f.seedTab(t, f.ws1, "tile-b", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tab-unrelated", "a", "")

		// Attempt to close tile-a while smuggling unrelated tab-unrelated in AdditionalCloseTabs.
		resp = f.exec(t, "tab1:layout", env(2, "close-tile-a", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId: "tile-a",
					AdditionalCloseTabs: []*leapmuxv1.TabIdent{
						{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-unrelated"},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetRejected(), "unrelated AdditionalCloseTabs must be rejected")
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, resp.GetResults()[0].GetRejected().GetReason())
		_, err := f.st.Layout().GetTab(ctx, f.owner, "tab-unrelated")
		require.NoError(t, err)
	})

	t.Run("replays and rejected commands do not bump user_sync_heads rev", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		cmd := env(1, "split-once", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId:    f.ws1Root,
					Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId:  "c-a",
					ChildBId:  "c-b",
				},
			},
		})
		resp1 := f.exec(t, "tab1:layout", cmd)
		require.NotNil(t, resp1.GetResults()[0].GetCommitted())
		revAfterCommit := resp1.GetRev()

		// Replay identical idempotency key must not advance rev.
		resp2 := f.exec(t, "tab1:layout", cmd)
		assert.Equal(t, revAfterCommit, resp2.GetRev(), "replay must not bump rev")

		// Rejected command must not advance rev.
		resp3 := f.exec(t, "tab1:layout", env(2, "missing-tile", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{TileId: "does-not-exist"},
			},
		}))
		require.NotNil(t, resp3.GetResults()[0].GetRejected())
		assert.Equal(t, revAfterCommit, resp3.GetRev(), "rejected command must not bump rev")
	})

	t.Run("lost-worker tab close emits slog.Warn audit record", func(t *testing.T) {
		t.Parallel()
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		f := newLayoutFixture(t, stubAuthChecker{
			allowWorker: func(workerID, _ string) (bool, error) {
				return workerID != "lost-worker", nil
			},
		})
		f.engine.Close()
		f.engine = layout.NewEngine(f.st, f.broadcaster, stubAuthChecker{
			allowWorker: func(workerID, _ string) (bool, error) {
				return workerID != "lost-worker", nil
			},
		}, layout.WithClock(func() time.Time { return f.now }), layout.WithLogger(logger))
		t.Cleanup(f.engine.Close)

		f.seedTab(t, f.ws1, f.ws1Root, "lost-worker", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "orphan-tab", "a", "")

		resp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    "tab1:layout",
			WorkerRetired: func(context.Context, store.Store, string) (bool, error) {
				return true, nil
			},
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				env(1, "close-orphan", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "orphan-tab"}},
						},
					},
				}),
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		logged := logBuf.String()
		assert.Contains(t, logged, "orphan tab closed")
		assert.Contains(t, logged, "tab_id=orphan-tab")
		assert.Contains(t, logged, "worker_id=lost-worker")
	})

	t.Run("PresenceTracker sweep preserves connected clients and uses monotonic seq without ties", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		broadcaster := syncbus.NewMemoryBroadcaster()
		defer broadcaster.Close()

		owner := userid.MustNew("u-presence-sweep")
		tracker := layout.NewPresenceTracker(broadcaster, func() time.Time { return now }, layout.WithPresenceClearGrace(0))
		defer tracker.Close()

		// Connected client stays alive across SweepInactive even when its heartbeat is old.
		tracker.OnConnect(owner, "connected-c")
		tracker.Heartbeat(owner, "connected-c")

		// Two heartbeats at the exact same timestamp pick the later call via monotonic seq (never "").
		tracker.Heartbeat(owner, "unconn-1")
		tracker.Heartbeat(owner, "unconn-2")
		assert.Equal(t, "unconn-2", tracker.Active(owner))

		// Sweep drops old unconnected entries and restores the connected subscriber as leader.
		tracker.SweepInactive(now.Add(time.Minute))
		assert.Equal(t, "connected-c", tracker.Active(owner), "connected subscriber must survive SweepInactive")

		// Surviving background subscriber is promoted when the active client disconnects cleanly.
		tracker.OnConnect(owner, "bg-c")
		assert.Equal(t, "connected-c", tracker.Active(owner))
		tracker.OnDisconnect(owner, "connected-c", true)
		assert.Equal(t, "bg-c", tracker.Active(owner))

		// Immediate OnDisconnect removes the last connected client cleanly.
		tracker.OnDisconnect(owner, "bg-c", true)
		assert.Equal(t, "", tracker.Active(owner))
	})
}

func TestEngine_PublishTab_AttentionMode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	allowReach := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }

	f := newLayoutFixture(t, nil)

	// PublishTab with UNSPECIFIED defaults to NORMAL on both new and replay.
	rootReq := &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "root-normal",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
	resp, err := f.engine.PublishTab(ctx, f.owner, f.worker1, rootReq, allowReach)
	require.NoError(t, err)
	require.NotNil(t, resp.GetPublished())
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, resp.GetPublished().GetAttentionMode())

	// Idempotent replay preserves AttentionMode.
	replay, err := f.engine.PublishTab(ctx, f.owner, f.worker1, rootReq, allowReach)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, replay.GetPublished().GetAttentionMode())

	// PublishTab with MUTED without parent succeeds.
	mutedResp, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_TERMINAL,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId:         "term-muted",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}, allowReach)
	require.NoError(t, err)
	require.NotNil(t, mutedResp.GetPublished())
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, mutedResp.GetPublished().GetAttentionMode())

	// PublishTab with DELEGATED + valid parent succeeds.
	delResp, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId:         "child-delegated",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				ParentTabId: "root-normal",
			},
		},
	}, allowReach)
	require.NoError(t, err)
	require.NotNil(t, delResp.GetPublished())
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, delResp.GetPublished().GetAttentionMode())

	// PublishTab rejects DELEGATED without parent and invalid ordinal 99 before tx.
	_, err = f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId:         "bad-delegated",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}, allowReach)
	require.Error(t, err)

	_, err = f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId:         "bad-ordinal",
			AttentionMode: leapmuxv1.TabAttentionMode(99),
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}, allowReach)
	require.Error(t, err)

	// PlaceNativeAgentTab with UNSPECIFIED and MUTED (new + idempotent replay).
	nativeDefaultReq := &leapmuxv1.PlaceNativeAgentTabRequest{
		RootAgentId:         "root-normal",
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "native-default",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
	pubNative, err := f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, nativeDefaultReq, allowReach)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, pubNative.GetAttentionMode())
	replayNative, err := f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, nativeDefaultReq, allowReach)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, replayNative.GetAttentionMode())

	nativeMutedReq := &leapmuxv1.PlaceNativeAgentTabRequest{
		RootAgentId:         "root-normal",
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId:         "native-muted",
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
	pubNativeMuted, err := f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, nativeMutedReq, allowReach)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, pubNativeMuted.GetAttentionMode())
	replayNativeMuted, err := f.engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, nativeMutedReq, allowReach)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, replayNativeMuted.GetAttentionMode())

	// Snapshot exposes stored AttentionMode on every LayoutTabRecord.
	snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
	require.NoError(t, err)
	modes := make(map[string]leapmuxv1.TabAttentionMode, len(snap.GetTabs()))
	for _, tab := range snap.GetTabs() {
		modes[tab.GetTab().GetTabId()] = tab.GetAttentionMode()
	}
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, modes["root-normal"])
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, modes["term-muted"])
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, modes["child-delegated"])
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, modes["native-default"])
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, modes["native-muted"])
}

func TestEngine_SetTabAttentionMode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("validation, auth scope, archived workspace, and state transitions", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "root", "a0", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "child", "a1", "root")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "native-sub", "a2", "")
		require.NoError(t, f.st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: f.owner, TabID: "native-sub", WorkerID: f.worker1, RootAgentID: "root",
		}))
		f.seedTab(t, f.ws1, f.ws1Root, f.worker2, leapmuxv1.TabType_TAB_TYPE_AGENT, "other-worker-tab", "a3", "")

		// Archive ws2 and place a tab in it.
		archSecID := id.Generate()
		require.NoError(t, f.st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
			ID: archSecID, UserID: f.owner, Name: "Archived", Position: "z",
			SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
			Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
		}))
		require.NoError(t, f.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: f.owner, WorkspaceID: f.ws2, SectionID: archSecID, Position: "a",
		}))
		f.seedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "arch-tab", "a0", "")

		setCmd := func(tabType leapmuxv1.TabType, tabID string, mode leapmuxv1.TabAttentionMode) *leapmuxv1.LayoutCommand {
			return &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SetTabAttentionMode{
					SetTabAttentionMode: &leapmuxv1.SetTabAttentionModeCommand{
						Tab:           &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID},
						AttentionMode: mode,
					},
				},
			}
		}

		snapshotModes := func() map[string]leapmuxv1.TabAttentionMode {
			t.Helper()
			snap, err := f.engine.GetSnapshot(ctx, f.owner, []string{f.ws1})
			require.NoError(t, err)
			modes := make(map[string]leapmuxv1.TabAttentionMode, len(snap.GetTabs()))
			for _, tab := range snap.GetTabs() {
				modes[tab.GetTab().GetTabId()] = tab.GetAttentionMode()
			}
			return modes
		}

		// Valid transitions: top-level -> MUTED, child -> DELEGATED, native-sub -> MUTED.
		resp := f.exec(t, "c1:layout",
			env(1, "k1", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "root", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED)),
			env(2, "k2", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "child", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED)),
			env(3, "k3", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "native-sub", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED)),
		)
		for i, res := range resp.GetResults() {
			require.NotNil(t, res.GetCommitted(), "cmd %d rejected: %v", i, res.GetRejected())
		}
		modes := snapshotModes()
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, modes["root"])
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, modes["child"])
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, modes["native-sub"])

		// Transition native-sub from MUTED back to NORMAL and verify stored snapshot.
		resp2 := f.exec(t, "c1:layout",
			env(4, "k4", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "native-sub", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL)),
		)
		require.NotNil(t, resp2.GetResults()[0].GetCommitted(), "cmd k4 rejected: %v", resp2.GetResults()[0].GetRejected())
		modes = snapshotModes()
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, modes["root"])
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, modes["child"])
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, modes["native-sub"])

		// Rejection cases.
		rejectCases := []struct {
			name   string
			cmd    *leapmuxv1.LayoutCommand
			reason leapmuxv1.LayoutCommandRejectionReason
		}{
			{"empty tab_id", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN},
			{"missing tab", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "missing", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND},
			{"tab_type mismatch", setCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "root", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND},
			{"archived workspace", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "arch-tab", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED},
			{"unspecified mode", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "root", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN},
			{"unknown mode", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "root", leapmuxv1.TabAttentionMode(99)), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN},
			{"delegated on top-level", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "root", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN},
			{"delegated on native subagent", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "native-sub", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED), leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN},
		}
		for i, tc := range rejectCases {
			r := f.exec(t, "c-rej:layout", env(uint64(i+1), fmt.Sprintf("rej-%d", i), tc.cmd))
			require.NotNil(t, r.GetResults()[0].GetRejected(), tc.name)
			assert.Equal(t, tc.reason, r.GetResults()[0].GetRejected().GetReason(), tc.name)
		}

		// Delegation WorkerScope rejects modifying a tab on worker2.
		scopedResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:       f.owner,
			PrincipalID: f.owner.String(),
			ClientID:    "deleg:layout",
			WorkerScope: func(workerID string) bool { return workerID == f.worker1 },
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				env(1, "scope-rej", setCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "other-worker-tab", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED)),
			},
		})
		require.NoError(t, err)
		require.NotNil(t, scopedResp.GetResults()[0].GetRejected())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, scopedResp.GetResults()[0].GetRejected().GetReason())
	})

	t.Run("CloseTabs, MoveTab clear_separated_parents, and FinishWorkerTabInventory reset DELEGATED and keep MUTED", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		// Case 1: CloseTabs with reparent-to-top-level.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p-close", "a0", "")
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-close-del", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker1, Position: "a1",
			ParentTabID: "p-close", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 1,
		}))
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-close-muted", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker1, Position: "a2",
			ParentTabID: "p-close", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, UpdatedRev: 1,
		}))
		closeResp := f.exec(t, "c-close:layout", env(1, "close-p", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{
				CloseTabs: &leapmuxv1.CloseTabsCommand{
					Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p-close"}},
					Reparents: []*leapmuxv1.SetTabParentCommand{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-close-del"}, ParentTabId: ""},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-close-muted"}, ParentTabId: ""},
					},
				},
			},
		}))
		require.NotNil(t, closeResp.GetResults()[0].GetCommitted())
		gotDel, err := f.st.Layout().GetTab(ctx, f.owner, "c-close-del")
		require.NoError(t, err)
		assert.Empty(t, gotDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotDel.AttentionMode)
		gotMuted, err := f.st.Layout().GetTab(ctx, f.owner, "c-close-muted")
		require.NoError(t, err)
		assert.Empty(t, gotMuted.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotMuted.AttentionMode)

		// Case 2: MoveTab across workspaces with clear_separated_parents.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p-move", "b0", "")
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-move-del", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker1, Position: "b1",
			ParentTabID: "p-move", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 1,
		}))
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-move-muted", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker1, Position: "b2",
			ParentTabID: "p-move", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, UpdatedRev: 1,
		}))
		moveResp := f.exec(t, "c-move:layout", env(1, "move-p", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_MoveTab{
				MoveTab: &leapmuxv1.MoveTabCommand{
					Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p-move"},
					TargetTileId: f.ws2Root, SourceTileId: f.ws1Root, SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws2,
					ClearSeparatedParents: true,
				},
			},
		}))
		require.NotNil(t, moveResp.GetResults()[0].GetCommitted())
		gotMoveDel, err := f.st.Layout().GetTab(ctx, f.owner, "c-move-del")
		require.NoError(t, err)
		assert.Empty(t, gotMoveDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotMoveDel.AttentionMode)
		gotMoveMuted, err := f.st.Layout().GetTab(ctx, f.owner, "c-move-muted")
		require.NoError(t, err)
		assert.Empty(t, gotMoveMuted.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotMoveMuted.AttentionMode)

		// Case 3: FinishWorkerTabInventory detaches mixed DELEGATED/MUTED orphans on worker2 when parent on worker1 retires.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p-inv", "c0", "")
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-inv-del", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker2, Position: "c1",
			ParentTabID: "p-inv", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, UpdatedRev: 1,
		}))
		require.NoError(t, f.st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: f.owner, TabID: "c-inv-muted", WorkspaceID: f.ws1, TileID: f.ws1Root,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: f.worker2, Position: "c2",
			ParentTabID: "p-inv", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, UpdatedRev: 1,
		}))
		inv, err := f.engine.BeginWorkerTabInventory(ctx, f.owner, f.worker1)
		require.NoError(t, err)
		// Report all other worker1 tabs as hosted, leaving p-inv absent so it retires.
		inv.RecordHostedTabs([]*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-close-del"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-close-muted"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "p-move"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-move-del"},
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "c-move-muted"},
		})
		require.NoError(t, f.engine.FinishWorkerTabInventory(ctx, inv))

		_, err = f.st.Layout().GetTab(ctx, f.owner, "p-inv")
		assert.ErrorIs(t, err, store.ErrNotFound)
		gotInvDel, err := f.st.Layout().GetTab(ctx, f.owner, "c-inv-del")
		require.NoError(t, err)
		assert.Empty(t, gotInvDel.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, gotInvDel.AttentionMode)
		gotInvMuted, err := f.st.Layout().GetTab(ctx, f.owner, "c-inv-muted")
		require.NoError(t, err)
		assert.Empty(t, gotInvMuted.ParentTabID)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, gotInvMuted.AttentionMode)
	})
}

func TestEngine_TabPinning(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	setPinnedCmd := func(tabType leapmuxv1.TabType, tabID string, pinned bool) *leapmuxv1.LayoutCommand {
		return &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SetTabPinned{
				SetTabPinned: &leapmuxv1.SetTabPinnedCommand{
					Tab:    &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID},
					Pinned: pinned,
				},
			},
		}
	}

	tabIDsOnTile := func(t *testing.T, f *layoutFixture, tileID string) []string {
		t.Helper()
		node, err := f.st.Layout().GetNode(ctx, f.owner, tileID)
		require.NoError(t, err)
		tabs, err := f.st.Layout().ListTabsByWorkspace(ctx, f.owner, node.WorkspaceID)
		require.NoError(t, err)
		out := make([]string, 0, len(tabs))
		for _, tab := range tabs {
			if tab.TileID == tileID {
				out = append(out, tab.TabID)
			}
		}
		return out
	}

	t.Run("pin and unpin positioning, boundaries, and idempotency", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-a", "d", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-b", "h", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-c", "m", "")

		// Pin C -> [C(pinned), A, B].
		resp := f.exec(t, "c1:layout", env(1, "pin-c", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-c", true)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		assert.Equal(t, []string{"tab-c", "tab-a", "tab-b"}, tabIDsOnTile(t, f, f.ws1Root))
		tabC, err := f.st.Layout().GetTab(ctx, f.owner, "tab-c")
		require.NoError(t, err)
		assert.True(t, tabC.Pinned)
		assert.Equal(t, lexorank.First(), tabC.Position)

		// Pin A -> [C(pinned), A(pinned), B].
		resp = f.exec(t, "c1:layout", env(2, "pin-a", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-a", true)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		assert.Equal(t, []string{"tab-c", "tab-a", "tab-b"}, tabIDsOnTile(t, f, f.ws1Root))
		tabA, err := f.st.Layout().GetTab(ctx, f.owner, "tab-a")
		require.NoError(t, err)
		assert.True(t, tabA.Pinned)
		assert.Equal(t, lexorank.After(tabC.Position), tabA.Position)

		// A command that changes nothing moves nothing. C is not the last pinned tab,
		// and B is not the first unpinned tab, so a new calculation would move both.
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-0", "e", "")
		resp = f.exec(t, "c1:layout",
			env(3, "pin-c-again", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-c", true)),
			env(4, "unpin-b-again", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "tab-b", false)),
		)
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		require.NotNil(t, resp.GetResults()[1].GetCommitted())
		assert.Equal(t, []string{"tab-c", "tab-a", "tab-0", "tab-b"}, tabIDsOnTile(t, f, f.ws1Root))
		require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{"tab-0"}))

		// Unpin C -> [A(pinned), C, B], prepended before B. A command that states no
		// tab type identifies the tab by its ID alone.
		resp = f.exec(t, "c1:layout", env(5, "unpin-c", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, "tab-c", false)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		assert.Equal(t, []string{"tab-a", "tab-c", "tab-b"}, tabIDsOnTile(t, f, f.ws1Root))
		tabC, err = f.st.Layout().GetTab(ctx, f.owner, "tab-c")
		require.NoError(t, err)
		assert.False(t, tabC.Pinned)
		assert.Less(t, tabC.Position, "h")

		// Unpinning the sole tab on a tile (no other unpinned tabs) -> lexorank.First().
		f.seedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "sole-tab", "z", "")
		require.NoError(t, f.st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
			UserID: f.owner, TabID: "sole-tab", Pinned: true, Position: "z", UpdatedRev: 10,
		}))
		resp = f.exec(t, "c1:layout", env(6, "unpin-sole", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "sole-tab", false)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		soleTab, err := f.st.Layout().GetTab(ctx, f.owner, "sole-tab")
		require.NoError(t, err)
		assert.False(t, soleTab.Pinned)
		assert.Equal(t, lexorank.First(), soleTab.Position)
	})

	t.Run("validation, archived workspace, and offline worker", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, stubAuthChecker{
			allowWorker: func(workerID, _ string) (bool, error) {
				return workerID != "offline-worker", nil
			},
		})
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "live-tab", "a", "")
		f.seedTab(t, f.ws1, f.ws1Root, "offline-worker", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "offline-tab", "b", "")
		f.seedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "arch-tab", "a", "")

		// Archive ws2.
		f.archiveWorkspace(t, f.ws2)

		// Nil / empty Tab -> VALUE_DOMAIN.
		resp := f.exec(t, "c1:layout",
			env(1, "nil-tab", &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabPinned{SetTabPinned: &leapmuxv1.SetTabPinnedCommand{Pinned: true}}}),
			env(2, "empty-id", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "", true)),
			env(3, "missing-id", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "does-not-exist", true)),
			env(4, "wrong-type", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "live-tab", true)),
			env(5, "archived-ws", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "arch-tab", true)),
			env(6, "offline-ok", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "offline-tab", true)),
		)
		require.Len(t, resp.GetResults(), 6)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[1].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, resp.GetResults()[2].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, resp.GetResults()[3].GetRejected().GetReason())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, resp.GetResults()[4].GetRejected().GetReason())
		assert.NotNil(t, resp.GetResults()[5].GetCommitted(), "offline worker tab in active workspace must be pinnable/unpinnable")

		offlineRow, err := f.st.Layout().GetTab(ctx, f.owner, "offline-tab")
		require.NoError(t, err)
		assert.True(t, offlineRow.Pinned)
	})

	t.Run("close protection across closing commands, native subagents, lost-worker, and auth precedence", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, stubAuthChecker{
			allowWorker: func(workerID, _ string) (bool, error) {
				return workerID != "retired-worker", nil
			},
		})

		// Split ws1Root into tile-a and tile-b, make tile-b a 1x2 grid (cell-0, cell-1), and add a floating window.
		resp := f.exec(t, "c1:layout",
			env(1, "split-root", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "tile-a", ChildBId: "tile-b",
					},
				},
			}),
			env(2, "grid-b", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MakeGrid{
					MakeGrid: &leapmuxv1.MakeGridCommand{
						TileId: "tile-b", Rows: 1, Cols: 2,
						Cells: []*leapmuxv1.GridCellSeed{
							{NodeId: "cell-0", Position: "0,0"},
							{NodeId: "cell-1", Position: "0,1"},
						},
					},
				},
			}),
			env(3, "add-fw", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
					AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
						WindowId: "fw-1", WorkspaceId: f.ws1, RootNodeId: "fw-root",
						X: 10, Y: 10, Width: 400, Height: 300, Opacity: 1.0,
					},
				},
			}),
			env(4, "split-tile-a", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: "tile-a", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
						ChildAId: "tile-a1", ChildBId: "tile-a2",
					},
				},
			}),
		)
		for _, r := range resp.GetResults() {
			require.NotNil(t, r.GetCommitted())
		}

		// Seed tabs:
		// - pinned-direct on tile-a1
		// - parent-u (unpinned) + child-p (pinned ordinary child) on tile-a1
		// - root-agent (unpinned) on cell-0, with pinned native subagent native-p on cell-1
		// - fw-pinned on fw-root
		// - retired-pinned on tile-a2 (retired worker, isolated from CloseTile on tile-a1)
		// - arch-pinned on archived ws2
		f.seedPinnedTab(t, f.ws1, "tile-a1", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "pinned-direct", "a", "")
		f.seedTab(t, f.ws1, "tile-a1", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "parent-u", "b", "")
		f.seedPinnedTab(t, f.ws1, "tile-a1", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "child-p", "c", "parent-u")
		f.seedTab(t, f.ws1, "cell-0", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "root-agent", "a", "")
		require.NoError(t, f.st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: f.owner, TabID: "native-p", WorkerID: f.worker1, RootAgentID: "root-agent",
		}))
		f.seedPinnedTab(t, f.ws1, "cell-1", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "native-p", "a", "")
		f.seedPinnedTab(t, f.ws1, "fw-root", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "fw-pinned", "a", "")
		f.seedPinnedTab(t, f.ws1, "tile-a2", "retired-worker", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "retired-pinned", "d", "")
		f.seedPinnedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "arch-pinned", "a", "")

		// Archive ws2.
		f.archiveWorkspace(t, f.ws2)

		resp = f.exec(t, "c1:layout", env(5, "split-cell0", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: "cell-0", Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "cell-0a", ChildBId: "cell-0b",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		// root-agent moved onto cell-0a while its pinned native subagent native-p sits on cell-1.

		closeResp, err := f.engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner:                   f.owner,
			PrincipalID:             f.owner.String(),
			ClientID:                "c1:layout",
			CanEditCheckoutPins:     true,
			CanCloseArtifactViewers: true,
			WorkerRetired: func(_ context.Context, _ store.Store, workerID string) (bool, error) {
				return workerID == "retired-worker", nil
			},
			Commands: []*leapmuxv1.LayoutCommandEnvelope{
				// 0: CloseTabs on pinned tab.
				env(6, "close-direct", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "pinned-direct"}},
						},
					},
				}),
				// 1: CloseTabs on unpinned parent with pinned ordinary child.
				env(7, "close-parent-child", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{
								{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "parent-u"},
								{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "child-p"},
							},
						},
					},
				}),
				// 2: CloseTabs([root-agent]) omitting its pinned native subagent view.
				env(8, "close-root-native", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "root-agent"}},
						},
					},
				}),
				// 3: Non-migrating CloseTile on tile holding root-agent while pinned native view sits on cell-1.
				env(9, "close-tile-offtile-native", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTile{
						CloseTile: &leapmuxv1.CloseTileCommand{TileId: "cell-0a"},
					},
				}),
				// 4: Non-migrating CloseTile on tile with pinned tab.
				env(10, "close-tile-pinned", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTile{
						CloseTile: &leapmuxv1.CloseTileCommand{TileId: "tile-a1"},
					},
				}),
				// 5: Non-migrating ReplaceGridWithLeaf on grid containing pinned tab.
				env(11, "replace-grid-pinned", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
						ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
							GridNodeId:        "tile-b",
							ReplacementLeafId: "grid-repl",
						},
					},
				}),
				// 6: CloseFloatingWindow on window containing pinned tab.
				env(12, "close-fw-pinned", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{
						CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{WindowId: "fw-1"},
					},
				}),
				// 7: Lost-worker recovery CloseTabs on pinned tab of retired worker.
				env(13, "close-lost-pinned", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "retired-pinned"}},
						},
					},
				}),
				// 8: CloseTabs on pinned tab inside archived workspace -> WORKSPACE_ARCHIVED (auth precedes pinned check).
				env(14, "close-arch-pinned", &leapmuxv1.LayoutCommand{
					Kind: &leapmuxv1.LayoutCommand_CloseTabs{
						CloseTabs: &leapmuxv1.CloseTabsCommand{
							Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "arch-pinned"}},
						},
					},
				}),
			},
		})
		require.NoError(t, err)
		require.Len(t, closeResp.GetResults(), 9)
		one := func(tabID string) string {
			return fmt.Sprintf("pinned tab %s cannot be closed; unpin it first", tabID)
		}
		for i, message := range []string{
			one("pinned-direct"), one("child-p"), one("native-p"), one("native-p"),
			"2 pinned tabs cannot be closed (child-p, pinned-direct); unpin them first",
			one("native-p"), one("fw-pinned"), one("retired-pinned"),
		} {
			rejected := closeResp.GetResults()[i].GetRejected()
			assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED, rejected.GetReason(), "case %d", i)
			assert.Equal(t, message, rejected.GetMessage(), "case %d", i)
		}
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, closeResp.GetResults()[8].GetRejected().GetReason())

		// Verify all tabs and structures remain intact.
		for _, tid := range []string{"pinned-direct", "parent-u", "child-p", "root-agent", "native-p", "fw-pinned", "retired-pinned", "arch-pinned"} {
			_, err := f.st.Layout().GetTab(ctx, f.owner, tid)
			require.NoError(t, err, "tab %s must remain live", tid)
		}
		for _, nodeID := range []string{"tile-a1", "tile-b", "cell-0a", "cell-1", "fw-root"} {
			_, err := f.st.Layout().GetNode(ctx, f.owner, nodeID)
			require.NoError(t, err, "node %s must remain live", nodeID)
		}
		_, err = f.st.Layout().GetFloatingWindow(ctx, f.owner, "fw-1")
		require.NoError(t, err)
	})

	t.Run("allowed migrations, partitioned MoveTab, and RewriteWorkspaceLayout preserve pinned state", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		resp := f.exec(t, "c1:layout", env(1, "split", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SplitTile{
				SplitTile: &leapmuxv1.SplitTileCommand{
					TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
					ChildAId: "dest", ChildBId: "src",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Dest has divergent partition tails [dp1(pinned,"d"), du1(unpinned,"m")]
		// so unpartitioned placement produces a distinct rank from partition tails.
		f.seedPinnedTab(t, f.ws1, "dest", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "dp1", "d", "")
		f.seedTab(t, f.ws1, "dest", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "du1", "m", "")
		f.seedPinnedTab(t, f.ws1, "src", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "sp1", "a", "")
		f.seedTab(t, f.ws1, "src", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "su1", "a", "")

		// Explicit LAST appends within the workspace pin partition.
		f.seedPinnedTab(t, f.ws1, "src", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "move-p", "b", "")
		f.seedTab(t, f.ws1, "src", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "move-u", "b", "")

		resp = f.exec(t, "c1:layout",
			env(2, "move-p", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MoveTab{
					MoveTab: &leapmuxv1.MoveTabCommand{
						Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "move-p"},
						TargetTileId: "dest", SourceTileId: "src", SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws1, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
					},
				},
			}),
			env(3, "move-u", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MoveTab{
					MoveTab: &leapmuxv1.MoveTabCommand{
						Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "move-u"},
						TargetTileId: "dest", SourceTileId: "src", SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws1, Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
					},
				},
			}),
		)
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		require.NotNil(t, resp.GetResults()[1].GetCommitted())
		assert.Equal(t, []string{"dp1", "move-p", "du1", "move-u"}, tabIDsOnTile(t, f, "dest"))
		moveP, err := f.st.Layout().GetTab(ctx, f.owner, "move-p")
		require.NoError(t, err)
		assert.True(t, moveP.Pinned)
		assert.Equal(t, lexorank.After("d"), moveP.Position)
		moveU, err := f.st.Layout().GetTab(ctx, f.owner, "move-u")
		require.NoError(t, err)
		assert.False(t, moveU.Pinned)
		assert.Equal(t, lexorank.After("m"), moveU.Position)

		// CloseTile with migrate_tabs_to_tile_id preserves the pin state and rank of each tab.
		migrateTo := "dest"
		resp = f.exec(t, "c1:layout", env(4, "close-migrate", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTile{
				CloseTile: &leapmuxv1.CloseTileCommand{
					TileId:              "src",
					MigrateTabsToTileId: &migrateTo,
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		// Inverse-split collapse collapses dest into ws1Root.
		assert.Equal(t, []string{"sp1", "dp1", "move-p", "su1", "du1", "move-u"}, tabIDsOnTile(t, f, f.ws1Root))
		sp1, err := f.st.Layout().GetTab(ctx, f.owner, "sp1")
		require.NoError(t, err)
		assert.True(t, sp1.Pinned)
		assert.Equal(t, "a", sp1.Position)
		su1, err := f.st.Layout().GetTab(ctx, f.owner, "su1")
		require.NoError(t, err)
		assert.False(t, su1.Pinned)
		assert.Equal(t, "a", su1.Position)

		// ReplaceGridWithLeaf with migrate_tabs_to_leaf_id onto a surviving sibling leaf
		// that already holds pinned and unpinned tabs preserves the pin state and rank of each tab.
		resp = f.exec(t, "c1:layout",
			env(5, "split-ws2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_SplitTile{
					SplitTile: &leapmuxv1.SplitTileCommand{
						TileId: f.ws2Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
						ChildAId: "g-dest", ChildBId: "g-root",
					},
				},
			}),
			env(6, "make-grid-ws2", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_MakeGrid{
					MakeGrid: &leapmuxv1.MakeGridCommand{
						TileId: "g-root", Rows: 1, Cols: 2,
						Cells: []*leapmuxv1.GridCellSeed{
							{NodeId: "g-c0", Position: "0,0"},
							{NodeId: "g-c1", Position: "0,1"},
						},
					},
				},
			}),
		)
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		require.NotNil(t, resp.GetResults()[1].GetCommitted())
		f.seedPinnedTab(t, f.ws2, "g-dest", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "gdp1", "d", "")
		f.seedTab(t, f.ws2, "g-dest", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "gdu1", "m", "")
		f.seedPinnedTab(t, f.ws2, "g-c0", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "gp1", "a", "")
		f.seedTab(t, f.ws2, "g-c1", f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "gu1", "a", "")

		resp = f.exec(t, "c1:layout", env(7, "replace-grid-migrate", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{
				ReplaceGridWithLeaf: &leapmuxv1.ReplaceGridWithLeafCommand{
					GridNodeId:          "g-root",
					ReplacementLeafId:   "g-leaf",
					MigrateTabsToLeafId: "g-dest",
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		assert.Equal(t, []string{"gp1", "gdp1", "gu1", "gdu1"}, tabIDsOnTile(t, f, "g-dest"))
		assert.Empty(t, tabIDsOnTile(t, f, "g-leaf"))
		gdp1, err := f.st.Layout().GetTab(ctx, f.owner, "gdp1")
		require.NoError(t, err)
		assert.True(t, gdp1.Pinned)
		gp1, err := f.st.Layout().GetTab(ctx, f.owner, "gp1")
		require.NoError(t, err)
		assert.True(t, gp1.Pinned)
		assert.Equal(t, "a", gp1.Position)
		gdu1, err := f.st.Layout().GetTab(ctx, f.owner, "gdu1")
		require.NoError(t, err)
		assert.False(t, gdu1.Pinned)
		gu1, err := f.st.Layout().GetTab(ctx, f.owner, "gu1")
		require.NoError(t, err)
		assert.False(t, gu1.Pinned)
		assert.Equal(t, "a", gu1.Position)

		// RewriteWorkspaceLayout preserves Pinned == true.
		resp = f.exec(t, "c1:layout", env(8, "rewrite-ws2", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
				RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
					WorkspaceId: f.ws2,
					Nodes: []*leapmuxv1.LayoutNodeRecord{
						{NodeId: f.ws2Root, WorkspaceId: f.ws2, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
					},
					TabPlacements: []*leapmuxv1.TabPlacementTarget{
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "gdp1"}, TileId: f.ws2Root},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "gp1"}, TileId: f.ws2Root},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "gdu1"}, TileId: f.ws2Root},
						{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "gu1"}, TileId: f.ws2Root},
					},
				},
			},
		}))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		assert.Equal(t, []string{"gp1", "gdp1", "gu1", "gdu1"}, tabIDsOnTile(t, f, f.ws2Root))
	})

	t.Run("a pinned view in an archived workspace blocks the close of its root until both are undone", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "root", "n", "")
		require.NoError(t, f.st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: f.owner, TabID: "view", WorkerID: f.worker1, RootAgentID: "root",
		}))
		f.seedPinnedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "view", "n", "")
		f.archiveWorkspace(t, f.ws2)
		closeRoot := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{
			Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "root"}},
		}}}
		unpinView := setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_AGENT, "view", false)

		resp := f.exec(t, "c1:layout", env(1, "close-blocked", closeRoot), env(2, "unpin-refused", unpinView))
		assert.Equal(t, "pinned tab view cannot be closed; unpin it first", resp.GetResults()[0].GetRejected().GetMessage())
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, resp.GetResults()[1].GetRejected().GetReason())
		assert.Equal(t, fmt.Sprintf("workspace %s is archived; unarchive it first", f.ws2), resp.GetResults()[1].GetRejected().GetMessage())

		require.NoError(t, f.st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{UserID: f.owner, WorkspaceID: f.ws2}))
		resp = f.exec(t, "c1:layout", env(3, "unpin", unpinView), env(4, "close", closeRoot))
		assert.NotNil(t, resp.GetResults()[0].GetCommitted(), resp.GetResults()[0])
		assert.NotNil(t, resp.GetResults()[1].GetCommitted(), resp.GetResults()[1])
	})

	t.Run("the pin check asks for the native views of every closed agent at once", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		for i, workerID := range []string{f.worker1, f.worker1, f.worker1, f.worker2} {
			f.seedTab(t, f.ws1, f.ws1Root, workerID, leapmuxv1.TabType_TAB_TYPE_AGENT, fmt.Sprintf("agent-%d", i), "n", "")
		}
		var queries atomic.Int32
		engine := layout.NewEngine(nativeViewQueryCounter{f.st, &queries}, f.broadcaster, stubAuthChecker{})
		t.Cleanup(engine.Close)

		resp, err := engine.ExecuteCommands(ctx, layout.ExecuteInput{
			Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "c1:layout",
			Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "close-tile", &leapmuxv1.LayoutCommand{
				Kind: &leapmuxv1.LayoutCommand_CloseTile{CloseTile: &leapmuxv1.CloseTileCommand{TileId: f.ws1Root, Recursive: true}},
			})},
		})
		require.NoError(t, err)
		require.NotNil(t, resp.GetResults()[0].GetCommitted(), resp.GetResults()[0])
		assert.Empty(t, tabIDsOnTile(t, f, f.ws1Root))
		assert.EqualValues(t, 2, queries.Load(), "one query for each Worker, not for each agent")
	})

	t.Run("partitioned creation placement via PublishTab", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		allowAll := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }

		// Seed p1 ("c") strictly before u1 ("h") so unpartitioned sibling sorting
		// would compute Mid("", "c") or Mid("c", "h") instead of Mid("", "h").
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "p1", "c", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "u1", "h", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "u2", "p", "")

		// p2 has the highest rank on the tile, so a place that counted the pinned
		// tabs would also put a last tab after "x".
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "p2", "x", "")
		for _, tc := range []struct {
			tabID     string
			insertion leapmuxv1.TabInsertion
			relative  string
			position  string
			order     []string
		}{
			{"new-first", leapmuxv1.TabInsertion_TAB_INSERTION_FIRST, "", lexorank.Mid("", "h"), []string{"p1", "p2", "new-first", "u1", "u2"}},
			{"new-last", leapmuxv1.TabInsertion_TAB_INSERTION_LAST, "", lexorank.After("p"), []string{"p1", "p2", "u1", "u2", "new-last"}},
			{"new-before-p1", leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, "p1", lexorank.Mid("", "h"), []string{"p1", "p2", "new-before-p1", "u1", "u2"}},
			{"new-after-p1", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "p1", lexorank.Mid("", "h"), []string{"p1", "p2", "new-after-p1", "u1", "u2"}},
			{"new-after-p2", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "p2", lexorank.Mid("", "h"), []string{"p1", "p2", "new-after-p2", "u1", "u2"}},
			{"new-before-u2", leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, "u2", lexorank.Mid("h", "p"), []string{"p1", "p2", "u1", "new-before-u2", "u2"}},
			{"new-after-u1", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "u1", lexorank.Mid("h", "p"), []string{"p1", "p2", "u1", "new-after-u1", "u2"}},
		} {
			pubResp, err := f.engine.PublishTab(ctx, f.owner, f.worker1, &leapmuxv1.TabPublication{
				TabType:             leapmuxv1.TabType_TAB_TYPE_TERMINAL,
				InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
				Creation: &leapmuxv1.TabCreation{
					TabId: tc.tabID,
					Placement: &leapmuxv1.TabPlacement{
						WorkspaceId:   f.ws1,
						Destination:   &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
						Insertion:     tc.insertion,
						RelativeTabId: tc.relative,
					},
				},
			}, allowAll)
			require.NoError(t, err)
			require.NotNil(t, pubResp.GetPublished(), "publish %s must succeed", tc.tabID)

			row, err := f.st.Layout().GetTab(ctx, f.owner, tc.tabID)
			require.NoError(t, err)
			assert.False(t, row.Pinned)
			assert.Equal(t, tc.position, row.Position, tc.tabID)
			assert.Equal(t, tc.order, tabIDsOnTile(t, f, f.ws1Root))

			// Remove so each sub-case tests cleanly against [p1, p2, u1, u2].
			require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{tc.tabID}))
		}
	})

	t.Run("CloseArtifactViewer blocks pinned tab after ownership checks", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)

		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-pin", "a", "")
		resp := f.exec(t, "c1:layout", env(1, "pin-art", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-pin", true)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())

		// Mismatched workerID returns ErrArtifactViewerDenied (not ErrTabPinned).
		err := f.engine.CloseArtifactViewer(ctx, f.owner, f.worker2, "art-pin")
		require.ErrorIs(t, err, layout.ErrArtifactViewerDenied)

		// Valid owner while pinned returns ErrTabPinned and leaves row + lifetime intact.
		err = f.engine.CloseArtifactViewer(ctx, f.owner, f.worker1, "art-pin")
		require.ErrorIs(t, err, layout.ErrTabPinned)
		viewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-pin")
		require.NoError(t, err)
		assert.False(t, viewer.Revoked)
		_, err = f.st.Layout().GetTab(ctx, f.owner, "art-pin")
		require.NoError(t, err)

		// Unpinning allows CloseArtifactViewer to succeed and revoke lifetime.
		resp = f.exec(t, "c1:layout", env(2, "unpin-art", setPinnedCmd(leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-pin", false)))
		require.NotNil(t, resp.GetResults()[0].GetCommitted())
		require.NoError(t, f.engine.CloseArtifactViewer(ctx, f.owner, f.worker1, "art-pin"))
		viewer, err = f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, "art-pin")
		require.NoError(t, err)
		assert.True(t, viewer.Revoked)
		_, err = f.st.Layout().GetTab(ctx, f.owner, "art-pin")
		require.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("CloseArtifactViewer refuses a live viewer of an archived workspace", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-live", "a", "")
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-pin", "b", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "art-gone", "c", "")
		require.NoError(t, f.st.Layout().DeleteTabsByIDs(ctx, f.owner, []string{"art-gone"}))
		f.archiveWorkspace(t, f.ws1)

		// A pinned viewer gives the same reason, because nobody can unpin it here.
		for _, tabID := range []string{"art-live", "art-pin"} {
			require.ErrorIs(t, f.engine.CloseArtifactViewer(ctx, f.owner, f.worker2, tabID), layout.ErrArtifactViewerDenied, tabID)
			require.ErrorIs(t, f.engine.CloseArtifactViewer(ctx, f.owner, f.worker1, tabID), layout.ErrWorkspaceArchived, tabID)
			viewer, err := f.st.ArtifactViewerLifetimes().Get(ctx, f.owner, tabID)
			require.NoError(t, err)
			assert.False(t, viewer.Revoked, tabID)
			_, err = f.st.Layout().GetTab(ctx, f.owner, tabID)
			require.NoError(t, err)
		}
		// The tab of this viewer is already closed, so the call only confirms the close.
		require.NoError(t, f.engine.CloseArtifactViewer(ctx, f.owner, f.worker1, "art-gone"))
	})
}

func TestLayoutRejectsNUL(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	const bad = "bad\x00id"
	cmds := []*leapmuxv1.LayoutCommand{
		{Kind: &leapmuxv1.LayoutCommand_SplitTile{SplitTile: &leapmuxv1.SplitTileCommand{
			TileId: f.ws1Root, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, ChildAId: bad, ChildBId: "b",
		}}},
		{Kind: &leapmuxv1.LayoutCommand_MakeGrid{MakeGrid: &leapmuxv1.MakeGridCommand{
			TileId: f.ws2Root, Rows: 1, Cols: 1, Cells: []*leapmuxv1.GridCellSeed{{NodeId: bad + "-grid", Position: "0,0"}},
		}}},
	}
	for _, pair := range [][2]string{{bad, "root"}, {"win", bad + "-root"}} {
		cmds = append(cmds, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
			AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
				WindowId: pair[0], WorkspaceId: f.ws1, RootNodeId: pair[1], Width: 600, Height: 400, Opacity: 1,
			},
		}})
	}
	for i, cmd := range cmds {
		resp := f.exec(t, "c:layout", env(uint64(i+1), fmt.Sprint(i), cmd))
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, resp.GetResults()[0].GetRejected().GetReason(), "command %d", i)
	}
}

func TestPostgresLayoutBatchRefusesMalformedReferences(t *testing.T) {
	if testing.Short() {
		t.Skip("PostgreSQL integration test")
	}
	server := storetest.SQLContainer{
		Image: "postgres:17-alpine", Port: 5432, Driver: "pgx",
		Env: map[string]string{"POSTGRES_USER": "test", "POSTGRES_PASSWORD": "test", "POSTGRES_DB": "leapmux_test"},
		ReadyDSN: func(host, port string) string {
			return fmt.Sprintf("postgres://test:test@%s:%s/leapmux_test?sslmode=disable", host, port)
		},
	}
	host, port := server.Start(t)
	st, err := postgres.Open(t.Context(), config.PostgresConfig{DSN: server.ReadyDSN(host, port)}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := newLayoutFixtureWithStore(t, st, nil)
	const invalid = "bad\x00id"
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "one", "h", "")
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "two", "n", "")
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "three", "t", "")
	invalidTarget := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTabsAndClose{MoveTabsAndClose: &leapmuxv1.MoveTabsAndCloseCommand{
		WorkspaceId: f.ws1, TargetTileId: invalid,
		Source: &leapmuxv1.MoveTabsAndCloseCommand_TileId{TileId: f.ws1Root},
		Leaves: []*leapmuxv1.ReviewedLeaf{{TileId: f.ws1Root, Tabs: []*leapmuxv1.TabIdent{agentID("one"), agentID("two"), agentID("three")}}},
	}}}
	inv := f.inventory(t, f.ws1)
	a, b := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	inv.AddedLocations = []*leapmuxv1.SidebarLocationRank{{WorkerId: f.worker1, LocationId: a}, {WorkerId: invalid, LocationId: b}}
	invalidLocation := orderLocations(f.ws1, a, b, [][]byte{a, b}, inv)
	invalidReview := proto.CloneOf(invalidTarget)
	invalidReview.GetMoveTabsAndClose().TargetTileId = f.ws1Root
	invalidReview.GetMoveTabsAndClose().Leaves[0].TileId = invalid
	invalidLeaf := splitLeaf(f.ws1Root, "unused-left", "unused-right")
	invalidLeaf.ExpectedLeaves = []*leapmuxv1.ExpectedLayoutLeaf{{WorkspaceId: f.ws1, TileId: invalid, LeafRev: 1}}
	invalidRelative := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
		Tab: agentID("one"), SourceTileId: f.ws1Root, TargetTileId: f.ws1Root,
		SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws1,
		Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, RelativeTabId: invalid,
	}}}
	for _, tc := range []struct {
		name   string
		cmd    *leapmuxv1.LayoutCommand
		reason leapmuxv1.LayoutCommandRejectionReason
	}{
		{"location worker", invalidLocation, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED},
		{"bulk target", invalidTarget, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED},
		{"bulk review", invalidReview, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED},
		{"leaf guard", invalidLeaf, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED},
		{"relative tab", invalidRelative, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.graph(t)
			first := env(1, id.Generate(), orderPeers(f.ws1, "two", "one", false))
			last := env(3, id.Generate(), orderPeers(f.ws1, "three", "one", false))
			clientID := id.Generate()
			batch := []*leapmuxv1.LayoutCommandEnvelope{first, env(2, id.Generate(), tc.cmd), last}
			resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
				Owner: f.owner, PrincipalID: f.owner.String(), ClientID: clientID, Commands: batch, CanArrangeSidebar: true,
				WorkerRetired: func(ctx context.Context, tx store.Store, workerID string) (bool, error) {
					_, err := tx.Workers().GetByID(ctx, workerID)
					return false, err
				},
			})
			require.NoError(t, err)
			require.Len(t, resp.Results, 3)
			require.NotNil(t, resp.Results[0].GetCommitted())
			assert.Equal(t, tc.reason, resp.Results[1].GetRejected().GetReason())
			require.NotNil(t, resp.Results[2].GetCommitted())
			assert.Equal(t, uint64(3), resp.AckedClientSeq)
			after := f.graph(t)
			require.Len(t, after.Tabs, 3)
			assert.Equal(t, []string{"two", "three", "one"}, store.MapSlice(after.Tabs, func(row *leapmuxv1.LayoutTabRecord) string { return row.GetTab().GetTabId() }))
			assert.Equal(t, before.Nodes, after.Nodes)
			assert.Equal(t, before.FloatingWindows, after.FloatingWindows)
			replayed := f.exec(t, clientID, batch...)
			assert.True(t, proto.Equal(resp, replayed))
		})
	}
	// An invalid optional cleanup leaves the source in place and preserves
	// the independently valid move.
	move := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
		Tab: agentID("one"), SourceWorkspaceId: f.ws1, SourceTileId: f.ws1Root, TargetWorkspaceId: f.ws2, TargetTileId: f.ws2Root,
		CleanupFloatingWindowId: invalid,
	}}}
	result := f.submit(t, move)
	require.Equal(t, f.ws2Root, result.Effects.DestinationTileId)
	assert.Empty(t, result.Effects.RemovedWindowIds)
	assert.Empty(t, result.Effects.RemovedNodeIds)
}

func orderPeers(workspace, source, anchor string, after bool) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_ReorderTabs{ReorderTabs: &leapmuxv1.ReorderTabsCommand{
		WorkspaceId: workspace, Source: &leapmuxv1.SidebarTabRef{Tab: agentID(source)}, Anchor: &leapmuxv1.SidebarTabRef{Tab: agentID(anchor)}, After: after,
	}}}
}

func orderLocations(workspace string, source, anchor []byte, mask [][]byte, inventory *leapmuxv1.SetLocationOrderCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveLocation{MoveLocation: &leapmuxv1.MoveLocationCommand{
		WorkspaceId: workspace, LocationId: source, AnchorLocationId: anchor, MovableLocationIds: mask, Inventory: inventory,
	}}}
}

func (f *layoutFixture) inventory(t *testing.T, ws string) *leapmuxv1.SetLocationOrderCommand {
	t.Helper()
	snapshot, err := f.engine.GetSnapshot(t.Context(), f.owner, []string{ws})
	require.NoError(t, err)
	summary := snapshot.Workspaces[0]
	inv := &leapmuxv1.SetLocationOrderCommand{WorkspaceId: ws, ExpectedArranged: summary.LocationsArranged, ExpectedLocations: summary.LocationRanks, ExpectedPins: summary.Pins}
	for _, tab := range snapshot.Tabs {
		if tab.ParentTabId == "" {
			inv.ExpectedRoots = append(inv.ExpectedRoots, &leapmuxv1.LocationRoot{Tab: tab.Tab, ParentRev: tab.ParentRev, WorkerId: tab.WorkerId})
		}
	}
	return inv
}

func TestConcurrentSidebarOrder(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"tabs", "locations"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			f.submit(t, splitLeaf(f.ws1Root, "left", "right"))
			f.seedTab(t, f.ws1, "left", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "first", "b", "")
			f.seedTab(t, f.ws1, "right", f.worker2, leapmuxv1.TabType_TAB_TYPE_AGENT, "second", "z", "")
			before := orderPeers(f.ws1, "second", "first", false)
			after := orderPeers(f.ws1, "second", "first", true)
			if kind == "locations" {
				a, b := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
				inv := f.inventory(t, f.ws1)
				inv.AddedLocations = []*leapmuxv1.SidebarLocationRank{{WorkerId: f.worker1, LocationId: a}, {WorkerId: f.worker2, LocationId: b}}
				mask := [][]byte{a, b}
				init := orderLocations(f.ws1, b, a, mask, inv)
				before = orderLocations(f.ws1, b, a, mask, nil)
				after = orderLocations(f.ws1, a, b, mask, nil)
				result := f.exec(t, "setup", env(1, "first", init), env(2, "next", after))
				for _, r := range result.Results {
					require.NotNil(t, r.GetCommitted().GetEffects().GetLocationOrder(), r)
				}
				f.refuse(t, init)
			}
			f.rollback(t, "ack", before)
			old := f.graph(t).Rev
			_, err := f.st.UserSync().EnsureAndBumpRev(t.Context(), f.owner)
			require.NoError(t, err)
			early := env(2, "early", before)
			committed := f.exec(t, "lane", early)
			require.Equal(t, old, committed.Results[0].GetCommitted().GetPreviousLayoutRev())
			require.Equal(t, old+2, committed.Rev)
			late := env(1, "late", after)
			for range 2 {
				result := f.exec(t, "lane", late)
				require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED, result.Results[0].GetRejected().GetReason())
				assert.Equal(t, committed.Rev, result.Rev)
				assert.Equal(t, uint64(2), result.AckedClientSeq)
			}
			reversed := f.exec(t, "lane", env(4, "forward", after), env(3, "reversed", before))
			require.NotNil(t, reversed.Results[0].GetCommitted())
			assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED, reversed.Results[1].GetRejected().GetReason())
			assert.Equal(t, committed.Rev+1, reversed.Rev)
			assert.Equal(t, uint64(4), reversed.AckedClientSeq)
			if kind == "locations" {
				got := f.inventory(t, f.ws1).ExpectedLocations
				require.Len(t, got, 2)
				assert.Equal(t, after.GetMoveLocation().LocationId, got[0].LocationId)
				assert.Equal(t, after.GetMoveLocation().AnchorLocationId, got[1].LocationId)
			} else {
				a, err := f.st.Layout().GetTab(t.Context(), f.owner, "first")
				require.NoError(t, err)
				b, err := f.st.Layout().GetTab(t.Context(), f.owner, "second")
				require.NoError(t, err)
				assert.Less(t, a.Position, b.Position)
			}
			noop := f.exec(t, "lane", env(5, "noop", after), env(4, "refused", before))
			require.NotNil(t, noop.Results[1].GetRejected())
			assert.Equal(t, reversed.Rev, noop.Rev)
			assert.Equal(t, reversed.Rev, noop.Results[0].GetCommitted().GetRev())
			assert.True(t, noop.Results[0].GetCommitted().GetUnchanged())
			assert.True(t, proto.Equal(&leapmuxv1.LayoutEffects{}, noop.Results[0].GetCommitted().GetEffects()))
			batch := f.exec(t, "lane", env(6, "no-change", after), env(7, "change", before))
			assert.Equal(t, reversed.Rev+1, batch.Rev)
			assert.True(t, batch.Results[0].GetCommitted().GetUnchanged())
			assert.False(t, batch.Results[1].GetCommitted().GetUnchanged())
			for _, r := range batch.Results {
				require.Equal(t, batch.Rev, r.GetCommitted().GetRev())
				assert.Equal(t, reversed.Rev, r.GetCommitted().GetPreviousLayoutRev())
			}
			peer := f.exec(t, "peer", env(1, "peer", after))
			assert.Equal(t, batch.Rev+1, peer.Rev)
			replay := f.exec(t, "lane", early)
			assert.True(t, proto.Equal(committed.Results[0], replay.Results[0]))
			assert.Equal(t, peer.Rev, replay.Rev)
			f.archiveWorkspace(t, f.ws1)
			f.rollback(t, "stamp", before)
			archived := f.submit(t, before)
			require.NotNil(t, archived.PreviousArchivedLayoutRev)
			repeated := f.submit(t, before)
			assert.Equal(t, archived.Rev, repeated.GetPreviousArchivedLayoutRev())
			assert.Equal(t, archived.Rev, repeated.Rev)
			if kind == "tabs" {
				for _, change := range []func(*leapmuxv1.ReorderTabsCommand){
					func(r *leapmuxv1.ReorderTabsCommand) { r.Anchor.Tab.TabId = "other" },
					func(r *leapmuxv1.ReorderTabsCommand) { r.Source.Tab.TabType = 0 },
					func(r *leapmuxv1.ReorderTabsCommand) { r.Source.ParentRev = 1 },
					func(r *leapmuxv1.ReorderTabsCommand) { r.Anchor.NativeRootAgentId = "foreign" },
					func(r *leapmuxv1.ReorderTabsCommand) { r.Pinned = true },
				} {
					bad := proto.CloneOf(before)
					change(bad.GetReorderTabs())
					f.refuse(t, bad)
				}
			}
		})
	}
}

func TestSidebarOrderReplacement(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	ws := f.ws1
	for i, key := range []string{"a", "b", "c"} {
		f.seedTab(t, ws, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, key, string(rune('b'+i)), "")
	}
	pin := id.Generate()
	require.NoError(t, f.st.Layout().UpsertCheckoutPin(t.Context(), store.UpsertCheckoutPinParams{UserID: f.owner, WorkspaceID: ws, WorkerID: f.worker2, PinID: pin}))
	inv := f.inventory(t, ws)
	var mask [][]byte
	for i, worker := range []string{f.worker1, f.worker1, f.worker1, f.worker2} {
		location := bytes.Repeat([]byte{byte(i)}, 32)
		mask = append(mask, location)
		inv.AddedLocations = append(inv.AddedLocations, &leapmuxv1.SidebarLocationRank{WorkerId: worker, LocationId: location})
	}
	replace := func(inv *leapmuxv1.SetLocationOrderCommand) *leapmuxv1.LayoutCommand {
		return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetLocationOrder{SetLocationOrder: inv}}
	}
	first := orderLocations(ws, mask[2], mask[0], mask, inv)
	f.refuse(t, replace(inv))
	f.rollback(t, "insert", first)
	oneLocation := proto.CloneOf(inv)
	oneLocation.AddedLocations = oneLocation.AddedLocations[:1]
	f.refuse(t, orderLocations(ws, mask[2], mask[0], mask[:1], oneLocation))
	foreignOwner := storetest.SeedUser(t, f.st, "foreign-location-owner")
	foreign := storetest.SeedWorker(t, f.st, foreignOwner.ID).ID
	unrelated := storetest.SeedWorker(t, f.st, f.owner.String()).ID
	for _, worker := range []string{foreign, unrelated, "missing"} {
		invalid := proto.CloneOf(inv)
		invalid.AddedLocations[0].WorkerId = worker
		f.refuse(t, orderLocations(ws, mask[2], mask[0], mask, invalid))
	}
	for _, bad := range [][][]byte{nil, {mask[0]}, {mask[0], mask[0], mask[2]}, {mask[0], mask[2], make([]byte, 31)}, {mask[0], mask[2], bytes.Repeat([]byte{5}, 32)}} {
		f.refuse(t, orderLocations(ws, mask[2], mask[0], bad, inv))
	}
	race := func(first, second *leapmuxv1.LayoutCommand) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan *leapmuxv1.LayoutCommandResult, 2)
		var group sync.WaitGroup
		for _, cmd := range []*leapmuxv1.LayoutCommand{first, second} {
			group.Go(func() {
				<-start
				response, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{Owner: f.owner, PrincipalID: f.owner.String(), ClientID: id.Generate(), CanArrangeSidebar: true, Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, id.Generate(), cmd)}})
				if !assert.NoError(t, err) {
					return
				}
				results <- response.Results[0]
			})
		}
		close(start)
		group.Wait()
		close(results)
		accepted, refused := 0, 0
		for result := range results {
			if result.GetCommitted() != nil {
				accepted++
			} else if result.GetRejected() != nil {
				refused++
			}
		}
		assert.Equal(t, 1, accepted)
		assert.Equal(t, 1, refused)
	}
	race(first, orderLocations(ws, mask[1], mask[0], mask, inv))
	require.NoError(t, f.st.Layout().DeleteTabsByIDs(t.Context(), f.owner, []string{"c"}))
	saved := f.inventory(t, ws)
	require.Len(t, saved.ExpectedLocations, 4)
	f.submit(t, replace(saved))
	for _, removed := range [][][]byte{{mask[0], mask[0]}, {bytes.Repeat([]byte{0xff}, 32)}} {
		invalid := proto.CloneOf(saved)
		invalid.RemovedLocationIds = removed
		f.refuse(t, replace(invalid))
	}
	readded := proto.CloneOf(saved)
	readded.RemovedLocationIds = [][]byte{mask[3]}
	readded.AddedLocations = []*leapmuxv1.SidebarLocationRank{{WorkerId: f.worker2, LocationId: mask[3]}}
	f.refuse(t, replace(readded))
	for _, worker := range []string{f.worker1, f.worker2, "missing"} {
		change := proto.CloneOf(saved)
		change.AddedLocations = []*leapmuxv1.SidebarLocationRank{{WorkerId: worker, LocationId: bytes.Repeat([]byte{9}, 32)}}
		f.refuse(t, replace(change))
		change.RemovedLocationIds = [][]byte{mask[1]}
		f.refuse(t, replace(change))
	}
	left, right := proto.CloneOf(saved), proto.CloneOf(saved)
	left.RemovedLocationIds = [][]byte{mask[0]}
	right.RemovedLocationIds = [][]byte{mask[2]}
	f.rollback(t, "insert", replace(left))
	race(replace(left), replace(right))
	_, err := f.st.Layout().DeleteCheckoutPin(t.Context(), f.owner, ws, pin)
	require.NoError(t, err)
	withoutPin := f.inventory(t, ws)
	for _, retained := range withoutPin.ExpectedLocations {
		if retained.WorkerId == f.worker2 {
			withoutPin.RemovedLocationIds = append(withoutPin.RemovedLocationIds, retained.LocationId)
		}
	}
	require.Equal(t, [][]byte{mask[3]}, withoutPin.RemovedLocationIds)
	retainMissing := proto.CloneOf(withoutPin)
	retainMissing.RemovedLocationIds = nil
	f.refuse(t, replace(retainMissing))
	removed := f.submit(t, replace(withoutPin))
	for _, row := range removed.GetEffects().GetLocationOrder().GetLocations() {
		assert.NotEqual(t, f.worker2, row.WorkerId)
	}
	clearAll := f.inventory(t, ws)
	for _, row := range clearAll.ExpectedLocations {
		clearAll.RemovedLocationIds = append(clearAll.RemovedLocationIds, row.LocationId)
	}
	result := f.submit(t, replace(clearAll))
	require.NotNil(t, result.Effects.LocationOrder)
	assert.Empty(t, result.Effects.LocationOrder.Locations)
	assert.True(t, f.inventory(t, ws).ExpectedArranged)
}

func TestSidebarHierarchyAndPlacement(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "root", "b", "")
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "other", "c", "")
	for _, key := range []string{"first", "second"} {
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, key, "z", "root")
	}
	require.NoError(t, f.st.Layout().UpsertNativeAgentLineage(t.Context(), store.UpsertNativeAgentLineageParams{UserID: f.owner, WorkerID: f.worker1, TabID: "native", RootAgentID: "root"}))
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, agent, "native", "m", "")
	move := &leapmuxv1.MoveTabCommand{Tab: agentID("root"), SourceWorkspaceId: f.ws1, SourceTileId: f.ws1Root, TargetWorkspaceId: f.ws2, TargetTileId: f.ws2Root, ClearSeparatedParents: true,
		ExpectedHierarchy: &leapmuxv1.ExpectedTabHierarchy{Children: []*leapmuxv1.SidebarTabRef{{Tab: agentID("first"), ParentTabId: "root"}, {Tab: agentID("second"), ParentTabId: "root"}}}}
	action := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: move}}
	for _, change := range []func(*leapmuxv1.MoveTabCommand){
		func(m *leapmuxv1.MoveTabCommand) { m.ExpectedHierarchy.Children = m.ExpectedHierarchy.Children[1:] },
		func(m *leapmuxv1.MoveTabCommand) { m.ExpectedHierarchy.Children[0] = m.ExpectedHierarchy.Children[1] },
		func(m *leapmuxv1.MoveTabCommand) { m.ExpectedHierarchy.Children[0].ParentRev++ },
		func(m *leapmuxv1.MoveTabCommand) { m.ExpectedHierarchy.Children[0].ParentTabId = "other" },
		func(m *leapmuxv1.MoveTabCommand) {
			m.ExpectedHierarchy.Children[0].Tab.TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
		},
		func(m *leapmuxv1.MoveTabCommand) { m.Tab = agentID("native") },
		func(m *leapmuxv1.MoveTabCommand) { m.ClearSeparatedParents = false },
		func(m *leapmuxv1.MoveTabCommand) { m.TargetWorkspaceId = f.ws1 },
		func(m *leapmuxv1.MoveTabCommand) { m.SourceWorkspaceId = f.ws2 },
		func(m *leapmuxv1.MoveTabCommand) { m.SourceTileId = f.ws2Root },
	} {
		bad := proto.CloneOf(action)
		change(bad.GetMoveTab())
		f.refuse(t, bad)
	}
	parent := func(ws, previous, newID string, rev uint64) *leapmuxv1.LayoutCommand {
		return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabParent{SetTabParent: &leapmuxv1.SetTabParentCommand{
			Tab: agentID("first"), ParentTabId: newID, ExpectedParent: &leapmuxv1.ExpectedTabParent{WorkspaceId: ws, ParentTabId: previous, ParentRev: rev},
		}}}
	}
	f.submit(t, parent(f.ws1, "root", "", 0))
	f.refuse(t, action)
	f.submit(t, parent(f.ws1, "", "root", 1))
	f.refuse(t, action)
	move.ExpectedHierarchy.Children[0].ParentRev = 2
	result := f.submit(t, action)
	require.Equal(t, uint32(2), result.DetachedLinkCount)
	move.Tab = agentID("first")
	move.ExpectedHierarchy = &leapmuxv1.ExpectedTabHierarchy{ParentRev: 3}
	f.submit(t, parent(f.ws1, "", "other", 3))
	f.refuse(t, action)
	f.submit(t, parent(f.ws1, "other", "", 4))
	move.ExpectedHierarchy.ParentRev = 5
	f.submit(t, action)
	f.submit(t, parent(f.ws2, "", "root", 5))
	f.submit(t, parent(f.ws2, "root", "", 6))
	f.refuse(t, parent(f.ws2, "", "root", 5))
	noChange := f.submit(t, parent(f.ws2, "", "", 7))
	assert.True(t, noChange.Unchanged)
	assert.Empty(t, noChange.Effects.RankChanges)
}

func TestSidebarGuardedLeaf(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	f.submit(t, splitLeaf(f.ws1Root, "p", "q"))
	f.seedTab(t, f.ws1, "q", f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "x", "n", "")
	closeEmpty := func(tile string) *leapmuxv1.LayoutCommand {
		return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTile{CloseTile: &leapmuxv1.CloseTileCommand{TileId: tile, ExpectedWorkspaceId: &f.ws1, EnforceExpectedPhysicalTabs: true}}}
	}
	f.refuse(t, closeEmpty("q"))
	f.submit(t, splitLeaf("p", "a", "b"))
	first := f.submit(t, closeEmpty("a"))
	guard := &leapmuxv1.ExpectedLayoutLeaf{TileId: "p", WorkspaceId: f.ws1, LeafRev: first.Rev}
	toP := &leapmuxv1.LayoutCommand{ExpectedLeaves: []*leapmuxv1.ExpectedLayoutLeaf{guard}, Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
		Tab: agentID("x"), SourceWorkspaceId: f.ws1, TargetWorkspaceId: f.ws1, SourceTileId: "q", TargetTileId: "p",
	}}}
	sweep := closeEmpty("p")
	sweep.ExpectedLeaves = toP.ExpectedLeaves
	f.submit(t, splitLeaf("p", "a2", "b2"))
	f.refuse(t, toP)
	second := f.submit(t, closeEmpty("b2"))
	f.refuse(t, sweep)
	f.refuse(t, toP)
	for _, bad := range []*leapmuxv1.ExpectedLayoutLeaf{{TileId: "p", WorkspaceId: f.ws1}, {TileId: "p", WorkspaceId: f.ws2, LeafRev: second.Rev}} {
		stale := proto.CloneOf(toP)
		stale.ExpectedLeaves = []*leapmuxv1.ExpectedLayoutLeaf{bad}
		f.refuse(t, stale)
	}
	guard.LeafRev = second.Rev
	duplicate := proto.CloneOf(toP)
	duplicate.ExpectedLeaves = append(duplicate.ExpectedLeaves, guard)
	f.refuse(t, duplicate)
	f.submit(t, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SwapTiles{SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: "p", TileBId: "q"}}})
	f.submit(t, toP)
}

func TestSidebarDuplicateDelivery(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	for i, key := range []string{"a", "b", "c"} {
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, key, string(rune('b'+i)), "")
	}
	x, y := env(1, "x", orderPeers(f.ws1, "c", "a", false)), env(2, "y", orderPeers(f.ws1, "b", "a", false))
	duplicate := f.exec(t, "", x, y)
	assert.Zero(t, duplicate.AckedClientSeq)
	assert.Equal(t, uint64(1), duplicate.Rev)
	for i, entry := range []*leapmuxv1.LayoutCommandEnvelope{x, y} {
		replay := f.exec(t, "page", entry)
		require.Len(t, replay.Results, 1)
		assert.True(t, proto.Equal(duplicate.Results[i], replay.Results[0]))
		assert.Equal(t, entry.ClientSeq, replay.AckedClientSeq)
		assert.Equal(t, duplicate.Rev, replay.Rev)
	}
}

func TestMoveTabPinBorder(t *testing.T) {
	t.Parallel()
	newFixture := func(t *testing.T) *layoutFixture {
		t.Helper()
		f := newLayoutFixture(t, nil)
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p1", "b", "")
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "p2", "d", "")
		f.seedPinnedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "mp", "f", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "u1", "b", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "u2", "d", "")
		f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "mu", "f", "")
		return f
	}
	moveCmd := func(f *layoutFixture, tabID string, ins leapmuxv1.TabInsertion, relID string) *leapmuxv1.LayoutCommand {
		return &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
			Tab:               agentID(tabID),
			SourceWorkspaceId: f.ws1,
			TargetWorkspaceId: f.ws1,
			SourceTileId:      f.ws1Root,
			TargetTileId:      f.ws1Root,
			Insertion:         ins,
			RelativeTabId:     relID,
		}}}
	}

	orderedTabIDs := func(t *testing.T, f *layoutFixture) []string {
		t.Helper()
		tabs, err := f.st.Layout().ListTabsByWorkspace(t.Context(), f.owner, f.ws1)
		require.NoError(t, err)
		slices.SortFunc(tabs, func(a, b store.LayoutTab) int {
			if a.Pinned != b.Pinned {
				if a.Pinned {
					return -1
				}
				return 1
			}
			return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.TabID, b.TabID))
		})
		return store.MapSlice(tabs, func(tab store.LayoutTab) string { return tab.TabID })
	}

	t.Run("pinned tab BEFORE first unpinned tab lands at end of pinned partition", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.submit(t, moveCmd(f, "p1", leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, "u1"))
		assert.Equal(t, []string{"p2", "mp", "p1", "u1", "u2", "mu"}, orderedTabIDs(t, f))
	})

	t.Run("unpinned tab AFTER last pinned tab lands at start of unpinned partition", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.submit(t, moveCmd(f, "mu", leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, "mp"))
		assert.Equal(t, []string{"p1", "p2", "mp", "mu", "u1", "u2"}, orderedTabIDs(t, f))
	})

	for _, tc := range []struct {
		name string
		tab  string
		ins  leapmuxv1.TabInsertion
		rel  string
	}{
		{name: "pinned BEFORE second unpinned tab", tab: "p1", ins: leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, rel: "u2"},
		{name: "pinned AFTER first unpinned tab", tab: "p1", ins: leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, rel: "u1"},
		{name: "unpinned AFTER earlier pinned tab", tab: "mu", ins: leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, rel: "p1"},
		{name: "unpinned BEFORE last pinned tab", tab: "mu", ins: leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, rel: "mp"},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.refuse(t, moveCmd(f, tc.tab, tc.ins, tc.rel))
		})
	}
}

func TestWriteLocationsWorkerRejectionOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	ws := f.ws1
	f.seedTab(t, ws, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "a", "b", "")
	foreignOwner := storetest.SeedUser(t, f.st, "foreign-deterministic-owner")
	w1 := storetest.SeedWorker(t, f.st, foreignOwner.ID).ID
	w2 := storetest.SeedWorker(t, f.st, foreignOwner.ID).ID
	lowWorker, highWorker := w1, w2
	if lowWorker > highWorker {
		lowWorker, highWorker = highWorker, lowWorker
	}
	locA := bytes.Repeat([]byte{1}, 32)
	locB := bytes.Repeat([]byte{2}, 32)
	locC := bytes.Repeat([]byte{3}, 32)
	makeCmd := func() *leapmuxv1.LayoutCommand {
		inv := f.inventory(t, ws)
		inv.AddedLocations = []*leapmuxv1.SidebarLocationRank{
			{WorkerId: f.worker1, LocationId: locA},
			{WorkerId: lowWorker, LocationId: locB},
			{WorkerId: highWorker, LocationId: locC},
		}
		return orderLocations(ws, locC, locA, [][]byte{locA, locB, locC}, inv)
	}
	for _, tc := range []struct {
		name           string
		retiredWorker  string
		deniedWorker   string
		expectedReason leapmuxv1.LayoutCommandRejectionReason
	}{
		{
			name:           "retired lower worker ID always triggers order conflict before denied higher worker ID",
			retiredWorker:  lowWorker,
			deniedWorker:   highWorker,
			expectedReason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED,
		},
		{
			name:           "denied lower worker ID always triggers forbidden before retired higher worker ID",
			retiredWorker:  highWorker,
			deniedWorker:   lowWorker,
			expectedReason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 10 {
				resp, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
					Owner:             f.owner,
					PrincipalID:       f.owner.String(),
					ClientID:          id.Generate(),
					CanArrangeSidebar: true,
					WorkerScope: func(wid string) bool {
						return wid != tc.deniedWorker
					},
					WorkerRetired: func(_ context.Context, _ store.Store, wid string) (bool, error) {
						return wid == tc.retiredWorker, nil
					},
					Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, id.Generate(), makeCmd())},
				})
				require.NoError(t, err)
				require.Len(t, resp.Results, 1)
				rej := resp.Results[0].GetRejected()
				require.NotNil(t, rej)
				assert.Equal(t, tc.expectedReason, rej.Reason)
			}
		})
	}
}

// The Worker of a Computer tab can be off for a long time, so the Hub asks it nothing.
func TestAComputerTabClosesWithoutItsWorker(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	publication := agentPublication(f.ws1, "computer-close")
	publication.TabType = leapmuxv1.TabType_TAB_TYPE_COMPUTER
	published, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, publication, nil)
	require.NoError(t, err)
	tab := published.GetPublished().GetTab()

	response, err := f.engine.ExecuteCommands(t.Context(), layout.ExecuteInput{
		Owner: f.owner, PrincipalID: f.owner.String(),
		Commands: []*leapmuxv1.LayoutCommandEnvelope{env(1, "close", &leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{tab}}},
		})},
	})
	require.NoError(t, err)
	require.Len(t, response.GetResults(), 1)
	require.NotNil(t, response.GetResults()[0].GetCommitted(), response.GetResults()[0].GetRejected().GetMessage())

	retired, err := f.engine.CheckTabRetirement(t.Context(), f.owner, f.worker1, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	require.Len(t, retired, 1, "the Worker can prove the close when it connects again")
}
