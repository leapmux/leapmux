package layout

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func relativeOrder(env *pb.LayoutCommandEnvelope) bool {
	return env.GetClientSeq() > 0 && (env.GetCommand().GetReorderTabs() != nil || env.GetCommand().GetMoveLocation() != nil)
}

func orderChanged() cmdOutcome {
	return rejectOutcome(pb.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED, "the order changed")
}

func deniedOrder() cmdOutcome {
	return rejectOutcome(pb.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "not authorized to arrange these rows")
}

func matchesTabRef(row store.LayoutTab, ref *pb.SidebarTabRef) bool {
	return row.TabID == ref.GetTab().GetTabId() && row.TabType == ref.GetTab().GetTabType() &&
		row.ParentTabID == ref.GetParentTabId() && row.ParentRev == ref.GetParentRev() && row.NativeRootAgentID == ref.GetNativeRootAgentId()
}

func matchesHierarchy(row store.LayoutTab, children []store.LayoutTab, expected *pb.ExpectedTabHierarchy) bool {
	if row.ParentRev != expected.ParentRev || row.ParentTabID != expected.ParentTabId || len(children) != len(expected.Children) {
		return false
	}
	byID := make(map[string]store.LayoutTab, len(children))
	for _, child := range children {
		byID[child.TabID] = child
	}
	for _, ref := range expected.Children {
		id := ref.GetTab().GetTabId()
		child, ok := byID[id]
		if !ok || !IsOrdinaryTab(child) || child.WorkspaceID != row.WorkspaceID || child.ParentTabID != row.TabID || !matchesTabRef(child, ref) {
			return false
		}
		delete(byID, id)
	}
	return true
}

// A workspace has one sequence per pin state. Only the client knows which
// siblings share a private location inside that sequence.
type rankIntent struct {
	movingID          string
	pinned            bool
	insertion         pb.TabInsertion
	relativeID        string
	creating          bool
	preferRelativeTab bool
	parentID          string
}

type rankPlacement struct {
	position string
	peers    []*pb.TabRankChange
}

var errInvalidPlacement = errors.New("the reference tab or insertion is invalid for this workspace")

func workspaceRankPlacement(tabs []store.LayoutTab, intent rankIntent) (rankPlacement, error) {
	var peers, other []store.LayoutTab
	var current *store.LayoutTab
	for i := range tabs {
		t := tabs[i]
		switch {
		case t.TabID == intent.movingID:
			current = &tabs[i]
		case t.Pinned == intent.pinned:
			peers = append(peers, t)
		default:
			other = append(other, t)
		}
	}
	compare := func(a, b store.LayoutTab) int {
		return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.TabID, b.TabID))
	}
	slices.SortFunc(peers, compare)
	index := len(peers)
	switch intent.insertion {
	case pb.TabInsertion_TAB_INSERTION_FIRST, pb.TabInsertion_TAB_INSERTION_LAST:
		if intent.relativeID != "" {
			return rankPlacement{}, errInvalidPlacement
		}
		if intent.insertion == pb.TabInsertion_TAB_INSERTION_FIRST {
			index = 0
		}
	case pb.TabInsertion_TAB_INSERTION_BEFORE, pb.TabInsertion_TAB_INSERTION_AFTER:
		if intent.relativeID == "" || intent.relativeID == intent.movingID {
			return rankPlacement{}, errInvalidPlacement
		}
		matches := func(tab store.LayoutTab) bool { return tab.TabID == intent.relativeID }
		i := slices.IndexFunc(peers, matches)
		after := intent.insertion == pb.TabInsertion_TAB_INSERTION_AFTER
		switch {
		case intent.creating && intent.preferRelativeTab && (i < 0 || peers[i].ParentTabID != intent.parentID):
			// A vanished or pinned launcher cannot cancel a new tab. Append instead.
		case i >= 0:
			index = i
			if after {
				index++
			}
		case len(other) == 0:
			return rankPlacement{}, errInvalidPlacement
		case intent.creating:
			if !slices.ContainsFunc(other, matches) {
				return rankPlacement{}, errInvalidPlacement
			}
			index = 0
		case intent.pinned && !after && matches(slices.MinFunc(other, compare)):
			index = len(peers)
		case !intent.pinned && after && matches(slices.MaxFunc(other, compare)):
			index = 0
		default:
			return rankPlacement{}, errInvalidPlacement
		}
	default:
		return rankPlacement{}, errInvalidPlacement
	}
	if current != nil && current.Pinned == intent.pinned {
		if old, _ := slices.BinarySearchFunc(peers, *current, compare); old == index {
			return rankPlacement{position: current.Position}, nil
		}
	}
	positions := store.MapSlice(peers, func(tab store.LayoutTab) string { return tab.Position })
	position, respaced, err := lexorank.InsertAt(positions, index)
	if err != nil {
		return rankPlacement{}, err
	}
	result := rankPlacement{position: position}
	for i, rank := range respaced {
		if rank != positions[i] {
			result.peers = append(result.peers, rankChange(peers[i], rank))
		}
	}
	return result, nil
}

func rankChange(row store.LayoutTab, position string) *pb.TabRankChange {
	return &pb.TabRankChange{Tab: &pb.TabIdent{TabType: row.TabType, TabId: row.TabID}, Position: position}
}

func (p rankPlacement) changes(row store.LayoutTab) []*pb.TabRankChange {
	changes := p.peers
	if p.position != row.Position {
		changes = append(changes, rankChange(row, p.position))
	}
	slices.SortFunc(changes, func(a, b *pb.TabRankChange) int { return cmp.Compare(a.Tab.TabId, b.Tab.TabId) })
	return changes
}

func applySiblingPositionUpdates(ctx context.Context, tx store.Store, owner userid.UserID, ws string, changes []*pb.TabRankChange, rev uint64) error {
	for _, change := range changes {
		n, err := tx.Layout().UpdateTabRank(ctx, store.UpdateTabRankParams{UserID: owner, WorkspaceID: ws, TabID: change.Tab.TabId, Position: change.Position, UpdatedRev: rev})
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("a tab disappeared during a rank update")
		}
	}
	return nil
}

func (c *batchExecContext) execReorderTabs(ctx context.Context, cmd *pb.ReorderTabsCommand) (cmdOutcome, error) {
	ws, reason, msg, err := c.checkWorkspaceAccess(ctx, cmd.GetWorkspaceId())
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if c.archivedWS[ws.ID] && !c.input.CanArrangeSidebar {
		return deniedOrder(), nil
	}
	source, anchor := cmd.GetSource(), cmd.GetAnchor()
	if source.GetTab().GetTabId() == anchor.GetTab().GetTabId() {
		return orderChanged(), nil
	}
	rows, err := c.tx.Layout().ListTabsByWorkspace(ctx, c.input.Owner, ws.ID)
	if err != nil {
		return cmdOutcome{}, err
	}
	var moving *store.LayoutTab
	var found bool
	for i, row := range rows {
		switch row.TabID {
		case source.GetTab().GetTabId():
			if !matchesTabRef(row, source) {
				return orderChanged(), nil
			}
			moving = &rows[i]
		case anchor.GetTab().GetTabId():
			if !matchesTabRef(row, anchor) {
				return orderChanged(), nil
			}
			found = true
		default:
			continue
		}
		if row.Pinned != cmd.Pinned {
			return orderChanged(), nil
		}
		allowed, err := c.canUseWorker(ctx, row.WorkerID)
		if err != nil {
			return cmdOutcome{}, err
		}
		if !allowed {
			return deniedOrder(), nil
		}
	}
	if moving == nil || !found || (source.NativeRootAgentId == "" && anchor.NativeRootAgentId == "" && source.ParentTabId != anchor.ParentTabId) {
		return orderChanged(), nil
	}
	insertion := pb.TabInsertion_TAB_INSERTION_BEFORE
	if cmd.After {
		insertion = pb.TabInsertion_TAB_INSERTION_AFTER
	}
	placement, err := workspaceRankPlacement(rows, rankIntent{movingID: moving.TabID, pinned: cmd.Pinned, insertion: insertion, relativeID: anchor.Tab.TabId})
	if err != nil {
		return cmdOutcome{}, err
	}
	changes := placement.changes(*moving)
	if err := applySiblingPositionUpdates(ctx, c.tx, c.input.Owner, ws.ID, changes, c.newRev); err != nil {
		return cmdOutcome{}, err
	}
	return cmdOutcome{orderWorkspaceID: ws.ID, unchanged: len(changes) == 0, effects: &pb.LayoutEffects{RankChanges: changes}}, nil
}

func (c *batchExecContext) execMoveLocation(ctx context.Context, cmd *pb.MoveLocationCommand) (cmdOutcome, error) {
	return c.writeLocations(ctx, cmd.GetWorkspaceId(), cmd.GetInventory(), cmd)
}

func (c *batchExecContext) execSetLocationOrder(ctx context.Context, cmd *pb.SetLocationOrderCommand) (cmdOutcome, error) {
	return c.writeLocations(ctx, cmd.GetWorkspaceId(), cmd, nil)
}

func sameLocations(a, b []*pb.SidebarLocationRank) bool {
	return slices.EqualFunc(a, b, func(x, y *pb.SidebarLocationRank) bool {
		return x.GetWorkerId() == y.GetWorkerId() && bytes.Equal(x.GetLocationId(), y.GetLocationId())
	})
}

func updatedLocations(saved []*pb.SidebarLocationRank, inv *pb.SetLocationOrderCommand) ([]*pb.SidebarLocationRank, bool) {
	if inv == nil {
		return slices.Clone(saved), true
	}
	if !sameLocations(saved, inv.ExpectedLocations) {
		return nil, false
	}
	removed := make(map[string]bool)
	for _, id := range inv.RemovedLocationIds {
		if removed[string(id)] {
			return nil, false
		}
		removed[string(id)] = true
	}
	var result []*pb.SidebarLocationRank
	known := make(map[string]bool, len(saved))
	for _, rank := range saved {
		id := string(rank.LocationId)
		known[id] = true
		if removed[id] {
			delete(removed, id)
		} else {
			result = append(result, rank)
		}
	}
	if len(removed) > 0 {
		return nil, false
	}
	for _, rank := range inv.AddedLocations {
		id := string(rank.GetLocationId())
		if len(id) != sha256.Size || !validLayoutID(rank.GetWorkerId()) || known[id] {
			return nil, false
		}
		known[id] = true
		result = append(result, &pb.SidebarLocationRank{WorkerId: rank.WorkerId, LocationId: rank.LocationId})
	}
	return result, true
}

// A sender can move only its known slots. Retain every other slot at its live index.
func permuteLocations(rows []*pb.SidebarLocationRank, move *pb.MoveLocationCommand) bool {
	mask := make(map[string]bool, len(move.MovableLocationIds))
	for _, id := range move.MovableLocationIds {
		if len(id) != sha256.Size || mask[string(id)] {
			return false
		}
		mask[string(id)] = true
	}
	var slots []int
	var selected []*pb.SidebarLocationRank
	from, to := -1, -1
	for i, row := range rows {
		if !mask[string(row.LocationId)] {
			continue
		}
		if bytes.Equal(row.LocationId, move.LocationId) {
			from = len(selected)
		}
		if bytes.Equal(row.LocationId, move.AnchorLocationId) {
			to = len(selected)
		}
		slots = append(slots, i)
		selected = append(selected, row)
	}
	if len(selected) != len(mask) || from < 0 || to < 0 || from == to {
		return false
	}
	source := selected[from]
	selected = slices.Delete(selected, from, from+1)
	if from < to {
		to--
	}
	if move.After {
		to++
	}
	selected = slices.Insert(selected, to, source)
	for i, index := range slots {
		rows[index] = selected[i]
	}
	return true
}

func locationCandidates(tabs []store.LayoutTab, pins []store.WorkspaceCheckoutPin, inv *pb.SetLocationOrderCommand) (map[string]int, bool) {
	roots := make(map[string]store.LayoutTab)
	pinWorkers := make(map[string]string)
	counts := make(map[string]int)
	for _, tab := range tabs {
		if tab.ParentTabID == "" {
			roots[tab.TabID] = tab
			counts[tab.WorkerID]++
		}
	}
	for _, pin := range pins {
		pinWorkers[pin.PinID] = pin.WorkerID
		counts[pin.WorkerID]++
	}
	if inv == nil {
		return counts, true
	}
	for _, ref := range inv.ExpectedRoots {
		id := ref.GetTab().GetTabId()
		row, ok := roots[id]
		if !ok || row.TabType != ref.GetTab().GetTabType() || row.WorkerID != ref.GetWorkerId() || row.ParentRev != ref.GetParentRev() {
			return nil, false
		}
		delete(roots, id)
	}
	for _, pin := range inv.ExpectedPins {
		worker, ok := pinWorkers[pin.GetPinId()]
		if !ok || pin.GetWorkerId() != worker {
			return nil, false
		}
		delete(pinWorkers, pin.PinId)
	}
	return counts, len(roots) == 0 && len(pinWorkers) == 0
}

func (c *batchExecContext) writeLocations(ctx context.Context, wsID string, inv *pb.SetLocationOrderCommand, move *pb.MoveLocationCommand) (cmdOutcome, error) {
	ws, reason, msg, err := c.checkWorkspaceAccess(ctx, wsID)
	if err != nil || reason != 0 {
		return rejectOutcome(reason, msg), err
	}
	if !c.input.CanArrangeSidebar {
		return deniedOrder(), nil
	}
	if !ws.LocationsArranged && (move == nil || inv == nil) || inv != nil && (inv.WorkspaceId != wsID || inv.ExpectedArranged != ws.LocationsArranged) {
		return orderChanged(), nil
	}
	ls, owner := c.tx.Layout(), c.input.Owner
	ranks, err := ls.ListLocationRanksByWorkspaces(ctx, owner, []string{wsID})
	if err != nil {
		return cmdOutcome{}, err
	}
	saved := store.MapSlice(ranks, func(row store.LocationRank) *pb.SidebarLocationRank {
		return &pb.SidebarLocationRank{WorkerId: row.WorkerID, LocationId: row.LocationID}
	})
	rows, ok := updatedLocations(saved, inv)
	if !ok || (move != nil && !permuteLocations(rows, move)) {
		return orderChanged(), nil
	}
	tabs, err := ls.ListTabsByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}
	pins, err := ls.ListCheckoutPinsByWorkspace(ctx, owner, wsID)
	if err != nil {
		return cmdOutcome{}, err
	}
	capacity, ok := locationCandidates(tabs, pins, inv)
	if !ok {
		return orderChanged(), nil
	}
	counts := make(map[string]int)
	for _, row := range rows {
		counts[row.WorkerId]++
	}
	for _, row := range saved {
		if _, ok := counts[row.WorkerId]; !ok {
			counts[row.WorkerId] = 0
		}
	}
	for _, worker := range slices.Sorted(maps.Keys(counts)) {
		n := counts[worker]
		retired, err := c.isWorkerRetired(ctx, worker)
		if err != nil {
			return cmdOutcome{}, err
		}
		if retired {
			if n > 0 {
				return orderChanged(), nil
			}
			continue
		}
		allowed, err := c.canUseWorker(ctx, worker)
		if err != nil {
			return cmdOutcome{}, err
		}
		if !allowed {
			return deniedOrder(), nil
		}
		if n > 0 && capacity[worker] == 0 {
			return orderChanged(), nil
		}
	}
	for _, rank := range inv.GetAddedLocations() {
		if counts[rank.WorkerId] > capacity[rank.WorkerId] {
			return orderChanged(), nil
		}
	}
	out := cmdOutcome{orderWorkspaceID: wsID, effects: &pb.LayoutEffects{}}
	if ws.LocationsArranged && sameLocations(rows, saved) {
		out.unchanged = true
		return out, nil
	}
	if !ws.LocationsArranged {
		if err := ls.MarkLocationsArranged(ctx, owner, wsID); err != nil {
			return cmdOutcome{}, err
		}
		ws.LocationsArranged = true
	}
	if err := ls.DeleteLocationRanksByWorkspace(ctx, owner, wsID); err != nil {
		return cmdOutcome{}, err
	}
	if len(rows) > 0 {
		locationRows := make([]store.LocationRank, len(rows))
		for i, row := range rows {
			locationRows[i] = store.LocationRank{
				UserID:      owner,
				WorkspaceID: wsID,
				WorkerID:    row.WorkerId,
				LocationID:  row.LocationId,
				Ordinal:     int32(i),
			}
		}
		if err := ls.InsertLocationRanks(ctx, locationRows); err != nil {
			return cmdOutcome{}, err
		}
	}
	out.effects.LocationOrder = &pb.LocationOrderResult{WorkspaceId: wsID, Locations: rows}
	return out, nil
}
