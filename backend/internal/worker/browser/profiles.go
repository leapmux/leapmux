package browser

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
)

// A named profile keeps a user's sign-ins across Worker restarts. Its session
// runs in a browser process of its own, with the user data directory
// <DataDir>/browser/profiles/<name>, and uses that process's default browser
// context, which persists. The session's egress proxy is the process's
// browser-wide proxy, so Chromium's own requests from the profile (network
// time, account listing, Safe Browsing keys) leave through it, as a desktop
// Chrome's do. A profile backs one tab at a time.
//
// The process lives as long as one open of its session: the session's
// suspension, its close, its idle stop, and the Worker's shutdown stop it with
// Browser.close, so it commits its cookies. No stop, idle stop, or crash
// removes the profile's directory; only DeleteBrowserProfile does.

// profileNamePattern is the rule of a profile name, which
// contracts/browser-profile.json states for the Worker and the browser alike.
// A name that matches joins a path as one element and never climbs out of
// its directory.
var profileNamePattern = regexp.MustCompile(contracts.BrowserProfileNamePattern)

// ValidProfileName reports whether name is a profile name.
func ValidProfileName(name string) bool { return profileNamePattern.MatchString(name) }

// CheckProfileName refuses a name that is no profile name with an
// *ArgumentError, before the name joins any path.
func CheckProfileName(name string) error {
	if !ValidProfileName(name) {
		return &ArgumentError{Message: fmt.Sprintf("%q is not a profile name: %s", name, contracts.BrowserProfileNameRule)}
	}
	return nil
}

// ProfilesDir is the directory of the named profiles.
func ProfilesDir(dataDir string) string { return filepath.Join(dataDir, "browser", "profiles") }

// ProfileDir is the user data directory of one profile. It refuses a name that
// is no profile name before it joins one, and a Worker with no data directory.
func ProfileDir(dataDir, name string) (string, error) {
	if err := CheckProfileName(name); err != nil {
		return "", err
	}
	if dataDir == "" {
		return "", &RefusedError{Message: "this Worker has no data directory to keep browser profiles in"}
	}
	return filepath.Join(ProfilesDir(dataDir), name), nil
}

// singletonLockName is the lock that Chromium keeps in a user data directory
// while a process uses it. A process that crashed leaves it behind, and the
// next process then refuses the directory.
const singletonLockName = "SingletonLock"

// profileProcess is the browser process of one profile and of the one tab that
// uses it.
type profileProcess struct {
	name  string
	tabID string
	proc  *browserProcess
	// idleTimer is the process's idle stop; guarded by the manager's mu.
	idleTimer    *quartz.Timer
	idleInterval uint64
	stopping     bool
}

// stopIdleTimer stops the idle stop. The caller holds the manager's mu.
func (pp *profileProcess) stopIdleTimer() {
	if pp.idleTimer != nil {
		pp.idleTimer.Stop()
		pp.idleTimer = nil
	}
}

// profileInUseError is the refusal of a second tab that names a profile.
func profileInUseError(name string) error {
	return &RefusedError{Message: fmt.Sprintf("the profile %s is in use by another browser tab", name)}
}

// profileInUseLocked reports whether a tab uses the profile name on this
// manager: a registered session names it, or its process runs. The caller
// holds mu.
func (m *Manager) profileInUseLocked(name string) bool {
	if m.profiles[name] != nil {
		return true
	}
	for _, s := range m.sessions {
		if s.key.Profile == name {
			return true
		}
	}
	return false
}

// startProfile starts the browser process of s's profile, whose browser-wide
// proxy is proxyURL, the session's egress proxy. The profile's lock covers
// the start, so a delete never races it, and so does the removal of a stale
// SingletonLock: no process of this manager owns the directory then.
func (m *Manager) startProfile(s *Session, proxyURL string) (*profileProcess, error) {
	s.mu.Lock()
	name, tabID := s.key.Profile, s.tabID
	s.mu.Unlock()
	m.profileMu.Lock()
	defer m.profileMu.Unlock()
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil, ErrShutdown
	}
	if pp := m.profiles[name]; pp != nil {
		m.mu.Unlock()
		// One open of a session at a time stops its process before the next
		// open starts, so only another tab can hold it.
		return nil, profileInUseError(name)
	}
	m.mu.Unlock()
	start := m.startProfileProcess
	if m.startProfileFn != nil {
		start = m.startProfileFn
	}
	proc, err := start(name, proxyURL)
	if err != nil {
		return nil, err
	}
	pp := &profileProcess{name: name, tabID: tabID, proc: proc}
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		proc.kill()
		<-proc.exited
		return nil, ErrShutdown
	}
	m.profiles[name] = pp
	m.armProfileIdleLocked(pp)
	// Under mu while shutdown is false, as Manager.loops requires.
	m.loops.Go(func() { m.watchProfile(pp) })
	m.loops.Go(func() {
		m.routeTargetEvents(proc, func(cdp.BrowserContextID) *Session { return m.sessionOfProfile(pp) })
	})
	m.mu.Unlock()
	return pp, nil
}

// startProfileProcess starts one profile's browser. The caller holds
// profileMu and found no process of the profile running.
func (m *Manager) startProfileProcess(name, proxyURL string) (*browserProcess, error) {
	select {
	case <-m.sweepDone:
	case <-m.ctx.Done():
		return nil, ErrShutdown
	}
	dir, err := ProfileDir(m.cfg.Locate.DataDir, name)
	if err != nil {
		return nil, err
	}
	exe, err := m.executable()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the directory of the profile %s: %w", name, err)
	}
	return m.window.start(func(windowed bool, ozonePlatform string) (*browserProcess, error) {
		// Before each start: a windowed start that exited can leave its lock
		// behind for the headless start that follows it.
		if err := os.Remove(filepath.Join(dir, singletonLockName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("browser: remove a stale SingletonLock of a profile", "profile", name, "error", err)
		}
		return startBrowser(m.ctx, processConfig{
			exe:           exe,
			dataDir:       m.cfg.Locate.DataDir,
			noSandbox:     m.cfg.NoSandbox,
			clock:         m.clock,
			profileDir:    dir,
			proxyServer:   proxyURL,
			windowed:      windowed,
			ozonePlatform: ozonePlatform,
		})
	})
}

// sessionOfProfile is the session that the process pp runs, while it runs it.
func (m *Manager) sessionOfProfile(pp *profileProcess) *Session {
	m.mu.Lock()
	s := m.sessions[pp.tabID]
	m.mu.Unlock()
	if s == nil || !s.runsOn(pp.proc) {
		return nil
	}
	return s
}

// stopProfileAt stops a profile's process with Browser.close. Its
// reservation stays visible to starts and deletions until it is reaped.
func (m *Manager) stopProfileAt(pp *profileProcess, deadline time.Time) {
	m.mu.Lock()
	ownStop := !pp.stopping
	pp.stopping = true
	pp.stopIdleTimer()
	m.mu.Unlock()
	pp.proc.stopAt(deadline)
	<-pp.proc.exited
	if ownStop {
		m.forgetProfile(pp)
	}
}

func (m *Manager) forgetProfile(pp *profileProcess) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.profiles[pp.name] == pp {
		delete(m.profiles, pp.name)
	}
}

// stopAllProfiles stops the remaining profile processes in parallel.
func (m *Manager) stopAllProfiles(deadline time.Time) {
	m.mu.Lock()
	left := make([]*profileProcess, 0, len(m.profiles))
	for _, pp := range m.profiles {
		left = append(left, pp)
	}
	m.mu.Unlock()
	var stopping sync.WaitGroup
	for _, pp := range left {
		stopping.Go(func() { m.stopProfileAt(pp, deadline) })
	}
	stopping.Wait()
}

// watchProfile handles an unexpected end of the CDP connection.
func (m *Manager) watchProfile(pp *profileProcess) {
	select {
	case <-m.ctx.Done():
		return
	case <-pp.proc.conn.Done():
	}
	m.mu.Lock()
	if m.profiles[pp.name] != pp || pp.stopping {
		m.mu.Unlock()
		return
	}
	pp.stopping = true
	pp.stopIdleTimer()
	s := m.sessions[pp.tabID]
	m.mu.Unlock()
	pp.proc.kill()
	<-pp.proc.exited
	slog.Warn("browser: the browser of a profile ended unexpectedly", "profile", pp.name, "error", pp.proc.conn.Err(), "exit", pp.proc.exitErr)
	if s != nil {
		s.suspendOn(pp.proc, fmt.Sprintf("The browser of the profile %s stopped unexpectedly. The next use starts it again with the profile's sign-ins.", pp.name))
	}
	m.forgetProfile(pp)
}

// armProfileIdleLocked starts a profile's idle timer when nothing holds its
// tab. The caller holds mu.
func (m *Manager) armProfileIdleLocked(pp *profileProcess) {
	if pp.idleTimer != nil || pp.stopping || m.shutdown || m.holds[pp.tabID] > 0 || m.profiles[pp.name] != pp {
		return
	}
	pp.idleInterval++
	interval := pp.idleInterval
	pp.idleTimer = m.clock.AfterFunc(m.cfg.IdleTimeout, func() { m.profileIdleStop(pp, interval) }, "browser", "profile-idle")
}

// profileIdleStop suspends a profile's session, which stops its process,
// when the process still runs and nothing holds its tab.
func (m *Manager) profileIdleStop(pp *profileProcess, interval uint64) {
	m.mu.Lock()
	if m.profiles[pp.name] != pp || pp.idleTimer == nil || pp.idleInterval != interval || pp.stopping || m.holds[pp.tabID] > 0 || m.shutdown {
		m.mu.Unlock()
		return
	}
	pp.stopping = true
	pp.stopIdleTimer()
	s := m.sessions[pp.tabID]
	m.mu.Unlock()
	slog.Info("browser: stopping the idle browser of a profile", "profile", pp.name, "idle_timeout", m.cfg.IdleTimeout)
	if s != nil {
		s.suspendOn(pp.proc, "")
	}
	m.stopProfileAt(pp, m.clock.Now().Add(closeGrace))
	m.forgetProfile(pp)
}

// ListProfiles lists the named profiles of this Worker: the directories under
// ProfilesDir whose names are profile names, sorted. A Worker with no data
// directory has none.
func (m *Manager) ListProfiles() ([]string, error) {
	if m.cfg.Locate.DataDir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(ProfilesDir(m.cfg.Locate.DataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list the browser profiles: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && ValidProfileName(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// DeleteProfile removes a profile's directory and its sign-ins. inUse reports
// whether a tab's stored payload names the profile, which the caller reads
// from the tabs that it stores.
//
// It refuses a name that is no profile name before the name joins a path, and
// a profile in use: one that inUse reports, that a registered session names,
// or whose process runs. The profile's lock covers the check and the removal,
// and also every start of a profile's process, so a delete never races a
// start, and a directory is never removed while its process runs.
func (m *Manager) DeleteProfile(name string, inUse func() (bool, error)) error {
	dir, err := ProfileDir(m.cfg.Locate.DataDir, name)
	if err != nil {
		return err
	}
	m.profileMu.Lock()
	defer m.profileMu.Unlock()
	m.mu.Lock()
	busy := m.profileInUseLocked(name)
	m.mu.Unlock()
	if !busy {
		if busy, err = inUse(); err != nil {
			return err
		}
	}
	if busy {
		return &RefusedError{Message: fmt.Sprintf("the profile %s is in use by a browser tab; close the tab first", name)}
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return &NotFoundError{Message: fmt.Sprintf("no browser profile %s on this Worker", name)}
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("delete the browser profile %s: %w", name, err)
	}
	return nil
}
