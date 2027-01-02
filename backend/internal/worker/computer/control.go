package computer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

// Actor is who caused an event, as the audit log records it. The zero value is the
// Worker itself.
type Actor struct {
	Kind leapmuxv1.ComputerAuditActorKind
	// ID is the tab of an agent or the account of a viewer.
	ID string
	// cause tells why the Worker itself acted. It is empty for a request of a user.
	cause string
}

// workerActor is the Worker, also for an event that the operating system caused. So the log
// says that no person did it.
func workerActor(cause string) Actor {
	return Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_SYSTEM, cause: cause}
}

func (a Actor) orWorker() Actor {
	if a.Kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_UNSPECIFIED {
		return workerActor(a.cause)
	}
	return a
}

// IdleController is the controller of a session while no agent and no viewer controls it.
// A person sits in front of the desktop of the machine itself, and only a user can give that
// one to an agent. Nobody sits in front of a virtual desktop, so its agent takes control by
// itself (see takeControl).
func IdleController(mode leapmuxv1.ComputerSessionMode) leapmuxv1.ComputerController {
	if mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL {
		return leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY
	}
	return leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL
}

// controlledLocked reports whether an agent or a viewer has control.
func (s *computerSession) controlledLocked() bool {
	return s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT || s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER
}

// setControllerLocked also begins a new turn of control when a person had control before,
// because the person can have changed the desktop.
func (s *computerSession) setControllerLocked(controller leapmuxv1.ComputerController) {
	person := s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER || s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL
	if person && controller != s.controller {
		s.controlTurn++
	}
	s.controller = controller
}

// dropLeaseLocked ends the control of an agent or of a viewer. It keeps Private Entry, because
// the frames of a private session stay hidden until the companion confirms its end.
func (m *Manager) dropLeaseLocked(s *computerSession) {
	m.finishInputLocked(s)
	s.setControllerLocked(IdleController(s.mode))
	s.controllingViewerID = ""
	s.leaseHolderID = ""
	s.leaseExpiresAt = time.Time{}
}

// clearControlLocked ends the control of an agent or of a viewer, and Private Entry.
func (m *Manager) clearControlLocked(s *computerSession) {
	m.dropLeaseLocked(s)
	s.privateEntry = false
	s.privateEntryStreamID = 0
	s.privateInputLogged = false
}

// controlRevocation is an end of the control of an agent or of a viewer that the companion
// does not know yet.
type controlRevocation struct {
	tabID            string
	holder           string
	generation       uint64
	nativeGeneration uint64
	companion        *companionConn
	// idle is the controller after the revocation.
	idle leapmuxv1.ComputerController
}

// revokeControlLocked takes control from an agent or a viewer that is not in Private
// Entry. From then on, admitActionLocked and admitViewerInputLocked refuse its
// requests. The caller broadcasts the state, releases m.mu, and must then call
// finishControlRevocation.
func (m *Manager) revokeControlLocked(s *computerSession) controlRevocation {
	revocation := controlRevocation{
		tabID: s.tabID, holder: s.leaseHolderID, generation: s.generation,
		nativeGeneration: s.nativeGeneration, companion: m.companion, idle: IdleController(s.mode),
	}
	m.dropLeaseLocked(s)
	return revocation
}

// revokeForTakeover ends the control of an agent or of a viewer at once, when a valid
// request gives the control to somebody else. setControl then waits for policyMu, and the
// previous controller must not act during that wait. setControl also releases its inputs.
// It returns nil when nobody lost control, as when the viewer in control starts Private
// Entry. Private Entry ends only with a new capture, so setControl ends it.
func (m *Manager) revokeForTakeover(req *leapmuxv1.SetComputerControlRequest) *controlRevocation {
	if req.GetController() == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_UNSPECIFIED && !req.GetPrivateEntry() {
		return nil // The request keeps the kind of the present controller, which must stay readable.
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, grant, err := m.admitControlLocked(req)
	keepsControl := err == nil && s.controller == grant.controller && s.leaseHolderID == grant.holder
	if err != nil || keepsControl || s.privateEntry || !s.controlledLocked() {
		return nil
	}
	revocation := m.revokeControlLocked(s)
	m.broadcastStateLocked(s)
	return &revocation
}

// finishControlRevocation makes the companion release the inputs of the previous
// controller and show who has control now. It runs with policyMu held
// and without m.mu. Another operation can hold policyMu between revokeControlLocked and
// this function. It can replace the native session, and it can give control to somebody else.
// Each of the two releases these inputs itself, and a second release would end an input of
// the new controller.
func (m *Manager) finishControlRevocation(ctx context.Context, revocation controlRevocation, actor Actor, event leapmuxv1.ComputerAuditEventKind, detail string) error {
	var err error
	if m.needsRelease(revocation) {
		err = m.releaseInputs(revocation.companion, revocation.tabID, revocation.nativeGeneration)
		// The previous controller lost control also when an input is still pressed.
		err = errors.Join(err, m.showController(revocation.companion, revocation.tabID))
	}
	m.recordAudit(ctx, auditEntry{actor: actor, event: event, tabID: revocation.tabID, detail: detail, generation: revocation.generation})
	return err
}

func (m *Manager) needsRelease(revocation controlRevocation) bool {
	if !m.runsNative(revocation.companion, revocation.tabID, revocation.nativeGeneration) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[revocation.tabID]
	return s != nil && !s.controlledLocked()
}

// releaseControlLocked takes control from the present controller for a new one. It
// returns when the companion released the inputs of the previous controller, so
// nobody controls the session before that. A paused session has no controller, but it
// can still hold an input of its last one. It runs with policyMu and m.mu held,
// releases m.mu during the companion call, and returns with it held.
func (m *Manager) releaseControlLocked(s *computerSession) error {
	comp, expected := m.companion, s.generation
	m.dropLeaseLocked(s)
	if comp == nil || s.nativeGeneration == 0 {
		return nil
	}
	generation := s.nativeGeneration
	m.mu.Unlock()
	err := m.releaseInputs(comp, s.tabID, generation)
	m.mu.Lock()
	if err != nil {
		return err
	}
	if s.generation != expected || m.companion != comp {
		return sessionChanged("The Computer session changed during the transfer of control. Try again.")
	}
	return nil
}

// showController shows the present controller in the indicator on the host screen,
// and gives the state of Private Entry to the companion. policyMu keeps two updates
// in the order of their changes.
func (m *Manager) showController(comp *companionConn, tabID string) error {
	m.mu.Lock()
	s := m.sessions[tabID]
	if s == nil || m.companion != comp || s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
		m.mu.Unlock()
		return nil
	}
	overlay := &computeripcv1.UpdateOverlayRequest{
		TabId:             tabID,
		SessionGeneration: s.nativeGeneration,
		ActiveControl:     s.controlledLocked(),
		ControllerLabel:   controllerLabel(s.controller),
		PrivateEntry:      s.privateEntry,
	}
	m.mu.Unlock()
	if err := comp.send(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdateOverlay{UpdateOverlay: overlay}}); err != nil {
		m.detachCompanion(comp)
		return companionUnavailable("The companion could not show who controls the desktop. LeapMux disconnected it and paused the session.")
	}
	return nil
}

// controlGrant is the controller of a session.
type controlGrant struct {
	controller leapmuxv1.ComputerController
	// holder is the viewer or the agent that controls the session.
	holder string
	// privateStreamID is the watch stream in Private Entry, or 0.
	privateStreamID uint64
}

func (s *computerSession) controlLocked() controlGrant {
	return controlGrant{controller: s.controller, holder: s.leaseHolderID, privateStreamID: s.privateEntryStreamID}
}

func (m *Manager) grantControlLocked(s *computerSession, grant controlGrant) {
	// A controller that asks again keeps its period of control, and only its lease is new.
	if s.controlLocked() != grant {
		m.clearControlLocked(s)
		s.setControllerLocked(grant.controller)
		s.leaseHolderID = grant.holder
		s.privateEntry = grant.privateStreamID != 0
		s.privateEntryStreamID = grant.privateStreamID
		if grant.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER {
			s.controllingViewerID = grant.holder
		}
	}
	switch grant.controller {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		s.leaseExpiresAt = m.clock.Now().Add(m.viewerLeaseTTLLocked(s))
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT:
		// The request of the agent for help is done when it has control again.
		m.endHandoffLocked(s)
		m.renewAgentLeaseLocked(s)
	default:
	}
}

// SessionUse is what the close of a session would end. It is empty for a session that
// nobody uses, and when no session runs.
type SessionUse struct {
	PrivateEntry bool
	// UserControls is true while a signed-in user has control from a view.
	UserControls bool
	// ControllingAgentID is the agent that has control, or "".
	ControllingAgentID string
	Recording          bool
	// RecordedByUser is true when a user started the recording.
	RecordedByUser bool
}

// SessionUse returns what somebody does in the session of a tab now.
func (m *Manager) SessionUse(tabID string) SessionUse {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[tabID]
	if s == nil {
		return SessionUse{}
	}
	use := SessionUse{
		PrivateEntry: s.privateEntry, UserControls: s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		Recording: s.recording != nil, RecordedByUser: s.recording != nil && s.recording.ByUser(),
	}
	if s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT {
		use.ControllingAgentID = s.leaseHolderID
	}
	return use
}

// leaseTTLLocked returns how long the present controller keeps control after it used it.
func (m *Manager) leaseTTLLocked(s *computerSession) time.Duration {
	if s.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT {
		return m.cfg.AgentLeaseTTL
	}
	return m.viewerLeaseTTLLocked(s)
}

func (m *Manager) viewerLeaseTTLLocked(s *computerSession) time.Duration {
	if s.privateEntry {
		return m.cfg.PrivateEntryLeaseTTL
	}
	return m.cfg.ViewerLeaseTTL
}

// SetControl handles direct-account controller transitions, explicit handback
// after AWAITING_HANDBACK, and viewer-specific single-stream PrivateEntry. It ends the
// control of the previous controller before it waits for another operation.
func (m *Manager) SetControl(ctx context.Context, actorID string, req *leapmuxv1.SetComputerControlRequest) (*leapmuxv1.ComputerState, error) {
	if req == nil || !tabcreation.ValidTabID(req.GetTabId()) {
		return nil, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "invalid tab_id")
	}

	revoked := m.revokeForTakeover(req)
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	return m.setControl(ctx, Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: actorID}, req, revoked)
}

// takeControl gives control to the agent that sends a request, when nobody has it and the
// agent needs no user for it. admitActionLocked decides that, and it also gives the reason of
// each refusal, so takeControl returns only an error of the change itself. Each request of an
// agent that needs control calls it once, before its first step. An agent that loses control
// during a request does not get it back in that request.
func (m *Manager) takeControl(ctx context.Context, sender actionSender) error {
	available := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		_, err := m.admitActionLocked(sender)
		return errors.Is(err, errNobodyControls)
	}
	if !available() {
		return nil
	}
	// The companion must release each input of the previous controller first.
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	if !available() {
		return nil // Somebody took control during the wait, also another request of this agent.
	}
	_, err := m.setControl(ctx, Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT, ID: sender.id}, &leapmuxv1.SetComputerControlRequest{
		TabId: sender.tabID, SessionGeneration: sender.generation, Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
	}, nil)
	return err
}

// TakesControl reports whether the next action of the agent gives it control (see
// takeControl).
func (m *Manager) TakesControl(tabID, agentID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.admitLocked(admission{tabID: tabID, policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, requireActive: true})
	return err == nil && s.admitBoundAgentLocked(agentID) == nil && !s.controlledLocked() && errors.Is(s.refusalWithoutControlLocked(true), errNobodyControls)
}

// admitControlLocked checks a request for a new controller and returns the grant.
func (m *Manager) admitControlLocked(req *leapmuxv1.SetComputerControlRequest) (*computerSession, controlGrant, error) {
	s, err := m.admitLocked(admission{
		tabID: req.GetTabId(), policy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE,
		generation: req.GetSessionGeneration(), requireGeneration: true, allowPaused: true, allowPrivateEntry: true,
	})
	if err != nil {
		return nil, controlGrant{}, err
	}
	target := req.GetController()
	if target == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_UNSPECIFIED {
		target = s.controller
	}
	if req.GetPrivateEntry() {
		target = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER
	}
	switch target {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT, leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		if err := m.checkPolicyLocked(leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL); err != nil {
			return nil, controlGrant{}, err
		}
	default:
		// The request ends the control, whichever name it uses for that.
		target = IdleController(s.mode)
	}

	// Explicit handback gate after AWAITING_HANDBACK.
	if s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK {
		if !req.GetExplicitHandback() {
			return nil, controlGrant{}, awaitingHandback("This Computer session is paused, awaiting explicit handback by a user.")
		}
		if !s.authorityAvailable {
			return nil, controlGrant{}, awaitingHandback("The desktop is not available yet. " + s.blockedMessage)
		}
	}

	grant := controlGrant{controller: target}
	switch target {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		grant.holder = strings.TrimSpace(req.GetViewerId())
		if grant.holder == "" {
			return nil, controlGrant{}, newDomainError(codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "viewer_id is required for VIEWER control or Private Entry")
		}
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT:
		grant.holder = s.boundAgentID
		if grant.holder == "" {
			return nil, controlGrant{}, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "No agent is bound to this Computer tab. Select an agent for the tab first, and then give it control.")
		}
	default:
	}
	if req.GetPrivateEntry() {
		if grant.privateStreamID = s.privateStreamForLocked(grant.holder); grant.privateStreamID == 0 {
			return nil, controlGrant{}, newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, "Private Entry needs a live view of this desktop. Wait until the view connects, then try again.")
		}
	}
	return s, grant, nil
}

// privateStreamForLocked returns the stream that Private Entry binds to, or 0. It
// keeps the present stream, and else it selects the oldest one of the viewer.
func (s *computerSession) privateStreamForLocked(viewerID string) uint64 {
	var oldest uint64
	for _, w := range s.watchers {
		if w.disconnected || !w.isDirectAccount || w.viewerID != viewerID {
			continue
		}
		if w.id == s.privateEntryStreamID {
			return w.id
		}
		if oldest == 0 || w.id < oldest {
			oldest = w.id
		}
	}
	return oldest
}

// setControl runs while policyMu serializes session start, close and handback. The
// new controller gets control only after the companion released the inputs of the
// previous one. Otherwise nobody gets control, and setControl returns the error:
//
//   - When an input is still pressed, no agent and no viewer has control. A paused
//     session stays paused.
//   - When the companion does not confirm the release, the session pauses.
//
// revoked is what revokeForTakeover took for this request, or nil.
func (m *Manager) setControl(ctx context.Context, actor Actor, req *leapmuxv1.SetComputerControlRequest, revoked *controlRevocation) (*leapmuxv1.ComputerState, error) {
	m.mu.Lock()
	s, grant, err := m.admitControlLocked(req)
	if err == nil && actor.Kind == leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT {
		// The tab can get another agent while takeControl waits.
		err = s.admitBoundAgentLocked(actor.ID)
	}
	if err != nil {
		m.mu.Unlock()
		if revoked != nil {
			// The previous controller lost control already, and a key that it holds must not stay
			// pressed.
			err = errors.Join(err, m.finishControlRevocation(ctx, *revoked, actor, leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE,
				returnedControl(revoked.idle, "control returned to the local user")+", and the new controller was refused"))
		}
		return nil, err
	}
	comp := m.companion
	previous := s.controlLocked()
	handback := s.status == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
	switch {
	case handback && comp == nil:
		err = newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "computer companion is not connected")
	case handback:
		if err = m.releaseControlLocked(s); err == nil {
			err = m.startNativeLocked(comp, s)
		}
	case previous.privateStreamID != 0 && previous.privateStreamID != grant.privateStreamID:
		err = m.rotatePrivateSessionLocked(s)
	case previous != grant || revoked != nil:
		err = m.releaseControlLocked(s)
	}
	inputsHeld := errors.Is(err, errInputsHeld)
	if err != nil && (handback || !inputsHeld) {
		m.mu.Unlock()
		return nil, err
	}

	// The policy can fall, the viewer can leave, and the tab can get another agent during the
	// companion call.
	if inputsHeld || (grant.holder != "" && m.policy.effective() != leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL) ||
		(grant.privateStreamID != 0 && !s.watchesLocked(grant.privateStreamID)) ||
		(grant.controller == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT && grant.holder != s.boundAgentID) {
		grant = controlGrant{controller: IdleController(s.mode)}
	}
	if handback {
		m.endHandoffLocked(s)
		// The desktop can have changed during the pause.
		s.controlTurn++
	}
	m.grantControlLocked(s, grant)

	var pauseRec *computerRecording
	if s.privateEntry && previous.privateStreamID == 0 {
		s.pointer = hostPointer{}
		// Blank every non-controlling watcher immediately.
		for _, w := range s.watchers {
			w.discardPendingEvents()
			w.media.reset()
			if w.id != grant.privateStreamID {
				w.tryEnqueue(&leapmuxv1.ComputerEvent{
					Event: &leapmuxv1.ComputerEvent_ClearFrame{
						ClearFrame: &leapmuxv1.ComputerClearFrameEvent{
							SessionGeneration: s.generation,
							Reason:            leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_PRIVATE_ENTRY,
							Message:           "Private Entry active on another viewer stream",
						},
					},
				})
			}
		}
		pauseRec = s.detachRecordingLocked()
	}

	gen := s.generation
	native := comp != nil && s.nativeGeneration != 0
	privateChanged := previous.privateStreamID != s.privateEntryStreamID
	streamConfig, _ := s.watchConfigLocked()
	s.assignWatcherTiersLocked(streamConfig.low != nil)
	m.broadcastStateLocked(s)
	out := m.stateSnapshotLocked(s, grant.holder, s.privateEntry)
	m.mu.Unlock()

	if pauseRec != nil {
		offsetMs := max(m.clock.Now().UnixMilli()-pauseRec.StartUnixMs(), 0)
		pauseRec.writes.PushKept(func() {
			m.recorder.AppendTimeline(pauseRec.Recording, &leapmuxv1.MediaTimelineEvent{
				OffsetMs: offsetMs, Kind: "private_entry_start", Label: "Private Entry", Redacted: true,
			})
		})
		pauseRec.abandon(m.recorder, "private_entry")
	}

	if native {
		if pauseRec != nil {
			comp.stopRecording(req.GetTabId(), pauseRec.ID())
		}
		if showErr := m.showController(comp, req.GetTabId()); showErr != nil {
			err = showErr
		} else if handback || privateChanged {
			comp.sendViewerConfig(req.GetTabId(), gen, streamConfig)
		}
	}

	evKind := leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE
	detail := controlDetail(out.GetController())
	if handback {
		detail += ", after a pause"
	}
	if out.GetPrivateEntry() || previous.privateStreamID != 0 {
		evKind = leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_PRIVATE_ENTRY
		detail = "Private Entry ended"
		if out.GetPrivateEntry() {
			detail = "Private Entry started"
		}
	}
	if actor.cause != "" {
		detail += ": " + actor.cause
	}
	m.recordAudit(ctx, auditEntry{actor: actor, event: evKind, tabID: req.GetTabId(), detail: detail, generation: gen})
	m.reportBegunUse()
	if err != nil {
		return nil, err
	}
	return out, nil
}

// endPrivateEntry ends Private Entry and the control of its viewer on behalf of the Worker.
// It runs with policyMu held.
func (m *Manager) endPrivateEntry(ctx context.Context, tabID string, generation uint64, cause string) error {
	_, err := m.setControl(ctx, workerActor(cause), &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: generation, Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY,
	}, nil)
	return err
}

// rotatePrivateSessionLocked replaces the native capture generation before
// changing which viewers can receive frames. It runs with policyMu and m.mu held,
// releases m.mu during the companion calls, and returns with it held. After
// errInputsHeld, the new capture runs, and nobody gets the control.
func (m *Manager) rotatePrivateSessionLocked(s *computerSession) error {
	comp := m.companion
	oldGeneration := s.nativeGeneration
	m.globalGen++
	s.generation = m.globalGen
	expected := s.generation
	s.status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
	s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_PRIVATE_ENTRY
	s.blockedMessage = "Clearing Private Entry capture"
	m.dropLeaseLocked(s)
	s.pickerActivationID = ""
	m.broadcastClearFrameLocked(s, s.blockedReason, s.blockedMessage)
	if comp == nil || oldGeneration == 0 {
		m.clearControlLocked(s)
		s.authorityAvailable = false
		s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED
		s.blockedMessage = companionDisconnectedMessage
		m.broadcastStateLocked(s)
		return newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, "the companion could not clear Private Entry capture")
	}

	m.mu.Unlock()
	releaseErr := m.releaseInputs(comp, s.tabID, oldGeneration)
	err := releaseErr
	if errors.Is(err, errInputsHeld) {
		err = nil // The private frames must go also when an input is still pressed.
	}
	// Starting a fresh generation on the isolated desktop preserves its applications.
	stops := err == nil && s.mode != leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL
	if stops {
		stopCtx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
		err = m.stopNativeSession(stopCtx, comp, s.tabID, oldGeneration)
		cancel()
	}
	m.mu.Lock()
	if stops && err == nil {
		m.nativeStoppedLocked(s, comp, oldGeneration)
	}
	if err == nil && s.generation == expected {
		if err = m.startNativeLocked(comp, s); err == nil {
			return releaseErr
		}
	}
	if s.generation != expected {
		// A pause ended Private Entry already, and it cleared the frames.
		if err == nil {
			err = sessionChanged("computer session changed while clearing Private Entry capture")
		}
		return err
	}

	// The old capture can still run, so the companion must end before anybody sees the
	// session again.
	m.clearControlLocked(s)
	s.nativeGeneration = 0
	s.authorityAvailable = false
	s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED
	s.blockedMessage = "The companion could not clear Private Entry capture. Reconnect and explicitly hand back control."
	m.broadcastStateLocked(s)
	message := s.blockedMessage
	m.mu.Unlock()
	m.detachCompanion(comp)
	m.mu.Lock()
	return newDomainError(codes.Unavailable, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE, message)
}

// CheckLeaseExpirations enforces expired AGENT, VIEWER, and PrivateEntry leases.
// Exported so tests using a mock quartz.Clock can trigger immediate expiry checks.
func (m *Manager) CheckLeaseExpirations(ctx context.Context) {
	const cause = "control lease expired"
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
	now := m.clock.Now()
	var private, expired []controlRevocation

	m.mu.Lock()
	for _, s := range m.sessions {
		switch {
		case !s.leaseEndedLocked(now):
		case s.privateEntry:
			private = append(private, controlRevocation{tabID: s.tabID, generation: s.generation})
		default:
			expired = append(expired, m.revokeControlLocked(s))
			m.broadcastStateLocked(s)
		}
	}
	m.mu.Unlock()

	for _, session := range private {
		if err := m.endPrivateEntry(ctx, session.tabID, session.generation, cause); err != nil {
			slog.Warn("computer: end expired Private Entry", "tab_id", session.tabID, "error", err)
		}
	}
	for _, revocation := range expired {
		// finishControlRevocation reports a failed release, and nobody waits for the result.
		actor := workerActor(cause)
		actor.ID = revocation.holder
		_ = m.finishControlRevocation(ctx, revocation, actor, leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_LEASE_CHANGE, cause+"; "+returnedControl(revocation.idle, "returned to LOCAL"))
	}
}

// returnedControl describes the end of a control in the audit log. local is the text for a
// desktop that returns to the person at the machine.
func returnedControl(idle leapmuxv1.ComputerController, local string) string {
	if idle == leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY {
		return "nobody has control"
	}
	return local
}

func controllerLabel(c leapmuxv1.ComputerController) string {
	switch c {
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT:
		return "Agent"
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER:
		return "Viewer"
	case leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY:
		return "Nobody"
	default:
		return "Local"
	}
}
