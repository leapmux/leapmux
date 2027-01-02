package computer

// callHookLocked lets hookLoop make a call of a hook.
func (m *Manager) callHookLocked(call func()) {
	m.hookCalls = append(m.hookCalls, call)
	select {
	case m.hookWake <- struct{}{}:
	default: // The loop did not take the earlier calls yet.
	}
}

// hookLoop makes the calls of OnHandoff, OnHandoffEnded and OnDisplay. A hook can wait for
// the database, so it runs without a lock of the Manager. One goroutine makes all calls in
// their order, so the end of a handoff never comes before its request, and the last display
// is the one that stays.
func (m *Manager) hookLoop() {
	for ended := false; !ended; {
		select {
		case <-m.hookWake:
		case <-m.ctx.Done():
			ended = true // The shutdown ended the sessions before, and their handoffs with them.
		}
		m.mu.Lock()
		calls := m.hookCalls
		m.hookCalls = nil
		m.mu.Unlock()
		for _, call := range calls {
			call()
		}
	}
}
