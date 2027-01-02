package computer

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/worker/busywork"
)

// The Worker keeps its machine awake while somebody uses a desktop, because nobody can wake
// the machine from another place.

// InUse reports whether a signed-in user sees a desktop now, or whether a desktop is
// recorded. A view without a size is hidden. The stream of an agent does not count, because
// an agent that works keeps the machine awake itself. An interruption does not end a use, and
// a pause does.
func (m *Manager) InUse() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.status != leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE {
			continue
		}
		if s.recordingRuns {
			return true
		}
		for _, w := range s.watchers {
			if !w.disconnected && w.isDirectAccount && w.streamConfig != nil {
				return true
			}
		}
	}
	return false
}

// BusyWork lists what the user would lose by stopping this Worker. A paused
// virtual desktop keeps its applications until the native session ends.
func (m *Manager) BusyWork() []busywork.Computer {
	m.mu.Lock()
	defer m.mu.Unlock()
	var work []busywork.Computer
	for _, s := range m.sessions {
		virtual := s.mode == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL && s.nativeGeneration != 0
		if virtual || s.recordingRuns {
			work = append(work, busywork.Computer{TabID: s.tabID, Recording: s.recordingRuns, Applications: virtual})
		}
	}
	return work
}

// reportUse reports one action of a viewer or of an agent. The caller must not hold m.mu.
func (m *Manager) reportUse() {
	if m.cfg.OnUse != nil {
		m.cfg.OnUse()
	}
}

// reportBegunUse runs after each change that can begin a use: a view gets a size, a
// recording starts, or a paused session continues.
func (m *Manager) reportBegunUse() {
	if m.InUse() {
		m.reportUse()
	}
}
