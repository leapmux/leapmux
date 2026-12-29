package inputqueue

import (
	"context"
	"database/sql"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/timefmt"
)

// The pause RUN_ENDED holds the queue of every agent of an Automation run whose programs are closed. The
// messages of other agents wait behind it, and nothing of LeapMux starts the program again.
//
//   - Only EndAgentWork sets it. It replaces every other pause.
//   - An input that continues the run ends it: ContinueEndedRun, or EnqueueForRun for a new message.
//     Both do so in one transaction with what the caller writes about the run (see liftRunEnded).
//   - The deletion of the run ends it: ForgetEndedRun.
//   - Every other path of this package leaves it as it is: an interrupt, an archive, a restart, a crash, a
//     failed or uncertain delivery, a recovery after a Worker start, and a plain resume. The dispatch gate
//     admits nothing through it, also no retry.

// EndAgentWork pauses the queue of agentID with RUN_ENDED, removes each input that match selects, and calls
// apply, all in one transaction. A nil match removes nothing, and a nil apply writes nothing. An error of
// apply changes nothing.
//
// match sees only an input that the agent did not take yet. One that is on its way, or that waits for its
// echo, stays: its delivery still needs the row. A second call removes it after its delivery settled (see
// WaitForRetiredDispatch), together with a retry that a failed turn planned meanwhile. A repeated request for
// a removed input queues nothing, as after Delete.
//
// The turn that runs keeps its state, because the caller interrupts it afterwards. The agent must have a row.
func (m *Manager) EndAgentWork(ctx context.Context, agentID string, match func(ItemMetadata) bool, apply func(*sql.Tx) error) (Snapshot, error) {
	return m.mutateLocked(agentID, func() (Snapshot, bool, error) {
		snapshot, err := m.store.endAgentWork(ctx, agentID, match, apply)
		return snapshot, true, err
	})
}

// ContinueEndedRun calls apply, and ends the pause RUN_ENDED of agentID when apply reports true, in one
// transaction. Then the queue starts. An error of apply changes nothing. A queue without this pause stays as
// it is.
func (m *Manager) ContinueEndedRun(ctx context.Context, agentID string, apply func(*sql.Tx) (bool, error)) (Snapshot, error) {
	return m.mutateAndDrain(agentID, func() (Snapshot, bool, error) {
		return m.store.continueEndedRun(ctx, agentID, apply)
	})
}

// EnqueueForRun is EnqueueWithReceipt for an input that can change the Automation run of its agent. apply
// runs in the same transaction, after the insertion, and added reports whether this call added the input. A
// true result continues the run, so the pause RUN_ENDED ends with the input behind it. An error refuses the
// input, and the queue does not have it.
func (m *Manager) EnqueueForRun(ctx context.Context, input NewItem, apply func(tx *sql.Tx, added bool) (bool, error)) (Snapshot, EnqueueReceipt, error) {
	return m.enqueue(ctx, input, apply)
}

func (s *Store) endAgentWork(ctx context.Context, agentID string, match func(ItemMetadata) bool, apply func(*sql.Tx) error) (Snapshot, error) {
	q, err := s.beginStateTx(ctx, agentID)
	if err != nil {
		return Snapshot{}, err
	}
	defer q.rollback()
	before, err := q.snapshot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if match != nil {
		var ended []ItemMetadata
		for _, item := range before.Items {
			if !lockedInputState(item.State) && match(item.ItemMetadata) {
				ended = append(ended, item.ItemMetadata)
			}
		}
		if err := q.removeItems(ctx, ended); err != nil {
			return Snapshot{}, err
		}
	}
	q.staged.preemption = preemptionRequest{}
	if _, err := q.tx.ExecContext(ctx, `UPDATE agent_input_queue_state SET pause_reason = ?, pause_owner = ?, revision = revision + 1, updated_at = ? WHERE agent_id = ?`,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED, pauseOwnerRunEnded, timefmt.Format(q.now), agentID); err != nil {
		return Snapshot{}, err
	}
	if apply != nil {
		if err := apply(q.tx); err != nil {
			return Snapshot{}, err
		}
	}
	return q.commitSnapshot(ctx)
}

func (s *Store) continueEndedRun(ctx context.Context, agentID string, apply func(*sql.Tx) (bool, error)) (Snapshot, bool, error) {
	q, err := s.beginStateTx(ctx, agentID)
	if err != nil {
		return Snapshot{}, false, err
	}
	defer q.rollback()
	continues, err := apply(q.tx)
	if err != nil {
		return Snapshot{}, false, err
	}
	lifted := false
	if continues {
		if lifted, err = q.liftRunEnded(ctx); err != nil {
			return Snapshot{}, false, err
		}
	}
	snapshot, err := q.commitSnapshot(ctx)
	return snapshot, lifted, err
}

// ForgetEndedRun makes the queue of an agent an ordinary one in the transaction that deletes its run: the pause
// RUN_ENDED ends, and nothing starts by itself. An empty queue takes the next message as each queue does. A queue with
// an input gets the pause of a stopped agent, so its inputs wait for a resume. It reports whether the queue had the
// pause RUN_ENDED.
//
// The transaction can cover several agents, so it holds no lock of the manager. After the commit, the caller calls
// RefreshSnapshot for each agent.
func ForgetEndedRun(ctx context.Context, tx *sql.Tx, agentID string, now time.Time) (bool, error) {
	result, err := tx.ExecContext(ctx, `
		UPDATE agent_input_queue_state
		SET pause_reason = CASE WHEN waits THEN ? END, pause_owner = CASE WHEN waits THEN ? END,
			revision = revision + 1, updated_at = ?
		FROM (SELECT EXISTS (SELECT 1 FROM agent_input_queue_items WHERE agent_id = ?) AS waits)
		WHERE agent_id = ? AND pause_owner = ?`,
		leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, pauseOwnerAgentStopped, timefmt.Format(now),
		agentID, agentID, pauseOwnerRunEnded)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// liftRunEnded ends the pause RUN_ENDED because the run continues, and reports whether the queue had it.
func (q *queueTx) liftRunEnded(ctx context.Context) (bool, error) {
	result, err := resumeOwnedPause(ctx, q.tx, q.agentID, pauseOwnerRunEnded, q.now)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}
