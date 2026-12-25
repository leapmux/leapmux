package cmd

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// cmdCaptureHub wraps a recordingHub and captures every ExecuteLayoutCommands
// request sent to LayoutService so tests can inspect the exact commands and
// replay them through the real Hub layout.Engine.
type cmdCaptureHub struct {
	*recordingHub
	submitMu  sync.Mutex
	submitted [][]*leapmuxv1.LayoutCommand
	envelopes [][]*leapmuxv1.LayoutCommandEnvelope
}

func (h *cmdCaptureHub) CallInner(ctx context.Context, uid userid.UserID, procedure string, payload []byte) ([]byte, error) {
	if procedure == leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure {
		var req leapmuxv1.ExecuteLayoutCommandsRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		cmds := make([]*leapmuxv1.LayoutCommand, 0, len(req.GetCommands()))
		envs := make([]*leapmuxv1.LayoutCommandEnvelope, 0, len(req.GetCommands()))
		for _, env := range req.GetCommands() {
			envs = append(envs, proto.Clone(env).(*leapmuxv1.LayoutCommandEnvelope))
			cmds = append(cmds, proto.Clone(env.GetCommand()).(*leapmuxv1.LayoutCommand))
		}
		h.submitMu.Lock()
		h.submitted = append(h.submitted, cmds)
		h.envelopes = append(h.envelopes, envs)
		h.submitMu.Unlock()
		return marshalCommandFixture(payload, &leapmuxv1.ExecuteLayoutCommandsResponse{})
	}
	return h.recordingHub.CallInner(ctx, uid, procedure, payload)
}

type allowAllLayoutAuth struct{}

func (allowAllLayoutAuth) CanAccessWorkspace(context.Context, store.Store, string, string) (bool, error) {
	return true, nil
}

func (allowAllLayoutAuth) CanUseWorker(context.Context, store.Store, string, string) (bool, error) {
	return true, nil
}

// validateCommandsAgainstSnapshot seeds an in-memory SQLite Hub store from
// state, runs cmds through the real Hub layout.Engine, requires every command
// to commit, and returns the resulting indexed layoutSnapshot.
func validateCommandsAgainstSnapshot(t *testing.T, state *leapmuxv1.LayoutStateSnapshot, cmds []*leapmuxv1.LayoutCommand) *layoutSnapshot {
	t.Helper()
	ctx := t.Context()
	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	u := storetest.SeedUser(t, st, "cli-layout-validator")
	owner := userid.MustNew(u.ID)
	snap := indexLayoutSnapshot(state)

	// Seed workspaces.
	wsIDs := make([]string, 0, len(state.GetWorkspaces()))
	for _, ws := range state.GetWorkspaces() {
		wsIDs = append(wsIDs, ws.GetWorkspaceId())
		require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
			ID:          ws.GetWorkspaceId(),
			OwnerUserID: owner,
			SealedMeta:  sealtest.WorkspaceMeta(t, owner.String(), ws.GetWorkspaceId(), ws.GetWorkspaceId()),
			RootNodeID:  ws.GetRootNodeId(),
		}))
	}

	// Seed layout nodes (backfilling defaults matching production invariants).
	for _, n := range state.GetNodes() {
		wsID := n.GetWorkspaceId()
		if wsID == "" {
			wsID = nodeWorkspaceFromState(snap, n.GetNodeId())
		}
		kind := n.GetKind()
		if kind == leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED {
			kind = leapmuxv1.NodeKind_NODE_KIND_LEAF
		}
		var dirPtr *leapmuxv1.SplitDirection
		var ratiosJSON *string
		if kind == leapmuxv1.NodeKind_NODE_KIND_SPLIT {
			dir := n.GetDirection()
			if dir == leapmuxv1.SplitDirection_SPLIT_DIRECTION_UNSPECIFIED {
				dir = leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL
			}
			dirPtr = &dir
			ratios := n.GetRatios()
			if len(ratios) == 0 {
				count := max(len(snap.Children[n.GetNodeId()]), 2)
				ratios = equalRatios(count)
			}
			ratiosJSON = layout.EncodeRatiosJSON(ratios)
		}
		var rowsPtr, colsPtr *int32
		var rowRatiosJSON, colRatiosJSON *string
		if kind == leapmuxv1.NodeKind_NODE_KIND_GRID {
			rows := int(n.GetGridRows())
			cols := int(n.GetGridCols())
			if rows == 0 {
				rows = 2
			}
			if cols == 0 {
				cols = 2
			}
			r32, c32 := int32(rows), int32(cols)
			rowsPtr, colsPtr = &r32, &c32
			rowRatios := n.GetRowRatios()
			if len(rowRatios) == 0 {
				rowRatios = equalRatios(rows)
			}
			colRatios := n.GetColRatios()
			if len(colRatios) == 0 {
				colRatios = equalRatios(cols)
			}
			rowRatiosJSON = layout.EncodeRatiosJSON(rowRatios)
			colRatiosJSON = layout.EncodeRatiosJSON(colRatios)
		}
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:        owner,
			NodeID:        n.GetNodeId(),
			WorkspaceID:   wsID,
			Kind:          kind,
			ParentID:      n.GetParentId(),
			Position:      n.GetPosition(),
			Direction:     dirPtr,
			RatiosJSON:    ratiosJSON,
			GridRows:      rowsPtr,
			GridCols:      colsPtr,
			RowRatiosJSON: rowRatiosJSON,
			ColRatiosJSON: colRatiosJSON,
		}))
	}

	// Seed floating windows.
	for _, fw := range state.GetFloatingWindows() {
		x, y, w, h, op := fw.GetX(), fw.GetY(), fw.GetWidth(), fw.GetHeight(), fw.GetOpacity()
		if w == 0 {
			w = 640
		}
		if h == 0 {
			h = 420
		}
		if op == 0 {
			op = 1
		}
		require.NoError(t, st.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID:      owner,
			WindowID:    fw.GetWindowId(),
			WorkspaceID: fw.GetWorkspaceId(),
			RootNodeID:  fw.GetRootNodeId(),
			X:           x,
			Y:           y,
			Width:       w,
			Height:      h,
			Opacity:     op,
		}))
	}

	// Seed tabs (ordinary tabs before children so parent references stay valid).
	for _, tab := range state.GetTabs() {
		wsID := tab.GetWorkspaceId()
		if wsID == "" {
			wsID = nodeWorkspaceFromState(snap, tab.GetTileId())
		}
		workerID := tab.GetWorkerId()
		if workerID == "" {
			workerID = "worker-A"
		}
		pos := tab.GetPosition()
		if pos == "" {
			pos = "a"
		}
		var displayMode *leapmuxv1.TabDisplayMode
		if tab.DisplayMode != nil {
			v := tab.GetDisplayMode()
			displayMode = &v
		}
		var fileViewMode *leapmuxv1.TabFileViewMode
		if tab.FileViewMode != nil {
			v := tab.GetFileViewMode()
			fileViewMode = &v
		}
		var artifactViewMode *leapmuxv1.TabArtifactViewMode
		if tab.ArtifactViewMode != nil {
			v := tab.GetArtifactViewMode()
			artifactViewMode = &v
		}
		require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:           owner,
			TabID:            tab.GetTab().GetTabId(),
			TabType:          tab.GetTab().GetTabType(),
			WorkspaceID:      wsID,
			TileID:           tab.GetTileId(),
			WorkerID:         workerID,
			Position:         pos,
			ParentTabID:      tab.GetParentTabId(),
			ParentRev:        tab.GetParentRev(),
			DisplayMode:      displayMode,
			FileViewMode:     fileViewMode,
			FileDiffBase:     tab.FileDiffBase,
			ArtifactViewMode: artifactViewMode,
			UpdatedRev:       1,
		}))
		if rootID := tab.GetNativeRootAgentId(); rootID != "" {
			require.NoError(t, st.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
				UserID:      owner,
				TabID:       tab.GetTab().GetTabId(),
				WorkerID:    workerID,
				RootAgentID: rootID,
			}))
		}
		if tab.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
				return tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
					TabID:       tab.GetTab().GetTabId(),
					WorkerID:    workerID,
					WorkspaceID: wsID,
				})
			}))
		}
	}

	engine := layout.NewEngine(st, syncbus.NewMemoryBroadcaster(), allowAllLayoutAuth{})
	envelopes := make([]*leapmuxv1.LayoutCommandEnvelope, len(cmds))
	for i, cmd := range cmds {
		envelopes[i] = &leapmuxv1.LayoutCommandEnvelope{
			ClientSeq:      uint64(i + 1),
			IdempotencyKey: id.Generate(),
			Command:        cmd,
		}
	}
	resp, err := engine.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner:                   owner,
		PrincipalID:             u.ID,
		ClientID:                "cli-validator:layout",
		Commands:                envelopes,
		CanCloseArtifactViewers: true,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetResults(), len(cmds))
	for i, res := range resp.GetResults() {
		require.Nil(t, res.GetRejected(), "command %d rejected: %v (%s)", i, res.GetRejected().GetReason(), res.GetRejected().GetMessage())
		require.NotNil(t, res.GetCommitted(), "command %d must commit", i)
	}
	nextSnap, err := engine.GetSnapshot(ctx, owner, wsIDs)
	require.NoError(t, err)
	return indexLayoutSnapshot(nextSnap)
}
