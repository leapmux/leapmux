package agent

import (
	"context"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const sideQuestionProbeTTL = time.Minute

type sideQuestionProbeState struct {
	checkedAt time.Time
	supported bool
	inFlight  bool
	cancel    context.CancelFunc
}

// OffersSideQuestion returns the manager's cached side-question readiness for
// provider without blocking on subprocess discovery. When no fresh result is
// cached and the manager is open, it starts an asynchronous probe in the
// background so later snapshots reflect the probed installation state.
func (m *Manager) OffersSideQuestion(provider leapmuxv1.AgentProvider) bool {
	reg := m.registry.byProvider[provider]
	if reg.SideQuestionOptions == nil || reg.SideQuestionReady == nil {
		return false
	}

	m.mu.Lock()
	state := m.sideQuestionProbes[provider]
	supported := state != nil && state.supported
	needProbe := !m.closed && (state == nil || (!state.inFlight && time.Since(state.checkedAt) >= sideQuestionProbeTTL))
	if !needProbe {
		m.mu.Unlock()
		return supported
	}
	if state == nil {
		state = &sideQuestionProbeState{}
		m.sideQuestionProbes[provider] = state
	}
	probeCtx, cancel := context.WithCancel(context.Background())
	state.inFlight = true
	state.cancel = cancel
	m.catalogProbeWG.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.catalogProbeWG.Done()
		defer cancel()
		ready := reg.SideQuestionReady(probeCtx)
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.closed && probeCtx.Err() == nil {
			state.supported = ready
			state.checkedAt = time.Now()
		}
		state.inFlight = false
		state.cancel = nil
	}()
	return supported
}
