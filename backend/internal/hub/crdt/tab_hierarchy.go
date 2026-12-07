package crdt

import (
	"context"
	"errors"
	"maps"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
)

const (
	tabParentInvalid  = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PARENT_INVALID
	tabSubtreeChanged = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_SUBTREE_CHANGED
)

type tabAdmission struct {
	ordinaryTabID string
	nativeTabID   string
	lookupReceipt func(context.Context, string) (*PublicationReceipt, error)
	submitter     *TabSubmitAuthorization
}

// TabSubmitAuthorization carries the credentials used for public tab mutations
// through to canonical validation. WorkerScope still limits machine reach.
type TabSubmitAuthorization struct {
	Scopes        authscope.ScopeSet
	WorkerRetired func(context.Context, string) (bool, error)
}

// OrdinaryLiveTab reports whether tab is a live ordinary tab (not tombstoned,
// carrying an ordinary parent_tab_id register, and not a native subagent view).
func OrdinaryLiveTab(tab *leapmuxv1.TabRecord) bool {
	return tab != nil && HLCIsZero(tab.GetTombstoneAt()) && tab.GetParentTabId() != nil && tab.GetNativeRootAgentId() == nil
}

func ordinaryLiveTab(tab *leapmuxv1.TabRecord) bool {
	return OrdinaryLiveTab(tab)
}

// CanParentTabType reports whether tabType may own child tabs. Viewers (file,
// image, artifact) can be explicit children of an agent or terminal, never
// parents themselves.
func CanParentTabType(tabType leapmuxv1.TabType) bool {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return true
	default:
		return false
	}
}

// CanParentTab reports whether tab is an ordinary live tab that may own child
// tabs.
func CanParentTab(tab *leapmuxv1.TabRecord) bool {
	return OrdinaryLiveTab(tab) && CanParentTabType(tab.GetTabType())
}

func canParentTab(tab *leapmuxv1.TabRecord) bool {
	return CanParentTab(tab)
}

func nativeLiveTab(tab *leapmuxv1.TabRecord) bool {
	return tab != nil && HLCIsZero(tab.GetTombstoneAt()) && tab.GetNativeRootAgentId().GetValue() != ""
}

func tabIdentity(tab *leapmuxv1.TabRecord) *leapmuxv1.TabIdent {
	return &leapmuxv1.TabIdent{TabType: tab.GetTabType(), TabId: tab.GetTabId()}
}

func sameTabIdentity(tab *leapmuxv1.TabRecord, ident *leapmuxv1.TabIdent) bool {
	return tab != nil && tab.GetTabType() == ident.GetTabType() && tab.GetTabId() == ident.GetTabId()
}

func tabWorkspace(state *leapmuxv1.UserCrdtState, roots rootSet, tab *leapmuxv1.TabRecord) string {
	workspace, live := resolveTileWorkspace(state, tab.GetTileId().GetValue(), roots)
	if !live {
		return ""
	}
	return workspace
}

func makeTabTombstone(tab *leapmuxv1.TabRecord) *leapmuxv1.CrdtOp {
	return &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_TombstoneTab{
		TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: tabIdentity(tab)},
	}}
}

func setOrdinaryParent(tab *leapmuxv1.TabIdent, parentID string) *leapmuxv1.CrdtOp {
	return &leapmuxv1.CrdtOp{OpId: id.Generate(), Body: &leapmuxv1.CrdtOp_SetTabRegister{
		SetTabRegister: &leapmuxv1.SetTabRegisterOp{Tab: tab, Field: &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: parentID}},
	}}
}

func validateTabAdmission(ctx context.Context, pre *leapmuxv1.UserCrdtState, batch *leapmuxv1.OpBatch, admission tabAdmission) (leapmuxv1.BatchRejectionReason, string, error) {
	if admission.lookupReceipt != nil {
		admission.lookupReceipt = memoizedReceiptLookup(admission.lookupReceipt)
	}
	for _, op := range batch.GetOps() {
		ref := OpTarget(op)
		if ref.Kind != EntityKindTab {
			continue
		}
		current := pre.GetTabs()[ref.TabID]
		if set := op.GetSetTabRegister(); set != nil {
			switch set.GetField().(type) {
			case *leapmuxv1.SetTabRegisterOp_ParentTabId:
				if admission.ordinaryTabID != ref.TabID && !ordinaryLiveTab(current) {
					return tabParentInvalid, op.GetOpId(), nil
				}
			case *leapmuxv1.SetTabRegisterOp_NativeRootAgentId:
				if admission.nativeTabID != ref.TabID {
					return tabParentInvalid, op.GetOpId(), nil
				}
			case *leapmuxv1.SetTabRegisterOp_WorkerId:
				if (ordinaryLiveTab(current) || nativeLiveTab(current)) && set.GetWorkerId() != current.GetWorkerId().GetValue() {
					return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, op.GetOpId(), nil
				}
			}
		}
		registerOrRevive := op.GetSetTabRegister() != nil || op.GetReviveTab() != nil
		if !registerOrRevive || (op.GetReviveTab() == nil && current != nil && HLCIsZero(current.GetTombstoneAt())) {
			continue
		}
		if ref.TabID == admission.ordinaryTabID || ref.TabID == admission.nativeTabID {
			continue
		}
		if admission.lookupReceipt != nil {
			_, err := admission.lookupReceipt(ctx, ref.TabID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return 0, "", err
			}
			if err == nil {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TOMBSTONED_TARGET, op.GetOpId(), nil
			}
		}
		if admission.submitter != nil {
			return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_HUB_ONLY_OP, op.GetOpId(), nil
		}
	}
	return 0, "", nil
}

func memoizedReceiptLookup(lookup func(context.Context, string) (*PublicationReceipt, error)) func(context.Context, string) (*PublicationReceipt, error) {
	type lookupResult struct {
		receipt *PublicationReceipt
		err     error
	}
	results := map[string]lookupResult{}
	return func(ctx context.Context, tabID string) (*PublicationReceipt, error) {
		if cached, ok := results[tabID]; ok {
			return cached.receipt, cached.err
		}
		receipt, err := lookup(ctx, tabID)
		results[tabID] = lookupResult{receipt: receipt, err: err}
		return receipt, err
	}
}

func validateTabHierarchy(ctx context.Context, pre, post *leapmuxv1.UserCrdtState, preRoots, postRoots rootSet, batch *leapmuxv1.OpBatch, physicalTabs map[string]bool, admission tabAdmission, principal string, auth AuthChecker) (leapmuxv1.BatchRejectionReason, string, error) {
	retiredCache := make(map[string]bool)
	checkWorkerRetired := func(workerID string) (bool, error) {
		if retired, ok := retiredCache[workerID]; ok {
			return retired, nil
		}
		if admission.submitter == nil || admission.submitter.WorkerRetired == nil {
			return false, nil
		}
		retired, err := admission.submitter.WorkerRetired(ctx, workerID)
		if err != nil {
			return false, err
		}
		retiredCache[workerID] = retired
		return retired, nil
	}
	var retiredChildClearOpID string
	for _, op := range batch.GetOps() {
		set := op.GetSetTabRegister()
		if _, ok := set.GetField().(*leapmuxv1.SetTabRegisterOp_ParentTabId); !ok {
			continue
		}
		childID := set.GetTab().GetTabId()
		child := post.GetTabs()[childID]
		if !ordinaryLiveTab(child) {
			return tabParentInvalid, op.GetOpId(), nil
		}
		if childID == admission.ordinaryTabID {
			// The connector's captured origin supplies parent reach at publication.
			continue
		}
		childWorkerID := child.GetWorkerId().GetValue()
		childAllowed, err := auth.CanUseWorker(ctx, childWorkerID, principal)
		if err != nil {
			return tabParentInvalid, op.GetOpId(), err
		}
		if !childAllowed {
			// Lost-Worker stale-tab recovery may detach surviving direct children
			// whose own Worker is also retired; validateTabClose confirms the
			// batch is a pure lost-Worker recovery before permitting this clear.
			if set.GetParentTabId() == "" && admission.submitter != nil && admission.submitter.WorkerRetired != nil {
				retired, retiredErr := checkWorkerRetired(childWorkerID)
				if retiredErr != nil {
					return 0, "", retiredErr
				}
				if retired {
					if retiredChildClearOpID == "" {
						retiredChildClearOpID = op.GetOpId()
					}
					continue
				}
			}
			return tabParentInvalid, op.GetOpId(), nil
		}
		if parentID := set.GetParentTabId(); parentID != "" {
			parent := post.GetTabs()[parentID]
			if !canParentTab(parent) {
				return tabParentInvalid, op.GetOpId(), nil
			}
			parentAllowed, err := auth.CanUseWorker(ctx, parent.GetWorkerId().GetValue(), principal)
			if err != nil || !parentAllowed {
				return tabParentInvalid, op.GetOpId(), err
			}
		}
	}
	reason, opID, lostWorkerRecovery, err := validateTabClose(ctx, pre, post, preRoots, batch, physicalTabs, admission.submitter, checkWorkerRetired, principal, auth)
	if reason != 0 || err != nil {
		return reason, opID, err
	}
	if retiredChildClearOpID != "" && !lostWorkerRecovery {
		return tabParentInvalid, retiredChildClearOpID, nil
	}
	if topologyCanChange(batch) && !validTabForest(post, postRoots) {
		return tabParentInvalid, "", nil
	}
	return 0, "", nil
}

func topologyCanChange(batch *leapmuxv1.OpBatch) bool {
	if batchHasStructuralOp(batch.GetOps()) {
		return true
	}
	for _, op := range batch.GetOps() {
		if op.GetTombstoneTab() != nil || op.GetReviveTab() != nil {
			return true
		}
		switch op.GetSetTabRegister().GetField().(type) {
		case *leapmuxv1.SetTabRegisterOp_ParentTabId, *leapmuxv1.SetTabRegisterOp_TileId:
			return true
		}
	}
	return false
}

func validTabForest(state *leapmuxv1.UserCrdtState, roots rootSet) bool {
	workspaces := make(map[string]string)
	workspace := func(tab *leapmuxv1.TabRecord) string {
		tile := tab.GetTileId().GetValue()
		if result, ok := workspaces[tile]; ok {
			return result
		}
		result := tabWorkspace(state, roots, tab)
		workspaces[tile] = result
		return result
	}
	visited := make(map[string]bool)
	for _, tab := range state.GetTabs() {
		if !ordinaryLiveTab(tab) || tab.GetParentTabId().GetValue() == "" || visited[tab.GetTabId()] {
			continue
		}
		chain := make(map[string]struct{})
		for current := tab; current.GetParentTabId().GetValue() != "" && !visited[current.GetTabId()]; {
			currentID := current.GetTabId()
			if _, cycle := chain[currentID]; cycle {
				return false
			}
			chain[currentID] = struct{}{}
			parent := state.GetTabs()[current.GetParentTabId().GetValue()]
			if !canParentTab(parent) || workspace(current) == "" || workspace(current) != workspace(parent) {
				return false
			}
			current = parent
		}
		for tabID := range chain {
			visited[tabID] = true
		}
	}
	return true
}

func ordinaryChildren(state *leapmuxv1.UserCrdtState) map[string][]*leapmuxv1.TabRecord {
	children := make(map[string][]*leapmuxv1.TabRecord)
	for _, tab := range state.GetTabs() {
		if parentID := tab.GetParentTabId().GetValue(); parentID != "" && ordinaryLiveTab(tab) {
			children[parentID] = append(children[parentID], tab)
		}
	}
	return children
}

// tabSubtree walks iteratively so the number of parent edges does not limit nesting.
func tabSubtree(children map[string][]*leapmuxv1.TabRecord, root *leapmuxv1.TabRecord) []*leapmuxv1.TabRecord {
	tabs := []*leapmuxv1.TabRecord{root}
	for i := 0; i < len(tabs); i++ {
		tabs = append(tabs, children[tabs[i].GetTabId()]...)
	}
	return tabs
}

func closeTargetMatches(pre *leapmuxv1.UserCrdtState, roots rootSet, tab *leapmuxv1.TabRecord, target *leapmuxv1.TabCloseTarget) bool {
	parent := tab.GetParentTabId()
	return ordinaryLiveTab(tab) && sameTabIdentity(tab, target.GetTab()) &&
		target.GetParentTabId() == parent.GetValue() &&
		target.GetParentHlc() != nil && HLCCmp(target.GetParentHlc(), parent.GetHlc()) == 0 &&
		target.GetWorkerId() == tab.GetWorkerId().GetValue() &&
		target.GetWorkspaceId() == tabWorkspace(pre, roots, tab)
}

func validateTabClose(ctx context.Context, pre, post *leapmuxv1.UserCrdtState, roots rootSet, batch *leapmuxv1.OpBatch, physicalTabs map[string]bool, submitter *TabSubmitAuthorization, checkWorkerRetired func(string) (bool, error), principal string, auth AuthChecker) (leapmuxv1.BatchRejectionReason, string, bool, error) {
	closed := make(map[string]string)
	for _, op := range batch.GetOps() {
		if tombstone := op.GetTombstoneTab(); tombstone != nil {
			tabID := tombstone.GetTab().GetTabId()
			current := pre.GetTabs()[tabID]
			if ordinaryLiveTab(current) || nativeLiveTab(current) {
				if _, duplicate := closed[tabID]; duplicate || HLCIsZero(post.GetTabs()[tabID].GetTombstoneAt()) {
					return tabSubtreeChanged, op.GetOpId(), false, nil
				}
				closed[tabID] = op.GetOpId()
			}
		}
	}
	if len(closed) == 0 && len(batch.GetTabClosePlans()) == 0 && len(batch.GetStructuralTabClosePlans()) == 0 {
		return 0, "", false, nil
	}
	children := ordinaryChildren(pre)
	reviewed := make(map[string]struct{})
	for _, plan := range batch.GetTabClosePlans() {
		root := pre.GetTabs()[plan.GetRoot().GetTab().GetTabId()]
		if !closeTargetMatches(pre, roots, root, plan.GetRoot()) {
			return tabSubtreeChanged, "", false, nil
		}
		subtree := tabSubtree(children, root)
		if len(subtree) != len(plan.GetDescendants())+1 {
			return tabSubtreeChanged, "", false, nil
		}
		targets := make(map[string]*leapmuxv1.TabCloseTarget, len(subtree))
		targets[root.GetTabId()] = plan.GetRoot()
		for _, target := range plan.GetDescendants() {
			targetID := target.GetTab().GetTabId()
			if _, duplicate := targets[targetID]; duplicate {
				return tabSubtreeChanged, "", false, nil
			}
			targets[targetID] = target
		}
		for _, tab := range subtree {
			tabID := tab.GetTabId()
			if _, overlap := reviewed[tabID]; overlap || closed[tabID] == "" || !closeTargetMatches(pre, roots, tab, targets[tabID]) {
				return tabSubtreeChanged, "", false, nil
			}
			reviewed[tabID] = struct{}{}
		}
	}

	for _, op := range batch.GetOps() {
		tabID := OpTarget(op).TabID
		if closed[tabID] != "" && (op.GetSetTabRegister() != nil || op.GetReviveTab() != nil) {
			return tabSubtreeChanged, op.GetOpId(), false, nil
		}
	}

	if !validatePhysicalClose(pre, physicalTabs, closed, reviewed, children) {
		return tabSubtreeChanged, "", false, nil
	}
	lostWorkerCloses := 0
	for _, tabID := range slices.Sorted(maps.Keys(closed)) {
		opID := closed[tabID]
		tab := pre.GetTabs()[tabID]
		workerID := tab.GetWorkerId().GetValue()
		if submitter != nil {
			if !submitter.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ) || !submitter.Scopes.Allows(authscope.TabCloseScope(tab.GetTabType())) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, opID, false, nil
			}
			allowed, err := auth.CanUseWorker(ctx, workerID, principal)
			if err != nil {
				return 0, "", false, err
			}
			if !allowed {
				if submitter.WorkerRetired == nil {
					return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, opID, false, nil
				}
				retired, err := checkWorkerRetired(workerID)
				if err != nil {
					return 0, "", false, err
				}
				if !retired {
					return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INVALID_WORKER_REF, opID, false, nil
				}
				// The owner can remove a stale tab and detach its children.
				// The exception cannot authorize any live Worker teardown.
				lostWorkerCloses++
				continue
			}
		}
		if ordinaryLiveTab(tab) && len(children[tabID]) != 0 {
			if _, ok := reviewed[tabID]; !ok {
				return tabSubtreeChanged, opID, false, nil
			}
		}
	}
	if lostWorkerCloses != 0 && (lostWorkerCloses != len(closed) || len(reviewed) != 0 || len(batch.GetStructuralTabClosePlans()) != 0) {
		return tabSubtreeChanged, "", false, nil
	}
	if lostWorkerCloses != 0 && !validateLostWorkerEdgeClears(batch, closed, children) {
		return tabSubtreeChanged, "", false, nil
	}
	return 0, "", lostWorkerCloses != 0, nil
}

// A lost-Worker recovery can only clear the current direct surviving edges
// of the tabs it removes. A child moved since review keeps its new parent.
func validateLostWorkerEdgeClears(batch *leapmuxv1.OpBatch, closed map[string]string, children map[string][]*leapmuxv1.TabRecord) bool {
	expected := make(map[string]leapmuxv1.TabType)
	for tabID := range closed {
		for _, child := range children[tabID] {
			if closed[child.GetTabId()] == "" {
				expected[child.GetTabId()] = child.GetTabType()
			}
		}
	}
	for _, op := range batch.GetOps() {
		if op.GetTombstoneTab() != nil {
			continue
		}
		set := op.GetSetTabRegister()
		tab := set.GetTab()
		parent, ok := set.GetField().(*leapmuxv1.SetTabRegisterOp_ParentTabId)
		kind, expectedChild := expected[tab.GetTabId()]
		if !ok || parent.ParentTabId != "" || !expectedChild || kind != tab.GetTabType() {
			return false
		}
		delete(expected, tab.GetTabId())
	}
	return len(expected) == 0
}

// physicalCloseTabs verifies that the reviewed physical membership still
// matches the committed layout. It does not expand ordinary descendants.
func physicalCloseTabs(pre *leapmuxv1.UserCrdtState, plans []*leapmuxv1.StructuralTabClosePlan) (map[string]bool, bool) {
	plansByRoot := make(map[string]*leapmuxv1.StructuralTabClosePlan, len(plans))
	for _, plan := range plans {
		var rootID string
		switch target := plan.GetTarget().(type) {
		case *leapmuxv1.StructuralTabClosePlan_NodeId:
			rootID = target.NodeId
		case *leapmuxv1.StructuralTabClosePlan_FloatingWindowId:
			window := pre.GetFloatingWindows()[target.FloatingWindowId]
			if window == nil || !HLCIsZero(window.GetTombstoneAt()) {
				return nil, false
			}
			rootID = window.GetRootNodeId()
		default:
			return nil, false
		}
		if node := pre.GetNodes()[rootID]; node == nil || !HLCIsZero(node.GetTombstoneAt()) {
			return nil, false
		}
		if _, duplicate := plansByRoot[rootID]; duplicate {
			return nil, false
		}
		plansByRoot[rootID] = plan
	}
	children := BuildLiveChildrenIndex(pre)
	nodeRoot := make(map[string]string)
	for rootID := range plansByRoot {
		for _, nodeID := range subtreePostOrder(children, rootID) {
			if _, overlap := nodeRoot[nodeID]; overlap {
				return nil, false
			}
			nodeRoot[nodeID] = rootID
		}
	}
	physicalByRoot := make(map[string]map[string]leapmuxv1.TabType, len(plansByRoot))
	for rootID := range plansByRoot {
		physicalByRoot[rootID] = make(map[string]leapmuxv1.TabType)
	}
	for tabID, tab := range pre.GetTabs() {
		if tab == nil || !HLCIsZero(tab.GetTombstoneAt()) {
			continue
		}
		if rootID := nodeRoot[tab.GetTileId().GetValue()]; rootID != "" {
			physicalByRoot[rootID][tabID] = tab.GetTabType()
		}
	}
	physical := make(map[string]bool)
	for rootID, plan := range plansByRoot {
		// Distinct roots can review the same subtree even when it has no tabs.
		parentID := pre.GetNodes()[rootID].GetParentId()
		for remaining := len(pre.GetNodes()); parentID != ""; remaining-- {
			if remaining == 0 {
				return nil, false
			}
			if _, overlap := plansByRoot[parentID]; overlap {
				return nil, false
			}
			parent := pre.GetNodes()[parentID]
			if parent == nil || !HLCIsZero(parent.GetTombstoneAt()) {
				break
			}
			parentID = parent.GetParentId()
		}
		expected := physicalByRoot[rootID]
		if len(expected) != len(plan.GetPhysicalTabs()) {
			return nil, false
		}
		for _, tab := range plan.GetPhysicalTabs() {
			tabType, exists := expected[tab.GetTabId()]
			if !exists || tabType != tab.GetTabType() {
				return nil, false
			}
			physical[tab.GetTabId()] = true
			delete(expected, tab.GetTabId())
		}
	}
	return physical, true
}

// structuralCloseTargetsMatch checks the resulting layout against the reviewed
// targets. A registered root can collapse in place, and an inverse split can
// migrate tabs from the surviving sibling when it tombstones the reviewed leaf.
func structuralCloseTargetsMatch(pre, post *leapmuxv1.UserCrdtState, preRoots, postRoots rootSet, plans []*leapmuxv1.StructuralTabClosePlan) bool {
	retainedRoots := make(map[string]bool)
	for _, plan := range plans {
		switch target := plan.GetTarget().(type) {
		case *leapmuxv1.StructuralTabClosePlan_FloatingWindowId:
			windowID := target.FloatingWindowId
			rootID := pre.GetFloatingWindows()[windowID].GetRootNodeId()
			if HLCIsZero(post.GetFloatingWindows()[windowID].GetTombstoneAt()) || HLCIsZero(post.GetNodes()[rootID].GetTombstoneAt()) {
				return false
			}
		case *leapmuxv1.StructuralTabClosePlan_NodeId:
			nodeID := target.NodeId
			node := post.GetNodes()[nodeID]
			if _, registered := preRoots.roots[nodeID]; !registered {
				if HLCIsZero(node.GetTombstoneAt()) {
					return false
				}
				continue
			}
			// The node must become an empty leaf under the same root
			// registration. A leaf-kind write also clears an existing root
			// leaf in a recursive CLI close.
			if !HLCIsZero(node.GetTombstoneAt()) || node.GetKind().GetValue() != leapmuxv1.NodeKind_NODE_KIND_LEAF ||
				HLCCmp(node.GetKind().GetHlc(), pre.GetNodes()[nodeID].GetKind().GetHlc()) <= 0 ||
				postRoots.workspaceRoots[nodeID] != preRoots.workspaceRoots[nodeID] || postRoots.windowRoots[nodeID] != preRoots.windowRoots[nodeID] {
				return false
			}
			retainedRoots[nodeID] = true
		default:
			return false
		}
	}
	if len(retainedRoots) == 0 {
		return true
	}
	for _, node := range post.GetNodes() {
		if HLCIsZero(node.GetTombstoneAt()) && retainedRoots[node.GetParentId()] {
			return false
		}
	}
	for _, tab := range post.GetTabs() {
		if HLCIsZero(tab.GetTombstoneAt()) && retainedRoots[tab.GetTileId().GetValue()] {
			return false
		}
	}
	return true
}

func validatePhysicalClose(pre *leapmuxv1.UserCrdtState, physical map[string]bool, closed map[string]string, reviewed map[string]struct{}, children map[string][]*leapmuxv1.TabRecord) bool {
	if physical == nil {
		return true
	}

	expanded := maps.Clone(physical)
	for tabID := range physical {
		if ordinaryLiveTab(pre.GetTabs()[tabID]) {
			stack := append([]*leapmuxv1.TabRecord(nil), children[tabID]...)
			for len(stack) != 0 {
				next := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				descendant := next.GetTabId()
				if !expanded[descendant] {
					expanded[descendant] = true
					stack = append(stack, children[descendant]...)
				}
			}
		}
	}
	if len(expanded) != len(closed) {
		return false
	}
	for tabID := range expanded {
		if closed[tabID] == "" {
			return false
		}
		if ordinaryLiveTab(pre.GetTabs()[tabID]) {
			if _, ok := reviewed[tabID]; !ok {
				return false
			}
		}
	}
	return true
}
