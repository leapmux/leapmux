package computer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
)

const (
	// maxCompanionRestartDelay limits the growth of the delay between two starts of a
	// companion that fails.
	maxCompanionRestartDelay = time.Minute
	// externalCompanionRestarts is how many restart delays the Worker waits for a
	// companion that it did not start. A service manager can start it again, and two
	// companions would replace each other.
	externalCompanionRestarts = 5
)

// launchImpossibleError is a launch that fails in the same way until somebody changes
// the host, such as a missing application. The supervisor does not repeat it.
type launchImpossibleError struct{ reason string }

func (e *launchImpossibleError) Error() string { return e.reason }

// supervision is what the supervisor knows about the companion that the Worker starts.
// Manager.mu guards it, and Manager.managedProc.
type supervision struct {
	// connected is true after the managed process connected. The end of its connection
	// then ends the process also.
	connected bool
	backoff   *backoffutil.Backoff
	// retryAt is the earliest time of the next start, or zero.
	retryAt time.Time
	// blocked is true while a start is impossible. The supervisor then waits for a
	// change of the policy or for a request for the availability.
	blocked bool
	// problem tells the user why no companion runs, or it is empty.
	problem string
}

func newSupervision(restartDelay time.Duration) supervision {
	return supervision{backoff: backoffutil.NewBackoff(restartDelay, max(restartDelay, maxCompanionRestartDelay), 0)}
}

// startNow forgets the earlier failures.
func (s *supervision) startNow() {
	s.backoff.Reset()
	s.retryAt = time.Time{}
	s.blocked = false
	s.problem = ""
}

func (m *Manager) wakeSupervisor() {
	select {
	case m.supervisorWake <- struct{}{}:
	default:
	}
}

// startCompanionNow starts the companion without the delay of earlier failures. A
// change of the policy calls it, and so does an installation, which reloads the policy.
func (m *Manager) startCompanionNow() {
	m.mu.Lock()
	m.supervision.startNow()
	m.mu.Unlock()
	m.wakeSupervisor()
}

// companionSupervisorLoop is the only code that starts the companion. Each wake and
// each delay leads to one look at the state, so no event can start a second one.
func (m *Manager) companionSupervisorLoop() {
	defer m.wg.Done()
	launcher := m.cfg.CompanionLauncher
	if launcher == nil {
		launcher = defaultPlatformCompanionLauncher
	}
	for {
		var retry <-chan time.Time
		stopTimer := func() {}
		if delay := m.superviseCompanion(launcher); delay > 0 {
			timer := m.clock.NewTimer(delay)
			retry, stopTimer = timer.C, func() { timer.Stop() }
		}
		select {
		case <-m.ctx.Done():
			stopTimer()
			m.stopManagedCompanionGracefully(false, m.cfg.CompanionShutdownTimeout)
			return
		case <-m.supervisorWake:
			stopTimer()
		case <-retry:
		}
	}
}

// superviseCompanion starts the companion when the policy needs one and none runs. It
// returns the delay until the next look, or 0 when only a wake can change something.
func (m *Manager) superviseCompanion(launcher CompanionLauncher) time.Duration {
	m.mu.Lock()
	disabled := m.shutdown || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	proc := m.managedProc
	lost := proc != nil && m.supervision.connected && m.companion == nil
	m.mu.Unlock()
	switch {
	case disabled:
		return 0
	case lost:
		// The companion ends itself when its connection ends. One that does not can still
		// hold an input, so Stop sends a signal, and then it kills the process. The end of
		// the process plans the next start.
		stopProcess(proc, m.cfg.CompanionShutdownTimeout)
		return 0
	}

	m.mu.Lock()
	if m.companion != nil || m.managedProc != nil || m.supervision.blocked {
		m.mu.Unlock()
		return 0
	}
	if delay := m.supervision.retryAt.Sub(m.clock.Now()); !m.supervision.retryAt.IsZero() && delay > 0 {
		m.mu.Unlock()
		return delay
	}
	// An open tab still says in how many seconds this start comes.
	m.broadcastCompanionProblemLocked()
	m.mu.Unlock()

	started, err := m.launchCompanion(launcher)
	var impossible *launchImpossibleError
	switch {
	case errors.As(err, &impossible):
		m.companionBlocked(impossible.reason)
		return 0
	case err != nil:
		return m.companionFailed(err)
	}
	m.superviseProcess(started)
	return 0
}

func stopProcess(proc CompanionProcess, limit time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	if err := proc.Stop(ctx); err != nil {
		slog.Warn("computer: stop the companion process", "error", err)
	}
}

func (m *Manager) launchCompanion(launcher CompanionLauncher) (CompanionProcess, error) {
	endpoint, err := CompanionSocketEndpoint(m.SocketURL())
	if err != nil {
		return nil, &launchImpossibleError{err.Error()}
	}
	binary := m.resolveSupervisedCompanionBinary()
	if binary == "" && m.cfg.CompanionLauncher == nil {
		return nil, &launchImpossibleError{"LeapMux Computer Use is not installed. " + MissingCompanionHelp(runtime.GOOS)}
	}
	return launcher(m.ctx, CompanionLaunchSpec{DataDir: m.cfg.DataDir, BinaryPath: binary, SocketEndpoint: endpoint, OpenH264Path: m.installedOpenH264()})
}

func (m *Manager) resolveSupervisedCompanionBinary() string {
	if configured := strings.TrimSpace(m.cfg.CompanionBinaryPath); configured != "" {
		return configured
	}
	return LocateCompanionBinary()
}

// superviseProcess keeps a started process until it ends or until the policy turns
// Computer Use off.
func (m *Manager) superviseProcess(proc CompanionProcess) {
	m.mu.Lock()
	if m.shutdown || m.policy.effective() == leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF {
		m.mu.Unlock()
		stopProcess(proc, m.cfg.CompanionShutdownTimeout)
		return
	}
	m.managedProc = proc
	comp := m.companion
	m.supervision.connected = comp != nil
	if comp != nil {
		comp.managed = true
	}
	m.goLocked(func() { m.processEnded(proc, proc.Wait()) })
	m.mu.Unlock()
	if comp != nil {
		// The companion connected before this point.
		proc.Attach(peerProcessID(comp.conn))
	}
}

// processEnded plans the next start, unless the Worker asked the process to end.
func (m *Manager) processEnded(proc CompanionProcess, err error) {
	if err == nil {
		err = errors.New("it ended without an error")
	}
	m.mu.Lock()
	if m.managedProc != proc {
		m.mu.Unlock()
		return
	}
	// The delay must be set together with the end of the process, because the supervisor
	// starts a companion as soon as none runs and no delay applies.
	m.managedProc = nil
	delay := m.planRestartLocked("ended", err)
	m.mu.Unlock()
	slog.Warn("computer: the companion ended", "error", err, "restart_in", delay)
	m.wakeSupervisor()
}

// companionFailed plans the next start after a failed one, and returns the delay.
func (m *Manager) companionFailed(cause error) time.Duration {
	m.mu.Lock()
	delay := m.planRestartLocked("could not start", cause)
	m.mu.Unlock()
	slog.Warn("computer: the companion did not start", "error", cause, "restart_in", delay)
	return delay
}

// planRestartLocked returns a delay that grows with each failure.
func (m *Manager) planRestartLocked(outcome string, cause error) time.Duration {
	delay := m.supervision.backoff.Next()
	m.supervision.retryAt = m.clock.Now().Add(delay)
	// Preserve the signal or exit status and any explanation on standard error.
	detail := cause.Error()
	const violation = "exit status 0xc0000005"
	if detail == violation || strings.HasPrefix(detail, violation+": ") {
		detail = "exit code 0xC0000005, access violation" + strings.TrimPrefix(detail, violation)
	}
	m.supervision.problem = fmt.Sprintf("LeapMux Computer Use %s (%s).", outcome, detail)
	m.broadcastCompanionProblemLocked()
	return delay
}

// broadcastCompanionProblemLocked sends the present problem to the tabs that wait for a companion.
func (m *Manager) broadcastCompanionProblemLocked() {
	if m.supervision.problem == "" {
		return
	}
	for _, s := range m.sessions {
		if s.blockedReason == leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED {
			m.broadcastStateLocked(s)
		}
	}
}

// companionProblemLocked describes the next start at the time of this read.
// The supervisor alone sets the deadline. Reading the diagnostic never changes it.
func (m *Manager) companionProblemLocked() string {
	s := &m.supervision
	if s.problem == "" || s.blocked || s.retryAt.IsZero() {
		return s.problem
	}
	remaining := s.retryAt.Sub(m.clock.Now())
	if remaining <= 0 {
		return s.problem + " The Worker starts it again now."
	}
	seconds := 1 + (remaining-1)/time.Second
	if seconds == 1 {
		return s.problem + " The Worker starts it again in 1 second. See the log of the Worker for details."
	}
	return fmt.Sprintf("%s The Worker starts it again in %d seconds. See the log of the Worker for details.", s.problem, seconds)
}

// companionBlocked reports the same reason only once.
func (m *Manager) companionBlocked(reason string) {
	m.mu.Lock()
	known := m.supervision.problem == reason
	m.supervision.retryAt = time.Time{}
	m.supervision.blocked = true
	m.supervision.problem = reason
	if !known {
		m.broadcastCompanionProblemLocked()
	}
	m.mu.Unlock()
	if !known {
		slog.Warn("computer: the Worker cannot start the companion", "reason", reason)
	}
}

// companionConnectedLocked forgets the failures of the companion that just connected.
func (m *Manager) companionConnectedLocked(comp *companionConn) {
	m.supervision.startNow()
	// A process connects one time. A later connection is another companion, which replaced
	// the one of the Worker.
	comp.managed = m.managedProc != nil && !m.supervision.connected
	m.supervision.connected = m.supervision.connected || comp.managed
}

// companionDisconnectedLocked plans the start of a companion after the end of a
// connection. The end of its process does that for a companion of the Worker. The
// caller wakes the supervisor without m.mu.
func (m *Manager) companionDisconnectedLocked(comp *companionConn) {
	if !comp.managed {
		m.supervision.retryAt = m.clock.Now().Add(externalCompanionRestarts * m.cfg.CompanionRestartDelay)
	}
}

// stopManagedCompanionGracefully stops the supervised companion process cleanly:
// it closes the active companion IPC stream FIRST (giving leapmux-computer-use
// clean EOF to run ShutdownGuard, release held keys, and reap virtual desktops),
// then waits for the process to exit within limit, killing only as a last resort.
// When closeExternalIPC is false and no managed process is owned by this Manager,
// an externally connected companion stays connected.
func (m *Manager) stopManagedCompanionGracefully(closeExternalIPC bool, limit time.Duration) {
	m.mu.Lock()
	proc := m.managedProc
	m.managedProc = nil
	var comp *companionConn
	if proc != nil || closeExternalIPC {
		comp = m.companion
	}
	m.mu.Unlock()

	if comp != nil {
		m.detachCompanion(comp)
	}
	if proc != nil {
		stopProcess(proc, limit)
	}
}
