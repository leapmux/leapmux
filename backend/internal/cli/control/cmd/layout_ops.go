package cmd

import (
	"fmt"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const maxGridDimension = 20

func equalRatios(n int) []float64 {
	if n <= 0 {
		return nil
	}
	out := make([]float64, n)
	share := 1.0 / float64(n)
	for i := range out {
		out[i] = share
	}
	return out
}

func gridCellPosition(row, col int) string {
	return fmt.Sprintf("%d,%d", row, col)
}

func tabsOnTile(state *layoutSnapshot, tileID string) []layoutTabRef {
	if state == nil || tileID == "" {
		return nil
	}
	var rows []*leapmuxv1.LayoutTabRecord
	for _, tab := range state.Tabs {
		if tab.GetTileId() == tileID {
			rows = append(rows, tab)
		}
	}
	slices.SortFunc(rows, func(a, b *leapmuxv1.LayoutTabRecord) int {
		if a.GetPosition() != b.GetPosition() {
			if a.GetPosition() < b.GetPosition() {
				return -1
			}
			return 1
		}
		if a.GetTab().GetTabId() < b.GetTab().GetTabId() {
			return -1
		}
		if a.GetTab().GetTabId() > b.GetTab().GetTabId() {
			return 1
		}
		return 0
	})
	out := make([]layoutTabRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, refForTab(r))
	}
	return out
}

// findHeirTileID finds the nearest surviving leaf sibling (preferring left/up
// sibling, else right/down sibling, walking up ancestors within enclosingRootID).
func findHeirTileID(state *layoutSnapshot, closingTileID, enclosingRootID string) string {
	if state == nil || closingTileID == "" {
		return ""
	}
	cur := closingTileID
	seen := make(map[string]bool)
	for cur != "" && cur != enclosingRootID && !seen[cur] {
		seen[cur] = true
		node := state.Nodes[cur]
		if node == nil || node.GetParentId() == "" {
			return ""
		}
		parentID := node.GetParentId()
		siblings := state.Children[parentID]
		idx := slices.Index(siblings, cur)
		if idx >= 0 {
			var adj string
			if idx > 0 {
				adj = siblings[idx-1]
			} else if idx+1 < len(siblings) {
				adj = siblings[idx+1]
			}
			if adj != "" {
				if leaf := firstLiveLeaf(state, adj); leaf != "" {
					return leaf
				}
			}
		}
		cur = parentID
	}
	return ""
}

// LayoutCommand builders and LayoutStateSnapshot traversal helpers shared across
// CLI layout, tile, window, tab, file, and workspace commands.

func cmdSplitTile(tileID string, dir leapmuxv1.SplitDirection, childAID, childBID string, ratios []float64) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SplitTile{
			SplitTile: &leapmuxv1.SplitTileCommand{
				TileId:    tileID,
				Direction: dir,
				ChildAId:  childAID,
				ChildBId:  childBID,
				Ratios:    slices.Clone(ratios),
			},
		},
	}
}

func cmdMakeGrid(tileID string, rows, cols uint32, cells []*leapmuxv1.GridCellSeed, rowRatios, colRatios []float64) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_MakeGrid{
			MakeGrid: &leapmuxv1.MakeGridCommand{
				TileId:    tileID,
				Rows:      rows,
				Cols:      cols,
				Cells:     cells,
				RowRatios: slices.Clone(rowRatios),
				ColRatios: slices.Clone(colRatios),
			},
		},
	}
}

func cmdCloseTile(cmd *leapmuxv1.CloseTileCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTile{CloseTile: cmd},
	}
}

func cmdUpdateSplitRatios(nodeID string, ratios []float64) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_UpdateSplitRatios{
			UpdateSplitRatios: &leapmuxv1.UpdateSplitRatiosCommand{
				NodeId: nodeID,
				Ratios: slices.Clone(ratios),
			},
		},
	}
}

func cmdUpdateGridRatios(nodeID string, rowRatios, colRatios []float64) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_UpdateGridRatios{
			UpdateGridRatios: &leapmuxv1.UpdateGridRatiosCommand{
				NodeId:    nodeID,
				RowRatios: slices.Clone(rowRatios),
				ColRatios: slices.Clone(colRatios),
			},
		},
	}
}

func cmdReplaceGridWithLeaf(cmd *leapmuxv1.ReplaceGridWithLeafCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_ReplaceGridWithLeaf{ReplaceGridWithLeaf: cmd},
	}
}

func cmdSwapTiles(tileAID, tileBID string) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SwapTiles{
			SwapTiles: &leapmuxv1.SwapTilesCommand{
				TileAId: tileAID,
				TileBId: tileBID,
			},
		},
	}
}

func cmdRewriteWorkspaceLayout(cmd *leapmuxv1.RewriteWorkspaceLayoutCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{RewriteWorkspaceLayout: cmd},
	}
}

func cmdAddFloatingWindow(cmd *leapmuxv1.AddFloatingWindowCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{AddFloatingWindow: cmd},
	}
}

func cmdUpdateFloatingWindow(cmd *leapmuxv1.UpdateFloatingWindowCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_UpdateFloatingWindow{UpdateFloatingWindow: cmd},
	}
}

func cmdCloseFloatingWindow(cmd *leapmuxv1.CloseFloatingWindowCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{CloseFloatingWindow: cmd},
	}
}

func cmdMoveTab(tab *leapmuxv1.TabIdent, targetTileID, position string, clearSeparatedParents bool) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_MoveTab{
			MoveTab: &leapmuxv1.MoveTabCommand{
				Tab:                   tab,
				TargetTileId:          targetTileID,
				Position:              position,
				ClearSeparatedParents: clearSeparatedParents,
			},
		},
	}
}

func cmdSetTabParent(tab *leapmuxv1.TabIdent, parentTabID string) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabParent{
			SetTabParent: &leapmuxv1.SetTabParentCommand{
				Tab:         tab,
				ParentTabId: parentTabID,
			},
		},
	}
}

func cmdSetTabPresentation(cmd *leapmuxv1.SetTabPresentationCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabPresentation{SetTabPresentation: cmd},
	}
}

func cmdCloseTabs(cmd *leapmuxv1.CloseTabsCommand) *leapmuxv1.LayoutCommand {
	return &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: cmd},
	}
}

// projectLayoutNode reads the live subtree rooted at nodeID in display order.
func projectLayoutNode(state *layoutSnapshot, nodeID string) *layoutNode {
	if state == nil || nodeID == "" {
		return nil
	}
	record := state.Nodes[nodeID]
	if record == nil {
		return nil
	}
	kind := record.GetKind()
	node := &layoutNode{NodeID: nodeID, Kind: enumToken(kind)}
	switch kind {
	case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
		node.Direction = enumToken(record.GetDirection())
		node.Ratios = slices.Clone(record.GetRatios())
	case leapmuxv1.NodeKind_NODE_KIND_GRID:
		node.Rows = record.GetGridRows()
		node.Cols = record.GetGridCols()
		node.RowRatios = slices.Clone(record.GetRowRatios())
		node.ColRatios = slices.Clone(record.GetColRatios())
	case leapmuxv1.NodeKind_NODE_KIND_LEAF, leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED:
	}
	for _, childID := range state.Children[nodeID] {
		child := projectLayoutNode(state, childID)
		if child == nil && kind == leapmuxv1.NodeKind_NODE_KIND_GRID {
			child = &layoutNode{Kind: enumToken(leapmuxv1.NodeKind_NODE_KIND_LEAF)}
		}
		if child != nil {
			node.Children = append(node.Children, child)
		}
	}
	switch kind {
	case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
		switch len(node.Children) {
		case 0:
			return &layoutNode{Kind: enumToken(leapmuxv1.NodeKind_NODE_KIND_LEAF)}
		case 1:
			return node.Children[0]
		}
		node.Ratios = ratiosForLayoutSize(node.Ratios, len(node.Children))
	case leapmuxv1.NodeKind_NODE_KIND_GRID:
		if len(node.Children) > 0 {
			node.RowRatios = ratiosForLayoutSize(node.RowRatios, int(node.Rows))
			node.ColRatios = ratiosForLayoutSize(node.ColRatios, int(node.Cols))
		}
	case leapmuxv1.NodeKind_NODE_KIND_LEAF, leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED:
	}
	return node
}

// firstLiveLeaf walks the subtree rooted at rootNodeID and returns the ID of
// the first live leaf in depth-first display order.
func firstLiveLeaf(state *layoutSnapshot, rootNodeID string) string {
	if state == nil || rootNodeID == "" {
		return ""
	}
	visited := make(map[string]bool)
	var walk func(string) string
	walk = func(id string) string {
		if id == "" || visited[id] {
			return ""
		}
		visited[id] = true
		node := state.Nodes[id]
		if node == nil {
			return ""
		}
		if node.GetKind() == leapmuxv1.NodeKind_NODE_KIND_LEAF {
			return id
		}
		for _, childID := range state.Children[id] {
			if leaf := walk(childID); leaf != "" {
				return leaf
			}
		}
		return ""
	}
	return walk(rootNodeID)
}

// findNodeRoot walks node parents until a workspace root or floating-window
// root matches. Returns ("", "", false) when the chain does not end at a known root.
func findNodeRoot(state *layoutSnapshot, nodeID string) (workspaceID, rootNodeID string, isFloating bool) {
	if state == nil || nodeID == "" {
		return "", "", false
	}
	wsByRoot := make(map[string]string, len(state.Workspaces))
	for wsID, ws := range state.Workspaces {
		if ws.GetRootNodeId() != "" {
			wsByRoot[ws.GetRootNodeId()] = wsID
		}
	}
	fwByRoot := make(map[string]string, len(state.FloatingWindows))
	for _, fw := range state.FloatingWindows {
		if fw.GetRootNodeId() != "" {
			fwByRoot[fw.GetRootNodeId()] = fw.GetWorkspaceId()
		}
	}
	seen := make(map[string]bool)
	cur := nodeID
	for cur != "" && !seen[cur] {
		seen[cur] = true
		if wsID, ok := wsByRoot[cur]; ok {
			return wsID, cur, false
		}
		if wsID, ok := fwByRoot[cur]; ok {
			return wsID, cur, true
		}
		node := state.Nodes[cur]
		if node == nil {
			return "", "", false
		}
		cur = node.GetParentId()
	}
	return "", "", false
}

// collectSubtreeNodeIDs returns nodeID and all its descendant node IDs.
func collectSubtreeNodeIDs(state *layoutSnapshot, rootID string) map[string]bool {
	out := make(map[string]bool)
	if state == nil || rootID == "" {
		return out
	}
	queue := []string{rootID}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		if out[id] || state.Nodes[id] == nil {
			continue
		}
		out[id] = true
		queue = append(queue, state.Children[id]...)
	}
	return out
}

// tabsInSubtree returns all live tabs anchored to nodeID or any of its
// descendants, sorted by (tileID, position, tabID).
func tabsInSubtree(state *layoutSnapshot, rootID string) []layoutTabRef {
	subtree := collectSubtreeNodeIDs(state, rootID)
	var rows []*leapmuxv1.LayoutTabRecord
	for _, tab := range state.Tabs {
		if subtree[tab.GetTileId()] {
			rows = append(rows, tab)
		}
	}
	slices.SortFunc(rows, func(a, b *leapmuxv1.LayoutTabRecord) int {
		if a.GetTileId() != b.GetTileId() {
			if a.GetTileId() < b.GetTileId() {
				return -1
			}
			return 1
		}
		if a.GetPosition() != b.GetPosition() {
			if a.GetPosition() < b.GetPosition() {
				return -1
			}
			return 1
		}
		if a.GetTab().GetTabId() < b.GetTab().GetTabId() {
			return -1
		}
		if a.GetTab().GetTabId() > b.GetTab().GetTabId() {
			return 1
		}
		return 0
	})
	out := make([]layoutTabRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, refForTab(r))
	}
	return out
}

// findInverseSplitCollapse detects when closing tileID collapses its 2-child
// SPLIT parent whose surviving sibling is a LEAF onto destID (the highest
// single-child ancestor SPLIT). Matches Hub layout.Engine and tileOps.ts.
func findInverseSplitCollapse(state *layoutSnapshot, tileID string) (siblingID, destID string, collapses bool) {
	if state == nil {
		return "", "", false
	}
	node := state.Nodes[tileID]
	if node == nil || node.GetParentId() == "" {
		return "", "", false
	}
	parent := state.Nodes[node.GetParentId()]
	if parent == nil || parent.GetKind() != leapmuxv1.NodeKind_NODE_KIND_SPLIT {
		return "", "", false
	}
	siblings := state.Children[parent.GetNodeId()]
	if len(siblings) != 2 {
		return "", "", false
	}
	sibID := siblings[0]
	if sibID == tileID {
		sibID = siblings[1]
	}
	sib := state.Nodes[sibID]
	if sib == nil || sib.GetKind() != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return "", "", false
	}
	dest := parent.GetNodeId()
	for {
		cur := state.Nodes[dest]
		if cur == nil || cur.GetParentId() == "" {
			break
		}
		anc := state.Nodes[cur.GetParentId()]
		if anc == nil || anc.GetKind() != leapmuxv1.NodeKind_NODE_KIND_SPLIT {
			break
		}
		if len(state.Children[anc.GetNodeId()]) != 1 {
			break
		}
		dest = anc.GetNodeId()
	}
	return sibID, dest, true
}
