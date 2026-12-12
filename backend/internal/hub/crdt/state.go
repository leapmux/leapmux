package crdt

import (
	"maps"
	"math"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// PruneTombstonesAtOrBelow drops layout tombstones at or below watermark.
// It mutates state in place and returns the number of records pruned.
// Native transcript tombstones retain their immutable account-scoped identity.
// Ordinary tab identities are stored separately in publication receipts.
//
// Safety: callers MUST pass a PRIVATE, UNPUBLISHED state -- a fresh
// CloneState, never `m.state` -- AND must only invoke this with
// `watermark <= state.CompactionWatermark`.
//
// The private-clone precondition replaced "hold the manager mutex (write
// lock)", which was correct only while every reader held m.mu.RLock for the
// whole of its read. It no longer is: a reader may capture the generation
// pointer and walk it lock-free (materializedFromState), because a PUBLISHED
// generation is never mutated -- see commitState. Deleting from a published
// generation would break that for every such reader, and the damage is not
// confined to the current one: CloneStateForBatch aliases untouched entity maps
// and nextStateGeneration aliases all four, so a delete here reaches back into
// every older generation sharing that map. maybeCompact therefore prunes the
// clone it is about to publish, holding nothing.
//
// Pruning is safe under those preconditions because:
//
//   - HLC monotonicity: new ops carry canonical HLCs strictly above
//     `maxHlc >= watermark`, so the pre-apply tombstone check can never
//     reference a pruned record. The check is short-circuit-friendly
//     ("record exists AND record is tombstoned" → reject); a missing
//     record is treated as not-yet-created, which is exactly the
//     desired outcome.
//   - Stale-epoch retries: clients preserve each batch's first submission
//     epoch. Cleanup retains its dedup row while its committed epoch is
//     accepted. A lost-acknowledgement retry therefore returns the original
//     result or fails the stale-epoch check before Apply; reconnecting cannot
//     give the old batch a new epoch or fresh canonical HLCs.
//   - Id collision: client-minted ids are 48-char nanoids (62^48 search
//     space); a legitimate retry of a pre-tombstone batch hits the
//     dedup row while its epoch is accepted, or fails the epoch check once
//     that epoch is two or more behind.
//   - Subscribers connected before the pruning still hold the original
//     tombstone records locally and continue to apply remote ops
//     correctly. New subscribers bootstrap from the pruned state and
//     see the entity as if it never existed.
func PruneTombstonesAtOrBelow(state *leapmuxv1.UserCrdtState, watermark *leapmuxv1.HLC) int {
	if state == nil || HLCIsZero(watermark) {
		return 0
	}
	pruned := 0
	for id, n := range state.GetNodes() {
		ts := n.GetTombstoneAt()
		if HLCIsZero(ts) {
			continue
		}
		if HLCCmp(ts, watermark) <= 0 {
			delete(state.GetNodes(), id)
			pruned++
		}
	}
	for id, t := range state.GetTabs() {
		ts := t.GetTombstoneAt()
		if HLCIsZero(ts) || t.GetNativeRootAgentId().GetValue() != "" {
			continue
		}
		if HLCCmp(ts, watermark) <= 0 {
			delete(state.GetTabs(), id)
			pruned++
		}
	}
	for id, fw := range state.GetFloatingWindows() {
		ts := fw.GetTombstoneAt()
		if HLCIsZero(ts) {
			continue
		}
		if HLCCmp(ts, watermark) <= 0 {
			delete(state.GetFloatingWindows(), id)
			pruned++
		}
	}
	for wsID, ws := range state.GetWorkspaces() {
		var copyWS *leapmuxv1.WorkspaceContentsRecord
		for pinID, pin := range ws.GetPins() {
			if removed := pin.GetRemovedAt(); !HLCIsZero(removed) && HLCCmp(removed, watermark) <= 0 {
				if copyWS == nil {
					copyWS = proto.CloneOf(ws)
					state.Workspaces[wsID] = copyWS
				}
				delete(copyWS.Pins, pinID)
				pruned++
			}
		}
	}
	return pruned
}

// NewState returns an empty UserCrdtState seeded with the given user id.
// The workspaces map is initialized empty; the lifecycle create/delete
// paths add and remove entries via CreateWorkspaceOp /
// TombstoneWorkspaceOp in the op log (the same serialized pipeline every
// other op flows through).
func NewState(userID string) *leapmuxv1.UserCrdtState {
	return &leapmuxv1.UserCrdtState{
		UserId:          userID,
		Nodes:           map[string]*leapmuxv1.NodeRecord{},
		Tabs:            map[string]*leapmuxv1.TabRecord{},
		FloatingWindows: map[string]*leapmuxv1.FloatingWindowRecord{},
		Workspaces:      map[string]*leapmuxv1.WorkspaceContentsRecord{},
		MaxHlc:          &leapmuxv1.HLC{},
		CurrentEpoch:    1,
	}
}

// Apply mutates state in place, applying op with its canonical_hlc
// already set. Apply assumes the op has passed validation and that
// canonical_hlc is set; behavior is otherwise undefined.
//
// The transition function is:
//
//   - Op that identifies no entity, or register op that selects no register:
//     drop, and create no record. MaxHlc still advances, as it does for every
//     op.
//   - Tombstone op: write tombstone_at if hlc > current; clear all
//     non-tombstone registers on the entity.
//   - Set op on a tombstoned entity: drop (remove-wins).
//   - Set op on a live entity: replace the targeted register if
//     (op.canonical_hlc, op.origin_client_id) > current register HLC.
//   - parent_id (set-once): write only if pre-state is "" (zero value).
//
// Apply also normalizes -0.0 to +0.0 for every double register so
// byte-equal comparison across permutations is tractable.
func Apply(state *leapmuxv1.UserCrdtState, op *leapmuxv1.CrdtOp) {
	canon := op.GetCanonicalHlc()
	if canon == nil {
		return
	}
	advanceMaxHLC(state, canon)
	// The validator's own predicate. Bootstrap replays journal ops without the
	// validator, so Apply checks again: an op with an empty id would create a
	// record under the empty key, which every reader treats as a real entity.
	if !OpTarget(op).HasIdentity() || selectsNoRegister(op) {
		return
	}

	switch body := op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_SetNodeRegister:
		applySetNodeRegister(state, body.SetNodeRegister, canon)
	case *leapmuxv1.CrdtOp_TombstoneNode:
		applyTombstoneNode(state, body.TombstoneNode, canon)
	case *leapmuxv1.CrdtOp_SetTabRegister:
		applySetTabRegister(state, body.SetTabRegister, canon)
	case *leapmuxv1.CrdtOp_TombstoneTab:
		applyTombstoneTab(state, body.TombstoneTab, canon)
	case *leapmuxv1.CrdtOp_ReviveTab:
		applyReviveTab(state, body.ReviveTab, canon)
	case *leapmuxv1.CrdtOp_SetFloatingWindowRegister:
		applySetFloatingWindowRegister(state, body.SetFloatingWindowRegister, canon)
	case *leapmuxv1.CrdtOp_TombstoneFloatingWindow:
		applyTombstoneFloatingWindow(state, body.TombstoneFloatingWindow, canon)
	case *leapmuxv1.CrdtOp_AddCheckoutPin:
		add := body.AddCheckoutPin
		ws := state.Workspaces[add.GetWorkspaceId()]
		if ws == nil || ws.Pins[add.GetPinId()] != nil {
			return
		}
		if ws.Pins == nil {
			ws.Pins = make(map[string]*leapmuxv1.CheckoutPin)
		}
		ws.Pins[add.GetPinId()] = &leapmuxv1.CheckoutPin{WorkerId: add.GetWorkerId(), AddedAt: HLCClone(canon)}
	case *leapmuxv1.CrdtOp_RemoveCheckoutPin:
		remove := body.RemoveCheckoutPin
		pin := state.Workspaces[remove.GetWorkspaceId()].GetPins()[remove.GetPinId()]
		if pin != nil && HLCCmp(canon, pin.RemovedAt) > 0 {
			pin.RemovedAt = HLCClone(canon)
		}
	case *leapmuxv1.CrdtOp_CreateWorkspace:
		applyCreateWorkspace(state, body.CreateWorkspace)
	case *leapmuxv1.CrdtOp_TombstoneWorkspace:
		applyTombstoneWorkspace(state, body.TombstoneWorkspace)
	}
}

func advanceMaxHLC(state *leapmuxv1.UserCrdtState, hlc *leapmuxv1.HLC) {
	if HLCCmp(hlc, state.GetMaxHlc()) > 0 {
		state.MaxHlc = HLCClone(hlc)
	}
}

// canonicalizeZero collapses -0.0 to +0.0 so byte-equal output is
// well-defined. IEEE-754 makes -0.0 == 0.0 evaluate true, so we have
// to inspect the sign bit explicitly.
func canonicalizeZero(v float64) float64 {
	if math.Signbit(v) && v == 0 {
		return 0
	}
	return v
}

func canonicalizeZeros(values []float64) []float64 {
	out := make([]float64, len(values))
	for i, v := range values {
		out[i] = canonicalizeZero(v)
	}
	return out
}

// shouldWrite reports whether a write at hlc / clientID should
// supersede the current register HLC. The tie-break rule is
// (physical, logical, client_id) — but the comparison is folded into
// HLCCmp so the same rule is applied consistently.
func shouldWrite(currentHLC, opHLC *leapmuxv1.HLC) bool {
	return HLCCmp(opHLC, currentHLC) > 0
}

// --- LWW write helpers ---
//
// Each helper owns the canonical "compare HLC, replace whole wrapper"
// body for one LWW shape. They take a **wrapper so the caller can
// pass &rec.Field directly; the helper rewrites the slot only when
// the op's HLC strictly succeeds the current wrapper's HLC. Doubles
// canonicalise -0 → +0 so two clients that emit -0 vs +0 don't disagree
// on otherwise-identical state.

func setLWWString(slot **leapmuxv1.LWWString, hlc *leapmuxv1.HLC, value string) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWString{Value: value, Hlc: HLCClone(hlc)}
	}
}

func setLWWInt32(slot **leapmuxv1.LWWInt32, hlc *leapmuxv1.HLC, value int32) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWInt32{Value: value, Hlc: HLCClone(hlc)}
	}
}

func setLWWUint32(slot **leapmuxv1.LWWUint32, hlc *leapmuxv1.HLC, value uint32) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWUint32{Value: value, Hlc: HLCClone(hlc)}
	}
}

func setLWWDouble(slot **leapmuxv1.LWWDouble, hlc *leapmuxv1.HLC, value float64) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWDouble{Value: canonicalizeZero(value), Hlc: HLCClone(hlc)}
	}
}

func setLWWDoubles(slot **leapmuxv1.LWWDoubles, hlc *leapmuxv1.HLC, values []float64) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWDoubles{
			Value: &leapmuxv1.DoubleList{Values: canonicalizeZeros(values)},
			Hlc:   HLCClone(hlc),
		}
	}
}

func setLWWDirection(slot **leapmuxv1.LWWDirection, hlc *leapmuxv1.HLC, value leapmuxv1.SplitDirection) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWDirection{Value: value, Hlc: HLCClone(hlc)}
	}
}

func setLWWNodeKind(slot **leapmuxv1.LWWNodeKind, hlc *leapmuxv1.HLC, value leapmuxv1.NodeKind) {
	if shouldWrite((*slot).GetHlc(), hlc) {
		*slot = &leapmuxv1.LWWNodeKind{Value: value, Hlc: HLCClone(hlc)}
	}
}

// --- Node register transitions ---

func applySetNodeRegister(state *leapmuxv1.UserCrdtState, op *leapmuxv1.SetNodeRegisterOp, hlc *leapmuxv1.HLC) {
	id := op.GetNodeId()
	rec, ok := state.Nodes[id]
	if !ok {
		rec = &leapmuxv1.NodeRecord{NodeId: id}
		state.Nodes[id] = rec
	}
	if !HLCIsZero(rec.GetTombstoneAt()) {
		// Remove-wins: every later op on a tombstoned node is dropped.
		return
	}
	switch field := op.GetField().(type) {
	case *leapmuxv1.SetNodeRegisterOp_Kind:
		setLWWNodeKind(&rec.Kind, hlc, field.Kind)
	case *leapmuxv1.SetNodeRegisterOp_ParentId:
		// Set-once: only writes when slot is empty.
		if rec.GetParentId() == "" {
			rec.ParentId = field.ParentId
		}
	case *leapmuxv1.SetNodeRegisterOp_Position:
		setLWWString(&rec.Position, hlc, field.Position)
	case *leapmuxv1.SetNodeRegisterOp_Direction:
		setLWWDirection(&rec.Direction, hlc, field.Direction)
	case *leapmuxv1.SetNodeRegisterOp_Ratios:
		setLWWDoubles(&rec.Ratios, hlc, field.Ratios.GetValues())
	case *leapmuxv1.SetNodeRegisterOp_Rows:
		setLWWUint32(&rec.Rows, hlc, field.Rows)
	case *leapmuxv1.SetNodeRegisterOp_Cols:
		setLWWUint32(&rec.Cols, hlc, field.Cols)
	case *leapmuxv1.SetNodeRegisterOp_RowRatios:
		setLWWDoubles(&rec.RowRatios, hlc, field.RowRatios.GetValues())
	case *leapmuxv1.SetNodeRegisterOp_ColRatios:
		setLWWDoubles(&rec.ColRatios, hlc, field.ColRatios.GetValues())
	}
}

func applyTombstoneNode(state *leapmuxv1.UserCrdtState, op *leapmuxv1.TombstoneNodeOp, hlc *leapmuxv1.HLC) {
	id := op.GetNodeId()
	rec := state.Nodes[id]
	// Materialize the cleared tombstoned record both when no record
	// exists (so future Set ops drop under remove-wins) and when the
	// incoming HLC dominates the existing tombstone.
	if rec == nil || HLCCmp(hlc, rec.GetTombstoneAt()) > 0 {
		state.Nodes[id] = &leapmuxv1.NodeRecord{NodeId: id, TombstoneAt: HLCClone(hlc)}
	}
}

// --- Tab register transitions ---
//
// Apply admits a tab op only when its TabIdent carries both a type and an id
// (EntityRef.HasIdentity), so these read the two without a second check.

func applySetTabRegister(state *leapmuxv1.UserCrdtState, op *leapmuxv1.SetTabRegisterOp, hlc *leapmuxv1.HLC) {
	id, tabType := op.GetTab().GetTabId(), op.GetTab().GetTabType()
	rec, ok := state.Tabs[id]
	if !ok {
		rec = &leapmuxv1.TabRecord{TabType: tabType, TabId: id}
		state.Tabs[id] = rec
	}
	if rec.GetTabType() != tabType {
		// Defense in depth: validator already rejected this. Drop.
		return
	}
	if !HLCIsZero(rec.GetTombstoneAt()) {
		return
	}
	switch field := op.GetField().(type) {
	case *leapmuxv1.SetTabRegisterOp_TileId:
		setLWWString(&rec.TileId, hlc, field.TileId)
	case *leapmuxv1.SetTabRegisterOp_Position:
		setLWWString(&rec.Position, hlc, field.Position)
	case *leapmuxv1.SetTabRegisterOp_WorkerId:
		setLWWString(&rec.WorkerId, hlc, field.WorkerId)
	case *leapmuxv1.SetTabRegisterOp_DisplayMode:
		setLWWInt32(&rec.DisplayMode, hlc, field.DisplayMode)
	case *leapmuxv1.SetTabRegisterOp_FileViewMode:
		setLWWInt32(&rec.FileViewMode, hlc, field.FileViewMode)
	case *leapmuxv1.SetTabRegisterOp_FileDiffBase:
		setLWWString(&rec.FileDiffBase, hlc, field.FileDiffBase)
	case *leapmuxv1.SetTabRegisterOp_ParentTabId:
		setLWWString(&rec.ParentTabId, hlc, field.ParentTabId)
	case *leapmuxv1.SetTabRegisterOp_NativeRootAgentId:
		setLWWString(&rec.NativeRootAgentId, hlc, field.NativeRootAgentId)
	}
}

func applyTombstoneTab(state *leapmuxv1.UserCrdtState, op *leapmuxv1.TombstoneTabOp, hlc *leapmuxv1.HLC) {
	id, tabType := op.GetTab().GetTabId(), op.GetTab().GetTabType()
	rec := state.Tabs[id]
	// The tombstone is a true LWW register over both tombstone and revive
	// writes: a tombstone applies only when its HLC is newer than the current
	// tombstone AND the last revive (revived_at). Without the revive check, a
	// redelivered or out-of-order tombstone older than a successful revive
	// would re-close a tab the user reopened.
	if rec == nil || (HLCCmp(hlc, rec.GetTombstoneAt()) > 0 && HLCCmp(hlc, rec.GetRevivedAt()) > 0) {
		// Preserve the existing tab_type when one is on file (it's
		// immutable on the record); fall back to the op's tab_type
		// when materializing a tombstone for a never-seen tab.
		if rec != nil {
			tabType = rec.GetTabType()
		}
		state.Tabs[id] = &leapmuxv1.TabRecord{
			TabType:     tabType,
			TabId:       id,
			TombstoneAt: HLCClone(hlc),
		}
		if rec.GetNativeRootAgentId() != nil {
			state.Tabs[id].NativeRootAgentId = rec.GetNativeRootAgentId()
			state.Tabs[id].WorkerId = rec.GetWorkerId()
		}
	}
}

// applyReviveTab clears a tab's tombstone so a CLOSED tab can re-open. The
// revive is itself an LWW register write on the tombstone register: it clears
// TombstoneAt only when its HLC is strictly newer than the tombstone. An
// older-than-tombstone revive is a no-op (remove-wins for CONCURRENT
// set-vs-tombstone stays). Unlike applyTombstoneTab, revive preserves the
// record in place -- the same batch's SetTab* ops (co-scheduled after the
// revive) repopulate the tile/worker/position registers, and the post-batch
// completeness check demands they be present.
//
// The revive's HLC is recorded on revived_at as a monotone max: a redelivered
// or out-of-order revive can never regress revived_at below a prior successful
// revive. applyTombstoneTab requires a tombstone to be newer than BOTH the
// tombstone and the last revive, so regressing revived_at would let a later
// tombstone (newer than the stale revive, older than the real one) re-close a
// tab the user reopened. A losing revive (older than the tombstone) is a no-op
// and never stamps revived_at.
func applyReviveTab(state *leapmuxv1.UserCrdtState, op *leapmuxv1.ReviveTabOp, hlc *leapmuxv1.HLC) {
	id, tabType := op.GetTab().GetTabId(), op.GetTab().GetTabType()
	rec, ok := state.Tabs[id]
	if !ok {
		// A revive of a never-seen tab: materialize a live record (the same
		// batch's Set ops complete it). tab_type comes from the op's TabIdent.
		state.Tabs[id] = &leapmuxv1.TabRecord{
			TabType:   tabType,
			TabId:     id,
			RevivedAt: HLCClone(hlc),
		}
		return
	}
	if HLCCmp(hlc, rec.GetTombstoneAt()) > 0 {
		rec.TombstoneAt = nil
	}
	// revived_at is a monotone max: a winning revive keeps the newer of the
	// incoming and the existing revive HLC. A losing revive (the branch above
	// did not fire) still must not regress revived_at, so take the max here
	// unconditionally -- a stale redelivered revive older than the current
	// revived_at changes nothing.
	if HLCCmp(hlc, rec.GetRevivedAt()) > 0 {
		rec.RevivedAt = HLCClone(hlc)
	}
}

// --- Floating window register transitions ---

func applySetFloatingWindowRegister(state *leapmuxv1.UserCrdtState, op *leapmuxv1.SetFloatingWindowRegisterOp, hlc *leapmuxv1.HLC) {
	id := op.GetWindowId()
	rec, ok := state.FloatingWindows[id]
	if !ok {
		rec = &leapmuxv1.FloatingWindowRecord{WindowId: id}
		state.FloatingWindows[id] = rec
	}
	if !HLCIsZero(rec.GetTombstoneAt()) {
		return
	}
	switch field := op.GetField().(type) {
	case *leapmuxv1.SetFloatingWindowRegisterOp_WorkspaceId:
		setLWWString(&rec.WorkspaceId, hlc, field.WorkspaceId)
	case *leapmuxv1.SetFloatingWindowRegisterOp_X:
		setLWWDouble(&rec.X, hlc, field.X)
	case *leapmuxv1.SetFloatingWindowRegisterOp_Y:
		setLWWDouble(&rec.Y, hlc, field.Y)
	case *leapmuxv1.SetFloatingWindowRegisterOp_Width:
		setLWWDouble(&rec.Width, hlc, field.Width)
	case *leapmuxv1.SetFloatingWindowRegisterOp_Height:
		setLWWDouble(&rec.Height, hlc, field.Height)
	case *leapmuxv1.SetFloatingWindowRegisterOp_Opacity:
		setLWWDouble(&rec.Opacity, hlc, field.Opacity)
	case *leapmuxv1.SetFloatingWindowRegisterOp_RootNodeId:
		// Set-once.
		if rec.GetRootNodeId() == "" {
			rec.RootNodeId = field.RootNodeId
		}
	}
}

func applyTombstoneFloatingWindow(state *leapmuxv1.UserCrdtState, op *leapmuxv1.TombstoneFloatingWindowOp, hlc *leapmuxv1.HLC) {
	id := op.GetWindowId()
	rec := state.FloatingWindows[id]
	if rec == nil || HLCCmp(hlc, rec.GetTombstoneAt()) > 0 {
		state.FloatingWindows[id] = &leapmuxv1.FloatingWindowRecord{
			WindowId:    id,
			TombstoneAt: HLCClone(hlc),
		}
	}
}

// --- Workspace records ---

// applyCreateWorkspace creates a workspace's WorkspaceContentsRecord with its
// set-once root. The record is created when absent; an existing record keeps
// any root it already holds and takes this one only when its root is empty. So
// a re-drained create seed batch (after a transient consume fault) never
// clobbers a workspace the user has since rooted or populated. Apply never
// reaches it with an empty workspace id (see Apply's identity check).
//
// A dangling entry after a restart-then-delete-then-restart cycle is harmless:
// SQL `workspaces.deleted_at` is authoritative for visibility,
// ListAccessibleWorkspaces excludes deleted rows, and SubscriberFilter is built
// from that list -- so the dangling CRDT record can't reach any subscriber's
// projection.
func applyCreateWorkspace(state *leapmuxv1.UserCrdtState, op *leapmuxv1.CreateWorkspaceOp) {
	wsID := op.GetWorkspaceId()
	rec, ok := state.Workspaces[wsID]
	if !ok {
		rec = &leapmuxv1.WorkspaceContentsRecord{WorkspaceId: wsID}
		state.Workspaces[wsID] = rec
	}
	if rec.GetRootNodeId() == "" {
		rec.RootNodeId = op.GetRootNodeId()
	}
}

// applyTombstoneWorkspace removes the WorkspaceContentsRecord map entry.
// Idempotent: deleting an already-absent workspace is a no-op, so a
// re-drained delete batch (after a transient consume fault) is safe.
func applyTombstoneWorkspace(state *leapmuxv1.UserCrdtState, op *leapmuxv1.TombstoneWorkspaceOp) {
	delete(state.Workspaces, op.GetWorkspaceId())
}

// CloneState returns a deep copy of an UserCrdtState. Used by paths
// that mutate every record (manager bootstrap, tests). `proto.Clone`
// is deep on maps + nested messages so a single call covers every
// record kind plus the workspaces map. We re-allocate any nil maps
// because callers (Apply → ensureNode/Tab/FloatingWindow) assign into
// them directly and proto.Clone preserves nil-vs-empty.
//
// Most validator hot paths should use CloneStateForBatch instead — it
// deep-clones only the records the batch touches and shares refs for
// the rest, dropping per-batch cost from O(total entities) to
// O(|touched|).
func CloneState(state *leapmuxv1.UserCrdtState) *leapmuxv1.UserCrdtState {
	if state == nil {
		return nil
	}
	out := proto.Clone(state).(*leapmuxv1.UserCrdtState)
	ensureStateMaps(out)
	return out
}

// nextStateGeneration returns a new state header whose entity maps ALIAS
// `s`'s. It is the O(1) copy-on-write publish for a mutation that touches only
// header fields (the epoch, the watermarks) and no record.
//
// It exists because a published generation must never be mutated in place --
// see commitState's doc for the invariant and who depends on it. Writing
// `m.state.CurrentEpoch = n` under m.mu.Lock is correct only against readers
// that hold m.mu.RLock for their whole read; a reader that captures the
// generation pointer and walks it lock-free (materializedFromState) would race.
//
// Aliasing the maps is safe for THIS caller class and only this one: a
// header-only change writes no entry, so the shared maps are read-only from
// both generations. A mutation that adds, removes or replaces a record must go
// through CloneState / CloneStateForBatch instead, which is what every op does.
func nextStateGeneration(s *leapmuxv1.UserCrdtState) *leapmuxv1.UserCrdtState {
	if s == nil {
		return nil
	}
	out := newStateHeader(s)
	out.Nodes = s.GetNodes()
	out.Tabs = s.GetTabs()
	out.FloatingWindows = s.GetFloatingWindows()
	out.Workspaces = s.GetWorkspaces()
	return out
}

// nextStateGenerationWithOwnMaps returns a new generation whose four entity
// maps are the new generation's OWN, holding the same record pointers.
//
// It is the publish for a mutation that ADDS OR REMOVES entries but never
// touches a record's fields -- today that is compaction's tombstone prune, and
// nothing else. The cost is one pointer copy per entity, against
// `CloneState`'s protobuf-reflective deep clone of every record: ~7k pointer
// copies rather than ~60k message allocations on a 2400-node / 4800-tab
// account, paid on the manager goroutine (compaction shares the select loop
// with submitCh / internalCh / taskCh, so every queued submit waits it out).
//
// Sharing the RECORDS is what makes it cheap and is safe for the same reason
// CloneStateForBatch's aliasing of untouched records is: nothing mutates a
// record in place. Copying the MAPS is what makes it correct where
// nextStateGeneration would not be -- a delete on an aliased map reaches back
// into every older generation sharing it, including one a lock-free reader
// (materializedFromState) is walking right now.
//
// nil maps stay nil: maps.Clone(nil) is nil, and a caller that only deletes
// never needs an allocated one.
func nextStateGenerationWithOwnMaps(s *leapmuxv1.UserCrdtState) *leapmuxv1.UserCrdtState {
	if s == nil {
		return nil
	}
	out := newStateHeader(s)
	out.Nodes = maps.Clone(s.GetNodes())
	out.Tabs = maps.Clone(s.GetTabs())
	out.FloatingWindows = maps.Clone(s.GetFloatingWindows())
	out.Workspaces = maps.Clone(s.GetWorkspaces())
	return out
}

// newStateHeader returns a fresh generation carrying `src`'s NON-ENTITY fields
// and no records; the caller supplies the four entity maps, aliased or cloned
// as its copy semantics require.
//
// One home for the header field list because there are two hand-written
// generation builders (nextStateGeneration and CloneStateForBatch — CloneState
// uses proto.Clone and tracks new fields automatically). A field added to
// UserCrdtState had to be remembered in both, and being forgotten in either
// silently drops it from every commit or every epoch bump, with no test that
// would notice. Extending this one function is now the whole change.
//
// The HLC fields are deep-cloned because a caller may bump max_hlc while
// compaction advances the watermarks concurrently; EpochStartedAt is a
// timestamp that is only ever replaced wholesale, never mutated in place.
func newStateHeader(src *leapmuxv1.UserCrdtState) *leapmuxv1.UserCrdtState {
	return &leapmuxv1.UserCrdtState{
		UserId:               src.GetUserId(),
		MaxHlc:               HLCClone(src.GetMaxHlc()),
		CompactionWatermark:  HLCClone(src.GetCompactionWatermark()),
		OpRetentionWatermark: HLCClone(src.GetOpRetentionWatermark()),
		CurrentEpoch:         src.GetCurrentEpoch(),
		EpochStartedAt:       src.GetEpochStartedAt(),
	}
}

// CloneStateForBatch returns a working copy of `pre` suitable for the
// validator's Apply pass. The cost scales with the *kinds* of entities
// the batch touches — not the full state — because Apply only writes
// to the one entity map matching each op's body type:
//
//   - For each entity kind that the batch can write to (Nodes for any
//     SetNodeRegister/TombstoneNode op, Tabs for Set/TombstoneTab, …),
//     the corresponding map is cloned via `maps.Clone` and every
//     touched record's slot is deep-cloned so Apply's in-place
//     mutations land on the clone.
//   - For an entity kind no op in the batch can write to, the map is
//     shared with `pre`. A tab-only batch in a 50k-node user doc skips
//     three O(N) map copies.
//
// Safety invariant: Apply must only ever mutate records (and the map
// slot) of the entity kind matching the op's body. The unit tests in
// state_clone_for_batch_test.go pin this contract so future op
// additions can't silently regress.
//
// Top-level HLC fields (max_hlc, compaction_watermark,
// op_retention_watermark) are deep-cloned because Apply may bump
// max_hlc on every op and compaction may advance the watermarks
// concurrently with the validator's Apply pass.
func CloneStateForBatch(pre *leapmuxv1.UserCrdtState, batch []*leapmuxv1.CrdtOp) *leapmuxv1.UserCrdtState {
	if pre == nil {
		return nil
	}
	touched := batchTouchedIDs(batch)
	out := newStateHeader(pre)

	if len(touched.nodes) == 0 {
		out.Nodes = pre.GetNodes()
	} else {
		out.Nodes = maps.Clone(pre.GetNodes())
		if out.Nodes == nil {
			out.Nodes = map[string]*leapmuxv1.NodeRecord{}
		}
		for id := range touched.nodes {
			if n, ok := out.Nodes[id]; ok {
				out.Nodes[id] = cloneNode(n)
			}
		}
	}

	if len(touched.tabs) == 0 {
		out.Tabs = pre.GetTabs()
	} else {
		out.Tabs = maps.Clone(pre.GetTabs())
		if out.Tabs == nil {
			out.Tabs = map[string]*leapmuxv1.TabRecord{}
		}
		for id := range touched.tabs {
			if t, ok := out.Tabs[id]; ok {
				out.Tabs[id] = cloneTab(t)
			}
		}
	}

	if len(touched.windows) == 0 {
		out.FloatingWindows = pre.GetFloatingWindows()
	} else {
		out.FloatingWindows = maps.Clone(pre.GetFloatingWindows())
		if out.FloatingWindows == nil {
			out.FloatingWindows = map[string]*leapmuxv1.FloatingWindowRecord{}
		}
		for id := range touched.windows {
			if fw, ok := out.FloatingWindows[id]; ok {
				out.FloatingWindows[id] = cloneFloatingWindow(fw)
			}
		}
	}

	if len(touched.workspaces) == 0 {
		out.Workspaces = pre.GetWorkspaces()
	} else {
		out.Workspaces = maps.Clone(pre.GetWorkspaces())
		if out.Workspaces == nil {
			out.Workspaces = map[string]*leapmuxv1.WorkspaceContentsRecord{}
		}
		for id := range touched.workspaces {
			if ws, ok := out.Workspaces[id]; ok {
				// Pin updates mutate nested records in the working copy.
				out.Workspaces[id] = proto.CloneOf(ws)
			}
		}
	}

	return out
}

// touchedIDs is the per-batch set of ids whose records the validator
// may mutate via Apply. Membership is derived from each op's
// EntityRef; ops with EntityKindUnknown contribute nothing.
type touchedIDs struct {
	nodes      map[string]bool
	tabs       map[string]bool
	windows    map[string]bool
	workspaces map[string]bool
}

func batchTouchedIDs(batch []*leapmuxv1.CrdtOp) touchedIDs {
	t := touchedIDs{
		nodes:      map[string]bool{},
		tabs:       map[string]bool{},
		windows:    map[string]bool{},
		workspaces: map[string]bool{},
	}
	for _, op := range batch {
		ref := OpTarget(op)
		switch ref.Kind {
		case EntityKindNode:
			t.nodes[ref.NodeID] = true
		case EntityKindTab:
			t.tabs[ref.TabID] = true
		case EntityKindFloatingWindow:
			t.windows[ref.WindowID] = true
		case EntityKindWorkspaceRoot:
			t.workspaces[ref.WorkspaceID] = true
		default:
			// EntityKindUnknown names no entity, so it touches no id set.
		}
	}
	return t
}

func ensureStateMaps(s *leapmuxv1.UserCrdtState) {
	if s.Nodes == nil {
		s.Nodes = map[string]*leapmuxv1.NodeRecord{}
	}
	if s.Tabs == nil {
		s.Tabs = map[string]*leapmuxv1.TabRecord{}
	}
	if s.FloatingWindows == nil {
		s.FloatingWindows = map[string]*leapmuxv1.FloatingWindowRecord{}
	}
	if s.Workspaces == nil {
		s.Workspaces = map[string]*leapmuxv1.WorkspaceContentsRecord{}
	}
}

func cloneNode(n *leapmuxv1.NodeRecord) *leapmuxv1.NodeRecord {
	if n == nil {
		return nil
	}
	return proto.Clone(n).(*leapmuxv1.NodeRecord)
}

func cloneTab(t *leapmuxv1.TabRecord) *leapmuxv1.TabRecord {
	if t == nil {
		return nil
	}
	return proto.Clone(t).(*leapmuxv1.TabRecord)
}

func cloneFloatingWindow(f *leapmuxv1.FloatingWindowRecord) *leapmuxv1.FloatingWindowRecord {
	if f == nil {
		return nil
	}
	return proto.Clone(f).(*leapmuxv1.FloatingWindowRecord)
}
