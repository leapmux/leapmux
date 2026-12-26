package layout

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/util/validate"
)

// MaxGridDimension caps grid rows and columns.
const MaxGridDimension uint32 = 20

const (
	ratioTolerance = 1e-9
	maxIdemKeyLen  = 255
)

var (
	// ErrInvalidArgument indicates a malformed RPC boundary input that should
	// map to connect.CodeInvalidArgument.
	ErrInvalidArgument = errors.New("invalid layout argument")
	// ErrArtifactViewerDenied indicates an unauthorized or invalid artifact
	// viewer placement, move, or close.
	ErrArtifactViewerDenied = errors.New("artifact viewer placement or close is not authorized")
	// ErrTabPublicationConflict indicates that a tab ID belongs to a different
	// creation request or existing tab identity.
	ErrTabPublicationConflict = errors.New("the tab ID belongs to a different creation")
	// ErrNotFound indicates that the requested receipt or entity was not found.
	ErrNotFound = errors.New("layout record not found")
)

// EqualRatios returns an n-element slice whose values each equal 1/n.
func EqualRatios(n int) []float64 {
	if n <= 0 {
		return nil
	}
	r := 1.0 / float64(n)
	out := make([]float64, n)
	for i := range out {
		out[i] = r
	}
	return out
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// ValidRatios validates that values are finite, non-negative, sum to 1.0 within
// tolerance, and match expectedLen when expectedLen > 0.
func ValidRatios(values []float64, expectedLen int) bool {
	if len(values) == 0 {
		return false
	}
	if expectedLen > 0 && len(values) != expectedLen {
		return false
	}
	sum := 0.0
	for _, v := range values {
		if !isFinite(v) || v < 0 {
			return false
		}
		sum += v
	}
	return math.Abs(sum-1.0) < ratioTolerance
}

// ValidFloatingGeometry validates floating-window coordinates, size, and opacity.
func ValidFloatingGeometry(x, y, width, height, opacity float64) bool {
	return isFinite(x) && isFinite(y) &&
		isFinite(width) && width > 0 &&
		isFinite(height) && height > 0 &&
		isFinite(opacity) && opacity >= 0 && opacity <= 1
}

// EncodeRatiosJSON marshals ratios into a JSON array string pointer.
func EncodeRatiosJSON(values []float64) *string {
	if len(values) == 0 {
		return nil
	}
	b, err := json.Marshal(values)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// DecodeRatiosJSON unmarshals a stored JSON array string into float64 values.
func DecodeRatiosJSON(raw *string) []float64 {
	if raw == nil || *raw == "" {
		return nil
	}
	var values []float64
	if err := json.Unmarshal([]byte(*raw), &values); err != nil {
		return nil
	}
	return values
}

// ParseGridCellPosition parses canonical "row,col" coordinates into a flat
// row-major cell index for a rows x cols grid.
func ParseGridCellPosition(pos string, rows, cols uint32) (int, bool) {
	if rows == 0 || cols == 0 || rows > MaxGridDimension || cols > MaxGridDimension {
		return 0, false
	}
	row, rest, ok := parseCanonicalGridCoord(pos)
	if !ok || len(rest) == 0 || rest[0] != ',' || row >= rows {
		return 0, false
	}
	col, tail, ok := parseCanonicalGridCoord(rest[1:])
	if !ok || len(tail) != 0 || col >= cols {
		return 0, false
	}
	return int(row*cols + col), true
}

func parseCanonicalGridCoord(s string) (uint32, string, bool) {
	if len(s) == 0 || s[0] < '0' || s[0] > '9' {
		return 0, "", false
	}
	if s[0] == '0' {
		if len(s) > 1 && s[1] >= '0' && s[1] <= '9' {
			return 0, "", false
		}
		return 0, s[1:], true
	}
	var v uint32
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		v = v*10 + uint32(s[i]-'0')
		if v > MaxGridDimension {
			return 0, "", false
		}
		i++
	}
	return v, s[i:], true
}

// CanParentTabType reports whether tabType may own child tabs.
func CanParentTabType(tabType leapmuxv1.TabType) bool {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return true
	default:
		return false
	}
}

// IsOrdinaryTab reports whether tab is a regular (non-native-subagent) tab.
func IsOrdinaryTab(tab store.LayoutTab) bool {
	return tab.NativeRootAgentID == ""
}

// CanParentTab reports whether tab is an ordinary tab whose type may own children.
func CanParentTab(tab store.LayoutTab) bool {
	return IsOrdinaryTab(tab) && CanParentTabType(tab.TabType)
}

type tabPresentationFields struct {
	displayMode      *leapmuxv1.TabDisplayMode
	fileViewMode     *leapmuxv1.TabFileViewMode
	fileDiffBase     *leapmuxv1.TabFileDiffBase
	artifactViewMode *leapmuxv1.TabArtifactViewMode
}

// normalizeTabPresentation applies optional proto presentation overrides onto
// base and validates every enum ordinal.
func normalizeTabPresentation(
	base tabPresentationFields,
	displayMode *leapmuxv1.TabDisplayMode,
	fileViewMode *leapmuxv1.TabFileViewMode,
	fileDiffBase *leapmuxv1.TabFileDiffBase,
	artifactViewMode *leapmuxv1.TabArtifactViewMode,
) (tabPresentationFields, error) {
	out := base
	if displayMode != nil {
		v := *displayMode
		if v == leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_UNSPECIFIED {
			out.displayMode = nil
		} else if v < leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_RENDER || v > leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SPLIT {
			return tabPresentationFields{}, errors.New("invalid display_mode")
		} else {
			out.displayMode = &v
		}
	}
	if fileViewMode != nil {
		v := *fileViewMode
		if v == leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNSPECIFIED {
			out.fileViewMode = nil
		} else if v < leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_WORKING || v > leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF {
			return tabPresentationFields{}, errors.New("invalid file_view_mode")
		} else {
			out.fileViewMode = &v
		}
	}
	if fileDiffBase != nil {
		v := *fileDiffBase
		if v == leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_UNSPECIFIED {
			out.fileDiffBase = nil
		} else if v < leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_WORKING || v > leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED {
			return tabPresentationFields{}, errors.New("invalid file_diff_base")
		} else {
			out.fileDiffBase = &v
		}
	}
	if artifactViewMode != nil {
		v := *artifactViewMode
		if v == leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_UNSPECIFIED {
			out.artifactViewMode = nil
		} else if v < leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_PREVIEW || v > leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_COMPARE {
			return tabPresentationFields{}, errors.New("invalid artifact_view_mode")
		} else {
			out.artifactViewMode = &v
		}
	}
	return out, nil
}

// ValidateClientID checks ExecuteLayoutCommandsRequest.client_id boundaries.
func ValidateClientID(clientID string) error {
	if err := validate.SyncClientID(clientID); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	return nil
}

// ValidateIdempotencyKey checks LayoutCommandEnvelope.idempotency_key boundaries.
func ValidateIdempotencyKey(key string) error {
	if key == "" || len(key) > maxIdemKeyLen || strings.ContainsRune(key, '\x00') || !utf8.ValidString(key) {
		return fmt.Errorf("%w: idempotency_key must be non-empty valid UTF-8, <= %d bytes, and contain no NUL", ErrInvalidArgument, maxIdemKeyLen)
	}
	return nil
}

// HashLayoutCommand returns a deterministic SHA-256 digest of cmd.
func HashLayoutCommand(cmd *leapmuxv1.LayoutCommand) ([]byte, error) {
	if cmd == nil {
		return nil, fmt.Errorf("%w: layout command is required", ErrInvalidArgument)
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(cmd)
	if err != nil {
		return nil, fmt.Errorf("marshal layout command for hashing: %w", err)
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

// NodeToProto converts a stored LayoutNode into its protobuf representation.
func NodeToProto(n store.LayoutNode) *leapmuxv1.LayoutNodeRecord {
	rec := &leapmuxv1.LayoutNodeRecord{
		NodeId:      n.NodeID,
		WorkspaceId: n.WorkspaceID,
		Kind:        n.Kind,
		ParentId:    n.ParentID,
		Position:    n.Position,
		Ratios:      DecodeRatiosJSON(n.RatiosJSON),
		RowRatios:   DecodeRatiosJSON(n.RowRatiosJSON),
		ColRatios:   DecodeRatiosJSON(n.ColRatiosJSON),
	}
	if n.Direction != nil {
		rec.Direction = *n.Direction
	}
	if n.GridRows != nil && *n.GridRows > 0 {
		rec.GridRows = uint32(*n.GridRows)
	}
	if n.GridCols != nil && *n.GridCols > 0 {
		rec.GridCols = uint32(*n.GridCols)
	}
	return rec
}

// FloatingWindowToProto converts a stored LayoutFloatingWindow to protobuf.
func FloatingWindowToProto(fw store.LayoutFloatingWindow) *leapmuxv1.LayoutFloatingWindowRecord {
	return &leapmuxv1.LayoutFloatingWindowRecord{
		WindowId:    fw.WindowID,
		WorkspaceId: fw.WorkspaceID,
		RootNodeId:  fw.RootNodeID,
		X:           fw.X,
		Y:           fw.Y,
		Width:       fw.Width,
		Height:      fw.Height,
		Opacity:     fw.Opacity,
	}
}

// TabToProto converts a stored LayoutTab to protobuf.
func TabToProto(t store.LayoutTab) *leapmuxv1.LayoutTabRecord {
	attentionMode := t.AttentionMode
	if attentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
		attentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
	}
	rec := &leapmuxv1.LayoutTabRecord{
		Tab:               &leapmuxv1.TabIdent{TabType: t.TabType, TabId: t.TabID},
		WorkspaceId:       t.WorkspaceID,
		TileId:            t.TileID,
		WorkerId:          t.WorkerID,
		Position:          t.Position,
		ParentTabId:       t.ParentTabID,
		ParentRev:         t.ParentRev,
		NativeRootAgentId: t.NativeRootAgentID,
		AttentionMode:     attentionMode,
	}
	if t.DisplayMode != nil {
		v := *t.DisplayMode
		rec.DisplayMode = &v
	}
	if t.FileViewMode != nil {
		v := *t.FileViewMode
		rec.FileViewMode = &v
	}
	if t.FileDiffBase != nil {
		v := *t.FileDiffBase
		rec.FileDiffBase = &v
	}
	if t.ArtifactViewMode != nil {
		v := *t.ArtifactViewMode
		rec.ArtifactViewMode = &v
	}
	return rec
}

// BuildChildrenIndex builds a parent_id -> child node IDs adjacency map.
func BuildChildrenIndex(nodes []store.LayoutNode) map[string][]string {
	children := make(map[string][]string)
	for _, n := range nodes {
		if n.ParentID != "" {
			children[n.ParentID] = append(children[n.ParentID], n.NodeID)
		}
	}
	return children
}

// NodesByID indexes a slice of LayoutNode by NodeID.
func NodesByID(nodes []store.LayoutNode) map[string]store.LayoutNode {
	byID := make(map[string]store.LayoutNode, len(nodes))
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	return byID
}

// CollectSubtree returns the set of all node IDs reachable from rootID.
func CollectSubtree(children map[string][]string, rootID string) map[string]bool {
	subtree := map[string]bool{rootID: true}
	queue := []string{rootID}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range children[next] {
			if subtree[child] {
				continue
			}
			subtree[child] = true
			queue = append(queue, child)
		}
	}
	return subtree
}

// SubtreePostOrder returns all node IDs in rootID's subtree ordered leaves-first.
func SubtreePostOrder(children map[string][]string, rootID string) []string {
	type frame struct {
		id       string
		expanded bool
	}
	visited := map[string]bool{rootID: true}
	stack := []frame{{id: rootID}}
	var order []string
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if top.expanded {
			order = append(order, top.id)
			continue
		}
		stack = append(stack, frame{id: top.id, expanded: true})
		for _, child := range children[top.id] {
			if visited[child] {
				continue
			}
			visited[child] = true
			stack = append(stack, frame{id: child})
		}
	}
	return order
}

// LayoutChildIDs returns the display-ordered child node IDs of parentID.
func LayoutChildIDs(nodes map[string]store.LayoutNode, children map[string][]string, parentID string) []string {
	parent, ok := nodes[parentID]
	if !ok {
		return nil
	}
	if parent.Kind == leapmuxv1.NodeKind_NODE_KIND_GRID && parent.GridRows != nil && parent.GridCols != nil && *parent.GridRows > 0 && *parent.GridCols > 0 {
		rows, cols := uint32(*parent.GridRows), uint32(*parent.GridCols)
		if rows <= MaxGridDimension && cols <= MaxGridDimension {
			ordered := make([]string, int(rows*cols))
			for _, childID := range children[parentID] {
				idx, valid := ParseGridCellPosition(nodes[childID].Position, rows, cols)
				if !valid {
					continue
				}
				if other := ordered[idx]; other == "" || strings.Compare(childID, other) < 0 {
					ordered[idx] = childID
				}
			}
			return ordered
		}
	}
	ids := slices.Clone(children[parentID])
	slices.SortFunc(ids, func(a, b string) int {
		if c := strings.Compare(nodes[a].Position, nodes[b].Position); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return ids
}

// FirstLiveLeaf returns the first leaf node in display order reachable from rootID.
func FirstLiveLeaf(nodes map[string]store.LayoutNode, children map[string][]string, rootID string) string {
	visited := make(map[string]bool)
	var walk func(string) string
	walk = func(nodeID string) string {
		if nodeID == "" || visited[nodeID] {
			return ""
		}
		visited[nodeID] = true
		node, ok := nodes[nodeID]
		if !ok {
			return ""
		}
		if node.Kind == leapmuxv1.NodeKind_NODE_KIND_LEAF {
			return nodeID
		}
		for _, childID := range LayoutChildIDs(nodes, children, nodeID) {
			if leaf := walk(childID); leaf != "" {
				return leaf
			}
		}
		return ""
	}
	return walk(rootID)
}

// inverseSplitCollapse describes the ancestor chain that collapses into destID
// when closing a child of a 2-child SPLIT whose surviving sibling is a LEAF.
type inverseSplitCollapse struct {
	siblingID     string
	destID        string
	intermediates []string
}

// findInverseSplitCollapse inspects tileID's parent SPLIT chain and reports
// whether closing tileID collapses its parent SPLIT (and any single-child
// ancestor SPLIT chain) back into a LEAF. Matches tileOps.ts and layout_tile.go.
func findInverseSplitCollapse(nodes map[string]store.LayoutNode, children map[string][]string, tileID string) (inverseSplitCollapse, bool) {
	closing, ok := nodes[tileID]
	if !ok || closing.ParentID == "" {
		return inverseSplitCollapse{}, false
	}
	parent, ok := nodes[closing.ParentID]
	if !ok || parent.Kind != leapmuxv1.NodeKind_NODE_KIND_SPLIT {
		return inverseSplitCollapse{}, false
	}
	liveChildren := children[closing.ParentID]
	if len(liveChildren) != 2 {
		return inverseSplitCollapse{}, false
	}
	var siblingID string
	for _, cid := range liveChildren {
		if cid != tileID {
			siblingID = cid
		}
	}
	if siblingID == "" {
		return inverseSplitCollapse{}, false
	}
	sibling, ok := nodes[siblingID]
	if !ok || sibling.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return inverseSplitCollapse{}, false
	}

	destID := closing.ParentID
	var intermediates []string
	cur := parent
	for cur.ParentID != "" {
		up, exists := nodes[cur.ParentID]
		if !exists || up.Kind != leapmuxv1.NodeKind_NODE_KIND_SPLIT {
			break
		}
		upChildren := children[cur.ParentID]
		if len(upChildren) != 1 || upChildren[0] != destID {
			break
		}
		intermediates = append(intermediates, destID)
		destID = cur.ParentID
		cur = up
	}

	return inverseSplitCollapse{
		siblingID:     siblingID,
		destID:        destID,
		intermediates: intermediates,
	}, true
}

// isAncestor reports whether ancestorID is an ancestor of nodeID.
func isAncestor(nodes map[string]store.LayoutNode, ancestorID, nodeID string) bool {
	seen := make(map[string]bool)
	cur := nodeID
	for cur != "" {
		if cur == ancestorID {
			return true
		}
		if seen[cur] {
			return false
		}
		seen[cur] = true
		n, ok := nodes[cur]
		if !ok {
			return false
		}
		cur = n.ParentID
	}
	return false
}

// subtreeHasOtherLive reports whether rootID's subtree contains any non-root
// descendant node or any live tab.
func subtreeHasOtherLive(children map[string][]string, tabs []store.LayoutTab, rootID string) bool {
	subtree := CollectSubtree(children, rootID)
	if len(subtree) > 1 {
		return true
	}
	for _, t := range tabs {
		if subtree[t.TileID] {
			return true
		}
	}
	return false
}
