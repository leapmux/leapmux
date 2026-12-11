package cmd

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	"connectrpc.com/connect/v2"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

type tabCloseTopology struct {
	requested  []crdt.TabRef
	ordinary   []crdt.TabRef
	native     []crdt.TabRef
	plans      []*leapmuxv1.TabClosePlan
	structures []*leapmuxv1.StructuralTabClosePlan
}

func (t tabCloseTopology) all() []crdt.TabRef {
	return slices.Concat(t.ordinary, t.native)
}

func (t tabCloseTopology) cascade() bool {
	return slices.ContainsFunc(t.plans, func(plan *leapmuxv1.TabClosePlan) bool {
		return len(plan.GetDescendants()) != 0
	})
}

func ordinaryTabRecord(row *leapmuxv1.TabRecord) bool {
	return row != nil && crdt.HLCIsZero(row.GetTombstoneAt()) && row.GetNativeRootAgentId() == nil
}

func refForTab(row *leapmuxv1.TabRecord) crdt.TabRef {
	return crdt.TabRef{TabType: row.GetTabType(), TabID: row.GetTabId()}
}

func identForTab(ref crdt.TabRef) *leapmuxv1.TabIdent {
	return &leapmuxv1.TabIdent{TabType: ref.TabType, TabId: ref.TabID}
}

func freezeTabClose(state *leapmuxv1.UserMaterialized, selected []crdt.TabRef, structures ...*leapmuxv1.StructuralTabClosePlan) tabCloseTopology {
	topology := tabCloseTopology{requested: selected, structures: structures}
	tabs := state.GetTabs()
	children := make(map[string][]string)
	ids := make([]string, 0, len(tabs))
	for id := range tabs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		row := tabs[id]
		if parent := row.GetParentTabId().GetValue(); ordinaryTabRecord(row) && parent != "" {
			children[parent] = append(children[parent], id)
		}
	}
	selectedIDs := make(map[string]bool, len(selected))
	for _, ref := range selected {
		selectedIDs[ref.TabID] = true
	}
	covered := make(map[string]bool)
	ancestorBlocked := make(map[string]bool)
	seenNative := make(map[string]bool)
	workspaceByTile := make(map[string]string)
	appendNative := func(ref crdt.TabRef) {
		if !seenNative[ref.TabID] {
			topology.native = append(topology.native, ref)
			seenNative[ref.TabID] = true
		}
	}
	for _, ref := range selected {
		record := tabs[ref.TabID]
		if !ordinaryTabRecord(record) {
			// Records from native providers have no ordinary edge. A missing
			// record is rejected by the close command's placement preflight.
			appendNative(ref)
			continue
		}
		if hasSelectedAncestor(tabs, record, selectedIDs, ancestorBlocked) || covered[ref.TabID] {
			continue
		}
		plan := &leapmuxv1.TabClosePlan{Root: closeTarget(state, record, workspaceByTile)}
		queue := []string{ref.TabID}
		for i := 0; i < len(queue); i++ {
			tabID := queue[i]
			if covered[tabID] {
				continue
			}
			covered[tabID] = true
			tab := tabs[tabID]
			topology.ordinary = append(topology.ordinary, refForTab(tab))
			if tabID != ref.TabID {
				plan.Descendants = append(plan.Descendants, closeTarget(state, tab, workspaceByTile))
			}
			queue = append(queue, children[tabID]...)
		}
		if record.GetParentTabId() != nil {
			topology.plans = append(topology.plans, plan)
		}
	}
	if len(structures) == 0 {
		for _, id := range ids {
			row := tabs[id]
			if crdt.HLCIsZero(row.GetTombstoneAt()) && covered[row.GetNativeRootAgentId().GetValue()] {
				appendNative(refForTab(row))
			}
		}
	}
	return topology
}

func hasSelectedAncestor(tabs map[string]*leapmuxv1.TabRecord, row *leapmuxv1.TabRecord, selected, memo map[string]bool) bool {
	path := []string{}
	seen := map[string]bool{row.GetTabId(): true}
	parent, blocked := row.GetParentTabId().GetValue(), false
	for parent != "" {
		if known, ok := memo[parent]; ok {
			blocked = known
			break
		}
		if selected[parent] || seen[parent] {
			blocked = true
			break
		}
		seen[parent] = true
		path = append(path, parent)
		parent = tabs[parent].GetParentTabId().GetValue()
	}
	for _, id := range path {
		memo[id] = blocked
	}
	memo[row.GetTabId()] = blocked
	return blocked
}

func closeTarget(state *leapmuxv1.UserMaterialized, row *leapmuxv1.TabRecord, workspaceByTile map[string]string) *leapmuxv1.TabCloseTarget {
	tileID := row.GetTileId().GetValue()
	workspaceID, ok := workspaceByTile[tileID]
	if !ok {
		workspaceID = nodeWorkspaceFromState(state, tileID)
		workspaceByTile[tileID] = workspaceID
	}
	return &leapmuxv1.TabCloseTarget{
		Tab: identForTab(refForTab(row)), ParentTabId: row.GetParentTabId().GetValue(),
		WorkspaceId: workspaceID,
		WorkerId:    row.GetWorkerId().GetValue(), ParentHlc: proto.CloneOf(row.GetParentTabId().GetHlc()),
	}
}

func structureNodeClose(nodeID string, tabs []crdt.TabRef) *leapmuxv1.StructuralTabClosePlan {
	return &leapmuxv1.StructuralTabClosePlan{
		Target: &leapmuxv1.StructuralTabClosePlan_NodeId{NodeId: nodeID}, PhysicalTabs: tabIdentities(tabs),
	}
}

func structureWindowClose(windowID string, tabs []crdt.TabRef) *leapmuxv1.StructuralTabClosePlan {
	return &leapmuxv1.StructuralTabClosePlan{
		Target: &leapmuxv1.StructuralTabClosePlan_FloatingWindowId{FloatingWindowId: windowID}, PhysicalTabs: tabIdentities(tabs),
	}
}

func tabIdentities(tabs []crdt.TabRef) []*leapmuxv1.TabIdent {
	ids := make([]*leapmuxv1.TabIdent, 0, len(tabs))
	for _, ref := range tabs {
		ids = append(ids, identForTab(ref))
	}
	return ids
}

func (t tabCloseTopology) batch(bs *CRDTBootstrap, layoutOps []*leapmuxv1.CrdtOp) *leapmuxv1.OpBatch {
	ops := make([]*leapmuxv1.CrdtOp, 0, len(t.ordinary)+len(t.native)+len(layoutOps))
	closed := make(map[string]bool, len(t.ordinary)+len(t.native))
	for _, ref := range t.all() {
		closed[ref.TabID] = true
		ops = append(ops, opTombstoneTab(bs, ref.TabType, ref.TabID))
	}
	for _, op := range layoutOps {
		// Only surviving tabs move when a split collapses around closed tabs.
		if op.GetTombstoneTab() != nil || closed[op.GetSetTabRegister().GetTab().GetTabId()] || closed[op.GetReviveTab().GetTab().GetTabId()] {
			continue
		}
		ops = append(ops, op)
	}
	batch := crdtNewBatch(ops)
	batch.TabClosePlans = t.plans
	batch.StructuralTabClosePlans = t.structures
	return batch
}

func closePlannedTabs(s *session, cc *crdtCall, topology tabCloseTopology, nativeHints map[string]string, action tabCloseWorktree, allowSelf, allowBusy bool) (any, error) {
	for _, chosen := range topology.all() {
		if err := guardTabClose(chosen.TabID, allowSelf); err != nil {
			return nil, err
		}
	}
	if topology.cascade() && action != closeWorktreeKeep {
		return nil, cli.Usagef("closing this tab also closes its child tabs").
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	allBrowser := len(topology.ordinary) > 0 && !slices.ContainsFunc(topology.ordinary, func(ref crdt.TabRef) bool {
		return ref.TabType != leapmuxv1.TabType_TAB_TYPE_BROWSER
	})
	review, err := guardBulkCloseTabsWithOptions(s.inv.Printer, cc, topology.ordinary, bulkCloseGuardOptions{
		allowBusy:      allowBusy,
		keep:           true,
		skipGitInspect: action == closeWorktreeKeep && allBrowser,
	})
	if err != nil {
		return nil, err
	}
	if action == closeWorktreeUnspecified {
		for _, checkout := range review.Checkouts {
			if checkout.GetDisposition() == leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED {
				decision := lastTabCheckoutDecision(checkout)
				return nil, cli.Usagef("%s", lastTabPromptMessage(decision)).
					WithHint("pass --worktree keep and use the Git commands for individual checkouts")
			}
		}
	}
	if err := cc.submitCloseBatch(topology.batch(cc.bs, nil)); err != nil {
		return nil, err
	}
	results := finishPlannedTabClose(s.ctx, cc, topology, string(action), review.BusyOverride)
	for _, row := range results {
		if hint := nativeHints[row.ID]; hint != "" {
			row.InspectHint = hint
		}
		s.invalidateLocatedTab(row.ID)
	}
	return tabCloseBatchResult{Closed: results, Checkouts: review.Checkouts, BusyOverride: review.BusyOverride}, nil
}

func lastTabCheckoutDecision(checkout *leapmuxv1.TabCloseCheckoutReview) *leapmuxv1.InspectLastTabCloseResponse {
	if checkout == nil {
		return nil
	}
	return &leapmuxv1.InspectLastTabCloseResponse{
		Target: checkout.GetTarget(), ShouldPrompt: true,
		WorktreePath: checkout.GetCheckoutPath(), WorkingDir: checkout.GetCheckoutPath(),
		BranchName: checkout.GetBranchName(), GitState: checkout.GetGitState(),
		WorktreeRemovalBlockedReason: checkout.GetWorktreeRemovalBlockedReason(),
		WorktreeRemovalForceReasons:  checkout.GetWorktreeRemovalForceReasons(),
	}
}

func closeLostWorkerTab(s *session, cc *crdtCall, target tabTarget) (*tabCloseResult, error) {
	tabs := cc.bs.State.GetTabs()
	record := tabs[target.ID]
	workerID := record.GetWorkerId().GetValue()
	if !ordinaryTabRecord(record) || workerID == "" || workerID != target.WorkerID {
		return nil, cli.Usagef("--layout-only requires a stale tab with a deregistered Worker")
	}
	err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure,
		&leapmuxv1.GetWorkerRequest{WorkerId: workerID}, &leapmuxv1.GetWorkerResponse{})
	switch {
	case err == nil:
		return nil, cli.Usagef("--layout-only requires a deregistered Worker. Worker %s is still registered", cli.ShortID(workerID))
	case connect.CodeOf(err) != connect.CodeNotFound:
		return nil, err
	}

	var children []crdt.TabRef
	for _, row := range tabs {
		if ordinaryTabRecord(row) && row.GetParentTabId().GetValue() == target.ID {
			children = append(children, refForTab(row))
		}
	}
	slices.SortFunc(children, func(a, b crdt.TabRef) int { return cmp.Compare(a.TabID, b.TabID) })
	ops := make([]*leapmuxv1.CrdtOp, 0, len(children)+1)
	for _, child := range children {
		ops = append(ops, opSetTabParent(cc.bs, child.TabType, child.TabID, ""))
	}
	ops = append(ops, opTombstoneTab(cc.bs, target.Type, target.ID))
	// The Hub verifies the owner session, the absent Worker and the exact
	// surviving edges together. A rejection leaves every tab unchanged.
	if err := cc.submitCloseBatch(crdtNewBatch(ops)); err != nil {
		return nil, err
	}
	s.invalidateLocatedTab(target.ID)
	return &tabCloseResult{ID: target.ID, Type: resolve.TabTypeWireName(target.Type), Status: "ok", Tombstoned: true}, nil
}

func closeNativeTranscript(s *session, cc *crdtCall, target tabTarget) (*tabCloseResult, error) {
	descendants, inspectionErr := nativeTranscriptDescendants(s, cc.bs.State, target)
	ops := closeBatchOps(cc.bs, target.Type, target.ID, descendants)
	if err := cc.submitCloseBatch(crdtNewBatch(ops)); err != nil {
		return nil, err
	}
	for _, id := range descendants {
		s.invalidateLocatedTab(id)
	}
	s.invalidateLocatedTab(target.ID)
	result := &tabCloseResult{
		ID: target.ID, Type: resolve.TabTypeWireName(target.Type), Status: "ok", Tombstoned: true, ClosedSubagentIDs: descendants,
	}
	if inspectionErr != nil {
		result.InspectHint = "The Worker could not check for open descendant transcripts. " + inspectionErr.Error()
	}
	return result, nil
}

func nativeTranscriptDescendants(s *session, state *leapmuxv1.UserMaterialized, target tabTarget) ([]string, error) {
	tabs := state.GetTabs()
	row := tabs[target.ID]
	rootID, workerID := row.GetNativeRootAgentId().GetValue(), row.GetWorkerId().GetValue()
	if rootID == "" || workerID == "" {
		return nil, nil
	}
	openViews := make(map[string]bool)
	for id, row := range tabs {
		if id != target.ID && row.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT &&
			row.GetNativeRootAgentId().GetValue() == rootID && row.GetWorkerId().GetValue() == workerID &&
			crdt.HLCIsZero(row.GetTombstoneAt()) {
			openViews[id] = true
		}
	}
	if len(openViews) == 0 {
		return nil, nil
	}

	// The Hub stores the native root, and the Worker holds the immediate
	// provider parent. Read the lineage only if another view can close.
	response := &leapmuxv1.ListAgentsResponse{}
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
		&leapmuxv1.ListAgentsRequest{TabIds: []string{target.ID}, IncludeDescendants: true, LineageOnly: true}, response); err != nil {
		return nil, err
	}
	children := make(map[string][]string)
	for _, agent := range response.GetAgents() {
		parent, id := agent.GetParentAgentId(), agent.GetId()
		if parent != "" && id != "" {
			children[parent] = append(children[parent], id)
		}
	}
	var descendants []string
	seen := map[string]bool{target.ID: true}
	queue := []string{target.ID}
	for i := 0; i < len(queue); i++ {
		for _, id := range children[queue[i]] {
			if seen[id] {
				continue
			}
			seen[id] = true
			queue = append(queue, id)
			if openViews[id] {
				descendants = append(descendants, id)
			}
		}
	}
	return descendants, nil
}

func addNativeCloseDescendants(s *session, state *leapmuxv1.UserMaterialized, selected []tabTarget, topology *tabCloseTopology) map[string]string {
	ordinaryRoots := make(map[string]bool, len(topology.ordinary))
	for _, tab := range topology.ordinary {
		ordinaryRoots[tab.TabID] = true
	}
	seen := make(map[string]bool, len(topology.native))
	for _, tab := range topology.native {
		seen[tab.TabID] = true
	}
	tabs := state.GetTabs()
	type workerBatch struct {
		targetIDs []string
		openViews map[string]bool
	}
	batches := make(map[string]*workerBatch)
	var workerOrder []string
	for _, target := range selected {
		row := tabs[target.ID]
		root := row.GetNativeRootAgentId().GetValue()
		workerID := row.GetWorkerId().GetValue()
		if root == "" || workerID == "" || ordinaryRoots[root] {
			continue
		}
		batch := batches[workerID]
		if batch == nil {
			batch = &workerBatch{openViews: make(map[string]bool)}
			batches[workerID] = batch
			workerOrder = append(workerOrder, workerID)
		}
		batch.targetIDs = append(batch.targetIDs, target.ID)
	}
	for id, row := range tabs {
		if row.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT || !crdt.HLCIsZero(row.GetTombstoneAt()) {
			continue
		}
		root := row.GetNativeRootAgentId().GetValue()
		workerID := row.GetWorkerId().GetValue()
		if root == "" || ordinaryRoots[root] {
			continue
		}
		if batch := batches[workerID]; batch != nil {
			batch.openViews[id] = true
		}
	}
	hints := make(map[string]string)
	for _, workerID := range workerOrder {
		batch := batches[workerID]
		hasOtherOpenView := false
		for id := range batch.openViews {
			if !seen[id] {
				hasOtherOpenView = true
				break
			}
		}
		if !hasOtherOpenView {
			continue
		}
		response := &leapmuxv1.ListAgentsResponse{}
		if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
			&leapmuxv1.ListAgentsRequest{TabIds: batch.targetIDs, IncludeDescendants: true, LineageOnly: true}, response); err != nil {
			msg := "The Worker could not check for open descendant transcripts. " + err.Error()
			for _, id := range batch.targetIDs {
				hints[id] = msg
			}
			continue
		}
		children := make(map[string][]string)
		for _, agent := range response.GetAgents() {
			parent, id := agent.GetParentAgentId(), agent.GetId()
			if parent != "" && id != "" {
				children[parent] = append(children[parent], id)
			}
		}
		visited := make(map[string]bool, len(batch.targetIDs))
		queue := append([]string(nil), batch.targetIDs...)
		for _, id := range batch.targetIDs {
			visited[id] = true
		}
		for i := 0; i < len(queue); i++ {
			for _, id := range children[queue[i]] {
				if visited[id] {
					continue
				}
				visited[id] = true
				queue = append(queue, id)
				if batch.openViews[id] && !seen[id] {
					seen[id] = true
					topology.native = append(topology.native, refForTab(tabs[id]))
				}
			}
		}
	}
	return hints
}

func finishPlannedTabClose(ctx context.Context, cc *crdtCall, topology tabCloseTopology, action string, busyOverride bool) []*tabCloseResult {
	refs := topology.all()
	out := make([]*tabCloseResult, 0, len(refs))
	results := make(map[string]*tabCloseResult, len(refs))
	workerTabs := make([]crdt.TabRef, 0, len(topology.ordinary))
	for _, tab := range topology.ordinary {
		if tab.TabType == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			results[tab.TabID] = &tabCloseResult{ID: tab.TabID, Type: resolve.TabTypeWireName(tab.TabType), Status: "closed", Tombstoned: true}
			continue
		}
		workerTabs = append(workerTabs, tab)
	}
	byWorker, order, workerless := groupTabsByWorker(workerTabs, cc.bs.State)
	var resultsMu sync.Mutex
	var workersGroup errgroup.Group
	workersGroup.SetLimit(8)
	for _, host := range order {
		tabs := byWorker[host]
		workersGroup.Go(func() error {
			channelErr := withBestEffortWorkerChannel(ctx, cc.c, host, func(w workerCall) error {
				watch := newCloseOutcomeWatch(cc.c, w)
				var tabsGroup errgroup.Group
				tabsGroup.SetLimit(8)
				for _, tab := range tabs {
					tabsGroup.Go(func() error {
						resp, err := dispatchWorkerClose(ctx, func(method string, in, out proto.Message) error {
							return w.Call(ctx, method, in, out)
						}, watch, host, tab.TabID, tab.TabType, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)
						resultsMu.Lock()
						results[tab.TabID] = topologyCloseResult(tab, action, busyOverride, resp, err)
						resultsMu.Unlock()
						return nil
					})
				}
				return tabsGroup.Wait()
			})
			if channelErr != nil {
				resultsMu.Lock()
				for _, tab := range tabs {
					results[tab.TabID] = topologyCloseResult(tab, action, busyOverride, nil, channelErr)
				}
				resultsMu.Unlock()
			}
			return nil
		})
	}
	_ = workersGroup.Wait()
	for _, tab := range workerless {
		results[tab.TabID] = topologyCloseResult(tab, action, busyOverride, nil, errors.New("the tab has no reachable Worker"))
	}
	for _, tab := range topology.native {
		results[tab.TabID] = &tabCloseResult{ID: tab.TabID, Type: resolve.TabTypeWireName(tab.TabType), Status: "ok", Tombstoned: true}
	}
	native := slices.Clone(topology.native)
	slices.SortFunc(native, func(a, b crdt.TabRef) int { return cmp.Compare(a.TabID, b.TabID) })
	for _, tab := range slices.Concat(topology.requested, topology.ordinary, native) {
		if result := results[tab.TabID]; result != nil {
			out = append(out, result)
			delete(results, tab.TabID)
		}
	}
	return out
}

func topologyCloseResult(tab crdt.TabRef, action string, busyOverride bool, response *leapmuxv1.TabCloseOutcome, err error) *tabCloseResult {
	result := &tabCloseResult{
		ID: tab.TabID, Type: resolve.TabTypeWireName(tab.TabType), Status: "ok", Tombstoned: true,
		Worktree: action, BusyOverride: busyOverride, Teardown: enumToken(response.GetTeardownState()),
		WorkerCloseFailure: response.GetFailureMessage(), WorkerCloseFailureDetail: response.GetFailureDetail(),
		ClosedSubagentIDs: response.GetDescendantAgentIds(),
	}
	if err != nil {
		result.Teardown, result.WorkerCloseError = "pending", err.Error()
	}
	if result.Teardown != "confirmed" {
		result.Status = "partial_failure"
	}
	return result
}

func submitStructuralTabClose(cc *crdtCall, topology tabCloseTopology, ops []*leapmuxv1.CrdtOp, busyOverride bool) ([]*tabCloseResult, error) {
	if err := cc.submitCloseBatch(topology.batch(cc.bs, ops)); err != nil {
		return nil, err
	}
	return finishPlannedTabClose(cc.ctx, cc, topology, string(closeWorktreeKeep), busyOverride), nil
}
