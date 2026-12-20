package inputqueue

import "context"

// RestartSnapshot reads queue state without creating a coordinator or arming
// a maturity timer. Manual admission checks for another restart owner under
// the same coordinator lock used to acquire the guard.
func (m *Manager) RestartSnapshot(ctx context.Context, agentID string, rejectGuard bool) (Snapshot, error) {
	if !m.beginActivity() {
		return Snapshot{}, ErrManagerStopped
	}
	defer m.endActivity()
	m.mu.Lock()
	c := m.coordinators[agentID]
	m.mu.Unlock()
	if c == nil {
		return m.store.Snapshot(ctx, agentID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if rejectGuard && c.plannedRestarts != 0 {
		return Snapshot{}, ErrPlannedRestart
	}
	return m.store.Snapshot(ctx, agentID)
}

// RestartTurnActive reads the accepted turn independently of provider activity.
// The durable queue state survives a dispatch whose provider has not published
// its turn yet.
func (m *Manager) RestartTurnActive(ctx context.Context, agentID string) (bool, error) {
	state, _, err := readQueueStateRow(ctx, m.store.db, agentID)
	return state.activeTurn, err
}
