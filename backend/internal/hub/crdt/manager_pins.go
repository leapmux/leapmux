package crdt

import (
	"context"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"google.golang.org/protobuf/proto"
)

var ErrPinUnavailable = errors.New("the pin or its destination is unavailable")

func hasPinEdit(batch *leapmuxv1.OpBatch) bool {
	for _, op := range batch.GetOps() {
		if op.GetAddCheckoutPin() != nil || op.GetRemoveCheckoutPin() != nil {
			return true
		}
	}
	return false
}

func hasUnknownFields(msg proto.Message) bool { return len(msg.ProtoReflect().GetUnknown()) != 0 }

// Reject extra data before deduplication. A cached result checks the body
// hash but does not validate the submission envelope again.
func validPinBatch(batch *leapmuxv1.OpBatch) bool {
	if len(batch.TabClosePlans)+len(batch.StructuralTabClosePlans) > 0 || hasUnknownFields(batch) || !id.IsGenerated(batch.BatchId) {
		return false
	}
	ws := OpTarget(batch.Ops[0]).WorkspaceID
	if !id.IsGenerated(ws) {
		return false
	}
	seen := make(map[string]bool, len(batch.Ops))
	opIDs := make(map[string]bool, len(batch.Ops))
	for _, op := range batch.Ops {
		if !id.IsGenerated(op.GetOpId()) || opIDs[op.OpId] || hasUnknownFields(op) || hasUnknownFields(op.ClientHlc) || hasUnknownFields(op.CanonicalHlc) {
			return false
		}
		opIDs[op.OpId] = true
		if add := op.GetAddCheckoutPin(); add != nil {
			return len(batch.Ops) == 1 && id.IsGenerated(add.WorkerId) && id.IsGenerated(add.PinId) && !hasUnknownFields(add)
		}
		remove := op.GetRemoveCheckoutPin()
		if remove == nil || remove.WorkspaceId != ws || !id.IsGenerated(remove.PinId) || seen[remove.PinId] || hasUnknownFields(remove) {
			return false
		}
		seen[remove.PinId] = true
	}
	return true
}

// CheckPinRetirement reads the durable reservations and the current memberships
// on the same writer that consumes reservations and commits additions.
func (m *Manager) CheckPinRetirement(ctx context.Context, workerID string, ids []string, liveReservations func() ([]string, error)) ([]string, error) {
	var retired []string
	var readErr error
	err := m.runTask(ctx, func() {
		live, err := liveReservations()
		if err != nil {
			readErr = err
			return
		}
		pending := make(map[string]bool, len(ids))
		for _, pinID := range ids {
			pending[pinID] = true
		}
		for _, pinID := range live {
			delete(pending, pinID)
		}
		for _, ws := range m.state.GetWorkspaces() {
			for pinID, pin := range ws.GetPins() {
				if pin.GetWorkerId() == workerID && HLCIsZero(pin.GetRemovedAt()) {
					delete(pending, pinID)
				}
			}
		}
		for _, pinID := range ids {
			if pending[pinID] {
				retired = append(retired, pinID)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return retired, readErr
}
