package computer

import (
	"fmt"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// admission states what a request needs from the policy and from its session. Each
// request that reads or controls a desktop goes through admitLocked, so one state
// gives one answer.
type admission struct {
	tabID string
	// policy is the lowest effective policy that permits the request.
	policy leapmuxv1.ComputerPolicyMode
	// generation is the session generation that the client saw. 0 accepts each
	// generation, unless requireGeneration is set.
	generation        uint64
	requireGeneration bool
	// allowPaused admits a session that waits for an explicit handback.
	allowPaused bool
	// allowPrivateEntry admits a session while a viewer is in Private Entry.
	allowPrivateEntry bool
	// requireActive refuses a session whose native part does not run.
	requireActive bool
	// companion, when it is set, must still be the connected companion.
	companion *companionConn
}

func (m *Manager) admitLocked(a admission) (*computerSession, error) {
	if m.shutdown {
		return nil, newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "Computer Use is shutting down")
	}
	if err := m.checkPolicyLocked(a.policy); err != nil {
		return nil, err
	}
	s := m.sessions[a.tabID]
	if s == nil {
		return nil, newDomainError(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "computer session not found")
	}
	if s.privateEntry && !a.allowPrivateEntry {
		return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, "A viewer is in Private Entry. This desktop is hidden until the viewer leaves it.")
	}
	if s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK && !a.allowPaused {
		return nil, awaitingHandback("This Computer session is paused, awaiting explicit handback by a user.")
	}
	if a.requireActive && s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, "The Computer session is not active.")
	}
	if (a.requireGeneration || a.generation != 0) && a.generation != s.generation {
		return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE, fmt.Sprintf("stale or missing session_generation %d (current %d)", a.generation, s.generation))
	}
	if a.companion != nil && a.companion != m.companion {
		return nil, companionUnavailable("computer companion disconnected")
	}
	return s, nil
}

// AdmitInspection reports whether a request may read the desktop now, and returns the
// state of the session. A generation of 0 accepts each generation. The service checks
// it again before it publishes what an inspection returned.
func (m *Manager) AdmitInspection(tabID string, generation uint64) (*leapmuxv1.ComputerState, error) {
	return m.admittedState(inspection(tabID, generation))
}

// AdmitWait reports whether a request may wait for something that the screen does not
// show, such as the control of the agent, and returns the state of the session. It also
// admits a session that waits for a handback and a session in Private Entry, because the
// wait returns nothing of the screen. A generation of 0 accepts each generation.
func (m *Manager) AdmitWait(tabID string, generation uint64) (*leapmuxv1.ComputerState, error) {
	needs := inspection(tabID, generation)
	needs.allowPaused, needs.allowPrivateEntry = true, true
	return m.admittedState(needs)
}

func (m *Manager) admittedState(needs admission) (*leapmuxv1.ComputerState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.admitLocked(needs)
	if err != nil {
		return nil, err
	}
	return m.stateSnapshotLocked(s, "", false), nil
}

// checkPolicyLocked returns an error when the policy does not permit what needs the
// given mode.
func (m *Manager) checkPolicyLocked(needed leapmuxv1.ComputerPolicyMode) error {
	effective := m.policy.effective()
	if effective >= needed {
		return nil
	}
	message := "Computer Use is disabled on this Worker"
	if effective == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE {
		message = "Computer Use on this Worker permits viewing only. Enable the control mode on the host to control the desktop."
	}
	return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED, message)
}

func awaitingHandback(message string) *DomainError {
	return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK, message)
}

func companionUnavailable(message string) *DomainError {
	return newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, message)
}

func leaseHeld(code codes.Code, message string) *DomainError {
	return newDomainError(code, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD, message)
}

// actionSender is the sender of a batch of actions, of a handoff, or of a change of the
// recording.
type actionSender struct {
	tabID      string
	generation uint64
	kind       leapmuxv1.ComputerAuditActorKind
	id         string
	// recordingOnly is true for a user who starts or stops the recording. That needs no
	// control.
	recordingOnly bool
}

// admitActionLocked checks that the sender may act now. It also renews the agent
// lease, because an agent that acts uses its control. It returns errNobodyControls when the
// sender can take control (see takeControl).
func (m *Manager) admitActionLocked(sender actionSender) (*computerSession, error) {
	s, err := m.admitLocked(admission{
		tabID: sender.tabID, policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		generation: sender.generation, requireGeneration: true, requireActive: true,
	})
	if err != nil || sender.recordingOnly {
		return s, err
	}
	byAgent := sender.kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT
	if byAgent {
		if err := s.admitBoundAgentLocked(sender.id); err != nil {
			return nil, err
		}
	}
	switch s.controller {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT:
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		return nil, leaseHeld(codes.FailedPrecondition, "A viewer controls this desktop. The agent can act when it gets control back.")
	default:
		return nil, s.refusalWithoutControlLocked(byAgent)
	}
	// Only the desktop of a person needs a new permission after the end of the lease. On another
	// one, the agent would take control again at once.
	if s.leaseEndedLocked(m.clock.Now()) && IdleController(s.mode) == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL {
		return nil, leaseHeld(codes.FailedPrecondition, "The agent lost control, because it sent no request for too long. A user must give control back.")
	}
	if byAgent && s.leaseHolderID != sender.id {
		// The user gave control to the agent that was bound before.
		return nil, leaseHeld(codes.FailedPrecondition, "Another agent has control of this desktop. A user must give control to this agent.")
	}
	m.renewAgentLeaseLocked(s)
	return s, nil
}

func (s *computerSession) admitBoundAgentLocked(agentID string) error {
	switch {
	case agentID == "":
		return leaseHeld(codes.PermissionDenied, "This request does not identify the agent that sent it.")
	case s.boundAgentID == "":
		return leaseHeld(codes.PermissionDenied, "This Computer tab has no agent. A user must select one and give it control.")
	case s.boundAgentID != agentID:
		return leaseHeld(codes.PermissionDenied, "This Computer tab belongs to another agent.")
	}
	return nil
}

// errNobodyControls also refuses the rest of a request whose agent lost control while it ran.
var errNobodyControls = leaseHeld(codes.FailedPrecondition, "You lost control of this desktop during the request. Look at the screen, and then send again what did not run.")

// refusalWithoutControlLocked returns why the sender cannot act in a session that no agent and
// no viewer controls, or errNobodyControls when it can take control. byAgent is true for the
// agent of the tab.
func (s *computerSession) refusalWithoutControlLocked(byAgent bool) error {
	if s.controller != leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY {
		return leaseHeld(codes.FailedPrecondition, "The local user controls this desktop. The agent can act when it gets control back.")
	}
	if !byAgent {
		return leaseHeld(codes.FailedPrecondition, "Nobody controls this desktop. Take control in the tab, or give it to the agent.")
	}
	if s.handoff != nil {
		// Otherwise the agent would take back at once what it gave away.
		return leaseHeld(codes.FailedPrecondition, "Your request for help waits for a user. You can act again after the user hands control back. Wait for that with `leapmux computer wait --agent-control`.")
	}
	return errNobodyControls
}

// admitDesktopAction checks an action that changes the desktop. It refuses an agent that
// read the screen before it got control, because somebody else can have changed the
// desktop after that. A position of that read can then belong to another control, and a
// text can go to another field. An agent that read nothing knows no position.
func (m *Manager) admitDesktopAction(sender actionSender) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.admitActionLocked(sender)
	if err != nil {
		return err
	}
	if sender.kind != leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT {
		return nil
	}
	if turn, read := s.agentReads[sender.id]; read && turn != s.controlTurn {
		return errOldRead
	}
	return nil
}

var errOldRead = newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE,
	"A user controlled this desktop after your last read. Take a new snapshot before you act.")

// readsTheScreen reports whether an inspection shows what the desktop looks like now.
func readsTheScreen(req *leapmuxv1.InspectComputerRequest) bool {
	switch req.GetQuery().(type) {
	case *leapmuxv1.InspectComputerRequest_Snapshot, *leapmuxv1.InspectComputerRequest_Find,
		*leapmuxv1.InspectComputerRequest_Ocr, *leapmuxv1.InspectComputerRequest_Screenshot:
		return true
	default:
		return false
	}
}

func (m *Manager) controlTurnOf(tabID string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[tabID]; s != nil {
		return s.controlTurn
	}
	return 0
}

// keepReadLocked records that an agent read the screen in the given turn of control.
func (s *computerSession) keepReadLocked(agentID string, turn uint64) {
	if s.agentReads == nil {
		s.agentReads = make(map[string]uint64)
	}
	s.agentReads[agentID] = turn
}

// viewerInputSender is the viewer that sends a batch of input events.
type viewerInputSender struct {
	tabID      string
	generation uint64
	viewerID   string
}

// admitViewerInputLocked checks that the viewer controls the session and still sees
// it. The Worker releases the held inputs of a viewer when its stream ends. An event
// that arrives later could press a key that nothing releases.
func (m *Manager) admitViewerInputLocked(sender viewerInputSender) (*computerSession, error) {
	s, err := m.admitLocked(admission{
		tabID: sender.tabID, policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		generation: sender.generation, requireGeneration: true, requireActive: true, allowPrivateEntry: true,
	})
	if err != nil {
		return nil, err
	}
	if s.controller != leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER || s.controllingViewerID != sender.viewerID {
		return nil, leaseHeld(codes.FailedPrecondition, "This viewer does not control the desktop.")
	}
	if !s.controllingViewerWatchesLocked() {
		return nil, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, "Input needs an open view of this desktop. Wait until the view connects, then try again.")
	}
	return s, nil
}

// controllingViewerWatchesLocked reports whether an open stream shows the desktop to
// the viewer that controls it. During Private Entry, only its own stream counts.
func (s *computerSession) controllingViewerWatchesLocked() bool {
	if s.privateEntry {
		return s.watchesLocked(s.privateEntryStreamID)
	}
	for _, w := range s.watchers {
		if !w.disconnected && w.viewerID == s.controllingViewerID {
			return true
		}
	}
	return false
}

func (s *computerSession) watchesLocked(streamID uint64) bool {
	w := s.watchers[streamID]
	return w != nil && !w.disconnected
}

func (s *computerSession) leaseEndedLocked(now time.Time) bool {
	return !s.leaseExpiresAt.IsZero() && !now.Before(s.leaseExpiresAt) && !s.interruptionKeepsLeaseLocked()
}

func (m *Manager) renewAgentLeaseLocked(s *computerSession) {
	s.leaseExpiresAt = m.clock.Now().Add(m.cfg.AgentLeaseTTL)
}

// RenewAgentLease keeps the control of an agent that uses its tab. The service calls
// it for each request of an agent, because an agent that waits or reads the screen
// sends no action. It changes nothing for an agent that does not hold the lease, and
// it never restores a lease that ended.
func (m *Manager) RenewAgentLease(tabID, agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[tabID]
	if s == nil || agentID == "" || s.controller != leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT ||
		s.leaseHolderID != agentID || s.leaseEndedLocked(m.clock.Now()) {
		return
	}
	m.renewAgentLeaseLocked(s)
}
