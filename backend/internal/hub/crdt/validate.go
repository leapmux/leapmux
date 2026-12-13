package crdt

import (
	"context"
	"math"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ValidationResult is the outcome of validating a single batch. When
// Reason != UNSPECIFIED, the batch is rejected and OffendingOpID
// names the first op that failed (or "" if the failure is
// batch-level).
type ValidationResult struct {
	Reason        leapmuxv1.BatchRejectionReason
	OffendingOpID string
	// Err is set when a permission lookup during auth validation failed
	// transiently (a store error), as opposed to a genuine deny. The caller
	// surfaces it as a retryable error instead of a permanent FORBIDDEN
	// op-rejection, so a brief DB hiccup does not silently drop a user's edit.
	// When Err is non-nil, Reason/OffendingOpID/AffectedEntities are meaningless.
	Err error
	// AffectedEntities maps EntityRef -> (preWorkspaceID,
	// postWorkspaceID). The manager broadcasts per-entity and uses
	// this to compute visibility transitions per subscriber.
	AffectedEntities map[EntityRef]EntityWorkspaceTransition
}

// EntityWorkspaceTransition is "where was this entity, where is it now".
type EntityWorkspaceTransition struct {
	Pre  string
	Post string
}

// ValidateBatch runs the full validation pipeline against working
// copies of the state. The batch's ops MUST already have canonical
// HLCs assigned (so LWW outcomes are well-defined). Returns the
// per-batch result plus the post-batch working state on success.
//
// The pre-batch tombstone check is run against `pre`; the per-op
// checks (parent_immutable, root_immutable, root_node_protected, ...)
// are run against snapshot states tracked along the way.
//
// `ctx` is threaded through to every AuthChecker call so the
// backing implementation (which hits the DB) can observe request
// cancellation. Tests typically pass `context.Background()`.
func ValidateBatch(
	ctx context.Context,
	pre *leapmuxv1.UserCrdtState,
	batch []*leapmuxv1.CrdtOp,
	internal bool,
	principalID string,
	auth AuthChecker,
) (ValidationResult, *leapmuxv1.UserCrdtState) {
	return validateBatch(ctx, pre, &leapmuxv1.OpBatch{Ops: batch}, internal, principalID, auth, tabAdmission{})
}

func validateBatch(
	ctx context.Context,
	pre *leapmuxv1.UserCrdtState,
	wireBatch *leapmuxv1.OpBatch,
	internal bool,
	principalID string,
	auth AuthChecker,
	admission tabAdmission,
) (ValidationResult, *leapmuxv1.UserCrdtState) {
	batch := wireBatch.GetOps()
	result := ValidationResult{
		AffectedEntities: map[EntityRef]EntityWorkspaceTransition{},
	}
	// Memoize per-batch auth lookups. Each predicate is backed by a DB
	// fetch (workspaces / workers); a batch with N ops
	// touching the same workspace would otherwise issue N round-trips on
	// the manager goroutine, blocking every other submitter for the user.
	if !internal {
		auth = &memoAuthChecker{inner: auth}
	}

	// 0. Every op must NAME something. Nothing downstream tolerates a target
	//    with an empty id: OpTarget happily returns EntityRef{Kind: Node,
	//    NodeID: ""}, the completeness check reports an offending entity id as
	//    its failure signal (so an empty one reads as "no failure"), and the
	//    batch then commits and broadcasts normally. The damage surfaces much
	//    later and far away -- AffectedEntitiesToProto writes the empty identity
	//    into transitions_payload, transitionEntryRef refuses to decode it,
	//    MissingTransitionOp therefore reports the op as uncovered, and EVERY
	//    subsequent resume for that user fails with ErrResumeCorrupt and logs a
	//    corrupt journal row. One such batch disables delta-resume for the whole
	//    retention window and makes each reconnect pay the full projection scan
	//    #267 exists to remove, while blaming storage for an ordinary bad op.
	//    Rejecting here keeps the encode/decode round-trip total by construction.
	//
	//    Every register op must also WRITE something. One that selects no
	//    register is a no-op that apply ignores, and it has no place in the
	//    journal.
	for _, op := range batch {
		if !OpTarget(op).HasIdentity() || selectsNoRegister(op) {
			result.Reason = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN
			result.OffendingOpID = op.GetOpId()
			return result, nil
		}
	}
	if hasPinEdit(wireBatch) {
		ws := pre.Workspaces[OpTarget(batch[0]).WorkspaceID]
		if !validPinBatch(wireBatch) || ws == nil || (batch[0].GetAddCheckoutPin() != nil && ws.Pins[batch[0].GetAddCheckoutPin().GetPinId()] != nil) {
			result.Reason = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN
			return result, nil
		}
	}
	var physicalTabs map[string]bool
	if !internal {
		reason, opID, err := validateTabAdmission(ctx, pre, wireBatch, admission)
		if reason != 0 || err != nil {
			result.Reason, result.OffendingOpID, result.Err = reason, opID, err
			return result, nil
		}
		// Check the reviewed physical set before applying layout operations.
		// A late arrival would otherwise appear stranded by the proposed close.
		if plans := wireBatch.GetStructuralTabClosePlans(); len(plans) > 0 {
			var exact bool
			physicalTabs, exact = physicalCloseTabs(pre, plans)
			if !exact {
				result.Reason = tabSubtreeChanged
				return result, nil
			}
		}
	}

	// 1. Pre-apply tombstone check. Walking once over `pre` is enough
	//    because creation-order ops within the batch can't observe
	//    pre-batch tombstones; the validator's "set on tombstoned
	//    entity" check is against pre-batch state only.
	//
	//    A same-batch ReviveTab rescues companion SetTab* ops on the SAME tab:
	//    the revive clears the tombstone in `working`, but the pre-check runs
	//    against `pre`, so without an exemption the Set ops would be rejected
	//    before the revive applies. Collect the batch's revived tab ids and
	//    exempt them here. The revive op itself is always exempt (it targets a
	//    tombstoned tab by design).
	revivedTabs := batchRevivedTabIDs(batch)
	for _, op := range batch {
		if msg := preApplyTombstoneCheck(pre, op, revivedTabs); msg != "" {
			result.Reason = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TOMBSTONED_TARGET
			result.OffendingOpID = op.GetOpId()
			return result, nil
		}
	}

	// 2. tab_id cross-TabType uniqueness — both inter-batch and intra-batch.
	if reason, opID := validateTabIDCrossTabTypes(pre, batch); reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
		result.Reason = reason
		result.OffendingOpID = opID
		return result, nil
	}

	// 3. parent_id set-once, root_immutable, hub-only-op.
	for _, op := range batch {
		if reason, opID := validateSetOnce(pre, op, internal); reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
			result.Reason = reason
			result.OffendingOpID = opID
			return result, nil
		}
	}

	// 4. Apply working copy. CloneStateForBatch shares record refs with
	// `pre` except for entities the batch actually touches, so the
	// per-batch clone cost scales with |touched|, not |total entities|.
	working := CloneStateForBatch(pre, batch)
	for _, op := range batch {
		Apply(working, op)
	}

	// Pre/post workspace resolution is bounded to the EntityRefs the
	// batch actually touches. The full workspaceForEntities walk used
	// to scan every node, tab, and window in the user doc twice per batch;
	// for a batch that touches one tile in a large user doc that's enormous
	// overkill.
	//
	// `resolved` carries one entry per batch op alongside its target
	// ref + pre/post workspace. Subsequent passes (auth, tracking)
	// consume this slice instead of re-computing OpTarget or doing map
	// lookups, so each downstream loop sees ref+workspace data inline.
	preRoots := registeredRoots(pre)
	postRoots := registeredRoots(working)
	if plans := wireBatch.GetStructuralTabClosePlans(); !internal && len(plans) != 0 &&
		!structuralCloseTargetsMatch(pre, working, preRoots, postRoots, plans) {
		result.Reason = tabSubtreeChanged
		return result, nil
	}
	resolved := make([]resolvedOp, len(batch))
	preWSCache := map[EntityRef]string{}
	postWSCache := map[EntityRef]string{}
	for i, op := range batch {
		ref := OpTarget(op)
		entry := resolvedOp{op: op, ref: ref}
		if ref.Kind != EntityKindUnknown {
			preW, ok := preWSCache[ref]
			if !ok {
				preW = workspaceForEntity(pre, ref, preRoots)
				preWSCache[ref] = preW
			}
			// Tombstone ops wipe the post-state registers used to resolve the
			// entity's workspace, so workspaceForEntity is destined to return
			// "" — and the tracking loop below pins postW to preW anyway.
			// Skip the redundant post-state walk.
			var postW string
			if IsTombstoneOp(op) {
				postW = ""
			} else if cached, ok := postWSCache[ref]; ok {
				postW = cached
			} else {
				postW = workspaceForEntity(working, ref, postRoots)
				postWSCache[ref] = postW
			}
			entry.preW = preW
			entry.postW = postW
		}
		resolved[i] = entry
	}

	// 5. Tab placement invariant: every live tab's tile_id must
	//    resolve to a raw-live leaf. Pre-existing tabs already passed
	//    this check on the batch that registered them, so we only
	//    re-validate tabs whose chain could plausibly have transitioned
	//    in this batch — see tabPlacementCheck for the restriction logic.
	if opID := tabPlacementCheck(working, batch); opID != "" {
		result.Reason = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_TAB_PLACEMENT_INVALID
		result.OffendingOpID = opID
		return result, nil
	}

	// 6. Value-domain validation per op.
	for _, op := range batch {
		if reason, opID := valueDomainCheck(op); reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
			result.Reason = reason
			result.OffendingOpID = opID
			return result, nil
		}
	}

	// 7. Completeness check on live records in post-batch state.
	if opID := completenessCheck(working, postRoots); opID != "" {
		result.Reason = leapmuxv1.BatchRejectionReason_BATCH_REJECTION_INCOMPLETE_RECORD
		result.OffendingOpID = opID
		return result, nil
	}

	// Build the post-state parent→children adjacency once. Every
	// downstream check that walks node subtrees (rootChecks →
	// subtreeHasOtherLive, floatingMoveCheck, the transitive-subtree
	// loop below) reuses this index instead of rescanning the full
	// `working.Nodes` map, dropping the per-batch cost from O(N · ops)
	// to O(N + subtree-size · ops).
	postChildren := BuildAllChildrenIndex(working)

	// 8. Root protection + uniqueness.
	if reason, opID := rootChecks(working, batch, internal, preRoots, postRoots, postChildren); reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
		result.Reason = reason
		result.OffendingOpID = opID
		return result, nil
	}

	// 9. Floating-window cross-workspace move requires empty subtree.
	if reason, opID := floatingMoveCheck(working, pre, batch, postChildren); reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
		result.Reason = reason
		result.OffendingOpID = opID
		return result, nil
	}

	// 10. Auth check per op (skipped under internal=true).
	if !internal {
		for _, r := range resolved {
			reason, opID, err := authCheck(ctx, r.op, r.preW, r.postW, principalID, auth)
			if err != nil {
				result.Err = err
				return result, nil
			}
			if reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
				result.Reason = reason
				result.OffendingOpID = opID
				return result, nil
			}
		}
	}

	// 10b. Worker-reference check. SetTabRegisterOp.worker_id pins a
	// tab to a worker; without this gate, any client (including a
	// trustless CLI) could write an arbitrary worker_id into the
	// CRDT and orphan the tab. Empty worker_id is allowed — that's
	// the "clear" case (file tabs that haven't picked a worker yet,
	// or explicit unassignment).
	if !internal {
		reason, opID, err := validateWorkerRefs(ctx, batch, principalID, auth)
		if err != nil {
			result.Err = err
			return result, nil
		}
		if reason != leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED {
			result.Reason = reason
			result.OffendingOpID = opID
			return result, nil
		}
	}
	if !internal {
		reason, opID, err := validateTabHierarchy(ctx, pre, working, preRoots, postRoots, wireBatch, physicalTabs, admission, principalID, auth)
		if reason != 0 || err != nil {
			result.Reason, result.OffendingOpID, result.Err = reason, opID, err
			return result, nil
		}
	}

	// 11. Build the workspaces / affected-entities tracking, plus
	//     the transitive subtree affected by floating-window moves.
	for _, r := range resolved {
		preW := r.preW
		postW := r.postW
		// Tombstone ops wipe the registers used to resolve the entity's
		// post-workspace (parent_id / tile_id / workspace_id), so the
		// `workspaceForEntities` lookup returns "" for the post-state.
		// Without this override the broadcast layer would treat tombstones
		// as a becoming-hidden transition and emit `EntityRemoved` — even
		// to the originating client, whose pending tombstone is then
		// dropped as if redacted out-of-view. Pin the entity to its
		// pre-workspace so subscribers that already saw it receive the
		// raw tombstone op via the visible-to-visible path and apply it
		// through `consumeRemote`.
		if postW == "" && IsTombstoneOp(r.op) {
			postW = preW
		}
		if existing, ok := result.AffectedEntities[r.ref]; ok {
			result.AffectedEntities[r.ref] = EntityWorkspaceTransition{
				Pre:  existing.Pre,
				Post: postW,
			}
		} else {
			result.AffectedEntities[r.ref] = EntityWorkspaceTransition{Pre: preW, Post: postW}
		}

		// Transitive subtree: a SetFloatingWindowRegister(workspace_id=…)
		// that actually moves the window pulls every descendant
		// node and every tab whose tile_id resolves into the
		// window's subtree across the visibility boundary. The
		// validator currently bounds non-root descendants to zero,
		// but tabs and the window's root NodeRecord still need
		// transitive entries.
		body, ok := r.op.GetBody().(*leapmuxv1.CrdtOp_SetFloatingWindowRegister)
		if !ok {
			continue
		}
		setOp := body.SetFloatingWindowRegister
		if _, isWS := setOp.GetField().(*leapmuxv1.SetFloatingWindowRegisterOp_WorkspaceId); !isWS {
			continue
		}
		if preW == postW {
			continue
		}
		postFW := working.GetFloatingWindows()[setOp.GetWindowId()]
		if postFW == nil {
			continue
		}
		rootID := postFW.GetRootNodeId()
		if rootID == "" {
			continue
		}
		subtree := collectSubtree(postChildren, rootID)
		for nodeID := range subtree {
			rec := working.GetNodes()[nodeID]
			if rec == nil || !HLCIsZero(rec.GetTombstoneAt()) {
				continue
			}
			nref := EntityRef{Kind: EntityKindNode, NodeID: nodeID}
			if _, exists := result.AffectedEntities[nref]; !exists {
				result.AffectedEntities[nref] = EntityWorkspaceTransition{Pre: preW, Post: postW}
			}
		}
		for _, t := range working.GetTabs() {
			if !HLCIsZero(t.GetTombstoneAt()) {
				continue
			}
			if !subtree[t.GetTileId().GetValue()] {
				continue
			}
			tref := EntityRef{Kind: EntityKindTab, TabType: t.GetTabType(), TabID: t.GetTabId()}
			if _, exists := result.AffectedEntities[tref]; !exists {
				result.AffectedEntities[tref] = EntityWorkspaceTransition{Pre: preW, Post: postW}
			}
		}
	}

	return result, working
}

// preApplyTombstoneCheck returns a non-empty string when the op
// targets an already-tombstoned entity in `pre`. Redundant tombstones
// (`Tombstone…` on something already tombstoned) are allowed; only Set
// ops on tombstoned entities are rejected.
func preApplyTombstoneCheck(pre *leapmuxv1.UserCrdtState, op *leapmuxv1.CrdtOp, revivedTabs map[string]struct{}) string {
	switch op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_TombstoneNode, *leapmuxv1.CrdtOp_TombstoneTab, *leapmuxv1.CrdtOp_TombstoneFloatingWindow:
		return ""
	case *leapmuxv1.CrdtOp_ReviveTab:
		// A revive targets a tombstoned tab by design; never reject it.
		return ""
	}
	ref := OpTarget(op)
	switch ref.Kind {
	case EntityKindNode:
		if rec, ok := pre.GetNodes()[ref.NodeID]; ok && !HLCIsZero(rec.GetTombstoneAt()) {
			return op.GetOpId()
		}
	case EntityKindTab:
		// A same-batch revive rescues companion Set ops on this tab; exempt it.
		if _, revived := revivedTabs[ref.TabID]; revived {
			return ""
		}
		if rec, ok := pre.GetTabs()[ref.TabID]; ok && !HLCIsZero(rec.GetTombstoneAt()) {
			return op.GetOpId()
		}
	case EntityKindFloatingWindow:
		if rec, ok := pre.GetFloatingWindows()[ref.WindowID]; ok && !HLCIsZero(rec.GetTombstoneAt()) {
			return op.GetOpId()
		}
	default:
		// EntityKindUnknown names no record to check, and a workspace root's
		// tombstone is governed by the root-immutable rules rather than here.
	}
	return ""
}

// batchRevivedTabIDs returns the set of tab ids a ReviveTab op in the batch
// targets. Used to exempt companion SetTab* ops from the pre-apply tombstone
// check so a revive + re-placement batch validates.
func batchRevivedTabIDs(batch []*leapmuxv1.CrdtOp) map[string]struct{} {
	out := map[string]struct{}{}
	for _, op := range batch {
		if rt, ok := op.GetBody().(*leapmuxv1.CrdtOp_ReviveTab); ok {
			if id := rt.ReviveTab.GetTab().GetTabId(); id != "" {
				out[id] = struct{}{}
			}
		}
	}
	return out
}

// validateSetOnce enforces the set-once rules (parent_id, root_node_id) and the
// hub-only gate. The hub-only gate is hoisted to the top via isHubOnlyOp so the
// set of hub-only ops is enumerable in one place; the per-op cases below carry
// only the set-once rules.
func validateSetOnce(pre *leapmuxv1.UserCrdtState, op *leapmuxv1.CrdtOp, internal bool) (leapmuxv1.BatchRejectionReason, string) {
	if isHubOnlyOp(op) && !internal {
		return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_HUB_ONLY_OP, op.GetOpId()
	}
	switch body := op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_SetNodeRegister:
		setOp := body.SetNodeRegister
		if _, ok := setOp.GetField().(*leapmuxv1.SetNodeRegisterOp_ParentId); ok {
			// parent_id is set-once: any write to a node already present
			// in pre-batch state is a re-parent attempt.
			if _, exists := pre.GetNodes()[setOp.GetNodeId()]; exists {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_PARENT_IMMUTABLE, op.GetOpId()
			}
		}
	case *leapmuxv1.CrdtOp_SetFloatingWindowRegister:
		setOp := body.SetFloatingWindowRegister
		if _, ok := setOp.GetField().(*leapmuxv1.SetFloatingWindowRegisterOp_RootNodeId); ok {
			if _, exists := pre.GetFloatingWindows()[setOp.GetWindowId()]; exists {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_ROOT_IMMUTABLE, op.GetOpId()
			}
		}
	case *leapmuxv1.CrdtOp_CreateWorkspace:
		// CreateWorkspace and TombstoneWorkspace are hub-only (isHubOnlyOp
		// above refuses them from a client).
		// The root a create carries is set-once: a create against a workspace
		// that already has a root is refused rather than ignored, so a
		// re-drained create can tell that the create already landed.
		// TombstoneWorkspace is idempotent on apply, so it has no case here.
		createOp := body.CreateWorkspace
		if rec, ok := pre.GetWorkspaces()[createOp.GetWorkspaceId()]; ok && rec.GetRootNodeId() != "" {
			return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_ROOT_IMMUTABLE, op.GetOpId()
		}
	}
	return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED, ""
}

// valueDomainCheck rejects NaN/±∞/out-of-range values.
func valueDomainCheck(op *leapmuxv1.CrdtOp) (leapmuxv1.BatchRejectionReason, string) {
	switch body := op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_SetNodeRegister:
		setOp := body.SetNodeRegister
		switch field := setOp.GetField().(type) {
		case *leapmuxv1.SetNodeRegisterOp_Ratios:
			if !validRatios(field.Ratios.GetValues()) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetNodeRegisterOp_RowRatios:
			if !validRatios(field.RowRatios.GetValues()) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetNodeRegisterOp_ColRatios:
			if !validRatios(field.ColRatios.GetValues()) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetNodeRegisterOp_Rows:
			if field.Rows == 0 || field.Rows > MaxGridDimension {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetNodeRegisterOp_Cols:
			if field.Cols == 0 || field.Cols > MaxGridDimension {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		}
	case *leapmuxv1.CrdtOp_SetFloatingWindowRegister:
		setOp := body.SetFloatingWindowRegister
		switch field := setOp.GetField().(type) {
		case *leapmuxv1.SetFloatingWindowRegisterOp_X:
			if !finite(field.X) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetFloatingWindowRegisterOp_Y:
			if !finite(field.Y) {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetFloatingWindowRegisterOp_Width:
			if !finite(field.Width) || field.Width <= 0 {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetFloatingWindowRegisterOp_Height:
			if !finite(field.Height) || field.Height <= 0 {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		case *leapmuxv1.SetFloatingWindowRegisterOp_Opacity:
			if !finite(field.Opacity) || field.Opacity < 0 || field.Opacity > 1 {
				return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_VALUE_DOMAIN, op.GetOpId()
			}
		}
	}
	return leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED, ""
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

const ratioTolerance = 1e-9

func validRatios(values []float64) bool {
	if len(values) == 0 {
		return true
	}
	sum := 0.0
	for _, v := range values {
		if !finite(v) || v < 0 {
			return false
		}
		sum += v
	}
	return math.Abs(sum-1.0) < ratioTolerance
}

// completenessCheck ensures every live (non-tombstoned) record has
// every required field populated. `roots` is the post-batch registered
// roots map (workspace + floating-window roots), reused from the
// caller's `registeredRoots(state)` precomputation so the parentless-
// node case doesn't re-scan workspaces+floating-windows per node.
func completenessCheck(state *leapmuxv1.UserCrdtState, roots rootSet) string {
	for id, t := range state.GetTabs() {
		if !HLCIsZero(t.GetTombstoneAt()) {
			continue
		}
		if t.GetTileId() == nil || t.GetTileId().GetValue() == "" {
			return id
		}
		if t.GetWorkerId() == nil || t.GetWorkerId().GetValue() == "" {
			return id
		}
		if t.GetPosition() == nil {
			return id
		}
	}
	for id, n := range state.GetNodes() {
		if !HLCIsZero(n.GetTombstoneAt()) {
			continue
		}
		if n.GetKind() == nil {
			return id
		}
		// Non-root nodes must have a parent_id and a position, and that
		// parent must itself be LIVE.
		if n.GetParentId() == "" {
			// Allowed only when registered as a workspace or
			// floating-window root.
			if _, isRoot := roots.roots[id]; !isRoot {
				return id
			}
		} else {
			if n.GetPosition() == nil {
				return id
			}
			// A parent that is tombstoned (or gone entirely) leaves this node
			// live and unreachable from any registered root -- the same Rule 15
			// violation the parentless case above rejects, one link down.
			//
			// It is not hypothetical. applyLifecycleDelete enumerates a
			// workspace's entities from a captured generation and only then
			// submits, so a node created in that window is tombstoned nowhere:
			// its parent goes, it does not, and nothing ever collects it --
			// compaction prunes only tombstoned records, and the workspace
			// record is gone so no later enumeration reaches it. The sibling
			// race on TABS is already caught here's neighbour
			// (tabPlacementCheck's full walk rejects a tab over a tombstoned
			// tile), which is what makes this the right altitude: the two races
			// then share one mechanism and one recovery -- the batch is
			// rejected, applyLifecycleDelete returns an error, and the outbox
			// row is retried against the newer state.
			if parent, ok := state.GetNodes()[n.GetParentId()]; !ok || !HLCIsZero(parent.GetTombstoneAt()) {
				return id
			}
		}
		switch n.GetKind().GetValue() {
		case leapmuxv1.NodeKind_NODE_KIND_SPLIT:
			if n.GetDirection() == nil || n.GetRatios() == nil {
				return id
			}
		case leapmuxv1.NodeKind_NODE_KIND_GRID:
			if n.GetRows() == nil || n.GetCols() == nil {
				return id
			}
			if n.GetRowRatios() == nil || n.GetColRatios() == nil {
				return id
			}
		default:
			// LEAF has no shape registers to require, and UNSPECIFIED is caught
			// by the kind check above rather than here.
		}
	}
	for id, fw := range state.GetFloatingWindows() {
		if !HLCIsZero(fw.GetTombstoneAt()) {
			continue
		}
		if fw.GetWorkspaceId() == nil || fw.GetWorkspaceId().GetValue() == "" {
			return id
		}
		if fw.GetRootNodeId() == "" {
			return id
		}
		if fw.GetX() == nil || fw.GetY() == nil || fw.GetWidth() == nil || fw.GetHeight() == nil || fw.GetOpacity() == nil {
			return id
		}
	}
	return ""
}
