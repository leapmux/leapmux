package layout

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
)

type cmdOutcome struct {
	rejectedReason           leapmuxv1.LayoutCommandRejectionReason
	rejectedMessage          string
	closedArtifactPlacements map[string]*leapmuxv1.LayoutTabPlacement
	facts                    []*leapmuxv1.LayoutEventFact
	// closedTabs holds every tab that the command closed. Its Workers get a nudge.
	closedTabs           []store.LayoutTab
	lostWorkerClosedTabs []store.LayoutTab
}

func rejectOutcome(reason leapmuxv1.LayoutCommandRejectionReason, msg string) cmdOutcome {
	return cmdOutcome{rejectedReason: reason, rejectedMessage: msg}
}

type batchExecContext struct {
	engine *Engine
	tx     store.Store
	input  ExecuteInput
	newRev uint64
	now    time.Time

	lockedWorkspaces map[string]*store.Workspace
	archivedWS       map[string]bool
	lockedViewers    map[string]store.ArtifactViewerLifetime

	// Per-batch memoized auth lookups (errors are never cached).
	accessWSCache map[string]bool
	useWorker     map[string]bool
	workerRetired map[string]bool
}

func newBatchExecContext(e *Engine, tx store.Store, input ExecuteInput, newRev uint64, now time.Time) *batchExecContext {
	return &batchExecContext{
		engine:           e,
		tx:               tx,
		input:            input,
		newRev:           newRev,
		now:              now,
		lockedWorkspaces: make(map[string]*store.Workspace),
		archivedWS:       make(map[string]bool),
		lockedViewers:    make(map[string]store.ArtifactViewerLifetime),
		accessWSCache:    make(map[string]bool),
		useWorker:        make(map[string]bool),
		workerRetired:    make(map[string]bool),
	}
}

func (c *batchExecContext) canAccessWorkspace(ctx context.Context, wsID string) (bool, error) {
	if allowed, ok := c.accessWSCache[wsID]; ok {
		return allowed, nil
	}
	if c.engine.authChecker == nil {
		return true, nil
	}
	allowed, err := c.engine.authChecker.CanAccessWorkspace(ctx, c.tx, wsID, c.input.PrincipalID)
	if err != nil {
		return false, err
	}
	c.accessWSCache[wsID] = allowed
	return allowed, nil
}

// canUseWorker composes WorkerScope (delegation narrowing) with
// authChecker.CanUseWorker (owner + ACTIVE status) and memoizes per batch.
func (c *batchExecContext) canUseWorker(ctx context.Context, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	if allowed, ok := c.useWorker[workerID]; ok {
		return allowed, nil
	}
	if c.input.WorkerScope != nil && !c.input.WorkerScope(workerID) {
		c.useWorker[workerID] = false
		return false, nil
	}
	if c.engine.authChecker == nil {
		c.useWorker[workerID] = true
		return true, nil
	}
	allowed, err := c.engine.authChecker.CanUseWorker(ctx, c.tx, workerID, c.input.PrincipalID)
	if err != nil {
		return false, err
	}
	c.useWorker[workerID] = allowed
	return allowed, nil
}

func (c *batchExecContext) isWorkerRetired(ctx context.Context, workerID string) (bool, error) {
	if workerID == "" || c.input.WorkerRetired == nil {
		return false, nil
	}
	if retired, ok := c.workerRetired[workerID]; ok {
		return retired, nil
	}
	retired, err := c.input.WorkerRetired(ctx, c.tx, workerID)
	if err != nil {
		return false, err
	}
	c.workerRetired[workerID] = retired
	return retired, nil
}

// collectLockTargets gathers all workspace IDs and artifact tab IDs touched by
// non-replayed commands so they can be locked in strict ascending order.
func (c *batchExecContext) collectLockTargets(ctx context.Context, envs []*leapmuxv1.LayoutCommandEnvelope, pending []bool) ([]string, []string, error) {
	wsSet := make(map[string]struct{})
	nodeIDs := make(map[string]struct{})
	windowIDs := make(map[string]struct{})
	tabIDs := make(map[string]struct{})
	structuralNodeIDs := make(map[string]struct{})
	structuralWindowIDs := make(map[string]struct{})

	addWS := func(id string) {
		if id != "" {
			wsSet[id] = struct{}{}
		}
	}
	addNode := func(id string) {
		if id != "" {
			nodeIDs[id] = struct{}{}
		}
	}
	addWindow := func(id string) {
		if id != "" {
			windowIDs[id] = struct{}{}
		}
	}
	addTab := func(ident *leapmuxv1.TabIdent) {
		if ident != nil && ident.GetTabId() != "" {
			tabIDs[ident.GetTabId()] = struct{}{}
		}
	}
	addTabID := func(id string) {
		if id != "" {
			tabIDs[id] = struct{}{}
		}
	}

	for i, env := range envs {
		if !pending[i] {
			continue
		}
		switch k := env.GetCommand().GetKind().(type) {
		case *leapmuxv1.LayoutCommand_SplitTile:
			addNode(k.SplitTile.GetTileId())
		case *leapmuxv1.LayoutCommand_MakeGrid:
			addNode(k.MakeGrid.GetTileId())
		case *leapmuxv1.LayoutCommand_CloseTile:
			addNode(k.CloseTile.GetTileId())
			if k.CloseTile.GetTileId() != "" {
				structuralNodeIDs[k.CloseTile.GetTileId()] = struct{}{}
			}
			addNode(k.CloseTile.GetMigrateTabsToTileId())
			for _, t := range k.CloseTile.GetAdditionalCloseTabs() {
				addTab(t)
			}
			for _, r := range k.CloseTile.GetReparents() {
				addTab(r.GetTab())
				addTabID(r.GetParentTabId())
			}
		case *leapmuxv1.LayoutCommand_UpdateSplitRatios:
			addNode(k.UpdateSplitRatios.GetNodeId())
		case *leapmuxv1.LayoutCommand_UpdateGridRatios:
			addNode(k.UpdateGridRatios.GetNodeId())
		case *leapmuxv1.LayoutCommand_ReplaceGridWithLeaf:
			addNode(k.ReplaceGridWithLeaf.GetGridNodeId())
			if k.ReplaceGridWithLeaf.GetGridNodeId() != "" {
				structuralNodeIDs[k.ReplaceGridWithLeaf.GetGridNodeId()] = struct{}{}
			}
			addNode(k.ReplaceGridWithLeaf.GetMigrateTabsToLeafId())
			for _, t := range k.ReplaceGridWithLeaf.GetAdditionalCloseTabs() {
				addTab(t)
			}
			for _, r := range k.ReplaceGridWithLeaf.GetReparents() {
				addTab(r.GetTab())
				addTabID(r.GetParentTabId())
			}
		case *leapmuxv1.LayoutCommand_SwapTiles:
			addNode(k.SwapTiles.GetTileAId())
			addNode(k.SwapTiles.GetTileBId())
		case *leapmuxv1.LayoutCommand_RewriteWorkspaceLayout:
			addWS(k.RewriteWorkspaceLayout.GetWorkspaceId())
		case *leapmuxv1.LayoutCommand_AddFloatingWindow:
			addWS(k.AddFloatingWindow.GetWorkspaceId())
		case *leapmuxv1.LayoutCommand_UpdateFloatingWindow:
			addWindow(k.UpdateFloatingWindow.GetWindowId())
			addWS(k.UpdateFloatingWindow.GetWorkspaceId())
		case *leapmuxv1.LayoutCommand_CloseFloatingWindow:
			addWindow(k.CloseFloatingWindow.GetWindowId())
			if k.CloseFloatingWindow.GetWindowId() != "" {
				structuralWindowIDs[k.CloseFloatingWindow.GetWindowId()] = struct{}{}
			}
			for _, t := range k.CloseFloatingWindow.GetAdditionalCloseTabs() {
				addTab(t)
			}
			for _, r := range k.CloseFloatingWindow.GetReparents() {
				addTab(r.GetTab())
				addTabID(r.GetParentTabId())
			}
		case *leapmuxv1.LayoutCommand_MoveTab:
			addTab(k.MoveTab.GetTab())
			addNode(k.MoveTab.GetTargetTileId())
		case *leapmuxv1.LayoutCommand_ReorderTabs:
			addNode(k.ReorderTabs.GetTileId())
			for _, p := range k.ReorderTabs.GetPlacements() {
				addTab(p.GetTab())
			}
		case *leapmuxv1.LayoutCommand_SetTabParent:
			addTab(k.SetTabParent.GetTab())
			addTabID(k.SetTabParent.GetParentTabId())
		case *leapmuxv1.LayoutCommand_SetTabPresentation:
			addTab(k.SetTabPresentation.GetTab())
		case *leapmuxv1.LayoutCommand_SetTabAttentionMode:
			addTab(k.SetTabAttentionMode.GetTab())
		case *leapmuxv1.LayoutCommand_SetTabPinned:
			addTab(k.SetTabPinned.GetTab())
		case *leapmuxv1.LayoutCommand_CloseTabs:
			for _, t := range k.CloseTabs.GetTabs() {
				addTab(t)
			}
			for _, r := range k.CloseTabs.GetReparents() {
				addTab(r.GetTab())
				addTabID(r.GetParentTabId())
			}
		case *leapmuxv1.LayoutCommand_AddCheckoutPin:
			addWS(k.AddCheckoutPin.GetWorkspaceId())
		case *leapmuxv1.LayoutCommand_RemoveCheckoutPin:
			addWS(k.RemoveCheckoutPin.GetWorkspaceId())
		}
	}

	layoutStore := c.tx.Layout()
	owner := c.input.Owner

	if len(nodeIDs) > 0 {
		ids := make([]string, 0, len(nodeIDs))
		for nid := range nodeIDs {
			ids = append(ids, nid)
		}
		slices.Sort(ids)
		nodes, err := layoutStore.ListNodesByIDs(ctx, owner, ids)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve node workspaces: %w", err)
		}
		for _, node := range nodes {
			addWS(node.WorkspaceID)
		}
	}
	for wid := range windowIDs {
		fw, err := layoutStore.GetFloatingWindow(ctx, owner, wid)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("resolve window workspace: %w", err)
		}
		addWS(fw.WorkspaceID)
	}

	artifactTabSet := make(map[string]struct{})
	if len(tabIDs) > 0 {
		ids := make([]string, 0, len(tabIDs))
		for tid := range tabIDs {
			ids = append(ids, tid)
		}
		slices.Sort(ids)
		tabs, err := layoutStore.ListTabsByIDs(ctx, owner, ids)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve tabs for lock collection: %w", err)
		}
		for _, t := range tabs {
			addWS(t.WorkspaceID)
			if t.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
				artifactTabSet[t.TabID] = struct{}{}
			}
		}
	}

	// For structural closes, include any artifact tabs residing in the
	// affected workspaces so their artifact_viewer_lifetimes rows are locked in
	// sorted order right after workspace locks.
	if len(structuralNodeIDs) > 0 || len(structuralWindowIDs) > 0 {
		structuralWS := make([]string, 0, len(wsSet))
		for wsID := range wsSet {
			structuralWS = append(structuralWS, wsID)
		}
		slices.Sort(structuralWS)
		if len(structuralWS) > 0 {
			tabs, err := layoutStore.ListTabsByWorkspaces(ctx, owner, structuralWS)
			if err != nil {
				return nil, nil, fmt.Errorf("list workspace tabs for artifact locks: %w", err)
			}
			for _, t := range tabs {
				if t.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
					artifactTabSet[t.TabID] = struct{}{}
				}
			}
		}
	}

	// Also include each artifact viewer's recorded workspace_id in case it
	// differs from layout_tabs (lock order requires all workspaces first).
	artifactIDs := make([]string, 0, len(artifactTabSet))
	for tid := range artifactTabSet {
		artifactIDs = append(artifactIDs, tid)
	}
	slices.Sort(artifactIDs)
	for _, tid := range artifactIDs {
		hint, err := c.tx.ArtifactViewerLifetimes().Get(ctx, owner, tid)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read artifact viewer hint: %w", err)
		}
		addWS(hint.WorkspaceID)
	}

	wsIDs := make([]string, 0, len(wsSet))
	for wsID := range wsSet {
		wsIDs = append(wsIDs, wsID)
	}
	slices.Sort(wsIDs)
	return wsIDs, artifactIDs, nil
}

func (c *batchExecContext) lockAndCacheWorkspace(ctx context.Context, wsID string) (*store.Workspace, error) {
	if ws, locked := c.lockedWorkspaces[wsID]; locked {
		return ws, nil
	}
	ws, err := c.tx.Workspaces().LockForArtifactViewer(ctx, wsID)
	if errors.Is(err, store.ErrNotFound) {
		c.lockedWorkspaces[wsID] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock workspace %s: %w", wsID, err)
	}
	c.lockedWorkspaces[wsID] = ws
	if ws != nil && ws.DeletedAt == nil && c.input.Owner.Matches(ws.OwnerUserID) {
		archived, err := c.tx.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{
			UserID:      c.input.Owner,
			WorkspaceID: wsID,
		})
		if err != nil {
			return nil, fmt.Errorf("check workspace archived %s: %w", wsID, err)
		}
		c.archivedWS[wsID] = archived
	}
	return ws, nil
}

func (c *batchExecContext) lockWorkspacesSorted(ctx context.Context, wsIDs []string) error {
	for _, wsID := range wsIDs {
		if wsID == "" {
			continue
		}
		if _, err := c.lockAndCacheWorkspace(ctx, wsID); err != nil {
			return err
		}
	}
	return nil
}

func (c *batchExecContext) lockArtifactViewersSorted(ctx context.Context, artifactTabIDs []string) error {
	for _, tid := range artifactTabIDs {
		viewer, err := c.tx.ArtifactViewerLifetimes().Lock(ctx, c.input.Owner, tid)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("lock artifact viewer %s: %w", tid, err)
		}
		c.lockedViewers[tid] = viewer
	}
	return nil
}

// checkWorkspaceWritable verifies the workspace exists, is not deleted, is
// accessible to PrincipalID, and is not archived.
func (c *batchExecContext) checkWorkspaceWritable(ctx context.Context, wsID string) (*store.Workspace, leapmuxv1.LayoutCommandRejectionReason, string, error) {
	if wsID == "" {
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, "workspace ID is required", nil
	}
	ws, err := c.lockAndCacheWorkspace(ctx, wsID)
	if err != nil {
		return nil, 0, "", err
	}
	if ws == nil || ws.DeletedAt != nil {
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, "workspace does not exist", nil
	}
	if !c.input.Owner.Matches(ws.OwnerUserID) {
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "workspace access denied", nil
	}
	allowed, err := c.canAccessWorkspace(ctx, wsID)
	if err != nil {
		return nil, 0, "", err
	}
	if !allowed {
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "workspace access denied", nil
	}
	if c.archivedWS[wsID] {
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, "workspace is archived", nil
	}
	return ws, 0, "", nil
}

func (c *batchExecContext) executeOne(ctx context.Context, env *leapmuxv1.LayoutCommandEnvelope) (cmdOutcome, error) {
	switch k := env.GetCommand().GetKind().(type) {
	case *leapmuxv1.LayoutCommand_SplitTile:
		return c.execSplitTile(ctx, k.SplitTile)
	case *leapmuxv1.LayoutCommand_MakeGrid:
		return c.execMakeGrid(ctx, k.MakeGrid)
	case *leapmuxv1.LayoutCommand_CloseTile:
		return c.execCloseTile(ctx, k.CloseTile)
	case *leapmuxv1.LayoutCommand_UpdateSplitRatios:
		return c.execUpdateSplitRatios(ctx, k.UpdateSplitRatios)
	case *leapmuxv1.LayoutCommand_UpdateGridRatios:
		return c.execUpdateGridRatios(ctx, k.UpdateGridRatios)
	case *leapmuxv1.LayoutCommand_ReplaceGridWithLeaf:
		return c.execReplaceGridWithLeaf(ctx, k.ReplaceGridWithLeaf)
	case *leapmuxv1.LayoutCommand_RewriteWorkspaceLayout:
		return c.execRewriteWorkspaceLayout(ctx, k.RewriteWorkspaceLayout)
	case *leapmuxv1.LayoutCommand_AddFloatingWindow:
		return c.execAddFloatingWindow(ctx, k.AddFloatingWindow)
	case *leapmuxv1.LayoutCommand_UpdateFloatingWindow:
		return c.execUpdateFloatingWindow(ctx, k.UpdateFloatingWindow)
	case *leapmuxv1.LayoutCommand_CloseFloatingWindow:
		return c.execCloseFloatingWindow(ctx, k.CloseFloatingWindow)
	case *leapmuxv1.LayoutCommand_MoveTab:
		return c.execMoveTab(ctx, k.MoveTab)
	case *leapmuxv1.LayoutCommand_ReorderTabs:
		return c.execReorderTabs(ctx, k.ReorderTabs)
	case *leapmuxv1.LayoutCommand_SetTabParent:
		return c.execSetTabParent(ctx, k.SetTabParent)
	case *leapmuxv1.LayoutCommand_SetTabPresentation:
		return c.execSetTabPresentation(ctx, k.SetTabPresentation)
	case *leapmuxv1.LayoutCommand_SetTabAttentionMode:
		return c.execSetTabAttentionMode(ctx, k.SetTabAttentionMode)
	case *leapmuxv1.LayoutCommand_SetTabPinned:
		return c.execSetTabPinned(ctx, k.SetTabPinned)
	case *leapmuxv1.LayoutCommand_CloseTabs:
		return c.execCloseTabs(ctx, k.CloseTabs)
	case *leapmuxv1.LayoutCommand_AddCheckoutPin:
		return c.execAddCheckoutPin(ctx, k.AddCheckoutPin)
	case *leapmuxv1.LayoutCommand_RemoveCheckoutPin:
		return c.execRemoveCheckoutPin(ctx, k.RemoveCheckoutPin)
	case *leapmuxv1.LayoutCommand_SwapTiles:
		return c.execSwapTiles(ctx, k.SwapTiles)
	default:
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "unsupported layout command"), nil
	}
}

func (c *batchExecContext) execSplitTile(ctx context.Context, cmd *leapmuxv1.SplitTileCommand) (cmdOutcome, error) {
	tileID, childA, childB := cmd.GetTileId(), cmd.GetChildAId(), cmd.GetChildBId()
	if tileID == "" || childA == "" || childB == "" || childA == childB || childA == tileID || childB == tileID {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "split requires distinct non-empty tile and child IDs"), nil
	}
	dir := cmd.GetDirection()
	if dir != leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL && dir != leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid split direction"), nil
	}
	ratios := cmd.GetRatios()
	if len(ratios) == 0 {
		ratios = EqualRatios(2)
	} else if !ValidRatios(ratios, 2) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "split ratios must contain 2 finite non-negative values summing to 1"), nil
	}

	ls := c.tx.Layout()
	owner := c.input.Owner
	tile, err := ls.GetNode(ctx, owner, tileID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tile.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "only leaf tiles can be split"), nil
	}
	for _, cid := range []string{childA, childB} {
		if _, err := ls.GetNode(ctx, owner, cid); err == nil {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "child node ID already exists"), nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return cmdOutcome{}, err
		}
	}

	// Insert children before repointing tabs so FK (user_id, tile_id) holds.
	for _, child := range []struct {
		id  string
		pos string
	}{{childA, "a"}, {childB, "b"}} {
		if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      child.id,
			WorkspaceID: tile.WorkspaceID,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
			ParentID:    tileID,
			Position:    child.pos,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}
	if err := ls.RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
		UserID:        owner,
		FromTileIDs:   []string{tileID},
		ToWorkspaceID: tile.WorkspaceID,
		ToTileID:      childA,
		UpdatedRev:    c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      tileID,
		WorkspaceID: tile.WorkspaceID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_SPLIT,
		ParentID:    tile.ParentID,
		Position:    tile.Position,
		Direction:   &dir,
		RatiosJSON:  EncodeRatiosJSON(ratios),
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execMakeGrid(ctx context.Context, cmd *leapmuxv1.MakeGridCommand) (cmdOutcome, error) {
	tileID, rows, cols := cmd.GetTileId(), cmd.GetRows(), cmd.GetCols()
	if tileID == "" || rows == 0 || cols == 0 || rows > MaxGridDimension || cols > MaxGridDimension {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid dimensions"), nil
	}
	rowRatios := cmd.GetRowRatios()
	if len(rowRatios) == 0 {
		rowRatios = EqualRatios(int(rows))
	} else if !ValidRatios(rowRatios, int(rows)) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid row ratios"), nil
	}
	colRatios := cmd.GetColRatios()
	if len(colRatios) == 0 {
		colRatios = EqualRatios(int(cols))
	} else if !ValidRatios(colRatios, int(cols)) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid column ratios"), nil
	}

	expectedCells := int(rows * cols)
	cells := cmd.GetCells()
	if len(cells) != expectedCells {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "grid cells must match rows * cols"), nil
	}
	seenIDs := make(map[string]struct{}, expectedCells)
	seenCoords := make([]bool, expectedCells)
	var firstCellID string
	for _, cell := range cells {
		cid := cell.GetNodeId()
		if cid == "" || cid == tileID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid cell node ID"), nil
		}
		if _, dup := seenIDs[cid]; dup {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "duplicate grid cell node ID"), nil
		}
		seenIDs[cid] = struct{}{}
		idx, ok := ParseGridCellPosition(cell.GetPosition(), rows, cols)
		if !ok || seenCoords[idx] {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid or duplicate grid cell position"), nil
		}
		seenCoords[idx] = true
		if idx == 0 {
			firstCellID = cid
		}
	}

	ls := c.tx.Layout()
	owner := c.input.Owner
	tile, err := ls.GetNode(ctx, owner, tileID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tile.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "only leaf tiles can become grids"), nil
	}
	cellIDs := make([]string, len(cells))
	for i, cell := range cells {
		cellIDs[i] = cell.GetNodeId()
	}
	existingCells, err := ls.ListNodesByIDs(ctx, owner, cellIDs)
	if err != nil {
		return cmdOutcome{}, err
	}
	if len(existingCells) > 0 {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "grid cell node ID already exists"), nil
	}

	for _, cell := range cells {
		if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      cell.GetNodeId(),
			WorkspaceID: tile.WorkspaceID,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
			ParentID:    tileID,
			Position:    cell.GetPosition(),
		}); err != nil {
			return cmdOutcome{}, err
		}
	}
	if err := ls.RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
		UserID:        owner,
		FromTileIDs:   []string{tileID},
		ToWorkspaceID: tile.WorkspaceID,
		ToTileID:      firstCellID,
		UpdatedRev:    c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	gr, gc := int32(rows), int32(cols)
	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:        owner,
		NodeID:        tileID,
		WorkspaceID:   tile.WorkspaceID,
		Kind:          leapmuxv1.NodeKind_NODE_KIND_GRID,
		ParentID:      tile.ParentID,
		Position:      tile.Position,
		GridRows:      &gr,
		GridCols:      &gc,
		RowRatiosJSON: EncodeRatiosJSON(rowRatios),
		ColRatiosJSON: EncodeRatiosJSON(colRatios),
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execUpdateSplitRatios(ctx context.Context, cmd *leapmuxv1.UpdateSplitRatiosCommand) (cmdOutcome, error) {
	nodeID := cmd.GetNodeId()
	if nodeID == "" || !ValidRatios(cmd.GetRatios(), 0) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid split ratios"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	node, err := ls.GetNode(ctx, owner, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "split node not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, node.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if node.Kind != leapmuxv1.NodeKind_NODE_KIND_SPLIT {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "target node is not a split"), nil
	}
	wsNodes, err := ls.ListNodesByWorkspace(ctx, owner, node.WorkspaceID)
	if err != nil {
		return cmdOutcome{}, err
	}
	childCount := 0
	for _, n := range wsNodes {
		if n.ParentID == node.NodeID {
			childCount++
		}
	}
	if childCount == 0 || !ValidRatios(cmd.GetRatios(), childCount) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "split ratios length must match split child count"), nil
	}
	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      node.NodeID,
		WorkspaceID: node.WorkspaceID,
		Kind:        node.Kind,
		ParentID:    node.ParentID,
		Position:    node.Position,
		Direction:   node.Direction,
		RatiosJSON:  EncodeRatiosJSON(cmd.GetRatios()),
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execUpdateGridRatios(ctx context.Context, cmd *leapmuxv1.UpdateGridRatiosCommand) (cmdOutcome, error) {
	nodeID := cmd.GetNodeId()
	if nodeID == "" || (len(cmd.GetRowRatios()) == 0 && len(cmd.GetColRatios()) == 0) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "grid ratios update requires row_ratios or col_ratios"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	node, err := ls.GetNode(ctx, owner, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "grid node not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, node.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if node.Kind != leapmuxv1.NodeKind_NODE_KIND_GRID || node.GridRows == nil || node.GridCols == nil {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "target node is not a grid"), nil
	}
	rowJSON := node.RowRatiosJSON
	if len(cmd.GetRowRatios()) > 0 {
		if !ValidRatios(cmd.GetRowRatios(), int(*node.GridRows)) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid row ratios"), nil
		}
		rowJSON = EncodeRatiosJSON(cmd.GetRowRatios())
	}
	colJSON := node.ColRatiosJSON
	if len(cmd.GetColRatios()) > 0 {
		if !ValidRatios(cmd.GetColRatios(), int(*node.GridCols)) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid column ratios"), nil
		}
		colJSON = EncodeRatiosJSON(cmd.GetColRatios())
	}
	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:        owner,
		NodeID:        node.NodeID,
		WorkspaceID:   node.WorkspaceID,
		Kind:          node.Kind,
		ParentID:      node.ParentID,
		Position:      node.Position,
		GridRows:      node.GridRows,
		GridCols:      node.GridCols,
		RowRatiosJSON: rowJSON,
		ColRatiosJSON: colJSON,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execSwapTiles(ctx context.Context, cmd *leapmuxv1.SwapTilesCommand) (cmdOutcome, error) {
	aID, bID := cmd.GetTileAId(), cmd.GetTileBId()
	if aID == "" || bID == "" || aID == bID {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "swap requires two distinct tile IDs"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	nodeA, err := ls.GetNode(ctx, owner, aID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile_a not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	nodeB, err := ls.GetNode(ctx, owner, bID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile_b not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if nodeA.WorkspaceID != nodeB.WorkspaceID {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "swapped tiles must belong to the same workspace"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, nodeA.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if nodeA.ParentID == "" || nodeB.ParentID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, "cannot swap an enclosing root node"), nil
	}
	wsNodes, err := ls.ListNodesByWorkspace(ctx, owner, nodeA.WorkspaceID)
	if err != nil {
		return cmdOutcome{}, err
	}
	byID := NodesByID(wsNodes)
	if isAncestor(byID, aID, bID) || isAncestor(byID, bID, aID) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "cannot swap a tile with its ancestor or descendant"), nil
	}

	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:        owner,
		NodeID:        nodeA.NodeID,
		WorkspaceID:   nodeA.WorkspaceID,
		Kind:          nodeA.Kind,
		ParentID:      nodeB.ParentID,
		Position:      nodeB.Position,
		Direction:     nodeA.Direction,
		RatiosJSON:    nodeA.RatiosJSON,
		GridRows:      nodeA.GridRows,
		GridCols:      nodeA.GridCols,
		RowRatiosJSON: nodeA.RowRatiosJSON,
		ColRatiosJSON: nodeA.ColRatiosJSON,
	}); err != nil {
		return cmdOutcome{}, err
	}
	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:        owner,
		NodeID:        nodeB.NodeID,
		WorkspaceID:   nodeB.WorkspaceID,
		Kind:          nodeB.Kind,
		ParentID:      nodeA.ParentID,
		Position:      nodeA.Position,
		Direction:     nodeB.Direction,
		RatiosJSON:    nodeB.RatiosJSON,
		GridRows:      nodeB.GridRows,
		GridCols:      nodeB.GridCols,
		RowRatiosJSON: nodeB.RowRatiosJSON,
		ColRatiosJSON: nodeB.ColRatiosJSON,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execAddFloatingWindow(ctx context.Context, cmd *leapmuxv1.AddFloatingWindowCommand) (cmdOutcome, error) {
	winID, wsID, rootID := cmd.GetWindowId(), cmd.GetWorkspaceId(), cmd.GetRootNodeId()
	if winID == "" || wsID == "" || rootID == "" || !ValidFloatingGeometry(cmd.GetX(), cmd.GetY(), cmd.GetWidth(), cmd.GetHeight(), cmd.GetOpacity()) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid floating window parameters"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, wsID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	if _, err := ls.GetFloatingWindow(ctx, owner, winID); err == nil {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "floating window ID already exists"), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return cmdOutcome{}, err
	}
	if _, err := ls.GetNode(ctx, owner, rootID); err == nil {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "floating window root node ID already exists"), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return cmdOutcome{}, err
	}

	if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      rootID,
		WorkspaceID: wsID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}); err != nil {
		return cmdOutcome{}, err
	}
	if err := ls.UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
		UserID:      owner,
		WindowID:    winID,
		WorkspaceID: wsID,
		RootNodeID:  rootID,
		X:           cmd.GetX(),
		Y:           cmd.GetY(),
		Width:       cmd.GetWidth(),
		Height:      cmd.GetHeight(),
		Opacity:     cmd.GetOpacity(),
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execUpdateFloatingWindow(ctx context.Context, cmd *leapmuxv1.UpdateFloatingWindowCommand) (cmdOutcome, error) {
	winID := cmd.GetWindowId()
	if winID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "window_id is required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	fw, err := ls.GetFloatingWindow(ctx, owner, winID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "floating window not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, fw.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}

	x, y, w, h, opacity := fw.X, fw.Y, fw.Width, fw.Height, fw.Opacity
	if cmd.X != nil {
		x = *cmd.X
	}
	if cmd.Y != nil {
		y = *cmd.Y
	}
	if cmd.Width != nil {
		w = *cmd.Width
	}
	if cmd.Height != nil {
		h = *cmd.Height
	}
	if cmd.Opacity != nil {
		opacity = *cmd.Opacity
	}
	if !ValidFloatingGeometry(x, y, w, h, opacity) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid floating window geometry"), nil
	}

	targetWS := fw.WorkspaceID
	movingWS := cmd.WorkspaceId != nil && *cmd.WorkspaceId != fw.WorkspaceID
	if movingWS {
		targetWS = *cmd.WorkspaceId
		if _, reason, msg, err := c.checkWorkspaceWritable(ctx, targetWS); err != nil || reason != 0 {
			return rejectOutcome(reason, msg), err
		}
		nodes, err := ls.ListNodesByWorkspace(ctx, owner, fw.WorkspaceID)
		if err != nil {
			return cmdOutcome{}, err
		}
		tabs, err := ls.ListTabsByWorkspace(ctx, owner, fw.WorkspaceID)
		if err != nil {
			return cmdOutcome{}, err
		}
		if subtreeHasOtherLive(BuildChildrenIndex(nodes), tabs, fw.RootNodeID) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FLOATING_MOVE_WITH_DESCENDANTS, "cannot move floating window across workspaces while it contains child tiles or tabs"), nil
		}
		if err := ls.UpdateNodesWorkspace(ctx, owner, []string{fw.RootNodeID}, targetWS); err != nil {
			return cmdOutcome{}, err
		}
	}

	if err := ls.UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
		UserID:      owner,
		WindowID:    fw.WindowID,
		WorkspaceID: targetWS,
		RootNodeID:  fw.RootNodeID,
		X:           x,
		Y:           y,
		Width:       w,
		Height:      h,
		Opacity:     opacity,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execMoveTab(ctx context.Context, cmd *leapmuxv1.MoveTabCommand) (cmdOutcome, error) {
	tabIdent := cmd.GetTab()
	targetTileID := cmd.GetTargetTileId()
	if tabIdent == nil || tabIdent.GetTabId() == "" || targetTileID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tab and target_tile_id are required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	tabRow, err := ls.GetTab(ctx, owner, tabIdent.GetTabId())
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if tabIdent.GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && tabRow.TabType != tabIdent.GetTabType() {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab type mismatch"), nil
	}
	targetNode, err := ls.GetNode(ctx, owner, targetTileID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "target tile not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if targetNode.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "target tile is not a leaf"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tabRow.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	crossWorkspace := tabRow.WorkspaceID != targetNode.WorkspaceID
	if crossWorkspace {
		if _, reason, msg, err := c.checkWorkspaceWritable(ctx, targetNode.WorkspaceID); err != nil || reason != 0 {
			return rejectOutcome(reason, msg), err
		}
	}

	var separatedChildren []store.LayoutTab
	clearOwnParent := false
	if crossWorkspace && IsOrdinaryTab(*tabRow) {
		if tabRow.ParentTabID != "" {
			if !cmd.GetClearSeparatedParents() {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "cross-workspace move separates tab from its parent"), nil
			}
			allowed, err := c.canUseWorker(ctx, tabRow.WorkerID)
			if err != nil {
				return cmdOutcome{}, err
			}
			if !allowed {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to detach tab from parent"), nil
			}
			clearOwnParent = true
		}
		children, err := ls.ListTabsByParentIDs(ctx, owner, []string{tabRow.TabID})
		if err != nil {
			return cmdOutcome{}, err
		}
		if len(children) > 0 {
			if !cmd.GetClearSeparatedParents() {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "cross-workspace move separates tab from its children"), nil
			}
			for _, child := range children {
				allowed, err := c.canUseWorker(ctx, child.WorkerID)
				if err != nil {
					return cmdOutcome{}, err
				}
				if !allowed {
					return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to detach child tab"), nil
				}
			}
			separatedChildren = children
		}
	}

	if crossWorkspace && tabRow.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
		if err := c.moveArtifactViewerInTx(ctx, tabRow.TabID, targetNode.WorkspaceID); err != nil {
			if errors.Is(err, ErrArtifactViewerDenied) {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, err.Error()), nil
			}
			return cmdOutcome{}, err
		}
	}

	pos := cmd.GetPosition()
	if pos == "" {
		existing, err := ls.ListTabsByTile(ctx, owner, targetTileID)
		if err != nil {
			return cmdOutcome{}, err
		}
		pos = nextTileTabPosition(existing, tabRow.Pinned)
	}

	if err := ls.RepointTabsTile(ctx, store.RepointTabTileParams{
		UserID:      owner,
		TabID:       tabRow.TabID,
		WorkspaceID: targetNode.WorkspaceID,
		TileID:      targetTileID,
		Position:    pos,
		UpdatedRev:  c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	if clearOwnParent {
		if err := ls.UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID:      owner,
			TabID:       tabRow.TabID,
			ParentTabID: "",
			UpdatedRev:  c.newRev,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}
	if len(separatedChildren) > 0 {
		if _, err := ls.DetachTabsByParentIDs(ctx, store.DetachTabsByParentIDsParams{
			UserID:       owner,
			ParentTabIDs: []string{tabRow.TabID},
			UpdatedRev:   c.newRev,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}

	var outcome cmdOutcome
	if crossWorkspace {
		after := *tabRow
		after.WorkspaceID = targetNode.WorkspaceID
		after.TileID = targetTileID
		after.Position = pos
		outcome.facts = []*leapmuxv1.LayoutEventFact{TabMovedFact(*tabRow, after)}
	}
	return outcome, nil
}

func (c *batchExecContext) execReorderTabs(ctx context.Context, cmd *leapmuxv1.ReorderTabsCommand) (cmdOutcome, error) {
	tileID := cmd.GetTileId()
	placements := cmd.GetPlacements()
	if tileID == "" || len(placements) == 0 {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tile_id and placements are required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	tile, err := ls.GetNode(ctx, owner, tileID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tile.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "target tile is not a leaf"), nil
	}
	tileTabs, err := ls.ListTabsByTile(ctx, owner, tileID)
	if err != nil {
		return cmdOutcome{}, err
	}
	byID := make(map[string]store.LayoutTab, len(tileTabs))
	for _, t := range tileTabs {
		byID[t.TabID] = t
	}
	seen := make(map[string]struct{}, len(placements))
	for _, p := range placements {
		tid := p.GetTab().GetTabId()
		if tid == "" || p.GetPosition() == "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "placement requires tab_id and position"), nil
		}
		if p.GetTileId() != "" && p.GetTileId() != tileID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "placement tile_id does not match reorder tile_id"), nil
		}
		if _, dup := seen[tid]; dup {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "duplicate tab_id in reorder placements"), nil
		}
		seen[tid] = struct{}{}
		existing, ok := byID[tid]
		if !ok {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab is not on target tile"), nil
		}
		if p.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && existing.TabType != p.GetTab().GetTabType() {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab type mismatch"), nil
		}
	}
	for _, p := range placements {
		if err := ls.RepointTabsTile(ctx, store.RepointTabTileParams{
			UserID:      owner,
			TabID:       p.GetTab().GetTabId(),
			WorkspaceID: tile.WorkspaceID,
			TileID:      tileID,
			Position:    p.GetPosition(),
			UpdatedRev:  c.newRev,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}
	return cmdOutcome{}, nil
}

// loadWritableTab validates tabIdent, loads the tab row, checks any explicit
// tab type, and confirms its workspace is writable.
func (c *batchExecContext) loadWritableTab(ctx context.Context, tabIdent *leapmuxv1.TabIdent) (*store.LayoutTab, cmdOutcome, bool, error) {
	if tabIdent == nil || tabIdent.GetTabId() == "" {
		return nil, rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tab is required"), false, nil
	}
	tabRow, err := c.tx.Layout().GetTab(ctx, c.input.Owner, tabIdent.GetTabId())
	if errors.Is(err, store.ErrNotFound) {
		return nil, rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab not found"), false, nil
	}
	if err != nil {
		return nil, cmdOutcome{}, false, err
	}
	if tabIdent.GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && tabRow.TabType != tabIdent.GetTabType() {
		return nil, rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab type mismatch"), false, nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tabRow.WorkspaceID); err != nil || reason != 0 {
		return nil, rejectOutcome(reason, msg), false, err
	}
	return tabRow, cmdOutcome{}, true, nil
}

func (c *batchExecContext) execSetTabParent(ctx context.Context, cmd *leapmuxv1.SetTabParentCommand) (cmdOutcome, error) {
	child, outcome, ok, err := c.loadWritableTab(ctx, cmd.GetTab())
	if !ok {
		return outcome, err
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	if !IsOrdinaryTab(*child) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "native subagent tabs cannot change parent"), nil
	}
	// Standalone SetTabParent ALWAYS requires canUseWorker (never WorkerRetired fallback).
	childAllowed, err := c.canUseWorker(ctx, child.WorkerID)
	if err != nil {
		return cmdOutcome{}, err
	}
	if !childAllowed {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to modify child tab parent"), nil
	}

	parentID := cmd.GetParentTabId()
	if parentID != "" {
		if parentID == child.TabID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "tab cannot be its own parent"), nil
		}
		parent, err := ls.GetTab(ctx, owner, parentID)
		if errors.Is(err, store.ErrNotFound) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "parent tab not found"), nil
		}
		if err != nil {
			return cmdOutcome{}, err
		}
		if !CanParentTab(*parent) || parent.WorkspaceID != child.WorkspaceID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "invalid parent tab"), nil
		}
		parentAllowed, err := c.canUseWorker(ctx, parent.WorkerID)
		if err != nil {
			return cmdOutcome{}, err
		}
		if !parentAllowed {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to use parent tab worker"), nil
		}
		wsTabs, err := ls.ListTabsByWorkspace(ctx, owner, child.WorkspaceID)
		if err != nil {
			return cmdOutcome{}, err
		}
		tabsByID := make(map[string]store.LayoutTab, len(wsTabs))
		for _, t := range wsTabs {
			tabsByID[t.TabID] = t
		}
		seen := map[string]bool{child.TabID: true}
		for cur := parentID; cur != ""; {
			if seen[cur] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "tab parent cycle detected"), nil
			}
			seen[cur] = true
			t, ok := tabsByID[cur]
			if !ok {
				break
			}
			cur = t.ParentTabID
		}
	}

	if err := ls.UpdateTabParent(ctx, store.UpdateTabParentParams{
		UserID:      owner,
		TabID:       child.TabID,
		ParentTabID: parentID,
		UpdatedRev:  c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execSetTabPresentation(ctx context.Context, cmd *leapmuxv1.SetTabPresentationCommand) (cmdOutcome, error) {
	tabRow, outcome, ok, err := c.loadWritableTab(ctx, cmd.GetTab())
	if !ok {
		return outcome, err
	}

	pres, err := normalizeTabPresentation(
		tabPresentationFields{
			displayMode:      tabRow.DisplayMode,
			fileViewMode:     tabRow.FileViewMode,
			fileDiffBase:     tabRow.FileDiffBase,
			artifactViewMode: tabRow.ArtifactViewMode,
		},
		cmd.DisplayMode,
		cmd.FileViewMode,
		cmd.FileDiffBase,
		cmd.ArtifactViewMode,
	)
	if err != nil {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, err.Error()), nil
	}

	if err := c.tx.Layout().UpdateTabPresentation(ctx, store.UpdateTabPresentationParams{
		UserID:           c.input.Owner,
		TabID:            tabRow.TabID,
		DisplayMode:      pres.displayMode,
		FileViewMode:     pres.fileViewMode,
		FileDiffBase:     pres.fileDiffBase,
		ArtifactViewMode: pres.artifactViewMode,
		UpdatedRev:       c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execSetTabAttentionMode(ctx context.Context, cmd *leapmuxv1.SetTabAttentionModeCommand) (cmdOutcome, error) {
	tabRow, outcome, ok, err := c.loadWritableTab(ctx, cmd.GetTab())
	if !ok {
		return outcome, err
	}
	allowed, err := c.canUseWorker(ctx, tabRow.WorkerID)
	if err != nil {
		return cmdOutcome{}, err
	}
	if !allowed {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "not authorized to modify tab attention mode"), nil
	}

	mode := cmd.GetAttentionMode()
	switch mode {
	case leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED:
	case leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED:
		if !IsOrdinaryTab(*tabRow) || tabRow.ParentTabID == "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "delegated attention mode requires an ordinary child tab"), nil
		}
	default:
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid attention_mode"), nil
	}

	if err := c.tx.Layout().UpdateTabAttentionMode(ctx, store.UpdateTabAttentionModeParams{
		UserID:        c.input.Owner,
		TabID:         tabRow.TabID,
		AttentionMode: mode,
		UpdatedRev:    c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execSetTabPinned(ctx context.Context, cmd *leapmuxv1.SetTabPinnedCommand) (cmdOutcome, error) {
	tabIdent := cmd.GetTab()
	if tabIdent == nil || tabIdent.GetTabId() == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tab is required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	tabRow, err := ls.GetTab(ctx, owner, tabIdent.GetTabId())
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if tabIdent.GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && tabRow.TabType != tabIdent.GetTabType() {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab type mismatch"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tabRow.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}

	pinned := cmd.GetPinned()
	pos := tabRow.Position
	if tabRow.Pinned != pinned {
		tileTabs, err := ls.ListTabsByTile(ctx, owner, tabRow.TileID)
		if err != nil {
			return cmdOutcome{}, err
		}
		if pinned {
			maxPinnedPos := ""
			for _, t := range tileTabs {
				if t.TabID == tabRow.TabID || !t.Pinned {
					continue
				}
				if t.Position > maxPinnedPos {
					maxPinnedPos = t.Position
				}
			}
			if maxPinnedPos == "" {
				pos = lexorank.First()
			} else {
				pos = lexorank.After(maxPinnedPos)
			}
		} else {
			minUnpinnedPos := ""
			hasUnpinned := false
			for _, t := range tileTabs {
				if t.TabID == tabRow.TabID || t.Pinned {
					continue
				}
				if !hasUnpinned || t.Position < minUnpinnedPos {
					minUnpinnedPos = t.Position
					hasUnpinned = true
				}
			}
			if !hasUnpinned {
				pos = lexorank.First()
			} else {
				cand := lexorank.Mid("", minUnpinnedPos)
				if cand != "" && cand < minUnpinnedPos {
					pos = cand
				} else {
					pos = minUnpinnedPos
				}
			}
		}
	}

	if err := ls.UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
		UserID:     owner,
		TabID:      tabRow.TabID,
		Pinned:     pinned,
		Position:   pos,
		UpdatedRev: c.newRev,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

// tabCloseSpec unifies validation and execution across CloseTabs, CloseTile,
// CloseFloatingWindow, and ReplaceGridWithLeaf.
type tabCloseSpec struct {
	isStructural            bool
	physicalTabs            []store.LayoutTab
	expectedPhysical        []*leapmuxv1.TabIdent
	enforceExpectedPhysical bool
	requestedTabs           []*leapmuxv1.TabIdent
	guards                  []*leapmuxv1.TabCloseGuard
	reparents               []*leapmuxv1.SetTabParentCommand
}

type validatedTabClose struct {
	closedTabs           []store.LayoutTab
	closedByID           map[string]store.LayoutTab
	reparents            []*leapmuxv1.SetTabParentCommand
	artifactClose        []store.LayoutTab
	lostWorkerClosedTabs []store.LayoutTab
}

func (c *batchExecContext) validateTabClose(ctx context.Context, spec tabCloseSpec) (*validatedTabClose, leapmuxv1.LayoutCommandRejectionReason, string, error) {
	ls := c.tx.Layout()
	owner := c.input.Owner

	if spec.isStructural && spec.enforceExpectedPhysical {
		if len(spec.expectedPhysical) != len(spec.physicalTabs) {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "physical tabs on closed structure changed", nil
		}
		physByID := make(map[string]leapmuxv1.TabType, len(spec.physicalTabs))
		for _, t := range spec.physicalTabs {
			physByID[t.TabID] = t.TabType
		}
		for _, exp := range spec.expectedPhysical {
			tid := exp.GetTabId()
			tt, ok := physByID[tid]
			if !ok || (exp.GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && tt != exp.GetTabType()) {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "expected physical tab set mismatch", nil
			}
			delete(physByID, tid)
		}
	}

	closedByID := make(map[string]store.LayoutTab, len(spec.physicalTabs)+len(spec.requestedTabs))
	physicalOrdinary := make(map[string]bool, len(spec.physicalTabs))
	for _, t := range spec.physicalTabs {
		closedByID[t.TabID] = t
		if IsOrdinaryTab(t) {
			physicalOrdinary[t.TabID] = true
		}
	}
	for _, ident := range spec.requestedTabs {
		if ident == nil || ident.GetTabId() == "" {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tab ID is required", nil
		}
		tid := ident.GetTabId()
		if _, dup := closedByID[tid]; dup {
			if spec.isStructural || len(spec.guards) > 0 {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "duplicate tab in close set", nil
			}
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "duplicate tab in close set", nil
		}
		row, err := ls.GetTab(ctx, owner, tid)
		if errors.Is(err, store.ErrNotFound) {
			if spec.isStructural || len(spec.guards) > 0 {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "tab no longer exists", nil
			}
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab not found", nil
		}
		if err != nil {
			return nil, 0, "", err
		}
		if ident.GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && row.TabType != ident.GetTabType() {
			if spec.isStructural || len(spec.guards) > 0 {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "tab type mismatch", nil
			}
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tab type mismatch", nil
		}
		closedByID[tid] = *row
	}

	// Structural closes (CloseTile, CloseFloatingWindow, ReplaceGridWithLeaf)
	// may only close additional tabs that are transitive ordinary descendants
	// of the destroyed physical subtree.
	if spec.isStructural && len(spec.requestedTabs) > 0 {
		for _, ident := range spec.requestedTabs {
			tid := ident.GetTabId()
			tab := closedByID[tid]
			if !IsOrdinaryTab(tab) {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "additional close tab must be an ordinary descendant of closed physical tabs", nil
			}
			seen := map[string]bool{tid: true}
			reachedPhysical := false
			for cur := tab.ParentTabID; cur != ""; {
				if physicalOrdinary[cur] {
					reachedPhysical = true
					break
				}
				if seen[cur] {
					break
				}
				seen[cur] = true
				parent, ok := closedByID[cur]
				if !ok || !IsOrdinaryTab(parent) {
					break
				}
				cur = parent.ParentTabID
			}
			if !reachedPhysical {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "additional close tab must descend from a closed physical tab", nil
			}
		}
	}

	if len(closedByID) == 0 && len(spec.guards) == 0 && len(spec.reparents) == 0 {
		return &validatedTabClose{closedByID: closedByID}, 0, "", nil
	}

	// Sort closed tabs deterministically for validation, locking, and events.
	closedIDs := make([]string, 0, len(closedByID))
	for tid := range closedByID {
		closedIDs = append(closedIDs, tid)
	}
	slices.Sort(closedIDs)
	closedTabs := make([]store.LayoutTab, len(closedIDs))
	for i, tid := range closedIDs {
		closedTabs[i] = closedByID[tid]
	}

	// Verify workspace access + not archived for every closed tab.
	checkedWS := make(map[string]bool)
	for _, t := range closedTabs {
		if !checkedWS[t.WorkspaceID] {
			if _, reason, msg, err := c.checkWorkspaceWritable(ctx, t.WorkspaceID); err != nil || reason != 0 {
				return nil, reason, msg, err
			}
			checkedWS[t.WorkspaceID] = true
		}
	}

	// Validate guards against pre-state closed tabs.
	guarded := make(map[string]struct{}, len(spec.guards))
	for _, g := range spec.guards {
		tid := g.GetTab().GetTabId()
		if tid == "" {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "empty guard tab ID", nil
		}
		if _, dup := guarded[tid]; dup {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "duplicate tab close guard", nil
		}
		tab, ok := closedByID[tid]
		if !ok || !IsOrdinaryTab(tab) ||
			tab.TabType != g.GetTab().GetTabType() ||
			tab.ParentTabID != g.GetExpectedParentTabId() ||
			tab.WorkspaceID != g.GetExpectedWorkspaceId() ||
			tab.WorkerID != g.GetExpectedWorkerId() ||
			tab.ParentRev != g.GetExpectedParentRev() {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "tab close guard mismatch", nil
		}
		guarded[tid] = struct{}{}
	}

	// Load direct ordinary children of all closed tabs.
	var directChildren []store.LayoutTab
	if len(closedIDs) > 0 {
		var err error
		directChildren, err = ls.ListTabsByParentIDs(ctx, owner, closedIDs)
		if err != nil {
			return nil, 0, "", err
		}
	}
	childrenByParent := make(map[string][]store.LayoutTab)
	for _, ch := range directChildren {
		if IsOrdinaryTab(ch) && ch.ParentTabID != "" {
			childrenByParent[ch.ParentTabID] = append(childrenByParent[ch.ParentTabID], ch)
		}
	}

	// Authorize every closed tab (scope, artifact viewer, worker reach / lost-worker recovery).
	lostWorkerCloses := 0
	var artifactClose []store.LayoutTab
	for _, t := range closedTabs {
		if c.input.TabCloseScopeAllowed != nil && !c.input.TabCloseScopeAllowed(t.TabType) {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "caller lacks tab close scope", nil
		}
		if t.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			if !c.input.CanCloseArtifactViewers {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "artifact viewer close is not authorized", nil
			}
			// Validate existence and worker ownership before applyValidatedTabClose
			// writes any SQL reparents or revokes earlier sibling artifact viewers.
			viewer, err := c.getArtifactViewerInTx(ctx, t.TabID)
			if errors.Is(err, store.ErrNotFound) {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, ErrArtifactViewerDenied.Error(), nil
			}
			if err != nil {
				return nil, 0, "", err
			}
			if viewer.WorkerID != t.WorkerID {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, ErrArtifactViewerDenied.Error(), nil
			}
			artifactClose = append(artifactClose, t)
		}
		allowed, err := c.canUseWorker(ctx, t.WorkerID)
		if err != nil {
			return nil, 0, "", err
		}
		if !allowed {
			// Structural closes NEVER admit the WorkerRetired fallback.
			if spec.isStructural || c.input.WorkerRetired == nil {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "not authorized to close tab on worker", nil
			}
			retired, err := c.isWorkerRetired(ctx, t.WorkerID)
			if err != nil {
				return nil, 0, "", err
			}
			if !retired {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "not authorized to close tab on worker", nil
			}
			lostWorkerCloses++
		}
	}

	// Reject closing any pinned tab or any ordinary agent tab whose closure would
	// retire a live pinned native subagent view (even on another tile).
	blockedPinnedIDs := make(map[string]struct{})
	type nativeLineageExpect struct {
		workerID string
		rootID   string
	}
	lineageCandidates := make(map[string]nativeLineageExpect)
	for _, t := range closedTabs {
		if t.Pinned {
			blockedPinnedIDs[t.TabID] = struct{}{}
		}
		if IsOrdinaryTab(t) && t.TabType == leapmuxv1.TabType_TAB_TYPE_AGENT && t.WorkerID != "" {
			lineages, err := ls.ListNativeAgentLineagesByRoot(ctx, owner, t.WorkerID, t.TabID)
			if err != nil {
				return nil, 0, "", err
			}
			for _, lin := range lineages {
				if _, alreadyClosing := closedByID[lin.TabID]; alreadyClosing {
					continue
				}
				lineageCandidates[lin.TabID] = nativeLineageExpect{workerID: t.WorkerID, rootID: t.TabID}
			}
		}
	}
	if len(lineageCandidates) > 0 {
		candidateIDs := make([]string, 0, len(lineageCandidates))
		for tid := range lineageCandidates {
			candidateIDs = append(candidateIDs, tid)
		}
		slices.Sort(candidateIDs)
		liveNativeTabs, err := ls.ListTabsByIDs(ctx, owner, candidateIDs)
		if err != nil {
			return nil, 0, "", err
		}
		for _, nt := range liveNativeTabs {
			exp := lineageCandidates[nt.TabID]
			if nt.Pinned && nt.WorkerID == exp.workerID && nt.NativeRootAgentID == exp.rootID {
				blockedPinnedIDs[nt.TabID] = struct{}{}
			}
		}
	}
	if len(blockedPinnedIDs) > 0 {
		msg := "1 pinned tab cannot be closed; unpin it first"
		if len(blockedPinnedIDs) > 1 {
			msg = fmt.Sprintf("%d pinned tabs cannot be closed; unpin them first", len(blockedPinnedIDs))
		}
		return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED, msg, nil
	}

	// Pure lost-Worker recovery rules (matching tab_hierarchy.go:198-215, 412-417).
	if lostWorkerCloses > 0 {
		if lostWorkerCloses != len(closedTabs) || len(spec.guards) != 0 {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "lost-worker close cannot mix live workers or guards", nil
		}
		reason, msg, err := c.validateLostWorkerEdgeClears(ctx, closedByID, childrenByParent, spec.reparents)
		if err != nil || reason != 0 {
			return nil, reason, msg, err
		}
		return &validatedTabClose{
			closedTabs:           closedTabs,
			closedByID:           closedByID,
			reparents:            spec.reparents,
			artifactClose:        artifactClose,
			lostWorkerClosedTabs: closedTabs,
		}, 0, "", nil
	}

	// Validate reparents for live-worker closes (both CloseTabs and structural).
	reparentTarget := make(map[string]string, len(spec.reparents))
	reparentedChild := make(map[string]store.LayoutTab, len(spec.reparents))
	for _, rp := range spec.reparents {
		cid := rp.GetTab().GetTabId()
		if cid == "" {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "reparent tab ID is required", nil
		}
		if _, dup := reparentTarget[cid]; dup {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "duplicate reparent tab ID", nil
		}
		if _, closing := closedByID[cid]; closing {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "cannot reparent a tab that is being closed", nil
		}
		child, err := ls.GetTab(ctx, owner, cid)
		if errors.Is(err, store.ErrNotFound) {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "reparent child tab not found", nil
		}
		if err != nil {
			return nil, 0, "", err
		}
		if rp.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && child.TabType != rp.GetTab().GetTabType() {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "reparent child tab type mismatch", nil
		}
		if !IsOrdinaryTab(*child) {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "native subagent tabs cannot be reparented", nil
		}
		if !checkedWS[child.WorkspaceID] {
			if _, reason, msg, err := c.checkWorkspaceWritable(ctx, child.WorkspaceID); err != nil || reason != 0 {
				return nil, reason, msg, err
			}
			checkedWS[child.WorkspaceID] = true
		}
		allowed, err := c.canUseWorker(ctx, child.WorkerID)
		if err != nil {
			return nil, 0, "", err
		}
		if !allowed {
			return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to reparent child tab", nil
		}
		newParentID := rp.GetParentTabId()
		if newParentID != "" {
			if newParentID == cid {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "tab cannot be its own parent", nil
			}
			if _, closing := closedByID[newParentID]; closing {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "cannot reparent onto a closed tab", nil
			}
			parent, err := ls.GetTab(ctx, owner, newParentID)
			if errors.Is(err, store.ErrNotFound) {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "new parent tab not found", nil
			}
			if err != nil {
				return nil, 0, "", err
			}
			if !CanParentTab(*parent) || parent.WorkspaceID != child.WorkspaceID {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "invalid new parent tab", nil
			}
			parentAllowed, err := c.canUseWorker(ctx, parent.WorkerID)
			if err != nil {
				return nil, 0, "", err
			}
			if !parentAllowed {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to use new parent worker", nil
			}
		}
		reparentTarget[cid] = newParentID
		reparentedChild[cid] = *child
	}

	// Verify cycle freedom across reparents in each touched workspace.
	if len(reparentTarget) > 0 {
		wsToCheck := make(map[string]struct{})
		for _, ch := range reparentedChild {
			wsToCheck[ch.WorkspaceID] = struct{}{}
		}
		for wsID := range wsToCheck {
			wsTabs, err := ls.ListTabsByWorkspace(ctx, owner, wsID)
			if err != nil {
				return nil, 0, "", err
			}
			parentOf := make(map[string]string, len(wsTabs))
			for _, t := range wsTabs {
				if _, closing := closedByID[t.TabID]; closing {
					continue
				}
				if np, ok := reparentTarget[t.TabID]; ok {
					parentOf[t.TabID] = np
				} else {
					parentOf[t.TabID] = t.ParentTabID
				}
			}
			for tid := range reparentedChild {
				if reparentedChild[tid].WorkspaceID != wsID {
					continue
				}
				seen := make(map[string]bool)
				for cur := tid; cur != ""; {
					if seen[cur] {
						return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "reparent cycle detected", nil
					}
					seen[cur] = true
					cur = parentOf[cur]
				}
			}
		}
	}

	// Check surviving-child dangling references and guard coverage.
	for _, t := range closedTabs {
		if !IsOrdinaryTab(t) {
			continue
		}
		if spec.enforceExpectedPhysical {
			// Structural guarded close requires every ordinary closed tab to be guarded.
			if _, ok := guarded[t.TabID]; !ok {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "ordinary closed tab missing guard", nil
			}
		}
		kids := childrenByParent[t.TabID]
		hasUnreparentedChild := false
		for _, ch := range kids {
			if _, reparented := reparentTarget[ch.TabID]; reparented {
				continue
			}
			hasUnreparentedChild = true
			if _, childClosed := closedByID[ch.TabID]; !childClosed {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "closed tab has surviving child not in close set or reparents", nil
			}
			if _, childGuarded := guarded[ch.TabID]; !childGuarded {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "closed descendant tab missing guard", nil
			}
		}
		if hasUnreparentedChild {
			if _, ok := guarded[t.TabID]; !ok {
				return nil, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "closing parent tab with children requires TabCloseGuard", nil
			}
		}
	}

	return &validatedTabClose{
		closedTabs:    closedTabs,
		closedByID:    closedByID,
		reparents:     spec.reparents,
		artifactClose: artifactClose,
	}, 0, "", nil
}

// validateLostWorkerEdgeClears enforces exact tab_hierarchy.go:423-446 rules:
// reparents must clear parent_tab_id = "" on every surviving direct ordinary
// child of closedByID (and nothing else), and each child's Worker must pass
// canUseWorker or isWorkerRetired.
func (c *batchExecContext) validateLostWorkerEdgeClears(
	ctx context.Context,
	closedByID map[string]store.LayoutTab,
	childrenByParent map[string][]store.LayoutTab,
	reparents []*leapmuxv1.SetTabParentCommand,
) (leapmuxv1.LayoutCommandRejectionReason, string, error) {
	expected := make(map[string]store.LayoutTab)
	for parentID := range closedByID {
		for _, ch := range childrenByParent[parentID] {
			if _, closing := closedByID[ch.TabID]; !closing {
				expected[ch.TabID] = ch
			}
		}
	}
	for _, rp := range reparents {
		tid := rp.GetTab().GetTabId()
		ch, ok := expected[tid]
		if !ok || rp.GetParentTabId() != "" || (rp.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && ch.TabType != rp.GetTab().GetTabType()) {
			return leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "lost-worker recovery may only clear surviving direct child edges", nil
		}
		allowed, err := c.canUseWorker(ctx, ch.WorkerID)
		if err != nil {
			return 0, "", err
		}
		if !allowed {
			retired, err := c.isWorkerRetired(ctx, ch.WorkerID)
			if err != nil {
				return 0, "", err
			}
			if !retired {
				return leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "not authorized to detach surviving child on active foreign/deregistering worker", nil
			}
		}
		delete(expected, tid)
	}
	if len(expected) != 0 {
		return leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED, "lost-worker recovery must detach every surviving direct child", nil
	}
	return 0, "", nil
}

func (c *batchExecContext) getArtifactViewerInTx(ctx context.Context, tabID string) (store.ArtifactViewerLifetime, error) {
	if locked, ok := c.lockedViewers[tabID]; ok {
		return locked, nil
	}
	return c.tx.ArtifactViewerLifetimes().Get(ctx, c.input.Owner, tabID)
}

func (c *batchExecContext) moveArtifactViewerInTx(ctx context.Context, tabID, workspaceID string) error {
	viewer, err := c.tx.ArtifactViewerLifetimes().Lock(ctx, c.input.Owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.Revoked {
		return ErrArtifactViewerDenied
	}
	if viewer.WorkspaceID == workspaceID {
		return nil
	}
	return c.tx.ArtifactViewerLifetimes().Move(ctx, c.input.Owner, tabID, workspaceID)
}

func (c *batchExecContext) revokeArtifactViewerForCloseInTx(ctx context.Context, tabID, workerID string) error {
	if !c.input.CanCloseArtifactViewers {
		return ErrArtifactViewerDenied
	}
	viewer, err := c.tx.ArtifactViewerLifetimes().Lock(ctx, c.input.Owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.WorkerID != workerID {
		return ErrArtifactViewerDenied
	}
	if viewer.Revoked {
		return nil
	}
	return c.tx.ArtifactViewerLifetimes().Revoke(ctx, c.input.Owner, tabID)
}

type structuralSubtreeSnapshot struct {
	nodesByID   map[string]store.LayoutNode
	children    map[string][]string
	subtree     map[string]bool
	postOrder   []string
	subtreeTabs []store.LayoutTab
}

func (c *batchExecContext) loadSubtreeForStructuralClose(ctx context.Context, workspaceID, rootNodeID string) (structuralSubtreeSnapshot, error) {
	ls := c.tx.Layout()
	owner := c.input.Owner
	wsNodes, err := ls.ListNodesByWorkspace(ctx, owner, workspaceID)
	if err != nil {
		return structuralSubtreeSnapshot{}, err
	}
	nodesByID := NodesByID(wsNodes)
	children := BuildChildrenIndex(wsNodes)
	subtree := CollectSubtree(children, rootNodeID)
	postOrder := SubtreePostOrder(children, rootNodeID)

	wsTabs, err := ls.ListTabsByWorkspace(ctx, owner, workspaceID)
	if err != nil {
		return structuralSubtreeSnapshot{}, err
	}
	var subtreeTabs []store.LayoutTab
	for _, t := range wsTabs {
		if subtree[t.TileID] {
			subtreeTabs = append(subtreeTabs, t)
		}
	}
	sortTabsDeterministically(subtreeTabs)
	return structuralSubtreeSnapshot{
		nodesByID:   nodesByID,
		children:    children,
		subtree:     subtree,
		postOrder:   postOrder,
		subtreeTabs: subtreeTabs,
	}, nil
}

func (c *batchExecContext) applyValidatedTabCloseOutcome(ctx context.Context, v *validatedTabClose) (cmdOutcome, error) {
	if v == nil {
		return cmdOutcome{}, nil
	}
	closedArtifacts, facts, err := c.applyValidatedTabClose(ctx, v)
	if err != nil {
		if errors.Is(err, ErrArtifactViewerDenied) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, err.Error()), nil
		}
		return cmdOutcome{}, err
	}
	return cmdOutcome{
		closedArtifactPlacements: closedArtifacts,
		facts:                    facts,
		closedTabs:               v.closedTabs,
		lostWorkerClosedTabs:     v.lostWorkerClosedTabs,
	}, nil
}

// applyValidatedTabClose executes reparents, revokes artifact viewers, deletes
// closed tabs, and returns closed artifact placements and TabClosedFacts.
func (c *batchExecContext) applyValidatedTabClose(ctx context.Context, v *validatedTabClose) (map[string]*leapmuxv1.LayoutTabPlacement, []*leapmuxv1.LayoutEventFact, error) {
	ls := c.tx.Layout()
	owner := c.input.Owner

	for _, rp := range v.reparents {
		if err := ls.UpdateTabParent(ctx, store.UpdateTabParentParams{
			UserID:      owner,
			TabID:       rp.GetTab().GetTabId(),
			ParentTabID: rp.GetParentTabId(),
			UpdatedRev:  c.newRev,
		}); err != nil {
			return nil, nil, err
		}
	}

	var closedArtifacts map[string]*leapmuxv1.LayoutTabPlacement
	for _, at := range v.artifactClose {
		if err := c.revokeArtifactViewerForCloseInTx(ctx, at.TabID, at.WorkerID); err != nil {
			return nil, nil, err
		}
		if closedArtifacts == nil {
			closedArtifacts = make(map[string]*leapmuxv1.LayoutTabPlacement, len(v.artifactClose))
		}
		closedArtifacts[at.TabID] = TabPlacementProto(at)
	}

	if len(v.closedTabs) == 0 {
		return closedArtifacts, nil, nil
	}

	ids := make([]string, len(v.closedTabs))
	facts := make([]*leapmuxv1.LayoutEventFact, len(v.closedTabs))
	for i, t := range v.closedTabs {
		ids[i] = t.TabID
		facts[i] = TabClosedFact(t)
	}
	if err := ls.DeleteTabsByIDs(ctx, owner, ids); err != nil {
		return nil, nil, err
	}
	return closedArtifacts, facts, nil
}

func (c *batchExecContext) execCloseTabs(ctx context.Context, cmd *leapmuxv1.CloseTabsCommand) (cmdOutcome, error) {
	if len(cmd.GetTabs()) == 0 {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "at least one tab is required"), nil
	}
	validated, reason, msg, err := c.validateTabClose(ctx, tabCloseSpec{
		isStructural:  false,
		requestedTabs: cmd.GetTabs(),
		guards:        cmd.GetGuards(),
		reparents:     cmd.GetReparents(),
	})
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	return c.applyValidatedTabCloseOutcome(ctx, validated)
}

func (c *batchExecContext) execCloseTile(ctx context.Context, cmd *leapmuxv1.CloseTileCommand) (cmdOutcome, error) {
	tileID := cmd.GetTileId()
	if tileID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "tile_id is required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	tile, err := ls.GetNode(ctx, owner, tileID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "tile not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, tile.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}

	isRoot := tile.ParentID == ""
	if isRoot && !cmd.GetRecursive() {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, "enclosing root tile requires recursive close"), nil
	}
	if !isRoot && tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF && !cmd.GetRecursive() {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "closing a non-leaf tile requires recursive=true"), nil
	}

	sub, err := c.loadSubtreeForStructuralClose(ctx, tile.WorkspaceID, tileID)
	if err != nil {
		return cmdOutcome{}, err
	}
	nodesByID, children, subtree, postOrder, subtreeTabs := sub.nodesByID, sub.children, sub.subtree, sub.postOrder, sub.subtreeTabs

	if !isRoot {
		if parent, ok := nodesByID[tile.ParentID]; ok && parent.Kind == leapmuxv1.NodeKind_NODE_KIND_GRID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "cannot close a direct child of a grid node; replace the grid instead"), nil
		}
	}

	migrateTo := cmd.GetMigrateTabsToTileId()
	migrating := cmd.MigrateTabsToTileId != nil && migrateTo != ""

	var validatedClose *validatedTabClose
	if migrating {
		if len(cmd.GetAdditionalCloseTabs()) > 0 || len(cmd.GetTabGuards()) > 0 || cmd.GetEnforceExpectedPhysicalTabs() || len(cmd.GetReparents()) > 0 {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "cannot combine migrate_tabs_to_tile_id with tab close guards or additional closes"), nil
		}
		if isRoot && cmd.GetRecursive() && migrateTo == tileID {
			// Allowed: root flips to LEAF and absorbs all descendant tabs.
		} else {
			if subtree[migrateTo] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "migration destination cannot be inside closed subtree"), nil
			}
			destNode, ok := nodesByID[migrateTo]
			if !ok || destNode.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "migration destination must be a surviving leaf in the same workspace"), nil
			}
		}
	} else {
		var reason leapmuxv1.LayoutCommandRejectionReason
		var msg string
		validatedClose, reason, msg, err = c.validateTabClose(ctx, tabCloseSpec{
			isStructural:            true,
			physicalTabs:            subtreeTabs,
			expectedPhysical:        cmd.GetExpectedPhysicalTabs(),
			enforceExpectedPhysical: cmd.GetEnforceExpectedPhysicalTabs(),
			requestedTabs:           cmd.GetAdditionalCloseTabs(),
			guards:                  cmd.GetTabGuards(),
			reparents:               cmd.GetReparents(),
		})
		if err != nil || reason != 0 {
			return rejectOutcome(reason, msg), err
		}
	}

	outcome, err := c.applyValidatedTabCloseOutcome(ctx, validatedClose)
	if err != nil || outcome.rejectedReason != 0 {
		return outcome, err
	}

	if isRoot {
		// Enclosing root stays alive as a LEAF; delete any descendants after
		// repointing migrated tabs onto tileID (or migrateTo).
		if tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
			if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
				UserID:      owner,
				NodeID:      tile.NodeID,
				WorkspaceID: tile.WorkspaceID,
				Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
				ParentID:    "",
				Position:    "",
			}); err != nil {
				return cmdOutcome{}, err
			}
		}
		if migrating && len(subtreeTabs) > 0 {
			if migrateTo == tileID {
				// If tile was already LEAF, tabs are already on tileID.
				if tile.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
					if err := c.migrateTabsOntoTile(ctx, tile.WorkspaceID, tileID, subtreeTabs, nil); err != nil {
						return cmdOutcome{}, err
					}
				}
			} else {
				existingDest, err := ls.ListTabsByTile(ctx, owner, migrateTo)
				if err != nil {
					return cmdOutcome{}, err
				}
				if err := c.migrateTabsOntoTile(ctx, tile.WorkspaceID, migrateTo, subtreeTabs, existingDest); err != nil {
					return cmdOutcome{}, err
				}
			}
		}
		var descendants []string
		for _, nid := range postOrder {
			if nid != tileID {
				descendants = append(descendants, nid)
			}
		}
		if len(descendants) > 0 {
			if err := ls.DeleteNodesByIDs(ctx, owner, descendants); err != nil {
				return cmdOutcome{}, err
			}
		}
		return outcome, nil
	}

	// Non-root close: check inverse-split collapse verbatim against tileOps.ts.
	collapse, hasCollapse := findInverseSplitCollapse(nodesByID, children, tileID)
	if hasCollapse {
		destNode := nodesByID[collapse.destID]
		// 1. Flip destID to LEAF first.
		if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      destNode.NodeID,
			WorkspaceID: destNode.WorkspaceID,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
			ParentID:    destNode.ParentID,
			Position:    destNode.Position,
		}); err != nil {
			return cmdOutcome{}, err
		}
		// 2. Repoint siblingID's tabs onto destID BEFORE deleting nodes.
		siblingTabs, err := ls.ListTabsByTile(ctx, owner, collapse.siblingID)
		if err != nil {
			return cmdOutcome{}, err
		}
		if len(siblingTabs) > 0 {
			if err := ls.RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
				UserID:        owner,
				FromTileIDs:   []string{collapse.siblingID},
				ToWorkspaceID: destNode.WorkspaceID,
				ToTileID:      collapse.destID,
				UpdatedRev:    c.newRev,
			}); err != nil {
				return cmdOutcome{}, err
			}
		}
		// 3. Repoint tileID's subtree tabs onto actualDest BEFORE deleting nodes.
		if migrating && len(subtreeTabs) > 0 {
			if migrateTo == collapse.siblingID {
				if err := c.migrateTabsOntoTile(ctx, destNode.WorkspaceID, collapse.destID, subtreeTabs, siblingTabs); err != nil {
					return cmdOutcome{}, err
				}
			} else {
				existingDest, err := ls.ListTabsByTile(ctx, owner, migrateTo)
				if err != nil {
					return cmdOutcome{}, err
				}
				if err := c.migrateTabsOntoTile(ctx, tile.WorkspaceID, migrateTo, subtreeTabs, existingDest); err != nil {
					return cmdOutcome{}, err
				}
			}
		}
		// 4. Delete descendants + tileID + siblingID + collapsed intermediates.
		toDelete := make([]string, 0, len(postOrder)+1+len(collapse.intermediates))
		toDelete = append(toDelete, postOrder...)
		toDelete = append(toDelete, collapse.siblingID)
		toDelete = append(toDelete, collapse.intermediates...)
		if err := ls.DeleteNodesByIDs(ctx, owner, toDelete); err != nil {
			return cmdOutcome{}, err
		}
		return outcome, nil
	}

	// Non-collapsing non-root close: repoint migrated tabs BEFORE deleting nodes.
	if migrating && len(subtreeTabs) > 0 {
		existingDest, err := ls.ListTabsByTile(ctx, owner, migrateTo)
		if err != nil {
			return cmdOutcome{}, err
		}
		if err := c.migrateTabsOntoTile(ctx, tile.WorkspaceID, migrateTo, subtreeTabs, existingDest); err != nil {
			return cmdOutcome{}, err
		}
	}
	if err := ls.DeleteNodesByIDs(ctx, owner, postOrder); err != nil {
		return cmdOutcome{}, err
	}
	return outcome, nil
}

func (c *batchExecContext) execReplaceGridWithLeaf(ctx context.Context, cmd *leapmuxv1.ReplaceGridWithLeafCommand) (cmdOutcome, error) {
	gridID := cmd.GetGridNodeId()
	if gridID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "grid_node_id is required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	gridNode, err := ls.GetNode(ctx, owner, gridID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "grid node not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, gridNode.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if gridNode.Kind != leapmuxv1.NodeKind_NODE_KIND_GRID {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "target node is not a grid"), nil
	}

	isRoot := gridNode.ParentID == ""
	replacementID := cmd.GetReplacementLeafId()
	if isRoot {
		if replacementID != "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "root grid replacement must leave replacement_leaf_id empty"), nil
		}
	} else {
		if replacementID == "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "non-root grid replacement requires replacement_leaf_id"), nil
		}
		if _, err := ls.GetNode(ctx, owner, replacementID); err == nil {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "replacement_leaf_id already exists"), nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return cmdOutcome{}, err
		}
	}

	sub, err := c.loadSubtreeForStructuralClose(ctx, gridNode.WorkspaceID, gridID)
	if err != nil {
		return cmdOutcome{}, err
	}
	nodesByID, subtree, postOrder, subtreeTabs := sub.nodesByID, sub.subtree, sub.postOrder, sub.subtreeTabs

	survivingLeafID := gridID
	if !isRoot {
		survivingLeafID = replacementID
	}
	migrateTo := cmd.GetMigrateTabsToLeafId()
	migrating := migrateTo != ""

	var validatedClose *validatedTabClose
	if migrating {
		if len(cmd.GetAdditionalCloseTabs()) > 0 || len(cmd.GetTabGuards()) > 0 || cmd.GetEnforceExpectedPhysicalTabs() || len(cmd.GetReparents()) > 0 {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "cannot combine migrate_tabs_to_leaf_id with tab close guards or additional closes"), nil
		}
		if migrateTo != survivingLeafID {
			if subtree[migrateTo] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "migration destination cannot be inside replaced grid"), nil
			}
			destNode, ok := nodesByID[migrateTo]
			if !ok || destNode.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "migration destination must be a surviving leaf"), nil
			}
		}
	} else {
		var reason leapmuxv1.LayoutCommandRejectionReason
		var msg string
		validatedClose, reason, msg, err = c.validateTabClose(ctx, tabCloseSpec{
			isStructural:            true,
			physicalTabs:            subtreeTabs,
			expectedPhysical:        cmd.GetExpectedPhysicalTabs(),
			enforceExpectedPhysical: cmd.GetEnforceExpectedPhysicalTabs(),
			requestedTabs:           cmd.GetAdditionalCloseTabs(),
			guards:                  cmd.GetTabGuards(),
			reparents:               cmd.GetReparents(),
		})
		if err != nil || reason != 0 {
			return rejectOutcome(reason, msg), err
		}
	}

	outcome, err := c.applyValidatedTabCloseOutcome(ctx, validatedClose)
	if err != nil || outcome.rejectedReason != 0 {
		return outcome, err
	}

	if isRoot {
		if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      gridNode.NodeID,
			WorkspaceID: gridNode.WorkspaceID,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}); err != nil {
			return cmdOutcome{}, err
		}
	} else {
		if err := ls.UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      replacementID,
			WorkspaceID: gridNode.WorkspaceID,
			Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
			ParentID:    gridNode.ParentID,
			Position:    gridNode.Position,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}

	if migrating && len(subtreeTabs) > 0 {
		var existingDest []store.LayoutTab
		if migrateTo != survivingLeafID {
			existingDest, err = ls.ListTabsByTile(ctx, owner, migrateTo)
			if err != nil {
				return cmdOutcome{}, err
			}
		}
		if err := c.migrateTabsOntoTile(ctx, gridNode.WorkspaceID, migrateTo, subtreeTabs, existingDest); err != nil {
			return cmdOutcome{}, err
		}
	}

	toDelete := postOrder
	if isRoot {
		toDelete = make([]string, 0, len(postOrder)-1)
		for _, nid := range postOrder {
			if nid != gridID {
				toDelete = append(toDelete, nid)
			}
		}
	}
	if len(toDelete) > 0 {
		if err := ls.DeleteNodesByIDs(ctx, owner, toDelete); err != nil {
			return cmdOutcome{}, err
		}
	}
	return outcome, nil
}

func (c *batchExecContext) execCloseFloatingWindow(ctx context.Context, cmd *leapmuxv1.CloseFloatingWindowCommand) (cmdOutcome, error) {
	winID := cmd.GetWindowId()
	if winID == "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "window_id is required"), nil
	}
	ls := c.tx.Layout()
	owner := c.input.Owner
	fw, err := ls.GetFloatingWindow(ctx, owner, winID)
	if errors.Is(err, store.ErrNotFound) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "floating window not found"), nil
	}
	if err != nil {
		return cmdOutcome{}, err
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, fw.WorkspaceID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}

	sub, err := c.loadSubtreeForStructuralClose(ctx, fw.WorkspaceID, fw.RootNodeID)
	if err != nil {
		return cmdOutcome{}, err
	}
	postOrder, subtreeTabs := sub.postOrder, sub.subtreeTabs

	validatedClose, reason, msg, err := c.validateTabClose(ctx, tabCloseSpec{
		isStructural:            true,
		physicalTabs:            subtreeTabs,
		expectedPhysical:        cmd.GetExpectedPhysicalTabs(),
		enforceExpectedPhysical: cmd.GetEnforceExpectedPhysicalTabs(),
		requestedTabs:           cmd.GetAdditionalCloseTabs(),
		guards:                  cmd.GetTabGuards(),
		reparents:               cmd.GetReparents(),
	})
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}

	outcome, err := c.applyValidatedTabCloseOutcome(ctx, validatedClose)
	if err != nil || outcome.rejectedReason != 0 {
		return outcome, err
	}

	// Delete floating window before deleting its root node (FK root_node_id -> layout_nodes).
	if err := ls.DeleteFloatingWindow(ctx, owner, winID); err != nil {
		return cmdOutcome{}, err
	}
	if len(postOrder) > 0 {
		if err := ls.DeleteNodesByIDs(ctx, owner, postOrder); err != nil {
			return cmdOutcome{}, err
		}
	}
	return outcome, nil
}

func (c *batchExecContext) execRewriteWorkspaceLayout(ctx context.Context, cmd *leapmuxv1.RewriteWorkspaceLayoutCommand) (cmdOutcome, error) {
	wsID := cmd.GetWorkspaceId()
	ws, reason, msg, err := c.checkWorkspaceWritable(ctx, wsID)
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if !cmd.GetReplaceFloatingWindows() && len(cmd.GetFloatingWindows()) > 0 {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "floating_windows must be empty when replace_floating_windows is false"), nil
	}

	ls := c.tx.Layout()
	owner := c.input.Owner
	existingNodes, err := ls.ListNodesByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}
	existingFWs, err := ls.ListFloatingWindowsByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}
	existingTabs, err := ls.ListTabsByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}

	preservedNodes := make(map[string]bool)
	if !cmd.GetReplaceFloatingWindows() {
		existingChildren := BuildChildrenIndex(existingNodes)
		for _, fw := range existingFWs {
			for nid := range CollectSubtree(existingChildren, fw.RootNodeID) {
				preservedNodes[nid] = true
			}
		}
	}
	replacedNodes := make(map[string]bool)
	for _, n := range existingNodes {
		if !preservedNodes[n.NodeID] {
			replacedNodes[n.NodeID] = true
		}
	}

	// Validate new nodes.
	newNodes := make(map[string]store.UpsertLayoutNodeParams, len(cmd.GetNodes()))
	splitRatiosByID := make(map[string][]float64)
	var foreignCheckIDs []string
	for _, rec := range cmd.GetNodes() {
		nid := rec.GetNodeId()
		if nid == "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "node_id is required"), nil
		}
		if rec.GetWorkspaceId() != "" && rec.GetWorkspaceId() != wsID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "node workspace_id does not match rewrite workspace"), nil
		}
		if _, dup := newNodes[nid]; dup || preservedNodes[nid] {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "duplicate or preserved node_id in rewrite"), nil
		}
		if !replacedNodes[nid] {
			foreignCheckIDs = append(foreignCheckIDs, nid)
		}
		params := store.UpsertLayoutNodeParams{
			UserID:      owner,
			NodeID:      nid,
			WorkspaceID: wsID,
			Kind:        rec.GetKind(),
			ParentID:    rec.GetParentId(),
			Position:    rec.GetPosition(),
		}
		switch rec.GetKind() {
		case leapmuxv1.NodeKind_NODE_KIND_LEAF:
		case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
			dir := rec.GetDirection()
			if dir != leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL && dir != leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid split direction in rewrite"), nil
			}
			ratios := rec.GetRatios()
			if !ValidRatios(ratios, 0) {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid split ratios in rewrite"), nil
			}
			splitRatiosByID[nid] = ratios
			params.Direction = &dir
			params.RatiosJSON = EncodeRatiosJSON(ratios)
		case leapmuxv1.NodeKind_NODE_KIND_GRID:
			rows, cols := rec.GetGridRows(), rec.GetGridCols()
			if rows == 0 || cols == 0 || rows > MaxGridDimension || cols > MaxGridDimension {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid dimensions in rewrite"), nil
			}
			if !ValidRatios(rec.GetRowRatios(), int(rows)) || !ValidRatios(rec.GetColRatios(), int(cols)) {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid ratios in rewrite"), nil
			}
			gr, gc := int32(rows), int32(cols)
			params.GridRows = &gr
			params.GridCols = &gc
			params.RowRatiosJSON = EncodeRatiosJSON(rec.GetRowRatios())
			params.ColRatiosJSON = EncodeRatiosJSON(rec.GetColRatios())
		default:
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid node kind in rewrite"), nil
		}
		newNodes[nid] = params
	}
	if len(foreignCheckIDs) > 0 {
		existingForeign, err := ls.ListNodesByIDs(ctx, owner, foreignCheckIDs)
		if err != nil {
			return cmdOutcome{}, err
		}
		if len(existingForeign) > 0 {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "node_id already exists in another workspace"), nil
		}
	}

	wsRoot, ok := newNodes[ws.RootNodeID]
	if !ok || wsRoot.ParentID != "" {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, "rewrite must preserve workspace root_node_id as parentless root"), nil
	}

	registeredRoots := map[string]bool{ws.RootNodeID: true}
	existingFWIDs := make(map[string]bool, len(existingFWs))
	for _, fw := range existingFWs {
		existingFWIDs[fw.WindowID] = true
	}
	newFWs := make([]store.UpsertLayoutFloatingWindowParams, 0, len(cmd.GetFloatingWindows()))
	seenFWIDs := make(map[string]bool, len(cmd.GetFloatingWindows()))
	if cmd.GetReplaceFloatingWindows() {
		for _, fw := range cmd.GetFloatingWindows() {
			wid, rid := fw.GetWindowId(), fw.GetRootNodeId()
			if wid == "" || rid == "" || (fw.GetWorkspaceId() != "" && fw.GetWorkspaceId() != wsID) ||
				!ValidFloatingGeometry(fw.GetX(), fw.GetY(), fw.GetWidth(), fw.GetHeight(), fw.GetOpacity()) {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid floating window in rewrite"), nil
			}
			if seenFWIDs[wid] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "duplicate floating window_id in rewrite"), nil
			}
			seenFWIDs[wid] = true
			if !existingFWIDs[wid] {
				if _, err := ls.GetFloatingWindow(ctx, owner, wid); err == nil {
					return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "floating window_id already exists in another workspace"), nil
				} else if !errors.Is(err, store.ErrNotFound) {
					return cmdOutcome{}, err
				}
			}
			rootNode, exists := newNodes[rid]
			if !exists || rootNode.ParentID != "" || registeredRoots[rid] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ROOT_NODE_PROTECTED, "floating window root must be a unique parentless node in rewrite"), nil
			}
			registeredRoots[rid] = true
			newFWs = append(newFWs, store.UpsertLayoutFloatingWindowParams{
				UserID:      owner,
				WindowID:    wid,
				WorkspaceID: wsID,
				RootNodeID:  rid,
				X:           fw.GetX(),
				Y:           fw.GetY(),
				Width:       fw.GetWidth(),
				Height:      fw.GetHeight(),
				Opacity:     fw.GetOpacity(),
			})
		}
	}

	// Verify parent links, non-root positions, split child counts, unique grid cells, and cycle freedom.
	childCountByParent := make(map[string]int, len(newNodes))
	seenGridCells := make(map[string]map[int]bool)
	for nid, n := range newNodes {
		if n.ParentID == "" {
			if !registeredRoots[nid] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "unregistered parentless node in rewrite"), nil
			}
			continue
		}
		parent, exists := newNodes[n.ParentID]
		if !exists || parent.Kind == leapmuxv1.NodeKind_NODE_KIND_LEAF {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid parent link in rewrite"), nil
		}
		childCountByParent[n.ParentID]++
		if parent.Kind == leapmuxv1.NodeKind_NODE_KIND_GRID {
			idx, ok := ParseGridCellPosition(n.Position, uint32(*parent.GridRows), uint32(*parent.GridCols))
			if !ok {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "invalid grid cell position in rewrite"), nil
			}
			cells := seenGridCells[n.ParentID]
			if cells == nil {
				cells = make(map[int]bool)
				seenGridCells[n.ParentID] = cells
			}
			if cells[idx] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "duplicate grid cell position in rewrite"), nil
			}
			cells[idx] = true
		}
		seen := map[string]bool{nid: true}
		for cur := n.ParentID; cur != ""; {
			if seen[cur] {
				return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "node cycle in rewrite"), nil
			}
			seen[cur] = true
			cur = newNodes[cur].ParentID
		}
	}
	for nid, ratios := range splitRatiosByID {
		childCount := childCountByParent[nid]
		if childCount == 0 || !ValidRatios(ratios, childCount) {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "split ratios length must match split child count in rewrite"), nil
		}
	}

	// Validate tab placements cover exactly the tabs anchored in replaced nodes.
	requiredTabs := make(map[string]store.LayoutTab)
	for _, t := range existingTabs {
		if !preservedNodes[t.TileID] {
			requiredTabs[t.TabID] = t
		}
	}
	placements := cmd.GetTabPlacements()
	if len(placements) != len(requiredTabs) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "tab_placements must map every live tab in the replaced layout"), nil
	}
	seenTabs := make(map[string]struct{}, len(placements))
	for _, p := range placements {
		tid := p.GetTab().GetTabId()
		if tid == "" || p.GetTileId() == "" || p.GetPosition() == "" {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "tab placement requires tab, tile_id, and position"), nil
		}
		if _, dup := seenTabs[tid]; dup {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "duplicate tab in tab_placements"), nil
		}
		seenTabs[tid] = struct{}{}
		existing, ok := requiredTabs[tid]
		if !ok {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "tab placement specifies unmapped or preserved tab"), nil
		}
		if p.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && existing.TabType != p.GetTab().GetTabType() {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "tab placement type mismatch"), nil
		}
		target, ok := newNodes[p.GetTileId()]
		if !ok || target.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID, "tab placement target must be a leaf in the rewritten layout"), nil
		}
	}

	// Apply in cascade-safe order:
	// 1. Delete replaced floating windows (if replacing).
	if cmd.GetReplaceFloatingWindows() {
		if err := ls.DeleteFloatingWindowsByWorkspace(ctx, owner, wsID); err != nil {
			return cmdOutcome{}, err
		}
	}
	// 2. Insert/update all new nodes FIRST.
	for _, rec := range cmd.GetNodes() {
		if err := ls.UpsertNode(ctx, newNodes[rec.GetNodeId()]); err != nil {
			return cmdOutcome{}, err
		}
	}
	// 3. Insert new floating windows (after their root nodes exist).
	for _, fw := range newFWs {
		if err := ls.UpsertFloatingWindow(ctx, fw); err != nil {
			return cmdOutcome{}, err
		}
	}
	// 4. Repoint all mapped tabs BEFORE deleting replaced nodes so ON DELETE CASCADE never wipes surviving tabs.
	for _, p := range placements {
		if err := ls.RepointTabsTile(ctx, store.RepointTabTileParams{
			UserID:      owner,
			TabID:       p.GetTab().GetTabId(),
			WorkspaceID: wsID,
			TileID:      p.GetTileId(),
			Position:    p.GetPosition(),
			UpdatedRev:  c.newRev,
		}); err != nil {
			return cmdOutcome{}, err
		}
	}
	// 5. Delete replaced nodes that are not reused by the new layout.
	var deleteNodeIDs []string
	for nid := range replacedNodes {
		if _, reused := newNodes[nid]; !reused {
			deleteNodeIDs = append(deleteNodeIDs, nid)
		}
	}
	if len(deleteNodeIDs) > 0 {
		slices.Sort(deleteNodeIDs)
		if err := ls.DeleteNodesByIDs(ctx, owner, deleteNodeIDs); err != nil {
			return cmdOutcome{}, err
		}
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execAddCheckoutPin(ctx context.Context, cmd *leapmuxv1.AddCheckoutPinCommand) (cmdOutcome, error) {
	if !c.input.CanEditCheckoutPins {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "checkout pin edits require direct owner workspace:write access"), nil
	}
	wsID, workerID, pinID := cmd.GetWorkspaceId(), cmd.GetWorkerId(), cmd.GetPinId()
	if !id.IsGenerated(wsID) || !id.IsGenerated(workerID) || !id.IsGenerated(pinID) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "checkout pin requires generated workspace, worker, and pin IDs"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, wsID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	allowed, err := c.canUseWorker(ctx, workerID)
	if err != nil {
		return cmdOutcome{}, err
	}
	if !allowed {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "not authorized to pin worker"), nil
	}

	ls := c.tx.Layout()
	owner := c.input.Owner
	existingPins, err := ls.ListCheckoutPinsByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}
	for _, p := range existingPins {
		if p.PinID == pinID {
			return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "checkout pin already exists on workspace"), nil
		}
	}
	consumed, err := c.tx.Workspaces().ConsumePin(ctx, store.PinReservation{
		OwnerUserID: owner,
		WorkerID:    workerID,
		PinID:       pinID,
		ExpiresMS:   c.now.UnixMilli(),
	})
	if err != nil {
		return cmdOutcome{}, err
	}
	if !consumed {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "checkout pin reservation missing or expired"), nil
	}
	if err := ls.UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
		UserID:      owner,
		WorkspaceID: wsID,
		PinID:       pinID,
		WorkerID:    workerID,
		CreatedAt:   c.now,
	}); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{}, nil
}

func (c *batchExecContext) execRemoveCheckoutPin(ctx context.Context, cmd *leapmuxv1.RemoveCheckoutPinCommand) (cmdOutcome, error) {
	if !c.input.CanEditCheckoutPins {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "checkout pin edits require direct owner workspace:write access"), nil
	}
	wsID, pinID := cmd.GetWorkspaceId(), cmd.GetPinId()
	if !id.IsGenerated(wsID) || !id.IsGenerated(pinID) {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "remove checkout pin requires generated workspace and pin IDs"), nil
	}
	if _, reason, msg, err := c.checkWorkspaceWritable(ctx, wsID); err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	deleted, err := c.tx.Layout().DeleteCheckoutPin(ctx, c.input.Owner, wsID, pinID)
	if err != nil {
		return cmdOutcome{}, err
	}
	if deleted == 0 {
		return rejectOutcome(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND, "checkout pin not found"), nil
	}
	return cmdOutcome{}, nil
}

func sortTabsDeterministically(tabs []store.LayoutTab) {
	slices.SortFunc(tabs, func(a, b store.LayoutTab) int {
		if c := cmp.Compare(a.TileID, b.TileID); c != 0 {
			return c
		}
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.Position, b.Position); c != 0 {
			return c
		}
		return cmp.Compare(a.TabID, b.TabID)
	})
}

func nextTileTabPosition(existing []store.LayoutTab, pinned bool) string {
	maxPos := ""
	for _, t := range existing {
		if t.Pinned != pinned {
			continue
		}
		if t.Position > maxPos {
			maxPos = t.Position
		}
	}
	if maxPos == "" {
		return lexorank.First()
	}
	return lexorank.After(maxPos)
}

func (c *batchExecContext) migrateTabsOntoTile(ctx context.Context, workspaceID, destTileID string, moving []store.LayoutTab, existingOnDest []store.LayoutTab) error {
	nextPinnedPos := nextTileTabPosition(existingOnDest, true)
	nextUnpinnedPos := nextTileTabPosition(existingOnDest, false)
	placedPinned := false
	placedUnpinned := false
	ls := c.tx.Layout()
	owner := c.input.Owner
	for _, t := range moving {
		var pos string
		if t.Pinned {
			if placedPinned {
				nextPinnedPos = lexorank.After(nextPinnedPos)
			}
			pos = nextPinnedPos
			placedPinned = true
		} else {
			if placedUnpinned {
				nextUnpinnedPos = lexorank.After(nextUnpinnedPos)
			}
			pos = nextUnpinnedPos
			placedUnpinned = true
		}
		if err := ls.RepointTabsTile(ctx, store.RepointTabTileParams{
			UserID:      owner,
			TabID:       t.TabID,
			WorkspaceID: workspaceID,
			TileID:      destTileID,
			Position:    pos,
			UpdatedRev:  c.newRev,
		}); err != nil {
			return err
		}
	}
	return nil
}
