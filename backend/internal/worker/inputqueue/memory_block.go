package inputqueue

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// SetMemoryBlock stores what the block of the shared memory before an input says. The Dispatcher
// calls it for each delivery with a block, and the acceptance records it. Each delivery begins
// without one. The snapshot of the queue never shows a block, so the call moves no revision.
func (m *Manager) SetMemoryBlock(ctx context.Context, agentID, inputID string, block *leapmuxv1.MemoryBlock) error {
	return m.store.setMemoryBlock(ctx, agentID, inputID, block)
}

func (s *Store) setMemoryBlock(ctx context.Context, agentID, inputID string, block *leapmuxv1.MemoryBlock) error {
	encoded, err := proto.Marshal(block)
	if err != nil {
		return fmt.Errorf("encode the memory block of an input: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE agent_input_queue_items SET memory_block = ? WHERE agent_id = ? AND id = ?`, encoded, agentID, inputID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("store the memory block of an input: %w", cmp.Or(err, ErrNotFound))
	}
	return nil
}

// recordMemoryBlock says that the present session read the block of an input. It runs in the
// transaction of the acceptance, before the row of the queue goes.
func recordMemoryBlock(ctx context.Context, tx *sql.Tx, agentID, inputID string) error {
	var encoded []byte
	if err := tx.QueryRowContext(ctx, `SELECT memory_block FROM agent_input_queue_items WHERE agent_id = ? AND id = ?`, agentID, inputID).Scan(&encoded); err != nil {
		return fmt.Errorf("read the memory block of an input: %w", err)
	}
	var block leapmuxv1.MemoryBlock
	if err := proto.Unmarshal(encoded, &block); err != nil {
		return fmt.Errorf("decode the memory block of an input: %w", err)
	}
	if len(block.GetObjects()) == 0 {
		return nil
	}
	q := db.New(tx)
	if err := q.EnsurePresentMemorySession(ctx, agentID); err != nil {
		return fmt.Errorf("record the memory of a session: %w", err)
	}
	for _, o := range block.GetObjects() {
		state := leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_HOLDS
		if o.GetChangeId() == "" {
			state = leapmuxv1.MemoryBlockState_MEMORY_BLOCK_STATE_GONE
		}
		if err := q.PutMemoryBlockObject(ctx, db.PutMemoryBlockObjectParams{
			AgentID: agentID, ObjectID: o.GetObjectId(), BlockState: &state, BlockInputID: inputID,
			BlockChangeID: sql.NullString{String: o.GetChangeId(), Valid: o.GetChangeId() != ""},
		}); err != nil {
			return fmt.Errorf("record the memory of a session: %w", err)
		}
	}
	return nil
}

// DropMemoryBlock says that the provider dropped an input, so the session did not read its block.
// An input that the queue still holds loses the block, and a later acceptance then records nothing.
// An accepted one leaves its objects unknown, and the next block states them again.
func DropMemoryBlock(ctx context.Context, tx *sql.Tx, agentID, inputID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE agent_input_queue_items SET memory_block = NULL WHERE agent_id = ? AND id = ?`, agentID, inputID); err != nil {
		return fmt.Errorf("drop the memory block of an input: %w", err)
	}
	if err := db.New(tx).ForgetMemoryBlock(ctx, db.ForgetMemoryBlockParams{AgentID: agentID, BlockInputID: inputID}); err != nil {
		return fmt.Errorf("forget the memory block of an input: %w", err)
	}
	return nil
}
