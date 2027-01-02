package computer

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A pause ends the control, the capture and the recording of a session. The session continues
// only after a handback of a user.

func (m *Manager) atomicTeardownSession(tabID string, reason leapmuxv1.ComputerBlockedReason, message string, source *companionConn, nativeGeneration uint64) bool {
	m.mu.Lock()
	s, ok := m.sessions[tabID]
	if !ok || (source != nil && (source != m.companion || nativeGeneration == 0 || nativeGeneration != s.nativeGeneration)) {
		m.mu.Unlock()
		return false
	}
	if source != nil && m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.mu.Unlock()
		return false
	}
	oldGen := s.nativeGeneration
	paused := m.pauseSessionLocked(s, reason, message)
	m.mu.Unlock()

	if source != nil {
		// The caller is the companion IPC reader loop, which must stay free to read the
		// reply of the release.
		m.wg.Go(func() { m.releaseBlockedInputs(source, tabID, oldGen) })
	}
	m.finishSessionPause(paused)
	return true
}

// releaseBlockedInputs releases the inputs of a session that the companion blocked.
// The companion does the same before it reports the loss of the desktop, so this is the
// confirmation of it.
func (m *Manager) releaseBlockedInputs(comp *companionConn, tabID string, generation uint64) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	if m.runsNative(comp, tabID, generation) {
		_ = m.releaseInputs(comp, tabID, generation) // It writes a failure to the log.
	}
}

type pausedComputerSession struct {
	tabID      string
	generation uint64
	actor      Actor
	message    string
	recording  *computerRecording
}

func (m *Manager) pauseSessionLocked(s *computerSession, reason leapmuxv1.ComputerBlockedReason, message string) pausedComputerSession {
	if reason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED {
		s.nativeGeneration = 0
	}
	m.globalGen++
	s.generation = m.globalGen
	s.status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
	m.clearControlLocked(s)
	s.blockedReason = reason
	s.blockedMessage = message
	s.authorityAvailable = false
	s.pickerActivationID = ""
	m.endHandoffLocked(s)
	rec := s.detachRecordingLocked()

	m.broadcastClearFrameLocked(s, reason, message)
	m.broadcastStateLocked(s)
	actor := workerActor("")
	if reason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH {
		actor.Kind = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL
	}
	return pausedComputerSession{tabID: s.tabID, generation: s.generation, actor: actor, message: message, recording: rec}
}

func (m *Manager) finishSessionPause(paused pausedComputerSession) {
	if paused.recording != nil {
		paused.recording.abandon(m.recorder, "session_paused")
	}
	m.recordAuditLater(auditEntry{
		actor: paused.actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PAUSE,
		tabID: paused.tabID, detail: paused.message, generation: paused.generation,
	})
}

// pauseDisconnectedSessionsLocked invalidates the old companion's sessions
// before a replacement can become visible to any RPC.
func (m *Manager) pauseDisconnectedSessionsLocked() []pausedComputerSession {
	if m.shutdown || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		return nil
	}
	var paused []pausedComputerSession
	for _, s := range m.sessions {
		if s.nativeGeneration != 0 {
			paused = append(paused, m.pauseSessionLocked(s, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED, companionDisconnectedMessage))
		}
	}
	return paused
}

const companionDisconnectedMessage = "LeapMux Computer Use disconnected. Hand back control to continue when it is connected again."

func (m *Manager) finishCompanionDisconnect(paused []pausedComputerSession) {
	for _, s := range paused {
		m.finishSessionPause(s)
	}
}
