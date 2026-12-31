package agent

import (
	"context"
	"maps"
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

// CopySideQuestionOptions returns a new options map carrying only the allowed
// non-permission keys from base, with any overrides applied on top.
func CopySideQuestionOptions(base map[string]string, overrides map[string]string, allowedKeys ...string) map[string]string {
	out := make(map[string]string, len(allowedKeys)+len(overrides))
	for _, key := range allowedKeys {
		if value, present := base[key]; present {
			out[key] = value
		}
	}
	maps.Copy(out, overrides)
	return out
}

// OffersSideQuestion returns the manager's cached side-question readiness for
// provider without blocking on subprocess discovery. Providers with
// SideQuestionOptions and no SideQuestionReady hook are statically ready.
// Otherwise, when no fresh result is cached and the manager is open, it starts
// an asynchronous probe in the background so later snapshots reflect the
// probed installation state.
func (m *Manager) OffersSideQuestion(provider leapmuxv1.AgentProvider) bool {
	reg := m.registry.byProvider[provider]
	if reg.SideQuestionOptions == nil {
		return false
	}
	if reg.SideQuestionReady == nil {
		return true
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
