package layout_test

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type layoutParityFile struct {
	Cases []layoutParityCase `json:"cases"`
}

type layoutParityCase struct {
	Name                  string            `json:"name"`
	Initial               json.RawMessage   `json:"initial"`
	Commands              []json.RawMessage `json:"commands"`
	ExpectRejectedIndices []int             `json:"expectRejectedIndices"`
	Expected              json.RawMessage   `json:"expected"`
}

func TestLayoutCommandParity_GoMatchesSharedFixture(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "layout_command_parity.json"))
	require.NoError(t, err)

	var file layoutParityFile
	require.NoError(t, json.Unmarshal(raw, &file))
	require.NotEmpty(t, file.Cases)

	for _, tc := range file.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()

			var initial leapmuxv1.LayoutStateSnapshot
			require.NoError(t, protojson.Unmarshal(tc.Initial, &initial))
			var expected leapmuxv1.LayoutStateSnapshot
			require.NoError(t, protojson.Unmarshal(tc.Expected, &expected))

			st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			require.NoError(t, st.Migrator().Migrate(ctx))

			u := storetest.SeedUser(t, st, "parity-owner")
			owner := userid.MustNew(u.ID)

			wsIDs := make([]string, 0, len(initial.GetWorkspaces()))
			for _, ws := range initial.GetWorkspaces() {
				wsIDs = append(wsIDs, ws.GetWorkspaceId())
				require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
					ID:          ws.GetWorkspaceId(),
					OwnerUserID: owner,
					Title:       ws.GetWorkspaceId(),
					RootNodeID:  ws.GetRootNodeId(),
				}))
			}
			for _, n := range initial.GetNodes() {
				p := store.UpsertLayoutNodeParams{
					UserID:      owner,
					NodeID:      n.GetNodeId(),
					WorkspaceID: n.GetWorkspaceId(),
					Kind:        n.GetKind(),
					ParentID:    n.GetParentId(),
					Position:    n.GetPosition(),
				}
				if n.GetDirection() != leapmuxv1.SplitDirection_SPLIT_DIRECTION_UNSPECIFIED {
					d := n.GetDirection()
					p.Direction = &d
				}
				if len(n.GetRatios()) > 0 {
					p.RatiosJSON = layout.EncodeRatiosJSON(n.GetRatios())
				}
				if n.GetGridRows() > 0 {
					r := int32(n.GetGridRows())
					p.GridRows = &r
				}
				if n.GetGridCols() > 0 {
					c := int32(n.GetGridCols())
					p.GridCols = &c
				}
				if len(n.GetRowRatios()) > 0 {
					p.RowRatiosJSON = layout.EncodeRatiosJSON(n.GetRowRatios())
				}
				if len(n.GetColRatios()) > 0 {
					p.ColRatiosJSON = layout.EncodeRatiosJSON(n.GetColRatios())
				}
				require.NoError(t, st.Layout().UpsertNode(ctx, p))
			}
			for _, fw := range initial.GetFloatingWindows() {
				require.NoError(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
					UserID:      owner,
					WindowID:    fw.GetWindowId(),
					WorkspaceID: fw.GetWorkspaceId(),
					RootNodeID:  fw.GetRootNodeId(),
					X:           fw.GetX(),
					Y:           fw.GetY(),
					Width:       fw.GetWidth(),
					Height:      fw.GetHeight(),
					Opacity:     fw.GetOpacity(),
				}))
			}
			for _, tab := range initial.GetTabs() {
				if tab.GetNativeRootAgentId() != "" {
					require.NoError(t, st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
						UserID:      owner,
						TabID:       tab.GetTab().GetTabId(),
						WorkerID:    tab.GetWorkerId(),
						RootAgentID: tab.GetNativeRootAgentId(),
					}))
				}
				require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
					UserID:           owner,
					TabID:            tab.GetTab().GetTabId(),
					WorkspaceID:      tab.GetWorkspaceId(),
					TileID:           tab.GetTileId(),
					TabType:          tab.GetTab().GetTabType(),
					WorkerID:         tab.GetWorkerId(),
					Position:         tab.GetPosition(),
					ParentTabID:      tab.GetParentTabId(),
					ParentRev:        tab.GetParentRev(),
					UpdatedRev:       1,
					DisplayMode:      tab.DisplayMode,
					FileViewMode:     tab.FileViewMode,
					FileDiffBase:     tab.FileDiffBase,
					ArtifactViewMode: tab.ArtifactViewMode,
					AttentionMode:    tab.GetAttentionMode(),
					Pinned:           tab.GetPinned(),
				}))
				if tab.GetNativeRootAgentId() != "" {
					require.NoError(t, st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
						UserID:      owner,
						TabID:       tab.GetTab().GetTabId(),
						WorkerID:    tab.GetWorkerId(),
						RootAgentID: tab.GetNativeRootAgentId(),
					}))
				}
			}

			broadcaster := syncbus.NewMemoryBroadcaster()
			t.Cleanup(broadcaster.Close)
			engine := layout.NewEngine(st, broadcaster, stubAuthChecker{})
			t.Cleanup(engine.Close)

			rejectedSet := make(map[int]bool, len(tc.ExpectRejectedIndices))
			for _, idx := range tc.ExpectRejectedIndices {
				rejectedSet[idx] = true
			}

			for i, rawCmd := range tc.Commands {
				var cmd leapmuxv1.LayoutCommand
				require.NoError(t, protojson.Unmarshal(rawCmd, &cmd))
				resp, err := engine.ExecuteCommands(ctx, layout.ExecuteInput{
					Owner:                   owner,
					PrincipalID:             owner.String(),
					ClientID:                "parity:layout",
					CanEditCheckoutPins:     true,
					CanCloseArtifactViewers: true,
					Commands: []*leapmuxv1.LayoutCommandEnvelope{
						{
							ClientSeq:      uint64(i + 1),
							IdempotencyKey: id.Generate(),
							Command:        &cmd,
						},
					},
				})
				require.NoError(t, err)
				require.Len(t, resp.GetResults(), 1)
				if rejectedSet[i] {
					require.NotNil(t, resp.GetResults()[0].GetRejected(), "command %d must be rejected", i)
				} else {
					require.Nil(t, resp.GetResults()[0].GetRejected(), "command %d unexpectedly rejected: %v", i, resp.GetResults()[0].GetRejected())
				}
			}

			got, err := engine.GetSnapshot(ctx, owner, wsIDs)
			require.NoError(t, err)
			canonicalizeParitySnapshot(got)
			canonicalizeParitySnapshot(&expected)
			assert.True(t, proto.Equal(&expected, got), "snapshot mismatch:\nwant: %s\ngot:  %s", protojson.Format(&expected), protojson.Format(got))
		})
	}
}

func canonicalizeParitySnapshot(s *leapmuxv1.LayoutStateSnapshot) {
	s.UserId = ""
	s.Rev = 0
	slices.SortFunc(s.Workspaces, func(a, b *leapmuxv1.WorkspaceLayoutSummary) int {
		return cmp.Compare(a.GetWorkspaceId(), b.GetWorkspaceId())
	})
	slices.SortFunc(s.Nodes, func(a, b *leapmuxv1.LayoutNodeRecord) int {
		return cmp.Compare(a.GetNodeId(), b.GetNodeId())
	})
	slices.SortFunc(s.FloatingWindows, func(a, b *leapmuxv1.LayoutFloatingWindowRecord) int {
		return cmp.Compare(a.GetWindowId(), b.GetWindowId())
	})
	slices.SortFunc(s.Tabs, func(a, b *leapmuxv1.LayoutTabRecord) int {
		return cmp.Compare(a.GetTab().GetTabId(), b.GetTab().GetTabId())
	})
	for _, tab := range s.Tabs {
		if tab.AttentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
			tab.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
		}
	}
}
