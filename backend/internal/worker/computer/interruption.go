package computer

import (
	"errors"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// An interruption is a time in which the system itself gives no picture or takes no input,
// such as the separate screen of Windows for a permission. The session stays active. Its
// generation, its controller and its recording stay, and it continues without a handback.

// Interrupted reports whether the companion refused a request because of an interruption.
// The same request can succeed later.
func Interrupted(err error) bool {
	var refusal *DomainError
	return errors.As(err, &refusal) && refusal.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED
}

// takeInterruption applies a report of the companion: the message of an interruption that
// begins, or an empty one at its end.
func (m *Manager) takeInterruption(source *companionConn, event *computeripcv1.SessionInterruptionEvent) {
	m.mu.Lock()
	s := m.sessions[event.GetTabId()]
	// A pause gives the session a newer generation than its native part, and then the pause
	// counts. The event of a new capture can arrive before the reply to its start.
	generation := event.GetSessionGeneration()
	if s == nil || m.companion != source || generation != s.nativeGeneration || generation < s.generation ||
		event.GetMessage() == s.interruption {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	if event.GetMessage() == "" && !s.leaseExpiresAt.IsZero() && !s.leaseEndedLocked(now) {
		// The controller could not use its control, so it gets the complete time again.
		s.leaseExpiresAt = now.Add(m.leaseTTLLocked(s))
	}
	s.interruption = event.GetMessage()
	m.broadcastStateLocked(s)
	m.mu.Unlock()

	detail := event.GetMessage()
	if detail == "" {
		detail = "The interruption ended"
	}
	m.recordAuditLater(auditEntry{
		actor: workerActor(""), event: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_INTERRUPTION,
		tabID: event.GetTabId(), detail: detail, generation: generation,
	})
}

// presentInterruptionLocked returns why the system gives no picture or takes no input
// now, or "". A pause ends an interruption.
func (s *computerSession) presentInterruptionLocked() string {
	if s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		return ""
	}
	return s.interruption
}

// interruptionKeepsLeaseLocked reports whether the controller keeps its control only
// because of an interruption. A viewer renews its control with each picture that it
// shows, and none arrives now. A viewer without a stream left, so it gets no more time.
func (s *computerSession) interruptionKeepsLeaseLocked() bool {
	return s.presentInterruptionLocked() != "" &&
		(s.controller != leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER || s.controllingViewerWatchesLocked())
}
