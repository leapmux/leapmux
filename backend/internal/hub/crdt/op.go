// Package crdt implements the per-user commutative CRDT for workspace
// layouts and tabs. The model is documented in the plan at
// `~/.config/leapmux/solo/worker/plans/2026/05/`. In short:
//
//   - Every CRDT op is a single LWW register write or a tombstone.
//   - The hub assigns canonical HLCs on commit; client-supplied HLCs
//     are advisory.
//   - Apply is "merge max" per non-tombstone register on live entities,
//     or "canonical cleared form" on tombstoned entities.
//   - Higher-level intents (split a tile, make a grid, ...) are
//     client-side batches that share a contiguous canonical HLC range.
//
// The Apply transition function is byte-equal-deterministic over any
// permutation of a validated committed op log; this property is
// asserted by the commute/parity tests.
package crdt

import (
	"crypto/sha256"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

// HLCCmp compares two HLC values lex by (physical, logical, client_id).
// Returns -1 / 0 / +1 in the usual sense.
func HLCCmp(a, b *leapmuxv1.HLC) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	if a.GetPhysical() < b.GetPhysical() {
		return -1
	}
	if a.GetPhysical() > b.GetPhysical() {
		return 1
	}
	if a.GetLogical() < b.GetLogical() {
		return -1
	}
	if a.GetLogical() > b.GetLogical() {
		return 1
	}
	switch {
	case a.GetClientId() < b.GetClientId():
		return -1
	case a.GetClientId() > b.GetClientId():
		return 1
	}
	return 0
}

// HLCIsZero reports whether an HLC is unset (nil or all-zero).
func HLCIsZero(h *leapmuxv1.HLC) bool {
	return h == nil || (h.GetPhysical() == 0 && h.GetLogical() == 0 && h.GetClientId() == "")
}

// HLCClone returns a deep copy of an HLC. Returns nil for nil input.
func HLCClone(h *leapmuxv1.HLC) *leapmuxv1.HLC {
	if h == nil {
		return nil
	}
	return &leapmuxv1.HLC{
		Physical: h.GetPhysical(),
		Logical:  h.GetLogical(),
		ClientId: h.GetClientId(),
	}
}

// Clock is a hybrid logical clock. The hub holds one Clock per user,
// keyed by an `originClientID` that distinguishes the hub-side
// allocator from any client. Tick and Observe are NOT thread-safe;
// callers must serialize through the per-user manager goroutine.
type Clock struct {
	clientID string
	maxPhys  int64
	maxLog   int64
}

// CanonicalClockID is the client id of every canonical HLC. The manager
// stamps each committed op from one clock with this id, so the journal
// (user_op_batches and user_recent_batch_ids) stores no client id and
// rebuilds it from this constant when it reads an HLC back.
const CanonicalClockID = "hub-canonical"

// NewClock returns a Clock that stamps ops with the given client id.
func NewClock(clientID string) *Clock {
	return &Clock{clientID: clientID}
}

// Now is overridable in tests; defaults to time.Now().UnixMilli() at
// the call site that wires Tick.
type NowFunc func() int64

// Tick produces a new HLC strictly greater than every HLC the clock
// has previously produced or observed.
func (c *Clock) Tick(now int64) *leapmuxv1.HLC {
	if now > c.maxPhys {
		c.maxPhys = now
		c.maxLog = 0
	} else {
		c.maxLog++
	}
	return &leapmuxv1.HLC{
		Physical: c.maxPhys,
		Logical:  c.maxLog,
		ClientId: c.clientID,
	}
}

// Observe absorbs a remote HLC so the clock's next Tick is strictly
// greater than the observed value. Used at bootstrap time to seed the
// clock from state.max_hlc.
func (c *Clock) Observe(remote *leapmuxv1.HLC) {
	if remote == nil {
		return
	}
	if remote.GetPhysical() > c.maxPhys {
		c.maxPhys = remote.GetPhysical()
		c.maxLog = remote.GetLogical()
		return
	}
	if remote.GetPhysical() == c.maxPhys && remote.GetLogical() > c.maxLog {
		c.maxLog = remote.GetLogical()
	}
}

// Current returns the highest HLC the clock has produced or observed
// (without advancing it).
func (c *Clock) Current() *leapmuxv1.HLC {
	return &leapmuxv1.HLC{
		Physical: c.maxPhys,
		Logical:  c.maxLog,
		ClientId: c.clientID,
	}
}

// committedOpsBatch omits submission guards from the journal and broadcast.
func committedOpsBatch(batch *leapmuxv1.OpBatch) *leapmuxv1.OpBatch {
	if len(batch.GetTabClosePlans()) == 0 && len(batch.GetStructuralTabClosePlans()) == 0 {
		return batch
	}
	return &leapmuxv1.OpBatch{
		BatchId: batch.GetBatchId(),
		Epoch:   batch.GetEpoch(),
		Ops:     batch.GetOps(),
	}
}

// BatchBodyHash returns the SHA-256 of the marshaled batch body (op
// bodies only, with each op's hub-assigned identity fields stripped).
// Used as the dedup key for principal-aware idempotent retries.
//
// The stripped fields are op_id (assigned by client + observed by hub,
// but irrelevant for body equality), origin_client_id (overwritten by
// the hub at commit), client_hlc (advisory hint only), and canonical_hlc
// (assigned by the hub). A retry that carries the same semantic ops in
// the same order MUST hash to the same body_hash regardless of which
// client minted it or when.
func BatchBodyHash(batch *leapmuxv1.OpBatch) ([]byte, error) {
	if batch == nil {
		return nil, fmt.Errorf("nil batch")
	}
	bodyOps := make([]*leapmuxv1.CrdtOp, len(batch.GetOps()))
	for i, op := range batch.GetOps() {
		bodyOps[i] = &leapmuxv1.CrdtOp{Body: op.GetBody()}
	}
	// batch_id is NOT part of the body hash — clients may retry the
	// same semantic batch under a different batch_id, but dedup must
	// detect it as the same body.
	body := &leapmuxv1.OpBatch{
		Ops:                     bodyOps,
		TabClosePlans:           batch.GetTabClosePlans(),
		StructuralTabClosePlans: batch.GetStructuralTabClosePlans(),
	}
	bytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal batch body: %w", err)
	}
	sum := sha256.Sum256(bytes)
	return sum[:], nil
}

// MarshalOp returns the deterministic binary encoding of a fully
// canonical-stamped op (canonical_hlc set).
func MarshalOp(op *leapmuxv1.CrdtOp) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(op)
}

// UnmarshalOp parses a binary-encoded op.
func UnmarshalOp(data []byte) (*leapmuxv1.CrdtOp, error) {
	op := &leapmuxv1.CrdtOp{}
	if err := proto.Unmarshal(data, op); err != nil {
		return nil, fmt.Errorf("unmarshal op: %w", err)
	}
	return op, nil
}

// EntityKind classifies the target of an op.
type EntityKind int

const (
	EntityKindUnknown EntityKind = iota
	EntityKindNode
	EntityKindTab
	EntityKindFloatingWindow
	EntityKindWorkspaceRoot
)

// EntityRef identifies the target of an op. For tabs, TabType is
// also part of identity; the validator enforces tab_id uniqueness
// across TabTypes inside a single user doc.
type EntityRef struct {
	Kind        EntityKind
	NodeID      string
	TabType     leapmuxv1.TabType
	TabID       string
	WindowID    string
	WorkspaceID string
}

// isHubOnlyOp reports whether `op` is one of the hub-only ops — ops that
// clients may never submit and the hub drives exclusively through the internal
// submit pipeline. The set is: CreateWorkspace (lifecycle create record and
// root seed) and TombstoneWorkspace (lifecycle delete record removal). validateSetOnce calls
// this once at the top so the hub-only policy is enumerable in one place
// rather than re-stated as a `!internal` arm inside each op's case.
func isHubOnlyOp(op *leapmuxv1.CrdtOp) bool {
	switch op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_CreateWorkspace,
		*leapmuxv1.CrdtOp_TombstoneWorkspace:
		return true
	}
	return false
}

// IsTombstoneOp reports whether `op` is one of the entity-tombstone ops that
// wipe the registers used to resolve the entity's owning workspace. Tombstone
// ops wipe those registers (parent_id / tile_id / workspace_id) or — for
// TombstoneWorkspace — remove the WorkspaceContentsRecord outright, so callers
// that drive visibility transitions need to handle them specially: the
// post-state workspace can't be recovered from the entity record, and the
// broadcast layer must pin the entity to its pre-workspace (validate.go's
// post-pin) instead of treating it as a becoming-hidden transition.
//
// TombstoneWorkspace is included even though it targets the Workspaces map
// rather than a register-stripping entity: including it makes validate.go's
// post-pin fire for workspace deletes, so a TombstoneWorkspace op records a
// stable {Pre: wsID, Post: wsID} transition (no OUT) and is delivered via the
// Batch frame's EntityKindWorkspaceRoot arm (preVisible || postVisible) —
// instead of producing a spurious OUT transition that calls removed(), which
// returns nil because the proto EntityRemoved oneof has no workspace variant
// (the 0-byte-frame bug the removed() nil-guard patched at the call site).
func IsTombstoneOp(op *leapmuxv1.CrdtOp) bool {
	switch op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_TombstoneNode, *leapmuxv1.CrdtOp_TombstoneTab, *leapmuxv1.CrdtOp_TombstoneFloatingWindow, *leapmuxv1.CrdtOp_TombstoneWorkspace:
		return true
	}
	return false
}

// ToJSON renders the EntityRef's identifying fields as a JSON object,
// keyed by the proto field names callers expect on the wire. The shape
// is sparse — only the IDs relevant to the entity kind are included —
// and never carries the op-kind ("set_node_register" etc): callers that
// need an op-name label add their own "type" key alongside the result.
// Returns an empty map for EntityKindUnknown so JSON output stays a
// stable object shape across all op variants.
func (r EntityRef) ToJSON() map[string]any {
	switch r.Kind {
	case EntityKindNode:
		return map[string]any{"node_id": r.NodeID}
	case EntityKindTab:
		return map[string]any{"tab_type": r.TabType.String(), "tab_id": r.TabID}
	case EntityKindFloatingWindow:
		return map[string]any{"window_id": r.WindowID}
	case EntityKindWorkspaceRoot:
		return map[string]any{"workspace_id": r.WorkspaceID}
	default:
		// EntityKindUnknown, per the doc above: an empty object keeps the JSON
		// shape stable across every op variant.
		return map[string]any{}
	}
}

// HasIdentity reports whether this ref actually names an entity.
//
// The SINGLE definition of "is this a real target", shared by the submit-path
// validator (which rejects an op whose target has none) and by
// transitionEntryRef (which refuses to decode such an entry). Keeping one rule
// is what makes the AffectedEntitiesToProto -> transitionEntryRef round-trip
// total: an identity the encoder can write but the decoder cannot read is a
// batch that commits fine and then reports itself as a corrupt journal row on
// every later resume.
//
// A tab's identity is its type AND its id. Every tab op a client builds carries
// both. The validator refuses an op that lacks either, and Apply ignores one.
func (r EntityRef) HasIdentity() bool {
	switch r.Kind {
	case EntityKindNode:
		return r.NodeID != ""
	case EntityKindTab:
		return r.TabID != "" && r.TabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED
	case EntityKindFloatingWindow:
		return r.WindowID != ""
	case EntityKindWorkspaceRoot:
		return r.WorkspaceID != ""
	default:
		return false
	}
}

// OpTarget extracts the EntityRef an op acts on.
func OpTarget(op *leapmuxv1.CrdtOp) EntityRef {
	switch body := op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_SetNodeRegister:
		return EntityRef{Kind: EntityKindNode, NodeID: body.SetNodeRegister.GetNodeId()}
	case *leapmuxv1.CrdtOp_TombstoneNode:
		return EntityRef{Kind: EntityKindNode, NodeID: body.TombstoneNode.GetNodeId()}
	case *leapmuxv1.CrdtOp_SetTabRegister:
		return EntityRef{
			Kind:    EntityKindTab,
			TabType: body.SetTabRegister.GetTab().GetTabType(),
			TabID:   body.SetTabRegister.GetTab().GetTabId(),
		}
	case *leapmuxv1.CrdtOp_TombstoneTab:
		return EntityRef{
			Kind:    EntityKindTab,
			TabType: body.TombstoneTab.GetTab().GetTabType(),
			TabID:   body.TombstoneTab.GetTab().GetTabId(),
		}
	case *leapmuxv1.CrdtOp_ReviveTab:
		// ReviveTabOp clears a tab tombstone so a closed subagent tab can re-open.
		return EntityRef{
			Kind:    EntityKindTab,
			TabType: body.ReviveTab.GetTab().GetTabType(),
			TabID:   body.ReviveTab.GetTab().GetTabId(),
		}
	case *leapmuxv1.CrdtOp_SetFloatingWindowRegister:
		return EntityRef{Kind: EntityKindFloatingWindow, WindowID: body.SetFloatingWindowRegister.GetWindowId()}
	case *leapmuxv1.CrdtOp_TombstoneFloatingWindow:
		return EntityRef{Kind: EntityKindFloatingWindow, WindowID: body.TombstoneFloatingWindow.GetWindowId()}
	case *leapmuxv1.CrdtOp_CreateWorkspace:
		return EntityRef{Kind: EntityKindWorkspaceRoot, WorkspaceID: body.CreateWorkspace.GetWorkspaceId()}
	case *leapmuxv1.CrdtOp_TombstoneWorkspace:
		return EntityRef{Kind: EntityKindWorkspaceRoot, WorkspaceID: body.TombstoneWorkspace.GetWorkspaceId()}
	}
	return EntityRef{}
}

// selectsNoRegister reports whether op is a register op whose field oneof
// selects no register. Such an op writes nothing, so the validator refuses it
// and Apply ignores it, together with an op whose target has no identity
// (EntityRef.HasIdentity).
func selectsNoRegister(op *leapmuxv1.CrdtOp) bool {
	switch body := op.GetBody().(type) {
	case *leapmuxv1.CrdtOp_SetNodeRegister:
		return body.SetNodeRegister.GetField() == nil
	case *leapmuxv1.CrdtOp_SetTabRegister:
		return body.SetTabRegister.GetField() == nil
	case *leapmuxv1.CrdtOp_SetFloatingWindowRegister:
		return body.SetFloatingWindowRegister.GetField() == nil
	}
	return false
}
