package cmd

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect/v2"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

type tabCloseTopology struct {
	requested  []layoutTabRef
	ordinary   []layoutTabRef
	native     []layoutTabRef
	guards     []*leapmuxv1.TabCloseGuard
	hasCascade bool
}

func (t tabCloseTopology) all() []layoutTabRef {
	return slices.Concat(t.ordinary, t.native)
}

func (t tabCloseTopology) cascade() bool {
	return t.hasCascade
}

func ordinaryTabRecord(row *leapmuxv1.LayoutTabRecord) bool {
	return row != nil && row.GetNativeRootAgentId() == ""
}

func refForTab(row *leapmuxv1.LayoutTabRecord) layoutTabRef {
	return layoutTabRef{TabType: row.GetTab().GetTabType(), TabID: row.GetTab().GetTabId()}
}

func identForTab(ref layoutTabRef) *leapmuxv1.TabIdent {
	return &leapmuxv1.TabIdent{TabType: ref.TabType, TabId: ref.TabID}
}

func tabIdentities(tabs []layoutTabRef) []*leapmuxv1.TabIdent {
	ids := make([]*leapmuxv1.TabIdent, 0, len(tabs))
	for _, ref := range tabs {
		ids = append(ids, identForTab(ref))
	}
	return ids
}

// checkNoPinnedTabs fails fast with cli.CodeConflict when any tab in tabs, or
// any live native subagent view rooted on an ordinary tab in tabs, is pinned.
func checkNoPinnedTabs(state *layoutSnapshot, tabs []layoutTabRef) error {
	if state == nil || len(tabs) == 0 {
		return nil
	}
	closingIDs := make(map[string]bool, len(tabs))
	pinnedSet := make(map[string]struct{})
	for _, ref := range tabs {
		closingIDs[ref.TabID] = true
		if row := state.Tabs[ref.TabID]; row != nil && row.GetPinned() {
			pinnedSet[ref.TabID] = struct{}{}
		}
	}
	for id, row := range state.Tabs {
		if row == nil || !row.GetPinned() {
			continue
		}
		rootID := row.GetNativeRootAgentId()
		if rootID != "" && closingIDs[rootID] {
			pinnedSet[id] = struct{}{}
		}
	}
	if len(pinnedSet) == 0 {
		return nil
	}
	pinnedIDs := make([]string, 0, len(pinnedSet))
	for id := range pinnedSet {
		pinnedIDs = append(pinnedIDs, id)
	}
	slices.Sort(pinnedIDs)
	if len(pinnedIDs) == 1 {
		return cli.Newf(cli.CodeConflict, "cannot close pinned tab %s; unpin it first with \"leapmux tab unpin %s\"", pinnedIDs[0], pinnedIDs[0])
	}
	return cli.Newf(cli.CodeConflict, "cannot close %d pinned tabs (%s); unpin them first with \"leapmux tab unpin <tab>\"", len(pinnedIDs), strings.Join(pinnedIDs, ", "))
}

// freezeTabClose expands selected tabs to include all ordinary descendants and
// any native subagent views rooted on those tabs, capturing TabCloseGuards from
// the current LayoutStateSnapshot.
func freezeTabClose(state *layoutSnapshot, selected []layoutTabRef) tabCloseTopology {
	topology := tabCloseTopology{requested: selected}
	if state == nil {
		return topology
	}
	tabs := state.Tabs
	children := make(map[string][]string)
	ids := make([]string, 0, len(tabs))
	for id := range tabs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		row := tabs[id]
		if parent := row.GetParentTabId(); ordinaryTabRecord(row) && parent != "" {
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
	appendNative := func(ref layoutTabRef) {
		if !seenNative[ref.TabID] {
			topology.native = append(topology.native, ref)
			seenNative[ref.TabID] = true
		}
	}
	for _, ref := range selected {
		record := tabs[ref.TabID]
		if !ordinaryTabRecord(record) {
			appendNative(ref)
			continue
		}
		if hasSelectedAncestor(tabs, record, selectedIDs, ancestorBlocked) || covered[ref.TabID] {
			continue
		}
		queue := []string{ref.TabID}
		for i := 0; i < len(queue); i++ {
			tabID := queue[i]
			if covered[tabID] {
				continue
			}
			covered[tabID] = true
			tab := tabs[tabID]
			topology.ordinary = append(topology.ordinary, refForTab(tab))
			topology.guards = append(topology.guards, closeGuard(state, tab, workspaceByTile))
			if tabID != ref.TabID {
				topology.hasCascade = true
			}
			queue = append(queue, children[tabID]...)
		}
	}
	// Cascade off-tile native views rooted on closed ordinary tabs.
	for _, id := range ids {
		row := tabs[id]
		if row.GetNativeRootAgentId() != "" && covered[row.GetNativeRootAgentId()] {
			appendNative(refForTab(row))
		}
	}
	return topology
}

// keepTabsHint is the second remedy for a pinned tab on a closed tile.
const keepTabsHint = "pass --with-tabs=move to keep the tabs and their pins"

// reviewStructuralClose freezes the tabs that a close of target destroys, and
// refuses the close when a pin, the calling tab, or running work blocks it.
// physical holds the tabs on target. pinnedHint is the remedy to add to a refusal
// for a pinned tab, or "" when unpinning is the only one.
//
// The Hub admits only ordinary descendants beside the physical tabs, so the
// topology omits each native view outside physical. The Worker retires such a
// view when it closes the root agent. checkNoPinnedTabs still finds it when it is
// pinned.
func reviewStructuralClose(inv *cli.Invocation, lc *layoutCall, target string, physical []layoutTabRef, pinnedHint string) (tabCloseTopology, bulkTabCloseReview, error) {
	topology := freezeTabClose(lc.bs.State, physical)
	topology.native = slices.DeleteFunc(topology.native, func(ref layoutTabRef) bool {
		return !slices.Contains(physical, ref)
	})
	if err := checkNoPinnedTabs(lc.bs.State, topology.all()); err != nil {
		if pinnedHint != "" {
			err = cli.FromError(err).WithHint("%s", pinnedHint)
		}
		return topology, bulkTabCloseReview{}, err
	}
	if err := guardLayoutClose(target, topology.all(), boolFlag(inv, allowSelfFlag)); err != nil {
		return topology, bulkTabCloseReview{}, err
	}
	review, err := guardBulkCloseTabs(inv.Printer, lc, topology.ordinary, boolFlag(inv, "allow-busy"), false)
	return topology, review, err
}

func hasSelectedAncestor(tabs map[string]*leapmuxv1.LayoutTabRecord, row *leapmuxv1.LayoutTabRecord, selected, memo map[string]bool) bool {
	path := []string{}
	seen := map[string]bool{row.GetTab().GetTabId(): true}
	parent, blocked := row.GetParentTabId(), false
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
		parent = tabs[parent].GetParentTabId()
	}
	for _, id := range path {
		memo[id] = blocked
	}
	memo[row.GetTab().GetTabId()] = blocked
	return blocked
}

func closeGuard(state *layoutSnapshot, row *leapmuxv1.LayoutTabRecord, workspaceByTile map[string]string) *leapmuxv1.TabCloseGuard {
	wsID := row.GetWorkspaceId()
	if wsID == "" {
		tileID := row.GetTileId()
		var ok bool
		wsID, ok = workspaceByTile[tileID]
		if !ok {
			wsID = nodeWorkspaceFromState(state, tileID)
			workspaceByTile[tileID] = wsID
		}
	}
	return &leapmuxv1.TabCloseGuard{
		Tab:                 identForTab(refForTab(row)),
		ExpectedParentTabId: row.GetParentTabId(),
		ExpectedWorkspaceId: wsID,
		ExpectedWorkerId:    row.GetWorkerId(),
		ExpectedParentRev:   row.GetParentRev(),
	}
}

// closeTabsCommand builds a CloseTabsCommand covering every tab and guard in topology.
func (t tabCloseTopology) closeTabsCommand() *leapmuxv1.LayoutCommand {
	return cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs:   tabIdentities(t.all()),
		Guards: t.guards,
	})
}

// additionalCloseIdents returns the tabs in topology that are not part of physical.
func (t tabCloseTopology) additionalCloseIdents(physical []layoutTabRef) []*leapmuxv1.TabIdent {
	physSet := make(map[string]bool, len(physical))
	for _, p := range physical {
		physSet[p.TabID] = true
	}
	var extra []*leapmuxv1.TabIdent
	for _, ref := range t.all() {
		if !physSet[ref.TabID] {
			extra = append(extra, identForTab(ref))
		}
	}
	return extra
}

func closePlannedTabs(s *session, lc *layoutCall, topology tabCloseTopology, nativeHints map[string]string, action tabCloseWorktree, allowSelf, allowBusy bool) (any, error) {
	for _, chosen := range topology.all() {
		if err := guardTabClose(chosen.TabID, allowSelf); err != nil {
			return nil, err
		}
	}
	if topology.cascade() && action != closeWorktreeKeep {
		return nil, cli.Usagef("closing this tab also closes its child tabs").
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	allBrowserOrComputer := len(topology.ordinary) > 0 && !slices.ContainsFunc(topology.ordinary, func(ref layoutTabRef) bool {
		return ref.TabType != leapmuxv1.TabType_TAB_TYPE_BROWSER && ref.TabType != leapmuxv1.TabType_TAB_TYPE_COMPUTER
	})
	review, err := guardBulkCloseTabsWithOptions(s.inv.Printer, lc, topology.ordinary, bulkCloseGuardOptions{
		allowBusy:      allowBusy,
		keep:           true,
		skipGitInspect: action == closeWorktreeKeep && allBrowserOrComputer,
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
	if err := lc.submitCloseCommand(topology.closeTabsCommand(), topology.all()); err != nil {
		return nil, err
	}
	results := finishPlannedTabClose(s.ctx, lc, topology, action.answer(), string(action), review.BusyOverride)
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
		WorktreeRemovalVerdict: checkout.GetWorktreeRemovalVerdict(),
	}
}

func closeLostWorkerTab(s *session, lc *layoutCall, target tabTarget) (*tabCloseResult, error) {
	tabs := lc.bs.State.Tabs
	record := tabs[target.ID]
	workerID := record.GetWorkerId()
	if !ordinaryTabRecord(record) || workerID == "" || workerID != target.WorkerID {
		return nil, cli.Usagef("--layout-only requires a stale tab with a deregistered Worker")
	}
	if err := checkNoPinnedTabs(lc.bs.State, []layoutTabRef{refForTab(record)}); err != nil {
		return nil, err
	}
	err := hubCallUnary(s.ctx, s.c, leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure,
		&leapmuxv1.GetWorkerRequest{WorkerId: workerID}, &leapmuxv1.GetWorkerResponse{})
	switch {
	case err == nil:
		return nil, cli.Usagef("--layout-only requires a deregistered Worker. Worker %s is still registered", cli.ShortID(workerID))
	case connect.CodeOf(err) != connect.CodeNotFound:
		return nil, err
	}

	var children []layoutTabRef
	for _, row := range tabs {
		if ordinaryTabRecord(row) && row.GetParentTabId() == target.ID {
			children = append(children, refForTab(row))
		}
	}
	slices.SortFunc(children, func(a, b layoutTabRef) int { return cmp.Compare(a.TabID, b.TabID) })
	reparents := make([]*leapmuxv1.SetTabParentCommand, 0, len(children))
	for _, child := range children {
		reparents = append(reparents, &leapmuxv1.SetTabParentCommand{
			Tab:         identForTab(child),
			ParentTabId: "",
		})
	}
	targetRef := layoutTabRef{TabType: target.Type, TabID: target.ID}
	cmd := cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs:      []*leapmuxv1.TabIdent{identForTab(targetRef)},
		Reparents: reparents,
	})
	if err := lc.submitCloseCommand(cmd, []layoutTabRef{targetRef}); err != nil {
		return nil, err
	}
	s.invalidateLocatedTab(target.ID)
	return &tabCloseResult{ID: target.ID, Type: resolve.TabTypeWireName(target.Type), Status: "ok", Tombstoned: true}, nil
}

func closeNativeTranscript(s *session, lc *layoutCall, target tabTarget) (*tabCloseResult, error) {
	descendants, inspectionErr := nativeTranscriptDescendants(s, lc.bs.State, target)
	refs := make([]layoutTabRef, 0, 1+len(descendants))
	refs = append(refs, layoutTabRef{TabType: target.Type, TabID: target.ID})
	for _, id := range descendants {
		refs = append(refs, layoutTabRef{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: id})
	}
	if err := checkNoPinnedTabs(lc.bs.State, refs); err != nil {
		return nil, err
	}
	cmd := cmdCloseTabs(&leapmuxv1.CloseTabsCommand{
		Tabs: tabIdentities(refs),
	})
	if err := lc.submitCloseCommand(cmd, refs); err != nil {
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

func nativeTranscriptDescendants(s *session, state *layoutSnapshot, target tabTarget) ([]string, error) {
	tabs := state.Tabs
	row := tabs[target.ID]
	rootID, workerID := row.GetNativeRootAgentId(), row.GetWorkerId()
	if rootID == "" || workerID == "" {
		return nil, nil
	}
	openViews := make(map[string]bool)
	for id, row := range tabs {
		if id != target.ID && row.GetTab().GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT &&
			row.GetNativeRootAgentId() == rootID && row.GetWorkerId() == workerID {
			openViews[id] = true
		}
	}
	if len(openViews) == 0 {
		return nil, nil
	}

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

func addNativeCloseDescendants(s *session, state *layoutSnapshot, selected []tabTarget, topology *tabCloseTopology) map[string]string {
	ordinaryRoots := make(map[string]bool, len(topology.ordinary))
	for _, tab := range topology.ordinary {
		ordinaryRoots[tab.TabID] = true
	}
	seen := make(map[string]bool, len(topology.native))
	for _, tab := range topology.native {
		seen[tab.TabID] = true
	}
	tabs := state.Tabs
	type workerBatch struct {
		targetIDs []string
		openViews map[string]bool
	}
	batches := make(map[string]*workerBatch)
	var workerOrder []string
	for _, target := range selected {
		row := tabs[target.ID]
		root := row.GetNativeRootAgentId()
		workerID := row.GetWorkerId()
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
		if row.GetTab().GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT {
			continue
		}
		root := row.GetNativeRootAgentId()
		workerID := row.GetWorkerId()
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

// finishPlannedTabClose closes the tabs on their Workers after the Hub accepted
// the close. answer is what the user said about their worktrees, and shown is
// what the result says about them.
func finishPlannedTabClose(ctx context.Context, lc *layoutCall, topology tabCloseTopology, answer leapmuxv1.WorktreeAction, shown string, busyOverride bool) []*tabCloseResult {
	refs := topology.all()
	out := make([]*tabCloseResult, 0, len(refs))
	results := make(map[string]*tabCloseResult, len(refs))
	workerTabs := make([]layoutTabRef, 0, len(topology.ordinary))
	for _, tab := range topology.ordinary {
		if tabcreation.IsArtifactViewerTabType(tab.TabType) {
			results[tab.TabID] = &tabCloseResult{ID: tab.TabID, Type: resolve.TabTypeWireName(tab.TabType), Status: "closed", Tombstoned: true}
			continue
		}
		workerTabs = append(workerTabs, tab)
	}
	byWorker, order, workerless := groupTabsByWorker(workerTabs, lc.bs.State)
	var resultsMu sync.Mutex
	var workersGroup errgroup.Group
	workersGroup.SetLimit(8)
	for _, host := range order {
		tabs := byWorker[host]
		workersGroup.Go(func() error {
			channelErr := withBestEffortWorkerChannel(ctx, lc.c, host, func(w workerCall) error {
				watch := newCloseOutcomeWatch(lc.c, w)
				var tabsGroup errgroup.Group
				tabsGroup.SetLimit(8)
				for _, tab := range tabs {
					tabsGroup.Go(func() error {
						resp, err := dispatchWorkerClose(ctx, func(method string, in, out proto.Message) error {
							return w.Call(ctx, method, in, out)
						}, watch, host, tab.TabID, tab.TabType, answer)
						resultsMu.Lock()
						results[tab.TabID] = topologyCloseResult(tab, shown, busyOverride, resp, err)
						resultsMu.Unlock()
						return nil
					})
				}
				return tabsGroup.Wait()
			})
			if channelErr != nil {
				resultsMu.Lock()
				for _, tab := range tabs {
					results[tab.TabID] = topologyCloseResult(tab, shown, busyOverride, nil, channelErr)
				}
				resultsMu.Unlock()
			}
			return nil
		})
	}
	_ = workersGroup.Wait()
	for _, tab := range workerless {
		results[tab.TabID] = topologyCloseResult(tab, shown, busyOverride, nil, errors.New("the tab has no reachable Worker"))
	}
	for _, tab := range topology.native {
		results[tab.TabID] = &tabCloseResult{ID: tab.TabID, Type: resolve.TabTypeWireName(tab.TabType), Status: "ok", Tombstoned: true}
	}
	native := slices.Clone(topology.native)
	slices.SortFunc(native, func(a, b layoutTabRef) int { return cmp.Compare(a.TabID, b.TabID) })
	for _, tab := range slices.Concat(topology.requested, topology.ordinary, native) {
		if result := results[tab.TabID]; result != nil {
			out = append(out, result)
			delete(results, tab.TabID)
		}
	}
	return out
}

func topologyCloseResult(tab layoutTabRef, action string, busyOverride bool, response *leapmuxv1.TabCloseOutcome, err error) *tabCloseResult {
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

func submitStructuralTabClose(lc *layoutCall, topology tabCloseTopology, cmd *leapmuxv1.LayoutCommand, busyOverride bool) ([]*tabCloseResult, error) {
	if err := lc.submitCloseCommand(cmd, topology.all()); err != nil {
		return nil, err
	}
	// These commands have no option for the worktrees. They stay, but the user did not say so.
	return finishPlannedTabClose(lc.ctx, lc, topology, closeWorktreeUnspecified.answer(), string(closeWorktreeKeep), busyOverride), nil
}
