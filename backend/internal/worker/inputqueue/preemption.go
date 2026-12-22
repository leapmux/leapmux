package inputqueue

import (
	"context"
	"fmt"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/timefmt"
)

// A preemption makes one queued input the next input of the agent. It moves
// the input to the front, interrupts the running turn, and lets the ordinary
// drain at the end of the turn deliver the input. It works for each provider,
// also for one that can be steered.
//
// A preemption never interrupts a compaction of the context, because an
// interrupted compaction leaves the context as full as before. It waits
// instead, and it ends in one of these ways:
//
//   - The compaction ends and the turn goes on. The drain interrupts that turn
//     (see interruptAfterCompactionLocked). A failed compaction ends too.
//   - The turn ends, also when the provider never reports the end of the
//     compaction. The drain delivers the input, as after each turn.
//   - Something cancels the preemption: a pause, which includes an interrupt by
//     the user and an exit of the agent, an edit or a removal of the input, or
//     another input that comes in front of it. The input then waits as an
//     ordinary one.
//
// No time limit ends the wait, because LeapMux cannot tell a long compaction
// from one that hangs. An interrupt by the user ends both.

// preemptionRequest is the preemption that an agent's queue records. The zero
// value records none. Each writer replaces the whole value, so no field
// outlives the request that set it.
type preemptionRequest struct {
	// inputID is the preempted input. Background work does not hold this
	// input back (see blockedByBackgroundWork).
	inputID string
	// waitsForCompaction reports that the preemption did not interrupt the
	// running turn yet, because a compaction ran.
	waitsForCompaction bool
}

// preemptionSlot returns the index of the place that a preempted input takes in
// items, which are in effective order, or -1 when there is none. The place is
// the head, or the place directly behind a compaction that the agent still
// takes: some providers return from the dispatch of a compaction only when the
// compaction ends, and the input stays DISPATCHING until then.
func preemptionSlot[T priorityItem](items []T) int {
	head := headIndexOf(items)
	if head < 0 {
		return -1
	}
	metadata := items[head].priorityMetadata()
	if metadata.State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING &&
		metadata.Kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT {
		head++
	}
	if head == len(items) {
		return -1
	}
	return head
}

// leadsQueuedItems reports whether inputID is QUEUED and no other input that
// the agent did not take yet is in front of it.
func leadsQueuedItems(items []SnapshotItem, inputID string) bool {
	for i := range items {
		if !lockedInputState(items[i].State) {
			return items[i].ID == inputID && items[i].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
		}
	}
	return false
}

// preemptionWaits reports whether a preemption waits for the end of a
// compaction.
func (s Snapshot) preemptionWaits() bool {
	for i := range s.Items {
		if s.Items[i].PreemptsAfterCompaction {
			return true
		}
	}
	return false
}

// takeDuePreemption takes the interrupt that a waiting preemption still owes,
// when no compaction runs any more and the turn goes on. compactionRuns is the
// answer of the provider (see Dispatcher.CompactionRuns). The Boolean reports
// whether the caller must interrupt the turn now. Then the preemption waits no
// more, so no second drain interrupts the turn again.
func (s *Store) takeDuePreemption(ctx context.Context, agentID string, compactionRuns bool) (Snapshot, bool, error) {
	q, err := s.beginStateTx(ctx, agentID)
	if err != nil {
		return Snapshot{}, false, err
	}
	defer q.rollback()
	state, _, err := readQueueStateRow(ctx, q.tx, agentID)
	if err != nil {
		return Snapshot{}, false, err
	}
	due := q.staged.preemption.waitsForCompaction && !q.staged.compacts(compactionRuns) &&
		state.activeTurn && !state.paused && !q.staged.restarting
	if due {
		q.staged.preemption.waitsForCompaction = false
		if err := q.bumpRevision(ctx); err != nil {
			return Snapshot{}, false, err
		}
	}
	snapshot, err := q.commitSnapshot(ctx)
	return snapshot, due && err == nil, err
}

// failPreemption forgets the preemption of inputID after its interrupt failed.
// The input stays at the front, and the end of the turn delivers it. errText is
// the reason that the row shows until the next dispatch, or "" when the caller
// states the failure to the user itself.
func (s *Store) failPreemption(ctx context.Context, agentID, inputID, errText string) (Snapshot, error) {
	q, err := s.beginStateTx(ctx, agentID)
	if err != nil {
		return Snapshot{}, err
	}
	defer q.rollback()
	if inputID == "" || q.staged.preemption.inputID != inputID {
		return q.commitSnapshot(ctx)
	}
	q.staged.preemption = preemptionRequest{}
	if errText != "" {
		if err := q.setQueuedError(ctx, inputID, errText); err != nil {
			return Snapshot{}, err
		}
	}
	if err := q.bumpRevision(ctx); err != nil {
		return Snapshot{}, err
	}
	return q.commitSnapshot(ctx)
}

// setQueuedError writes the error text that the row of a queued input shows.
func (q *queueTx) setQueuedError(ctx context.Context, inputID, errText string) error {
	_, err := q.tx.ExecContext(ctx, `UPDATE agent_input_queue_items SET error = ?, updated_at = ? WHERE agent_id = ? AND id = ? AND state = ? AND error <> ?`,
		errText, timefmt.Format(q.now), q.agentID, inputID, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, errText)
	return err
}

// interruptForPreemptionLocked publishes snapshot and interrupts the running
// turn for the preemption that snapshot records. The Boolean reports whether
// the provider accepted the interrupt. When it did not and the turn still runs,
// the preemption is over: the error states the reason, and noteOnRow writes the
// reason on the row of the input also. A failure for a turn that already ended
// is no error, because the drain delivers the input.
//
// The caller holds c.mu, and holds it again on return. The provider call runs
// outside it. Until the call returns, the drain of the queue holds: a turn can
// end by itself just before the interrupt, and a drain that ran then would
// start the turn of the input that this interrupt must deliver, not stop.
func (m *Manager) interruptForPreemptionLocked(c *coordinator, ctx context.Context, agentID, inputID string, snapshot Snapshot, noteOnRow bool) (Snapshot, bool, error) {
	// Publication can run a replacement before the interrupt returns.
	// Pin the process now and keep manual restarts excluded until delivery.
	interrupt := m.dispatcher.CaptureInterrupt(agentID)
	c.preempting++
	m.enqueueSnapshotLocked(c, snapshot)
	m.unlockAndPublish(c)
	interruptErr := interrupt()
	c.mu.Lock()
	c.preempting--

	// The answer must reflect the world AFTER the interrupt, not before it.
	current, err := m.store.Snapshot(ctx, agentID)
	if err != nil {
		current = snapshot
	}
	if interruptErr == nil {
		return current, true, nil
	}
	if !current.ActiveTurn {
		return current, false, nil
	}
	failure := fmt.Errorf("%w: %w", ErrPreemptionInterrupt, interruptErr)
	rowText := ""
	if noteOnRow {
		rowText = "this message waits for the end of the turn: " + failure.Error()
	}
	cleared, clearErr := m.store.failPreemption(ctx, agentID, inputID, rowText)
	if clearErr != nil {
		m.enqueueFailureLocked(c, "agent input queue clear preemption failed", "agent_id", agentID, "input_id", inputID, "error", clearErr)
		return current, false, failure
	}
	m.enqueueSnapshotLocked(c, cleared)
	return cleared, false, failure
}

// interruptAfterCompactionLocked interrupts the turn for a preemption that
// waited for a compaction, when the compaction ended and the turn goes on. It
// reports whether it did. The drain loop calls it, so the interrupt and the
// delivery of the input never overlap. The caller holds c.mu, and holds it
// again on return.
func (m *Manager) interruptAfterCompactionLocked(c *coordinator, ctx context.Context, agentID string, snapshot Snapshot) bool {
	if !snapshot.preemptionWaits() {
		return false
	}
	due, taken, err := m.store.takeDuePreemption(ctx, agentID, m.dispatcher.CompactionRuns(agentID))
	if err != nil {
		m.enqueueFailureLocked(c, "agent input queue preemption after a compaction failed", "agent_id", agentID, "error", err)
		return false
	}
	if !taken {
		return false
	}
	inputID := due.BypassBackgroundWorkInputID
	if _, _, err := m.interruptForPreemptionLocked(c, ctx, agentID, inputID, due, true); err != nil {
		m.enqueueLogLocked(c, slog.LevelWarn, "interrupt for a preemption after a compaction failed", "agent_id", agentID, "input_id", inputID, "error", err)
	}
	if c.takeHeldDrain() {
		c.drainAgain = true
	}
	return true
}
