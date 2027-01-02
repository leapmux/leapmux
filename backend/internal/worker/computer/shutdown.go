package computer

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/locallisten"
)

// The shutdown has two steps. SuspendAll ends the control and the capture of every
// desktop at once. ShutdownWithin then ends the companion. Between them, a Browser
// recording can encode its last frames, because the companion is its encoder.

// SuspendAll begins the shutdown. It makes the companion release every held input
// first, and then it ends every session. It returns after limit at the latest. The
// companion stays connected, unless it does not confirm the release or the stop. The
// Manager refuses each later request for a session.
func (m *Manager) SuspendAll(limit time.Duration) {
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return
	}
	m.shutdown = true
	comp := m.companion
	// The companion can answer nothing, while another operation holds policyMu for its
	// call. The end of the connection ends each call, and it makes the companion release
	// every input. The rest of the limit is for the work after that.
	callLimit := limit * 3 / 4
	type openSession struct {
		tabID            string
		nativeGeneration uint64
	}
	open := make([]openSession, 0, len(m.sessions))
	for tabID, s := range m.sessions {
		open = append(open, openSession{tabID, s.nativeGeneration})
	}
	finished := m.goLocked(func() {
		for _, session := range open {
			if comp == nil || session.nativeGeneration == 0 {
				continue
			}
			if err := m.releaseInputs(comp, session.tabID, session.nativeGeneration); err != nil && !errors.Is(err, errInputsHeld) {
				break // The connection closed, and releaseInputs wrote the reason to the log.
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), callLimit)
		defer cancel()
		for _, session := range open {
			_ = m.SuspendSession(ctx, session.tabID) // It writes a failure to the log.
		}
	})
	m.mu.Unlock()

	defer m.limitCompanionCalls(callLimit).Stop()
	if !waitWithin(finished, limit) {
		slog.Warn("computer: some Computer sessions did not end before the limit of the shutdown", "sessions", len(m.ListSessions()))
	}
}

// ShutdownWithin ends the companion and the background work. It calls SuspendAll when
// nobody called it before. It returns after limit at the latest, and it reports in the
// log what still runs then.
func (m *Manager) ShutdownWithin(limit time.Duration) {
	deadline := time.Now().Add(limit)
	m.SuspendAll(limit / 3)

	// The end of the connection makes the companion end its virtual desktops, so its
	// process gets time before the kill.
	processLimit := time.Until(deadline) * 2 / 3
	m.mu.Lock()
	if m.ending {
		m.mu.Unlock()
		waitWithin(m.ended, limit)
		return
	}
	m.ending = true
	stopped := m.goLocked(func() {
		m.stopManagedCompanionGracefully(true, min(processLimit*3/4, m.cfg.CompanionShutdownTimeout))
	})
	ln := m.listener
	m.listener = nil
	m.mu.Unlock()
	if !waitWithin(stopped, processLimit) {
		slog.Warn("computer: the companion process did not end before the limit of the shutdown")
	}

	m.cancel()
	if ln != nil {
		locallisten.CloseAccepted(ln)
		_ = ln.Close()
	}
	go func() {
		defer close(m.ended)
		m.wg.Wait()
	}()
	if !waitWithin(m.ended, time.Until(deadline)) {
		slog.Warn("computer: the background work did not end before the limit of the shutdown")
	}
}

// goLocked runs work in the background and returns a channel that closes at its end.
// It runs with m.mu held, so the wait of ShutdownWithin, which begins after another
// section of m.mu, includes the work.
func (m *Manager) goLocked(work func()) <-chan struct{} {
	finished := make(chan struct{})
	m.wg.Go(func() {
		defer close(finished)
		work()
	})
	return finished
}

func waitWithin(finished <-chan struct{}, limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-finished:
		return true
	case <-timer.C:
		return false
	}
}
