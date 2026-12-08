package inputqueue

import (
	"context"
	"errors"
	"time"

	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// A steer or a preemption may address any input that waits behind the head.
// The store judges that input as if it were the head, and it moves the input
// to the head before the input dispatches. The move follows the rule of a
// user's Move, so the combined operation does nothing that a Move followed by
// an action on the head cannot do. A refused request writes nothing.

// readAddressedDispatchGate is readDispatchGate for the one input that a steer
// or a preemption addresses. The gate judges that input as the head, because
// the operation moves it to the head before the input dispatches (see
// promoteToHead). It returns ErrNotFound when the queue does not hold the
// input.
func readAddressedDispatchGate(ctx context.Context, tx db.DBTX, agentID, inputID string, now time.Time, ephem *agentEphemeralState, scope creationOwnerScope) (dispatchGate, StoredItem, queueOrdering, error) {
	ordering, err := readQueueOrdering(ctx, tx, agentID, now, ephem)
	if err != nil {
		return dispatchGate{}, StoredItem{}, queueOrdering{}, err
	}
	if indexOfItem(ordering.effective, inputID) < 0 {
		return dispatchGate{}, StoredItem{}, queueOrdering{}, ErrNotFound
	}
	item, _, found, err := getItemWithEphemeral(ctx, tx, agentID, inputID, false, ephem)
	if err != nil {
		return dispatchGate{}, StoredItem{}, queueOrdering{}, err
	}
	if !found {
		// The ordering read and this read share one transaction.
		return dispatchGate{}, StoredItem{}, queueOrdering{}, ErrConflict
	}
	gate, err := readDispatchGateFor(ctx, tx, agentID, now, item.OrderingMetadata, true, ephem, scope)
	return gate, item, ordering, err
}

// errOutsideHeadSegment refuses to move an item to the head when the item
// does not share the head's reorder segment, as when a dispatch in flight
// holds the head. It never leaves the store: each caller returns the state
// error of its own operation instead, ErrSteeringState or ErrPreemptionState.
var errOutsideHeadSegment = errors.New("queued agent input cannot move to the queue head")

// promoteToHead moves inputID in front of the head, so a steer or a
// preemption can address any item that waits behind the head. The move is a
// Move in front of the head, so the item must share the head's reorder
// segment: the combined operation does nothing that a Move followed by an
// action on the head cannot do. It returns the order after the move, and
// errOutsideHeadSegment, with nothing written, for an item that cannot reach
// the head.
//
// The item then IS the head while it dispatches, so every reader that
// assumes a dispatch at the head (HeadIndex, placeDispatchedItem, the echo
// matching of pendingSteerIDs) stays correct without a change.
func (q *queueTx) promoteToHead(ctx context.Context, ordering queueOrdering, inputID string) (queueOrdering, error) {
	items := ordering.effective
	head, target := headIndexOf(items), indexOfItem(items, inputID)
	if head < 0 || target < 0 {
		return queueOrdering{}, errOutsideHeadSegment
	}
	if head == target {
		return ordering, nil
	}
	segments := reorderSegments(items, q.now)
	if !sameReorderSegment(segments[head], segments[target]) {
		return queueOrdering{}, errOutsideHeadSegment
	}
	if _, err := q.moveWithinSegment(ctx, items, inputID, items[head].ID); err != nil {
		return queueOrdering{}, err
	}
	return readQueueOrdering(ctx, q.tx, q.agentID, q.now, &q.staged)
}
