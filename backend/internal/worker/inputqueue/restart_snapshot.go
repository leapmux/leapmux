package inputqueue

import (
	"context"
	"database/sql"
	"errors"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
)

type RestartState struct {
	HasItems, Dispatching, ActiveTurn bool
	PauseReason                       leapmuxv1.AgentInputQueuePauseReason
}

// Admission needs no previews, attachment metadata or background task rows.
func (s *Store) restartState(ctx context.Context, agentID string) (RestartState, error) {
	var result RestartState
	var state queueStateRow
	err := s.db.QueryRowContext(ctx, `SELECT active_turn, pause_reason,
		EXISTS (SELECT 1 FROM agent_input_queue_items WHERE agent_id = q.agent_id),
		EXISTS (SELECT 1 FROM agent_input_queue_items WHERE agent_id = q.agent_id AND state = ?)
		FROM agent_input_queue_state q WHERE agent_id = ?`,
		leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, agentID).
		Scan(&result.ActiveTurn, &state.reason, &result.HasItems, &result.Dispatching)
	if errors.Is(err, sql.ErrNoRows) {
		return RestartState{}, nil
	}
	result.PauseReason = workerdb.StorageEnumValue(state.reason)
	return result, err
}

func (m *Manager) existingCoordinator(id string) *coordinator {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.coordinators[id]
}

// RestartSnapshot reads queue state without creating a coordinator or arming
// a maturity timer. Manual admission checks for another restart owner under
// the same coordinator lock used to acquire the guard.
func (m *Manager) RestartSnapshot(ctx context.Context, agentID string, rejectGuard bool) (RestartState, error) {
	if !m.beginActivity() {
		return RestartState{}, ErrManagerStopped
	}
	defer m.endActivity()
	if !validateIdentity(agentID) {
		return RestartState{}, ErrInvalidInput
	}
	if c := m.existingCoordinator(agentID); c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if rejectGuard && c.plannedRestarts != 0 {
			return RestartState{}, ErrPlannedRestart
		}
	}
	return m.store.restartState(ctx, agentID)
}

// RestartTurnActive reads the accepted turn independently of provider activity.
// The durable queue state survives a dispatch whose provider has not published
// its turn yet.
func (m *Manager) RestartTurnActive(ctx context.Context, agentID string) (bool, error) {
	state, _, err := readQueueStateRow(ctx, m.store.db, agentID)
	return state.activeTurn, err
}
