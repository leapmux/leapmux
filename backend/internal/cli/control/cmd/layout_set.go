package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
)

func runLayoutSet(inv *cli.Invocation) (any, error) {
	target, err := readTargetTree(inv.Arg("file"), inv.Stdin)
	if err != nil {
		var cliErr *cli.Error
		if errors.As(err, &cliErr) {
			return nil, err
		}
		return nil, cli.Wrap(cli.CodeUsage, err, "")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ws, err := s.resolveExistingWorkspace(inv.Arg("workspace"))
	if err != nil {
		return nil, err
	}
	return s.submitLayoutSetWithRetry(ws.ID, target)
}

type layoutSetResult struct {
	WorkspaceID    string `json:"workspace_id"`
	RootNodeID     string `json:"root_node_id"`
	NewFirstLeafID string `json:"new_first_leaf_id"`
	OpsEmitted     int    `json:"ops_emitted"`
	Attempts       int    `json:"attempts"`
}

func (r *layoutSetResult) QuietLines() []string {
	if r == nil || r.RootNodeID == "" {
		return nil
	}
	return []string{r.RootNodeID}
}

const layoutSetMaxAttempts = 2

func submitLayoutRewriteWithRetry(
	lc *layoutCall,
	workspaceID string,
	target *layoutNode,
	floatingWindows []templateFloatingWindow,
) (tileMap map[string]string, firstLeaf string, err error) {
	tileMap, res, err := submitLayoutRewrite(lc, workspaceID, target, floatingWindows, true)
	if err != nil {
		return nil, "", err
	}
	return tileMap, res.NewFirstLeafID, nil
}

func (s *session) submitLayoutSetWithRetry(workspaceID string, target *layoutNode) (*layoutSetResult, error) {
	lc, err := s.openLayout(workspaceID)
	if err != nil {
		return nil, err
	}
	_, res, err := submitLayoutRewrite(lc, workspaceID, target, nil, false)
	return res, err
}

func submitLayoutRewrite(
	lc *layoutCall,
	workspaceID string,
	target *layoutNode,
	floatingWindows []templateFloatingWindow,
	replaceFloating bool,
) (map[string]string, *layoutSetResult, error) {
	var lastErr error
	for attempt := range layoutSetMaxAttempts {
		if attempt > 0 || lc.bs == nil {
			bs, err := layoutBootstrap(lc.ctx, lc.c, []string{workspaceID})
			if err != nil {
				return nil, nil, err
			}
			lc.bs = bs
		}
		rewriteCmd, rootID, firstLeaf, tileMap, nodeCount, berr := buildRewriteLayoutCommand(lc.bs, workspaceID, target, floatingWindows, replaceFloating)
		if berr != nil {
			return nil, nil, berr
		}
		committed, reason, submitErr := lc.trySubmitCommands(rewriteCmd)
		if committed {
			return tileMap, &layoutSetResult{
				WorkspaceID:    workspaceID,
				RootNodeID:     rootID,
				NewFirstLeafID: firstLeaf,
				OpsEmitted:     nodeCount,
				Attempts:       attempt + 1,
			}, nil
		}
		lastErr = submitErr
		if reason != leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID {
			return nil, nil, submitErr
		}
	}
	return nil, nil, cli.Newf(cli.CodeConflict, "another client changed the layout during each of %d attempts (last hub error: %v)", layoutSetMaxAttempts, lastErr).
		WithHint("run the same layout set again")
}

func buildRewriteLayoutCommand(
	bs *LayoutBootstrap,
	workspaceID string,
	target *layoutNode,
	floatingWindows []templateFloatingWindow,
	replaceFloating bool,
) (cmd *leapmuxv1.LayoutCommand, rootID, firstLeaf string, tileMap map[string]string, nodeCount int, err error) {
	rec := bs.State.Workspaces[workspaceID]
	if rec == nil || rec.GetRootNodeId() == "" {
		return nil, "", "", nil, 0, cli.Newf(cli.CodeConflict, "workspace has no root node yet")
	}
	rootID = rec.GetRootNodeId()
	tileMap = map[string]string{}

	nodes := []*leapmuxv1.LayoutNodeRecord{nodeRecordFor(workspaceID, rootID, "", "", target)}
	if !target.isLeaf() {
		var childRecords []*leapmuxv1.LayoutNodeRecord
		childRecords, firstLeaf = synthesizeNodeRecords(workspaceID, rootID, target, tileMap)
		nodes = append(nodes, childRecords...)
	} else {
		firstLeaf = rootID
		if target.TileRef != "" {
			tileMap[target.TileRef] = rootID
		}
	}

	var fwRecords []*leapmuxv1.LayoutFloatingWindowRecord
	if replaceFloating {
		for _, fw := range floatingWindows {
			winID := id.Generate()
			fwRootID := id.Generate()
			fwTree := fw.parsedTree
			nodes = append(nodes, nodeRecordFor(workspaceID, fwRootID, "", "", fwTree))
			if fwTree.isLeaf() {
				if fwTree.TileRef != "" {
					tileMap[fwTree.TileRef] = fwRootID
				}
			} else {
				childRecords, _ := synthesizeNodeRecords(workspaceID, fwRootID, fwTree, tileMap)
				nodes = append(nodes, childRecords...)
			}
			fwRecords = append(fwRecords, &leapmuxv1.LayoutFloatingWindowRecord{
				WindowId:    winID,
				WorkspaceId: workspaceID,
				RootNodeId:  fwRootID,
				X:           fw.X,
				Y:           fw.Y,
				Width:       fw.Width,
				Height:      fw.Height,
				Opacity:     fw.effectiveOpacity(),
			})
		}
	}

	replacedNodes := collectSubtreeNodeIDs(bs.State, rootID)
	if replaceFloating {
		for _, fw := range bs.State.FloatingWindows {
			if fw != nil && fw.GetWorkspaceId() == workspaceID && fw.GetRootNodeId() != "" {
				for nid := range collectSubtreeNodeIDs(bs.State, fw.GetRootNodeId()) {
					replacedNodes[nid] = true
				}
			}
		}
	}

	var placements []*leapmuxv1.TabPlacementTarget
	pos := lexorank.First()
	var mappedTabs []*leapmuxv1.LayoutTabRecord
	for _, t := range bs.State.Tabs {
		if t != nil && replacedNodes[t.GetTileId()] {
			mappedTabs = append(mappedTabs, t)
		}
	}
	for _, t := range mappedTabs {
		p := t.GetPosition()
		if p == "" {
			p = pos
			pos = lexorank.After(pos)
		}
		placements = append(placements, &leapmuxv1.TabPlacementTarget{
			Tab:      t.GetTab(),
			TileId:   firstLeaf,
			Position: p,
		})
	}

	cmd = &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_RewriteWorkspaceLayout{
			RewriteWorkspaceLayout: &leapmuxv1.RewriteWorkspaceLayoutCommand{
				WorkspaceId:            workspaceID,
				Nodes:                  nodes,
				FloatingWindows:        fwRecords,
				TabPlacements:          placements,
				ReplaceFloatingWindows: replaceFloating,
			},
		},
	}
	return cmd, rootID, firstLeaf, tileMap, len(nodes) + len(fwRecords) + len(placements), nil
}

func nodeRecordFor(workspaceID, nodeID, parentID, position string, target *layoutNode) *leapmuxv1.LayoutNodeRecord {
	kind := target.parsedKind()
	rec := &leapmuxv1.LayoutNodeRecord{
		NodeId:      nodeID,
		WorkspaceId: workspaceID,
		ParentId:    parentID,
		Position:    position,
		Kind:        kind,
	}
	switch kind {
	case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
		rec.Direction = target.parsedDirection()
		rec.Ratios = ratiosForLayoutSize(target.Ratios, len(target.Children))
	case leapmuxv1.NodeKind_NODE_KIND_GRID:
		rec.GridRows = target.Rows
		rec.GridCols = target.Cols
		rec.RowRatios = ratiosForLayoutSize(target.RowRatios, int(target.Rows))
		rec.ColRatios = ratiosForLayoutSize(target.ColRatios, int(target.Cols))
	case leapmuxv1.NodeKind_NODE_KIND_LEAF, leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED:
	}
	return rec
}

func synthesizeSubtreeRecords(workspaceID string, target *layoutNode, parentID, pos string, tileMap map[string]string) ([]*leapmuxv1.LayoutNodeRecord, string) {
	nodeID := id.Generate()
	records := []*leapmuxv1.LayoutNodeRecord{nodeRecordFor(workspaceID, nodeID, parentID, pos, target)}
	if target.isLeaf() {
		if tileMap != nil && target.TileRef != "" {
			tileMap[target.TileRef] = nodeID
		}
		return records, nodeID
	}
	childRecords, firstLeaf := synthesizeNodeRecords(workspaceID, nodeID, target, tileMap)
	records = append(records, childRecords...)
	return records, firstLeaf
}

func synthesizeNodeRecords(workspaceID, parentID string, parent *layoutNode, tileMap map[string]string) (records []*leapmuxv1.LayoutNodeRecord, firstLeaf string) {
	rank := lexorank.First()
	grid := parent.parsedKind() == leapmuxv1.NodeKind_NODE_KIND_GRID
	for index, child := range parent.Children {
		position := rank
		if grid {
			cols := int(parent.Cols)
			position = gridCellPosition(index/cols, index%cols)
		} else {
			rank = lexorank.After(rank)
		}
		childRecords, childFirst := synthesizeSubtreeRecords(workspaceID, child, parentID, position, tileMap)
		records = append(records, childRecords...)
		if firstLeaf == "" && childFirst != "" {
			firstLeaf = childFirst
		}
	}
	return records, firstLeaf
}

func (t *layoutNode) isLeaf() bool {
	return t != nil && t.parsedKind() == leapmuxv1.NodeKind_NODE_KIND_LEAF
}

func (t *layoutNode) parsedKind() leapmuxv1.NodeKind {
	if t == nil {
		return leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED
	}
	switch t.Kind {
	case "leaf":
		return leapmuxv1.NodeKind_NODE_KIND_LEAF
	case "split":
		return leapmuxv1.NodeKind_NODE_KIND_SPLIT
	case "grid":
		return leapmuxv1.NodeKind_NODE_KIND_GRID
	}
	return leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED
}

func (t *layoutNode) parsedDirection() leapmuxv1.SplitDirection {
	if t == nil {
		return leapmuxv1.SplitDirection_SPLIT_DIRECTION_UNSPECIFIED
	}
	dir, _ := parseSplitDirection(t.Direction)
	return dir
}

func readTargetTree(path string, stdin io.Reader) (*layoutNode, error) {
	if path == "" {
		path = "-"
	}
	data, err := readFileOrStdin(stdin, path, "tree file")
	if err != nil {
		return nil, err
	}
	return decodeTargetTreeBytes(data)
}

func decodeTargetTree(r io.Reader) (*layoutNode, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read tree: %w", err)
	}
	return decodeTargetTreeBytes(data)
}

func decodeTargetTreeBytes(data []byte) (*layoutNode, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("tree input is empty")
	}
	var err error
	data, err = unwrapLayoutTree(data)
	if err != nil {
		return nil, err
	}
	var t layoutNode
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("decode tree JSON: %w", err)
	}
	if err := validateAndNormalizeTree(&t, "root"); err != nil {
		return nil, err
	}
	return &t, nil
}

func unwrapLayoutTree(data []byte) ([]byte, error) {
	for range 2 {
		var probe struct {
			Kind *string         `json:"kind"`
			Data json.RawMessage `json:"data"`
			Tree json.RawMessage `json:"tree"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			return nil, fmt.Errorf("decode tree JSON: %w", err)
		}
		switch {
		case probe.Kind != nil:
			return data, nil
		case len(probe.Tree) > 0:
			return probe.Tree, nil
		case len(probe.Data) > 0:
			data = probe.Data
		default:
			return data, nil
		}
	}
	return data, nil
}

func validateOptionalRatios(ratios *[]float64, expected int, path, label, countPhrase string) error {
	if len(*ratios) == 0 {
		return nil
	}
	if len(*ratios) != expected {
		return fmt.Errorf("%s: %s length %d %s %d", path, label, len(*ratios), countPhrase, expected)
	}
	normalized, err := normalizeRatios(*ratios)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", path, label, err)
	}
	*ratios = normalized
	return nil
}

func validateAndNormalizeTree(t *layoutNode, path string) error {
	if t == nil {
		return fmt.Errorf("%s: node is null", path)
	}
	kind := t.parsedKind()
	if kind == leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED {
		return fmt.Errorf("%s: unrecognized kind %q (want one of leaf/split/grid)", path, t.Kind)
	}
	switch kind {
	case leapmuxv1.NodeKind_NODE_KIND_LEAF:
		if len(t.Children) > 0 {
			return fmt.Errorf("%s: LEAF nodes cannot have children (got %d)", path, len(t.Children))
		}
		if t.Direction != "" {
			return fmt.Errorf("%s: LEAF nodes cannot specify direction", path)
		}
		if len(t.Ratios) > 0 {
			return fmt.Errorf("%s: LEAF nodes cannot specify ratios", path)
		}
		if t.Rows != 0 || t.Cols != 0 {
			return fmt.Errorf("%s: LEAF nodes cannot specify rows/cols", path)
		}
		if len(t.RowRatios) > 0 || len(t.ColRatios) > 0 {
			return fmt.Errorf("%s: LEAF nodes cannot specify row_ratios/col_ratios", path)
		}
	case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
		if len(t.Children) < 2 {
			return fmt.Errorf("%s: SPLIT requires at least 2 children (got %d)", path, len(t.Children))
		}
		if t.parsedDirection() == leapmuxv1.SplitDirection_SPLIT_DIRECTION_UNSPECIFIED {
			return fmt.Errorf("%s: SPLIT requires direction=horizontal|vertical (got %q)", path, t.Direction)
		}
		if t.Rows != 0 || t.Cols != 0 {
			return fmt.Errorf("%s: SPLIT nodes cannot specify rows/cols (those are for GRID)", path)
		}
		if len(t.RowRatios) > 0 || len(t.ColRatios) > 0 {
			return fmt.Errorf("%s: SPLIT nodes cannot specify row_ratios/col_ratios (those are for GRID)", path)
		}
		if err := validateOptionalRatios(&t.Ratios, len(t.Children), path, "SPLIT ratios", "must match children count"); err != nil {
			return err
		}
	case leapmuxv1.NodeKind_NODE_KIND_GRID:
		if t.Rows == 0 || t.Cols == 0 {
			return fmt.Errorf("%s: GRID requires rows>=1 and cols>=1 (got rows=%d cols=%d)", path, t.Rows, t.Cols)
		}
		if t.Rows > uint32(maxGridDimension) || t.Cols > uint32(maxGridDimension) {
			return fmt.Errorf("%s: GRID rows/cols capped at %d (got rows=%d cols=%d)", path, maxGridDimension, t.Rows, t.Cols)
		}
		if t.Direction != "" {
			return fmt.Errorf("%s: GRID nodes cannot specify direction (that's for SPLIT)", path)
		}
		if len(t.Ratios) > 0 {
			return fmt.Errorf("%s: GRID nodes cannot specify ratios; use row_ratios + col_ratios", path)
		}
		expected := int(t.Rows) * int(t.Cols)
		if len(t.Children) != expected {
			return fmt.Errorf("%s: GRID with rows=%d cols=%d requires %d cells (got %d)", path, t.Rows, t.Cols, expected, len(t.Children))
		}
		if err := validateOptionalRatios(&t.RowRatios, int(t.Rows), path, "GRID row_ratios", "must equal rows"); err != nil {
			return err
		}
		if err := validateOptionalRatios(&t.ColRatios, int(t.Cols), path, "GRID col_ratios", "must equal cols"); err != nil {
			return err
		}
	default:
	}
	for i, child := range t.Children {
		if err := validateAndNormalizeTree(child, fmt.Sprintf("%s.children[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}
