package layout

import (
	"context"
	"errors"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
)

// A removal contains only validated changes. No refusal may follow the first write.
type structuralRemoval struct {
	workspaceID string
	windowID    string
	remove      []string
	leaf        *store.UpsertLayoutNodeParams
	promoted    string
}

func replacement(sub structuralSubtreeSnapshot, root store.LayoutNode, leafID string) *structuralRemoval {
	remove := slices.DeleteFunc(slices.Clone(sub.postOrder), func(id string) bool { return id == leafID })
	return &structuralRemoval{workspaceID: root.WorkspaceID, remove: remove, leaf: &store.UpsertLayoutNodeParams{
		NodeID: leafID, WorkspaceID: root.WorkspaceID, Kind: pb.NodeKind_NODE_KIND_LEAF, ParentID: root.ParentID, Position: root.Position,
	}}
}

func (c *batchExecContext) planGridReplacement(ctx context.Context, sub structuralSubtreeSnapshot, grid store.LayoutNode, leafID string) (*structuralRemoval, cmdOutcome, error) {
	const invalid = pb.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN
	if grid.Kind != pb.NodeKind_NODE_KIND_GRID {
		return nil, rejectOutcome(invalid, "target node is not a grid"), nil
	}
	if grid.ParentID == "" {
		if leafID != grid.NodeID {
			return nil, rejectOutcome(invalid, "root grid replacement must keep the root ID"), nil
		}
	} else {
		if !validLayoutID(leafID) {
			return nil, rejectOutcome(invalid, "non-root grid replacement requires a valid replacement_leaf_id"), nil
		}
		_, err := c.tx.Layout().GetNode(ctx, c.input.Owner, leafID)
		if err == nil {
			return nil, rejectOutcome(pb.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_DUPLICATE_ID, "replacement_leaf_id already exists"), nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, cmdOutcome{}, err
		}
	}
	return replacement(sub, grid, leafID), cmdOutcome{}, nil
}

func removeTile(sub structuralSubtreeSnapshot, tile store.LayoutNode) *structuralRemoval {
	if tile.ParentID == "" {
		if tile.Kind == pb.NodeKind_NODE_KIND_LEAF {
			return &structuralRemoval{workspaceID: tile.WorkspaceID}
		}
		return replacement(sub, tile, tile.NodeID)
	}
	collapse, ok := findInverseSplitCollapse(sub.nodesByID, sub.children, tile.NodeID)
	if !ok {
		return &structuralRemoval{workspaceID: tile.WorkspaceID, remove: sub.postOrder}
	}
	dest := sub.nodesByID[collapse.destID]
	plan := replacement(sub, dest, dest.NodeID)
	plan.promoted = collapse.siblingID
	plan.remove = append(plan.remove, collapse.siblingID)
	plan.remove = append(plan.remove, collapse.intermediates...)
	return plan
}

func (c *batchExecContext) loadSingleTabCleanupLeaf(ctx context.Context, row store.LayoutTab) (structuralSubtreeSnapshot, store.LayoutNode, bool, error) {
	sub, err := c.loadSubtreeForStructuralClose(ctx, row.WorkspaceID, row.TileID)
	if err != nil {
		return structuralSubtreeSnapshot{}, store.LayoutNode{}, false, err
	}
	tile := sub.nodesByID[row.TileID]
	if tile.Kind != pb.NodeKind_NODE_KIND_LEAF || len(sub.subtreeTabs) != 1 || sub.subtreeTabs[0].TabID != row.TabID || sub.subtreeTabs[0].TabType != row.TabType {
		return structuralSubtreeSnapshot{}, store.LayoutNode{}, false, nil
	}
	return sub, tile, true, nil
}

func (c *batchExecContext) prepareFloatingWindowCleanup(ctx context.Context, row store.LayoutTab, windowID string) (*structuralRemoval, error) {
	if windowID == "" || !validLayoutID(windowID) {
		return nil, nil
	}
	sub, tile, ok, err := c.loadSingleTabCleanupLeaf(ctx, row)
	if err != nil || !ok {
		return nil, err
	}
	window, err := c.tx.Layout().GetFloatingWindow(ctx, c.input.Owner, windowID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if window.WorkspaceID != row.WorkspaceID || window.RootNodeID != row.TileID || tile.ParentID != "" {
		return nil, nil
	}
	return &structuralRemoval{workspaceID: row.WorkspaceID, windowID: windowID, remove: sub.postOrder}, nil
}

func (c *batchExecContext) prepareMainSplitCleanup(ctx context.Context, row store.LayoutTab, parentSplitID string) (*structuralRemoval, error) {
	if parentSplitID == "" {
		return nil, nil
	}
	sub, tile, ok, err := c.loadSingleTabCleanupLeaf(ctx, row)
	if err != nil || !ok {
		return nil, err
	}
	parent := sub.nodesByID[tile.ParentID]
	ws := c.lockedWorkspaces[row.WorkspaceID]
	if parent.Kind != pb.NodeKind_NODE_KIND_SPLIT || parent.NodeID != parentSplitID || len(sub.children[parent.NodeID]) < 2 || !isAncestor(sub.nodesByID, ws.RootNodeID, row.TileID) {
		return nil, nil
	}
	return removeTile(sub, tile), nil
}

// Verify emptiness before a cascading delete. This also covers a promoted sibling.
func (c *batchExecContext) removeEmptyNodes(ctx context.Context, plan *structuralRemoval, effects *pb.LayoutEffects) error {
	if len(plan.remove) == 0 {
		return nil
	}
	ls, owner := c.tx.Layout(), c.input.Owner
	tabs, err := ls.ListTabsByWorkspace(ctx, owner, plan.workspaceID)
	if err != nil {
		return err
	}
	removed := make(map[string]bool, len(plan.remove))
	for _, id := range plan.remove {
		removed[id] = true
	}
	for _, row := range tabs {
		if removed[row.TileID] {
			return errors.New("the source still contains tabs after the move")
		}
	}
	if plan.windowID != "" {
		if err := ls.DeleteFloatingWindow(ctx, owner, plan.windowID); err != nil {
			return err
		}
		effects.RemovedWindowIds = []string{plan.windowID}
	}
	if err := ls.DeleteNodesByIDs(ctx, owner, plan.remove); err != nil {
		return err
	}
	effects.RemovedNodeIds = slices.Sorted(slices.Values(plan.remove))
	return nil
}

func (c *batchExecContext) finishRemoval(ctx context.Context, plan *structuralRemoval, out cmdOutcome) (cmdOutcome, error) {
	return c.finishRemovalWithMigration(ctx, plan, nil, "", out)
}

func (c *batchExecContext) finishRemovalWithMigration(ctx context.Context, plan *structuralRemoval, tabs []store.LayoutTab, target string, out cmdOutcome) (cmdOutcome, error) {
	effects := out.effects
	if effects == nil {
		effects = &pb.LayoutEffects{}
		out.effects = effects
	}
	if target != "" {
		effects.DestinationTileId = target
	}
	// Create a grid replacement before repointing its tabs. For a split,
	// repoint the sibling separately so it retains its original ranks.
	if plan.leaf != nil {
		leaf := *plan.leaf
		leaf.UserID, leaf.LeafRev = c.input.Owner, c.newRev
		if err := c.tx.Layout().UpsertNode(ctx, leaf); err != nil {
			return cmdOutcome{}, err
		}
		if plan.promoted != "" {
			if err := c.tx.Layout().RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
				UserID: c.input.Owner, FromTileIDs: []string{plan.promoted}, ToWorkspaceID: plan.workspaceID, ToTileID: leaf.NodeID, UpdatedRev: c.newRev,
			}); err != nil {
				return cmdOutcome{}, err
			}
			effects.Promotions = []*pb.TilePromotion{{FromTileId: plan.promoted, ToTileId: leaf.NodeID}}
			if effects.DestinationTileId == plan.promoted {
				effects.DestinationTileId = leaf.NodeID
			}
		}
	}
	if target != "" {
		fromTileIDs := distinctSourceTiles(tabs, effects.DestinationTileId)
		if len(fromTileIDs) > 0 {
			if err := c.tx.Layout().RepointTabsTileBulk(ctx, store.RepointTabsTileBulkParams{
				UserID: c.input.Owner, FromTileIDs: fromTileIDs, ToWorkspaceID: plan.workspaceID, ToTileID: effects.DestinationTileId, UpdatedRev: c.newRev,
			}); err != nil {
				return cmdOutcome{}, err
			}
		}
	}
	return out, c.removeEmptyNodes(ctx, plan, effects)
}

func distinctSourceTiles(tabs []store.LayoutTab, destTileID string) []string {
	if len(tabs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tabs))
	out := make([]string, 0, len(tabs))
	for _, row := range tabs {
		if row.TileID == destTileID {
			continue
		}
		if _, ok := seen[row.TileID]; ok {
			continue
		}
		seen[row.TileID] = struct{}{}
		out = append(out, row.TileID)
	}
	slices.Sort(out)
	return out
}

func matchesReview(sub structuralSubtreeSnapshot, leaves []*pb.ReviewedLeaf) bool {
	expected := make(map[string]map[string]pb.TabType)
	for id := range sub.subtree {
		if sub.nodesByID[id].Kind == pb.NodeKind_NODE_KIND_LEAF {
			expected[id] = make(map[string]pb.TabType)
		}
	}
	if len(expected) == 0 || len(leaves) != len(expected) {
		return false
	}
	for _, row := range sub.subtreeTabs {
		byID := expected[row.TileID]
		if byID == nil {
			return false
		}
		byID[row.TabID] = row.TabType
	}
	for _, leaf := range leaves {
		byID, ok := expected[leaf.GetTileId()]
		if !ok || len(byID) != len(leaf.Tabs) {
			return false
		}
		for _, tab := range leaf.Tabs {
			if tab.GetTabType() == 0 || byID[tab.TabId] != tab.TabType {
				return false
			}
			delete(byID, tab.TabId)
		}
		delete(expected, leaf.TileId)
	}
	return true
}

func (c *batchExecContext) execMoveTabsAndClose(ctx context.Context, cmd *pb.MoveTabsAndCloseCommand) (cmdOutcome, error) {
	ws, reason, msg, err := c.checkWorkspaceWritable(ctx, cmd.GetWorkspaceId())
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	target := cmd.GetTargetTileId()
	if !validLayoutID(target) {
		return orderChanged(), nil
	}
	root := cmd.GetTileId()
	switch cmd.GetSource().(type) {
	case *pb.MoveTabsAndCloseCommand_GridNodeId:
		root = cmd.GetGridNodeId()
	case *pb.MoveTabsAndCloseCommand_FloatingWindowId:
		window, err := c.tx.Layout().GetFloatingWindow(ctx, c.input.Owner, cmd.GetFloatingWindowId())
		if errors.Is(err, store.ErrNotFound) {
			return orderChanged(), nil
		}
		if err != nil {
			return cmdOutcome{}, err
		}
		if window.WorkspaceID != ws.ID {
			return orderChanged(), nil
		}
		root = window.RootNodeID
	}
	if !validLayoutID(root) {
		return orderChanged(), nil
	}
	sub, err := c.loadSubtreeForStructuralClose(ctx, ws.ID, root)
	if err != nil {
		return cmdOutcome{}, err
	}
	node, ok := sub.nodesByID[root]
	if !ok || !matchesReview(sub, cmd.Leaves) {
		return orderChanged(), nil
	}
	var plan *structuralRemoval
	if cmd.GetGridNodeId() != "" {
		plan, _, err = c.planGridReplacement(ctx, sub, node, target)
		if err != nil {
			return cmdOutcome{}, err
		}
		if plan == nil {
			return orderChanged(), nil
		}
	} else {
		if sub.subtree[target] || sub.nodesByID[target].Kind != pb.NodeKind_NODE_KIND_LEAF {
			return orderChanged(), nil
		}
		if cmd.GetFloatingWindowId() != "" {
			plan = &structuralRemoval{workspaceID: ws.ID, windowID: cmd.GetFloatingWindowId(), remove: sub.postOrder}
		} else {
			if node.Kind != pb.NodeKind_NODE_KIND_LEAF || sub.nodesByID[node.ParentID].Kind != pb.NodeKind_NODE_KIND_SPLIT || len(sub.children[node.ParentID]) < 2 {
				return orderChanged(), nil
			}
			plan = removeTile(sub, node)
		}
	}
	return c.finishRemovalWithMigration(ctx, plan, sub.subtreeTabs, target, cmdOutcome{})
}
