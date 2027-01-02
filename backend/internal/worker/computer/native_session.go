package computer

import (
	"context"
	"errors"
	"log/slog"
	"runtime"

	"google.golang.org/grpc/codes"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// startSession returns an error when the reply does not confirm the requested
// generation. The result of the start is then unknown.
func (c *companionConn) startSession(ctx context.Context, start *computeripcv1.StartSessionRequest) (*computeripcv1.StartSessionResponse, error) {
	reply, err := c.call(ctx, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartSession{StartSession: start}})
	if err != nil {
		return nil, err
	}
	started := reply.GetStartSessionResp()
	if started.GetSessionGeneration() != start.GetSessionGeneration() {
		return nil, companionUnavailable("The companion did not confirm that the Computer session started.")
	}
	return started, nil
}

func (c *companionConn) stopSession(ctx context.Context, tabID string, generation uint64) error {
	reply, err := c.call(ctx, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StopSession{
		StopSession: &computeripcv1.StopSessionRequest{TabId: tabID, SessionGeneration: generation},
	}})
	if err != nil {
		return err
	}
	if reply.GetStopSessionResp() == nil {
		return companionUnavailable("companion did not confirm that Computer Use stopped")
	}
	return nil
}

// errInputsHeld means that the companion answers, but that the system refused the release
// of a key or a mouse button. The companion repeats the release by itself, so the
// connection stays open.
var errInputsHeld = newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED,
	"A key or a mouse button of the previous controller is still pressed, so nobody gets control now. The system can refuse the release while a program with administrator rights has the focus. Move the focus away from that program, and then try again.")

func (c *companionConn) releaseHeldInputs(ctx context.Context, tabID string, generation uint64) error {
	reply, err := c.call(ctx, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ReleaseHeldInputs{
		ReleaseHeldInputs: &computeripcv1.ReleaseHeldInputsRequest{TabId: tabID, SessionGeneration: generation},
	}})
	if err != nil {
		return err
	}
	released := reply.GetReleaseHeldInputsResp()
	if released == nil {
		return companionUnavailable("companion did not confirm that it released the held inputs")
	}
	if !released.GetHeldInputsReleased() {
		return errInputsHeld
	}
	return nil
}

// detachCompanion ends the connection of comp and pauses each session that it
// served. The companion stops every session and releases every input when its
// connection ends, so this is the answer to each request whose result must be sure
// and is not.
func (m *Manager) detachCompanion(comp *companionConn) {
	comp.close()
	m.mu.Lock()
	var paused []pausedComputerSession
	if m.companion == comp {
		m.companion = nil
		paused = m.pauseDisconnectedSessionsLocked()
		m.companionDisconnectedLocked(comp)
	}
	m.mu.Unlock()
	m.finishCompanionDisconnect(paused)
	m.wakeSupervisor()
}

// stopNativeSession detaches the companion when it does not confirm the stop. ctx
// must not end with the request of a client.
func (m *Manager) stopNativeSession(ctx context.Context, comp *companionConn, tabID string, generation uint64) error {
	if err := comp.stopSession(ctx, tabID, generation); err != nil {
		slog.Warn("computer: the companion did not confirm the stop of a session", "tab_id", tabID, "session_generation", generation, "error", err)
		m.detachCompanion(comp)
		return companionUnavailable("companion did not confirm that Computer Use stopped")
	}
	return nil
}

// quietNativeSession ends what the previous agent did on a virtual desktop: its
// recording rec, the capture for the viewers, and its held inputs. The desktop and its
// applications stay until the next start replaces the capture. The companion serves the
// requests in order, so its answer to the last one confirms all of them. The session has
// no controller then, and a handback asks for the release again, so an input that stays
// pressed needs no report.
func (m *Manager) quietNativeSession(comp *companionConn, tabID string, generation uint64, rec *computerRecording) {
	if rec != nil {
		comp.stopRecording(tabID, rec.ID())
	}
	comp.updateStreamConfig(tabID, generation, watcherStreamConfig{primary: &leapmuxv1.MediaStreamConfig{}})
	_ = m.releaseInputs(comp, tabID, generation) // It writes a failure to the log.
}

// nativeStoppedLocked records that comp confirmed the stop of a native session. The
// session no longer exists there, so the companion cannot report the return of the
// desktop. A handback is thus possible at once. The companion refuses its start while
// the desktop is protected.
func (m *Manager) nativeStoppedLocked(s *computerSession, comp *companionConn, generation uint64) {
	if s.nativeGeneration == generation {
		s.nativeGeneration = 0
		s.authorityAvailable = m.companion == comp
	}
}

// runsNative reports whether comp still has this native session of the tab. The stop or
// the disconnect that ended another one released its inputs, and the companion refuses
// each request for it.
func (m *Manager) runsNative(comp *companionConn, tabID string, generation uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[tabID]
	return s != nil && comp != nil && generation != 0 && s.nativeGeneration == generation && m.companion == comp
}

// releaseInputs makes the companion release each key and button that the session
// holds. The end of a client request does not stop it. The caller must report an error
// of it, and must give control to nobody. The error is one of two:
//
//   - errInputsHeld: an input is still pressed, and the session continues.
//   - The companion did not confirm the release. releaseInputs then detaches the
//     companion, which releases every input at the end of its connection.
func (m *Manager) releaseInputs(comp *companionConn, tabID string, generation uint64) error {
	ctx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
	defer cancel()
	err := comp.releaseHeldInputs(ctx, tabID, generation)
	if err == nil {
		return nil
	}
	slog.Warn("computer: the companion did not confirm the release of held inputs", "tab_id", tabID, "session_generation", generation, "error", err)
	if errors.Is(err, errInputsHeld) {
		return err
	}
	m.detachCompanion(comp)
	return companionUnavailable("The companion did not confirm that it released the held keys and mouse buttons. LeapMux disconnected it and paused the session.")
}

// nextNativeGenerationLocked returns a generation that the companion did not see for
// this session. The companion refuses each other one, also after a start that failed.
func (m *Manager) nextNativeGenerationLocked(s *computerSession) uint64 {
	generation := s.generation
	if generation <= s.lastStartGeneration {
		m.globalGen++
		generation = m.globalGen
	}
	s.lastStartGeneration = generation
	return generation
}

// hostHasVirtualDesktop reports whether a VIRTUAL session can have a desktop of its
// own. Nothing falls back to the physical desktop: Private Entry hides the physical
// desktop in one session, and a second session on it would show it.
func (m *Manager) hostHasVirtualDesktop() bool {
	m.mu.Lock()
	comp := m.companion
	available := comp != nil && comp.availability.GetVirtualModeAvailable()
	m.mu.Unlock()
	if comp != nil {
		return available
	}
	return runtime.GOOS == "linux" && LinuxVirtualBackend() != ""
}

func noVirtualDesktop() *DomainError {
	return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE,
		"This Worker has no virtual desktop. A virtual desktop needs Linux with sway or Xvfb. Use the physical mode to open the desktop of this host.")
}

// startNativeLocked starts the native session of s, and makes s ACTIVE when the
// companion confirms it. It is the only way to start one. It runs with policyMu and
// m.mu held, releases m.mu during the companion calls, and returns with it held. The
// caller completes the state in the same m.mu section, broadcasts it, and then gives
// the view sizes to the companion with sendViewerConfig.
//
// s keeps its generation until the start succeeds, so a client can repeat a request
// that failed. The start does not end with the request of a client, because the
// companion would then run a session that the Worker does not know. When the result
// is unknown, the companion must confirm the stop of that session.
func (m *Manager) startNativeLocked(comp *companionConn, s *computerSession) error {
	if s.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL && !comp.availability.GetVirtualModeAvailable() {
		return noVirtualDesktop()
	}
	expected, displayID := s.generation, s.activeDisplayID
	for {
		previous := s.nativeGeneration
		generation := m.nextNativeGenerationLocked(s)
		// An event of the new session can arrive before its reply.
		s.nativeGeneration, s.interruption = generation, ""
		start := &computeripcv1.StartSessionRequest{TabId: s.tabID, Mode: s.mode, SessionGeneration: generation, DisplayId: displayID}
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
		started, err := comp.startSession(ctx, start)
		cancel()
		m.mu.Lock()

		unchanged := m.sessions[s.tabID] == s && s.generation == expected && m.companion == comp
		if err == nil && unchanged {
			s.activateLocked(started)
			m.reportDisplayLocked(s)
			return nil
		}
		// The authority was available before the start. An event that ended it for this
		// generation proves that the companion has the new session, also when the start then
		// failed. A disable ends the authority also, and it proves nothing.
		blocked := s.nativeGeneration == generation && !s.authorityAvailable &&
			s.blockedReason != leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_POLICY_DISABLED
		if companionRefused(err) && !blocked {
			// Nothing started. A session that the companion blocked before is still there,
			// and it reports the return of the desktop with its own generation.
			if s.nativeGeneration == generation {
				s.nativeGeneration = previous
			}
			var refusal *DomainError
			if unchanged && displayID != "" && errors.As(err, &refusal) && refusal.Code == codes.NotFound {
				// The display is gone. An empty ID selects the primary display.
				displayID = ""
				continue
			}
			return err
		}
		if err == nil {
			err = sessionChanged("The Computer session changed while it started. Try again.")
		}
		if s.nativeGeneration != generation || m.companion != comp {
			return err // The connection ended, and the native session with it.
		}
		if !s.authorityAvailable {
			// The companion blocked the new session, and it must stay to report the return
			// of the desktop. After a disable, the caller of the disable stops it.
			return err
		}
		if s.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL && previous != 0 {
			// A stop ends the applications of the isolated desktop. The next start replaces
			// this session without that loss.
			return err
		}
		m.mu.Unlock()
		stopCtx, cancel := context.WithTimeout(context.Background(), m.nativeCallTimeout)
		stopErr := m.stopNativeSession(stopCtx, comp, s.tabID, generation)
		cancel()
		m.mu.Lock()
		if stopErr == nil {
			m.nativeStoppedLocked(s, comp, generation)
		}
		return err
	}
}

func (s *computerSession) activateLocked(started *computeripcv1.StartSessionResponse) {
	s.generation = started.GetSessionGeneration()
	s.nativeGeneration = s.generation
	s.displays = started.GetDisplays()
	labelDisplays(s.displays)
	if started.GetActiveDisplayId() != "" {
		s.activeDisplayID = started.GetActiveDisplayId()
	}
	s.status = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE
	s.authorityAvailable = true
	s.blockedReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_UNSPECIFIED
	s.blockedMessage = ""
}

func sessionChanged(message string) *DomainError {
	return newDomainError(codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE, message)
}

// sendViewerConfig gives the view sizes of the viewers to a session that just
// started or whose viewers changed, and requests a keyframe for each tier. A viewer
// sends its size only when it changes.
func (c *companionConn) sendViewerConfig(tabID string, generation uint64, config watcherStreamConfig) {
	c.updateStreamConfig(tabID, generation, config)
	for _, low := range []bool{false, true} {
		if hasViewport(config.tier(low)) {
			c.sendMediaFeedback(tabID, generation, low, &leapmuxv1.MediaFeedback{RequestKeyframe: true})
		}
	}
}
