package cmd

import (
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
)

func runTileSplit(inv *cli.Invocation) (any, error) {
	direction := stringFlag(inv, "direction")
	dirEnum, ok := parseSplitDirection(direction)
	if !ok {
		return nil, cli.Usagef("--direction must be horizontal|vertical")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lc, _, tileID, err := s.openTile(inv.Arg("tile"))
	if err != nil {
		return nil, err
	}
	kind := lc.bs.State.Nodes[tileID].GetKind()
	if kind != leapmuxv1.NodeKind_NODE_KIND_LEAF && kind != leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED {
		return nil, cli.Usagef("tile %s is a %s node; only leaf tiles can be split", tileID, kindLabel(kind))
	}
	childA := id.Generate()
	childB := id.Generate()
	if err := lc.submitCommands(cmdSplitTile(tileID, dirEnum, childA, childB, []float64{0.5, 0.5})); err != nil {
		return nil, err
	}
	return tileSplitResult{
		SplitTileID:                tileID,
		LeafTileWithExistingTabsID: childA,
		LeafTileWithEmptyTabsID:    childB,
	}, nil
}

type tileSplitResult struct {
	SplitTileID                string `json:"split_tile_id"`
	LeafTileWithExistingTabsID string `json:"leaf_tile_with_existing_tabs_id"`
	LeafTileWithEmptyTabsID    string `json:"leaf_tile_with_empty_tabs_id"`
}

func (r tileSplitResult) QuietLines() []string {
	if r.LeafTileWithEmptyTabsID == "" {
		return nil
	}
	return []string{r.LeafTileWithEmptyTabsID}
}

func runTileClose(inv *cli.Invocation) (any, error) {
	allowSelf := boolFlag(inv, allowSelfFlag)
	allowBusy := boolFlag(inv, "allow-busy")
	withTabs := stringFlag(inv, "with-tabs")
	recursive := boolFlag(inv, "recursive")
	policy, err := parseWithTabsPolicy(withTabs)
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lc, _, tileID, err := s.openTile(inv.Arg("tile"))
	if err != nil {
		return nil, err
	}

	tileRec := lc.bs.State.Nodes[tileID]
	kind := tileRec.GetKind()
	isLeaf := kind == leapmuxv1.NodeKind_NODE_KIND_LEAF || kind == leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED

	if kind == leapmuxv1.NodeKind_NODE_KIND_GRID {
		return nil, cli.Usagef("tile %s is a grid", tileID).
			WithHint(`run "leapmux tile remove-grid %s" to remove it, with --with-tabs close or move when the grid has tabs`, tileID)
	}
	if !isLeaf && !recursive {
		return nil, cli.Usagef("tile %s is a %s node, not a leaf; use `tile close --recursive` to cascade-close the subtree",
			tileID, kindLabel(kind))
	}
	if parentID, ok := isGridCell(lc.bs.State, tileID); ok {
		return nil, cli.Usagef("tile %s is a cell of grid %s; closing one cell would leave a hole that nothing can fill", tileID, parentID).
			WithHint(`close the tabs on the cell with "leapmux tab close", or remove the whole grid with "leapmux tile remove-grid %s"`, parentID)
	}

	_, enclosingRootID, _ := nodeRootFromState(lc.bs.State, tileID)

	var tabsAffected []layoutTabRef
	if recursive {
		tabsAffected = tabsInSubtree(lc.bs.State, tileID)
	} else {
		tabsAffected = tabsOnTile(lc.bs.State, tileID)
	}

	if len(tabsAffected) > 0 && policy == withTabsUnspecified {
		return nil, cli.Usagef("tile %s has %d live tab(s); pass --with-tabs=close to tombstone them or --with-tabs=move to migrate them to the heir tile",
			tileID, len(tabsAffected))
	}

	topology := freezeTabClose(lc.bs.State, tabsAffected)

	var review bulkTabCloseReview
	if policy != withTabsMove {
		if err := checkNoPinnedTabs(lc.bs.State, topology.all()); err != nil {
			return nil, err
		}
		if err := guardLayoutClose("tile "+tileID, topology.all(), allowSelf); err != nil {
			return nil, err
		}
		if review, err = guardBulkCloseTabs(inv.Printer, lc, topology.ordinary, allowBusy, false); err != nil {
			return nil, err
		}
	}

	keepRoot := tileID == enclosingRootID
	migrateTo := ""
	heirID := ""
	if policy == withTabsMove && len(tabsAffected) > 0 {
		if recursive && keepRoot {
			migrateTo = tileID
			heirID = tileID
		} else {
			migrateTo = findHeirTileID(lc.bs.State, tileID, enclosingRootID)
			if migrateTo == "" {
				return nil, cli.Usagef("no heir tile available for the tabs on %s; pass --with-tabs=close instead", tileID)
			}
			heirID = migrateTo
			if sibID, destID, collapses := findInverseSplitCollapse(lc.bs.State, tileID); collapses && heirID == sibID {
				heirID = destID
			}
		}
	}

	closeSpec := &leapmuxv1.CloseTileCommand{
		TileId:    tileID,
		Recursive: recursive,
	}
	if migrateTo != "" {
		closeSpec.MigrateTabsToTileId = &migrateTo
	}
	if policy != withTabsMove {
		closeSpec.TabGuards = topology.guards
		closeSpec.ExpectedPhysicalTabs = tabIdentities(tabsAffected)
		closeSpec.EnforceExpectedPhysicalTabs = true
		closeSpec.AdditionalCloseTabs = topology.additionalCloseIdents(tabsAffected)
	}

	cleanup, err := submitTilePolicyCommand(lc, policy, topology, cmdCloseTile(closeSpec), review.BusyOverride)
	if err != nil {
		return nil, err
	}
	out := tileCloseResult{
		TileID: tileID,
	}
	switch policy {
	case withTabsClose:
		out.TabsClosed = len(topology.all())
	case withTabsMove:
		out.TabsMoved = len(tabsAffected)
		out.HeirTileID = heirID
	default:
	}
	out.WorkerCleanup = cleanup
	out.bulkTabCloseReview = review
	return out, nil
}

type tileCloseResult struct {
	bulkTabCloseReview
	WorkerCleanup []*tabCloseResult `json:"worker_cleanup,omitempty"`
	TileID        string            `json:"tile_id"`
	TabsClosed    int               `json:"tabs_closed"`
	TabsMoved     int               `json:"tabs_moved"`
	HeirTileID    string            `json:"heir_tile_id,omitempty"`
}

func (r tileCloseResult) QuietLines() []string { return []string{r.TileID} }

type tileMakeGridResult struct {
	GridTileID                 string   `json:"grid_tile_id"`
	Rows                       int      `json:"rows"`
	Cols                       int      `json:"cols"`
	LeafTileIDs                []string `json:"leaf_tile_ids"`
	LeafTileWithExistingTabsID string   `json:"leaf_tile_with_existing_tabs_id"`
	TabsMoved                  int      `json:"tabs_moved"`
}

// QuietLines prints the cells, one per line in row-major order: a script makes a grid to put
// something in each cell. The first cell holds the tabs of the tile that became the grid.
func (r tileMakeGridResult) QuietLines() []string { return r.LeafTileIDs }

type tileRemoveGridResult struct {
	bulkTabCloseReview
	WorkerCleanup []*tabCloseResult `json:"worker_cleanup,omitempty"`
	GridTileID    string            `json:"grid_tile_id"`
	TabsClosed    int               `json:"tabs_closed"`
	TabsMoved     int               `json:"tabs_moved"`
	LeafTileID    string            `json:"leaf_tile_id,omitempty"`
}

func (r tileRemoveGridResult) QuietLines() []string {
	if r.LeafTileID != "" {
		return []string{r.LeafTileID}
	}
	return []string{r.GridTileID}
}

type withTabsPolicy int

const (
	withTabsUnspecified withTabsPolicy = iota
	withTabsClose
	withTabsMove
)

var withTabsPolicyMap = map[string]withTabsPolicy{
	"close": withTabsClose,
	"move":  withTabsMove,
}

func parseWithTabsPolicy(s string) (withTabsPolicy, error) {
	if s == "" {
		return withTabsUnspecified, nil
	}
	v, ok := withTabsPolicyMap[s]
	if !ok {
		return withTabsUnspecified, cli.Usagef(`--with-tabs must be "close" or "move"; got %q`, s)
	}
	return v, nil
}

func isGridCell(state *layoutSnapshot, nodeID string) (gridID string, ok bool) {
	rec := state.Nodes[nodeID]
	if rec == nil {
		return "", false
	}
	kind := rec.GetKind()
	if kind != leapmuxv1.NodeKind_NODE_KIND_LEAF && kind != leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED {
		return "", false
	}
	parentID := rec.GetParentId()
	if parentID == "" {
		return "", false
	}
	parent := state.Nodes[parentID]
	if parent == nil || parent.GetKind() != leapmuxv1.NodeKind_NODE_KIND_GRID {
		return "", false
	}
	return parentID, true
}

func runTileMakeGrid(inv *cli.Invocation) (any, error) {
	rows, err := inv.Command.Flags().GetInt("rows")
	if err != nil {
		return nil, err
	}
	cols, err := inv.Command.Flags().GetInt("cols")
	if err != nil {
		return nil, err
	}
	if rows < 1 || rows > maxGridDimension || cols < 1 || cols > maxGridDimension {
		return nil, cli.Usagef("--rows and --cols must be in [1, %d]", maxGridDimension)
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lc, _, tileID, err := s.openTile(inv.Arg("tile"))
	if err != nil {
		return nil, err
	}

	kind := lc.bs.State.Nodes[tileID].GetKind()
	if kind != leapmuxv1.NodeKind_NODE_KIND_LEAF && kind != leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED {
		return nil, cli.Usagef("tile %s is a %s node; only leaf tiles can be converted to a grid", tileID, kindLabel(kind))
	}

	tabsOnLeaf := tabsOnTile(lc.bs.State, tileID)
	rowRatios := equalRatios(rows)
	colRatios := equalRatios(cols)
	cells := make([]*leapmuxv1.GridCellSeed, 0, rows*cols)
	cellTileIDs := make([]string, 0, rows*cols)
	for r := range rows {
		for c := range cols {
			cellID := id.Generate()
			cellTileIDs = append(cellTileIDs, cellID)
			cells = append(cells, &leapmuxv1.GridCellSeed{
				NodeId:   cellID,
				Position: gridCellPosition(r, c),
			})
		}
	}
	if err := lc.submitCommands(cmdMakeGrid(tileID, uint32(rows), uint32(cols), cells, rowRatios, colRatios)); err != nil {
		return nil, err
	}

	return tileMakeGridResult{
		GridTileID:                 tileID,
		Rows:                       rows,
		Cols:                       cols,
		LeafTileIDs:                cellTileIDs,
		LeafTileWithExistingTabsID: cellTileIDs[0],
		TabsMoved:                  len(tabsOnLeaf),
	}, nil
}

func runTileRemoveGrid(inv *cli.Invocation) (any, error) {
	allowSelf := boolFlag(inv, allowSelfFlag)
	allowBusy := boolFlag(inv, "allow-busy")
	withTabs := stringFlag(inv, "with-tabs")
	policy, err := parseWithTabsPolicy(withTabs)
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lc, _, gridID, err := s.openTile(inv.Arg("tile"))
	if err != nil {
		return nil, err
	}
	if err := preflightTileKind(lc.bs.State, gridID, leapmuxv1.NodeKind_NODE_KIND_GRID, "remove-grid", "GRID", ""); err != nil {
		return nil, err
	}
	gridRec := lc.bs.State.Nodes[gridID]
	tabsInSub := tabsInSubtree(lc.bs.State, gridID)

	if len(tabsInSub) > 0 && policy == withTabsUnspecified {
		return nil, cli.Usagef("grid %s has %d live tab(s); pass --with-tabs=close to tombstone them or --with-tabs=move to collapse the grid back to a single tile with the tabs preserved",
			gridID, len(tabsInSub))
	}

	topology := freezeTabClose(lc.bs.State, tabsInSub)

	var review bulkTabCloseReview
	if policy != withTabsMove {
		if err := checkNoPinnedTabs(lc.bs.State, topology.all()); err != nil {
			return nil, err
		}
		if err := guardLayoutClose("grid "+gridID, topology.all(), allowSelf); err != nil {
			return nil, err
		}
		if review, err = guardBulkCloseTabs(inv.Printer, lc, topology.ordinary, allowBusy, false); err != nil {
			return nil, err
		}
	}

	isRoot := gridRec.GetParentId() == ""
	out := tileRemoveGridResult{GridTileID: gridID}
	var cmd *leapmuxv1.LayoutCommand

	switch policy {
	case withTabsMove:
		newLeaf := ""
		migrateLeaf := gridID
		if isRoot {
			out.LeafTileID = gridID
		} else {
			newLeaf = id.Generate()
			migrateLeaf = newLeaf
			out.LeafTileID = newLeaf
		}
		cmd = cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
			GridNodeId:          gridID,
			ReplacementLeafId:   newLeaf,
			MigrateTabsToLeafId: migrateLeaf,
		})
		out.TabsMoved = len(tabsInSub)

	default:
		out.TabsClosed = len(topology.all())
		if isRoot {
			cmd = cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
				GridNodeId:                  gridID,
				TabGuards:                   topology.guards,
				ExpectedPhysicalTabs:        tabIdentities(tabsInSub),
				EnforceExpectedPhysicalTabs: true,
				AdditionalCloseTabs:         topology.additionalCloseIdents(tabsInSub),
			})
		} else {
			// Non-root grid close with no replacement leaf uses CloseTileCommand{recursive: true}.
			cmd = cmdCloseTile(&leapmuxv1.CloseTileCommand{
				TileId:                      gridID,
				Recursive:                   true,
				TabGuards:                   topology.guards,
				ExpectedPhysicalTabs:        tabIdentities(tabsInSub),
				EnforceExpectedPhysicalTabs: true,
				AdditionalCloseTabs:         topology.additionalCloseIdents(tabsInSub),
			})
		}
	}

	cleanup, err := submitTilePolicyCommand(lc, policy, topology, cmd, review.BusyOverride)
	if err != nil {
		return nil, err
	}
	out.WorkerCleanup = cleanup
	out.bulkTabCloseReview = review
	return out, nil
}

func submitTilePolicyCommand(lc *layoutCall, policy withTabsPolicy, topology tabCloseTopology, cmd *leapmuxv1.LayoutCommand, busyOverride bool) ([]*tabCloseResult, error) {
	if policy == withTabsMove {
		return nil, lc.submitCommands(cmd)
	}
	return submitStructuralTabClose(lc, topology, cmd, busyOverride)
}

type tileSwapResult struct {
	TileA       string `json:"tile_a"`
	TileB       string `json:"tile_b"`
	WorkspaceID string `json:"workspace_id"`
	ReissuedIDs bool   `json:"reissued_ids"`
}

func (r tileSwapResult) QuietLines() []string { return []string{r.TileA, r.TileB} }

func runTileSwap(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	lc, wsA, tileA, err := s.openTile(inv.Arg("tile-a"))
	if err != nil {
		return nil, err
	}
	tileB, err := s.resolveSecondTile(lc.bs.State, wsA, inv.Arg("tile-b"))
	if err != nil {
		return nil, err
	}
	if tileA == tileB {
		return nil, cli.Usagef("cannot swap tile %s with itself", tileA)
	}

	var lastErr error
	for attempt := range layoutSetMaxAttempts {
		if attempt > 0 {
			bs, berr := layoutBootstrap(lc.ctx, lc.c, []string{wsA})
			if berr != nil {
				return nil, berr
			}
			lc.bs = bs
		}
		if err := preflightTile(lc.bs.State, wsA, tileA); err != nil {
			return nil, err
		}
		if err := preflightTile(lc.bs.State, wsA, tileB); err != nil {
			return nil, err
		}
		nodeA := lc.bs.State.Nodes[tileA]
		nodeB := lc.bs.State.Nodes[tileB]
		if nodeA.GetParentId() == "" || nodeB.GetParentId() == "" {
			return nil, cli.Newf(cli.CodeConflict, "cannot swap a workspace root tile")
		}
		if isTileAncestor(lc.bs.State, tileA, tileB) || isTileAncestor(lc.bs.State, tileB, tileA) {
			return nil, cli.Newf(cli.CodeConflict, "cannot swap a tile with one of its descendants")
		}

		committed, reason, submitErr := lc.trySubmitCommands(&leapmuxv1.LayoutCommand{
			Kind: &leapmuxv1.LayoutCommand_SwapTiles{
				SwapTiles: &leapmuxv1.SwapTilesCommand{TileAId: tileA, TileBId: tileB},
			},
		})
		if committed {
			return tileSwapResult{
				TileA:       tileA,
				TileB:       tileB,
				WorkspaceID: wsA,
				ReissuedIDs: false,
			}, nil
		}
		lastErr = submitErr
		if reason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID {
			return nil, submitErr
		}
	}
	return nil, cli.Newf(cli.CodeConflict, "another client changed the layout during each of %d attempts (last Hub error: %v)", layoutSetMaxAttempts, lastErr).
		WithHint("run the same tile swap again")
}

func (s *session) resolveSecondTile(state *layoutSnapshot, wsID, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if exact := resolve.ExplicitID(resolve.KindTile, trimmed); exact != "" {
		return exact, nil
	}
	if trimmed != "" &&
		trimmed != resolve.SelfTarget &&
		!strings.HasPrefix(trimmed, "id:") &&
		!strings.HasPrefix(trimmed, "title:") &&
		!strings.HasPrefix(trimmed, "name:") &&
		len(trimmed) >= resolve.MinPrefixLength {
		tileID, ok, err := lookupTileInState(state, wsID, trimmed)
		if err != nil {
			return "", err
		}
		if ok {
			return tileID, nil
		}
	}
	target, err := s.resolveOne(resolve.KindTile, raw)
	if err != nil {
		return "", err
	}
	return target.ID, nil
}

func isTileAncestor(state *layoutSnapshot, ancestor, descendant string) bool {
	seen := map[string]bool{}
	cur := descendant
	for cur != "" && !seen[cur] {
		seen[cur] = true
		n := state.Nodes[cur]
		if n == nil {
			return false
		}
		p := n.GetParentId()
		if p == ancestor {
			return true
		}
		cur = p
	}
	return false
}

func completeSwapTiles(cmd *cobra.Command, _ cli.ArgSpec, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeTargetsOfKind(cmd, resolve.KindTile, toComplete, true)
}
