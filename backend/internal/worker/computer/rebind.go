package computer

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ChangeAgent gives a tab another agent, or none with "". The old agent loses control at once,
// as with a takeover, and the new one gets none: the session has its IdleController then.
// Nothing else changes, such as the picture, a recording, a pause, or the control of a user.
// by is who chose the agent. It returns nil when the tab has no session.
func (m *Manager) ChangeAgent(ctx context.Context, by Actor, tabID, agentID string) *leapmuxv1.ComputerState {
	entry := auditEntry{actor: by.orWorker(), event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE, tabID: tabID, detail: "Changed the agent to " + agentID}
	if agentID == "" {
		entry.detail = "Removed the agent"
	}
	m.mu.Lock()
	s := m.sessions[tabID]
	if s == nil {
		m.mu.Unlock()
		m.recordAudit(ctx, entry)
		return nil
	}
	if s.boundAgentID == agentID {
		defer m.mu.Unlock()
		return m.stateSnapshotLocked(s, "", false)
	}
	s.boundAgentID = agentID
	// The old agent can have changed the desktop, so each earlier read is too old.
	s.controlTurn++
	m.endHandoffLocked(s)
	entry.generation = s.generation
	agentControls := s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT
	var revocation controlRevocation
	if agentControls {
		revocation = m.revokeControlLocked(s)
	}
	m.broadcastStateLocked(s)
	m.mu.Unlock()

	if agentControls {
		// The change is valid also when an input stays pressed: nobody gets control before its
		// release. Without an answer of the companion, the session pauses, and its state says so.
		m.policyMu.Lock()
		_ = m.finishControlRevocation(ctx, revocation, entry.actor, entry.event, entry.detail)
		m.policyMu.Unlock()
	} else {
		m.recordAudit(ctx, entry)
	}
	return m.SessionState(tabID)
}

// CommitFailoverBinding updates the paused session under the same tab lock.
// A closed session reads the new binding from storage when it opens.
func (m *Manager) CommitFailoverBinding(tabID, agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[tabID]; s != nil && s.boundAgentID != agentID {
		if turn, read := s.agentReads[s.boundAgentID]; read {
			// The new agent continues the conversation of the old one, so it knows the same
			// positions.
			s.keepReadLocked(agentID, turn)
		}
		s.boundAgentID = agentID
		// A handback requested during the transaction still refers to the old agent.
		m.globalGen++
		s.generation = m.globalGen
		m.broadcastStateLocked(s)
	}
}

// PauseForFailover ends the control of an agent, and also the one of a viewer, and pauses the
// session until an explicit handback. The service holds the tab lock until the transfer
// commits or rolls back. A virtual desktop keeps its applications.
func (m *Manager) PauseForFailover(ctx context.Context, tabID string) {
	// Serialize native stop with session startup and explicit handback.
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	m.mu.Lock()
	s := m.sessions[tabID]
	if s == nil {
		m.mu.Unlock()
		return
	}

	comp := m.companion
	nativeGen := s.nativeGeneration
	runsNative := comp != nil && nativeGen != 0 && s.authorityAvailable
	// A stop ends every application of a virtual desktop. Its native session stays, and the
	// handback replaces the capture.
	quietNative := runsNative && s.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL
	stopNative := runsNative && !quietNative
	// An already blocked companion has stopped media and released held inputs.
	// Keep that session so it can report when the authorized desktop returns.
	if s.authorityAvailable || s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_UNSPECIFIED {
		s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_SESSION_AUTHORITY_LOST
		s.blockedMessage = "Agent failover paused this session. Hand back control to resume."
	}
	if stopNative {
		s.authorityAvailable = false
	}
	m.globalGen++
	s.generation = m.globalGen
	m.clearControlLocked(s)
	s.status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
	s.pickerActivationID = ""
	m.endHandoffLocked(s)
	rec := s.detachRecordingLocked()
	newGen := s.generation
	actor := workerActor("")
	actor.ID = s.boundAgentID
	m.broadcastClearFrameLocked(s, s.blockedReason, s.blockedMessage)
	m.broadcastStateLocked(s)
	m.mu.Unlock()

	if rec != nil {
		rec.abandon(m.recorder, "failover")
	}
	if stopNative {
		// Finish revocation even if the caller disconnects during a transfer.
		stopCtx, cancel := context.WithTimeout(m.ctx, m.nativeCallTimeout)
		stopErr := comp.stopSession(stopCtx, tabID, nativeGen)
		cancel()

		m.mu.Lock()
		if s.nativeGeneration == nativeGen {
			s.nativeGeneration = 0
			s.authorityAvailable = m.companion != nil && (stopErr == nil || m.companion != comp)
			if stopErr != nil && m.companion == comp {
				s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED
				s.blockedMessage = "The companion did not confirm the old session stopped. Reconnect the companion before handing back control."
				m.broadcastStateLocked(s)
			}
		}
		m.mu.Unlock()
		if stopErr != nil {
			m.detachCompanion(comp)
		}
	}
	if quietNative {
		m.quietNativeSession(comp, tabID, nativeGen, rec)
	}
	m.recordAudit(ctx, auditEntry{
		actor: actor, event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE,
		tabID: tabID, detail: "The control ended. A user must hand it back", generation: newGen,
	})
}
