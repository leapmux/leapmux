package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/useronly"
)

type profileAccessGrant struct {
	workerID string
	agentID  string
	ctx      context.Context
	cancel   context.CancelCauseFunc
}

// ProfileAccess returns the live permission of the exact agent bound at Hand Back.
func (s *Session) ProfileAccess(workerID, agentID string) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if agentID == "" || s.profileGrant.workerID != workerID || s.profileGrant.agentID != agentID {
		return nil
	}
	return s.profileGrant.ctx
}

// GrantProfileAccess hands this live profile session to its bound agent.
func (s *Session) GrantProfileAccess(generation, workerID, agentID string) error {
	s.mu.Lock()
	if s.closed || s.proc == nil || ended(s.proc.conn.Done()) || generation == "" || generation != s.profileSessionID ||
		agentID == "" || agentID != s.boundAgentID || workerID == "" {
		s.mu.Unlock()
		return &RefusedError{Message: "the browser profile session or binding changed"}
	}
	if s.profileGrant.ctx != nil && s.profileGrant.workerID == workerID && s.profileGrant.agentID == agentID {
		s.mu.Unlock()
		return nil
	}
	s.clearProfileGrantLocked()
	ctx, cancel := context.WithCancelCause(context.Background())
	s.profileGrant = profileAccessGrant{workerID: workerID, agentID: agentID, ctx: ctx, cancel: cancel}
	s.pickerControl = nil
	picker := s.clearPickerLocked()
	finish := s.setControllerLocked(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	s.mu.Unlock()
	s.finishPickerAsync(picker)
	finish()
	return nil
}

// SetProfileBinding updates the binding the viewer uses for Hand Back.
func (s *Session) SetProfileBinding(agentID string) {
	s.mu.Lock()
	if s.closed || s.boundAgentID == agentID {
		s.mu.Unlock()
		return
	}
	finish := s.setControllerLocked(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.boundAgentID = agentID
	s.mu.Unlock()
	finish()
}

func (s *Session) clearProfileGrantLocked() {
	if s.profileGrant.cancel != nil {
		s.profileGrant.cancel(errUserTookControl)
		s.profileGrant = profileAccessGrant{}
	}
}

// profileProcessSlot reserves the profile through launch and process teardown.
// Manager.mu protects the slot and its timers.
type profileProcessSlot struct {
	session        *Session
	proc           *browserProcess
	done           chan struct{}
	idle           *quartz.Timer
	idleGeneration uint64
}

func (p *profileProcessSlot) cancelIdle() {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	p.idleGeneration++
}

func (m *Manager) startProfileProcess(ctx context.Context, session *Session, proxyURL string) (*profileProcessSlot, error) {
	profileID := session.key.ProfileID
	dir, err := ProfileDir(m.cfg.Locate.DataDir, profileID)
	if err != nil {
		return nil, err
	}
	for {
		m.mu.Lock()
		if m.shutdown {
			m.mu.Unlock()
			return nil, ErrShutdown
		}
		if active := m.profileProcs[profileID]; active != nil {
			m.mu.Unlock()
			if active.session != session {
				return nil, &RefusedError{Message: "the browser profile is used by another tab"}
			}
			select {
			case <-active.done:
				continue
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			case <-m.ctx.Done():
				return nil, ErrShutdown
			}
		}
		p := &profileProcessSlot{session: session, done: make(chan struct{})}
		m.profileProcs[profileID] = p
		m.loops.Add(1)
		m.mu.Unlock()
		defer m.loops.Done()

		openCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
		defer cancel()
		if err := m.launchProfileProcess(openCtx, p, dir, proxyURL); err != nil {
			m.finishProfileProcess(p)
			return nil, err
		}
		return p, nil
	}
}

func (m *Manager) launchProfileProcess(ctx context.Context, slot *profileProcessSlot, dir, proxyURL string) error {
	if err := m.WaitReady(ctx); err != nil {
		return err
	}
	if err := verifyProfileInactive(ctx, dir); err != nil {
		return err
	}
	var (
		proc *browserProcess
		err  error
	)
	if m.profileStartFn != nil {
		proc, err = m.profileStartFn(ctx, dir, proxyURL)
	} else {
		var exe Executable
		exe, err = m.executable(ctx)
		if err != nil {
			return err
		}
		proc, err = m.window.start(func(windowed bool, ozonePlatform string) (*browserProcess, error) {
			return startBrowser(ctx, processConfig{
				exe: exe, dataDir: m.cfg.Locate.DataDir, profileDir: dir, proxyURL: proxyURL,
				noSandbox: m.cfg.NoSandbox, clock: m.clock, windowed: windowed, ozonePlatform: ozonePlatform,
			})
		})
	}
	if err != nil {
		return err
	}
	events, err := discoverTargets(ctx, proc)
	m.mu.Lock()
	if err != nil || m.shutdown {
		m.mu.Unlock()
		proc.stop(closeGrace)
		<-proc.exited
		if err != nil {
			return err
		}
		events.Close()
		return ErrShutdown
	}
	slot.proc = proc
	m.loops.Go(func() {
		m.routeTargetEvents(proc, events, func(cdp.BrowserContextID) *Session { return slot.session })
	})
	m.loops.Go(func() {
		select {
		case <-m.ctx.Done():
		case <-proc.conn.Done():
			slot.session.suspendOn(proc, "The browser stopped unexpectedly. The next use starts it again.")
		}
	})
	m.mu.Unlock()
	return nil
}

func (m *Manager) scheduleProfileIdleLocked(slot *profileProcessSlot) {
	if slot.proc == nil || slot.idle != nil || m.shutdown || m.holds[slot.session.tabID] != 0 {
		return
	}
	slot.idleGeneration++
	generation := slot.idleGeneration
	slot.idle = m.clock.AfterFunc(m.cfg.IdleTimeout, func() {
		m.mu.Lock()
		if m.shutdown || m.profileProcs[slot.session.key.ProfileID] != slot || slot.idleGeneration != generation {
			m.mu.Unlock()
			return
		}
		slot.cancelIdle()
		m.loops.Add(1)
		m.mu.Unlock()
		defer m.loops.Done()
		slot.session.suspendOn(slot.proc, "")
	}, "browser", "profile-idle")
}

func (m *Manager) releaseProfileProcess(slot *profileProcessSlot, deadline time.Time) {
	slot.proc.stopAt(deadline)
	<-slot.proc.exited
	m.finishProfileProcess(slot)
}

func (m *Manager) finishProfileProcess(slot *profileProcessSlot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := slot.session.key.ProfileID
	if m.profileProcs[id] == slot {
		slot.cancelIdle()
		delete(m.profileProcs, id)
		close(slot.done)
	}
}

func verifyProfileInactive(ctx context.Context, dir string) error {
	processes, err := runDirProcesses(ctx, dir)
	if err != nil {
		return fmt.Errorf("check browser profile process ownership: %w", err)
	}
	if len(processes) != 0 {
		return &RefusedError{Message: "Chromium still uses the browser profile"}
	}
	return nil
}

// RemoveProfile deletes an inactive profile directory after the service has
// committed its deletion state. Chromium keeps ownership of singleton files
// during its lifetime.
func (m *Manager) RemoveProfile(ctx context.Context, profileID string) error {
	dir, err := ProfileDir(m.cfg.Locate.DataDir, profileID)
	if err != nil {
		return err
	}
	if err := m.WaitProfileInactive(ctx, profileID); err != nil {
		return err
	}
	if err := useronly.VerifyDirectory(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.RemoveAll(dir)
}

// WaitProfileInactive confirms that no Chromium process still uses the profile.
func (m *Manager) WaitProfileInactive(ctx context.Context, profileID string) error {
	dir, err := ProfileDir(m.cfg.Locate.DataDir, profileID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	slot := m.profileProcs[profileID]
	m.mu.Unlock()
	if slot != nil {
		select {
		case <-slot.done:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return verifyProfileInactive(ctx, dir)
}
