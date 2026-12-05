package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// A named profile keeps a user's sign-ins across Worker restarts. Its session
// runs in a browser process of its own, with the user data directory
// below <DataDir>/browser/profiles, and uses that process's default browser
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
	return filepath.Join(ProfilesDir(dataDir), profileDirComponent(name)), nil
}

var windowsDeviceName = regexp.MustCompile(`^(aux|con|nul|prn|com[0-9]|lpt[0-9])$`)

// profileDirComponent escapes Windows device names on every platform. The
// leading underscore cannot occur in a user-facing profile name.
func profileDirComponent(name string) string {
	if windowsDeviceName.MatchString(name) {
		return "_" + name
	}
	return name
}

// singletonLockName is the lock that Chromium keeps in a user data directory
// while a process uses it. A process that crashed leaves it behind, and the
// next process then refuses the directory.
const singletonLockName = "SingletonLock"

// profileReservation holds exclusive use of one profile directory during
// launch, browser use and reap, or deletion.
type profileReservation struct {
	name     string
	tabID    string
	proc     *browserProcess
	deleting bool
	// released closes when this reservation no longer owns the profile.
	released chan struct{}
	// idleTimer is the process's idle stop; guarded by the manager's mu.
	idleTimer    *quartz.Timer
	idleInterval uint64
	stopping     bool
}

// stopIdleTimer stops the idle stop. The caller holds the manager's mu.
func (pp *profileReservation) stopIdleTimer() {
	if pp.idleTimer != nil {
		pp.idleTimer.Stop()
		pp.idleTimer = nil
	}
}

// profileInUseError is the refusal of a second tab that uses the profile.
func profileInUseError(name string) error {
	return &RefusedError{Message: fmt.Sprintf("the profile %s is in use by another browser tab", name)}
}

// profileInUseLocked reports whether a tab uses the profile name on this
// manager: a registered session uses it, or its process runs. The caller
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

// startProfile reserves one profile while its browser launches. The caller
// can leave before the launch answers, in which case the launch reaps what
// it started and releases the reservation.
func (m *Manager) startProfile(ctx context.Context, s *Session, proxyURL string) (*profileReservation, error) {
	name, tabID := s.key.Profile, s.tabID
	for {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.shutdown {
			m.mu.Unlock()
			return nil, ErrShutdown
		}
		if current := m.profiles[name]; current != nil {
			m.mu.Unlock()
			if current.deleting || current.tabID != tabID {
				return nil, profileInUseError(name)
			}
			// The session serializes its opens. Its previous process can
			// remain reserved while suspension reaps it.
			select {
			case <-current.released:
				continue
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			case <-m.ctx.Done():
				return nil, ErrShutdown
			}
		}
		pp := &profileReservation{name: name, tabID: tabID, released: make(chan struct{})}
		result := make(chan error)
		m.profiles[name] = pp
		m.loops.Go(func() { m.launchProfile(ctx, pp, proxyURL, result) })
		m.mu.Unlock()
		select {
		case err := <-result:
			if err != nil {
				return nil, err
			}
			return pp, nil
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-m.ctx.Done():
			return nil, ErrShutdown
		}
	}
}

func (m *Manager) launchProfile(ctx context.Context, pp *profileReservation, proxyURL string, result chan<- error) {
	var proc *browserProcess
	var err error
	if m.startProfileFn != nil {
		proc, err = m.startProfileFn(pp.name, proxyURL)
	} else {
		proc, err = m.startProfileProcess(ctx, pp.name, proxyURL)
	}
	var targetEvents *cdpconn.EventStream
	if err == nil {
		targetEvents, err = discoverTargets(ctx, proc)
	}
	published := false
	if err == nil {
		m.mu.Lock()
		if !m.shutdown && ctx.Err() == nil {
			pp.proc = proc
			published = true
			m.armProfileIdleLocked(pp)
			m.loops.Go(func() { m.watchProfile(pp) })
			m.loops.Go(func() {
				m.routeTargetEvents(proc, targetEvents, func(cdp.BrowserContextID) *Session { return m.sessionOfProfile(pp) })
			})
		} else if m.shutdown {
			err = ErrShutdown
		} else {
			err = context.Cause(ctx)
		}
		m.mu.Unlock()
	}
	if !published {
		if proc != nil {
			proc.kill()
			<-proc.exited
		}
		m.forgetProfile(pp)
	}
	select {
	case result <- err:
		return
	case <-ctx.Done():
	case <-m.ctx.Done():
	}
	if published {
		m.stopProfileAt(pp, m.clock.Now().Add(closeGrace))
	}
}

// startProfileProcess runs while its launch holds the profile reservation.
func (m *Manager) startProfileProcess(ctx context.Context, name, proxyURL string) (*browserProcess, error) {
	select {
	case <-m.sweepDone:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-m.ctx.Done():
		return nil, ErrShutdown
	}
	dir, err := ProfileDir(m.cfg.Locate.DataDir, name)
	if err != nil {
		return nil, err
	}
	exe, err := m.executable(ctx)
	if err != nil {
		return nil, err
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	for _, location := range []string{ProfilesDir(m.cfg.Locate.DataDir), dir} {
		if err := os.MkdirAll(location, 0o700); err != nil {
			return nil, fmt.Errorf("create the directory of the profile %s: %w", name, err)
		}
		info, err := os.Lstat(location)
		if err != nil {
			return nil, fmt.Errorf("inspect the directory of the profile %s: %w", name, err)
		}
		if !info.IsDir() {
			return nil, &RefusedError{Message: fmt.Sprintf("the profile %s requires a directory at %s", name, location)}
		}
	}
	return m.window.start(func(windowed bool, ozonePlatform string) (*browserProcess, error) {
		// Before each start: a windowed start that exited can leave its lock
		// behind for the headless start that follows it.
		if err := os.Remove(filepath.Join(dir, singletonLockName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("browser: remove a stale SingletonLock of a profile", "profile", name, "error", err)
		}
		return startBrowser(ctx, processConfig{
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
func (m *Manager) sessionOfProfile(pp *profileReservation) *Session {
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
func (m *Manager) stopProfileAt(pp *profileReservation, deadline time.Time) {
	m.mu.Lock()
	pp.stopping = true
	pp.stopIdleTimer()
	m.mu.Unlock()
	pp.proc.stopAt(deadline)
	<-pp.proc.exited
	m.forgetProfile(pp)
}

func (m *Manager) forgetProfile(pp *profileReservation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.profiles[pp.name] == pp {
		delete(m.profiles, pp.name)
		close(pp.released)
	}
}

// stopAllProfiles stops the remaining profile processes in parallel.
func (m *Manager) stopAllProfiles(deadline time.Time) {
	m.mu.Lock()
	left := make([]*profileReservation, 0, len(m.profiles))
	for _, pp := range m.profiles {
		if pp.proc != nil {
			left = append(left, pp)
		}
	}
	m.mu.Unlock()
	var stopping sync.WaitGroup
	for _, pp := range left {
		stopping.Go(func() { m.stopProfileAt(pp, deadline) })
	}
	stopping.Wait()
}

// watchProfile handles an unexpected end of the CDP connection.
func (m *Manager) watchProfile(pp *profileReservation) {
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
func (m *Manager) armProfileIdleLocked(pp *profileReservation) {
	if pp.idleTimer != nil || pp.stopping || m.shutdown || m.holds[pp.tabID] > 0 || m.profiles[pp.name] != pp {
		return
	}
	pp.idleInterval++
	interval := pp.idleInterval
	pp.idleTimer = m.clock.AfterFunc(m.cfg.IdleTimeout, func() { m.profileIdleStop(pp, interval) }, "browser", "profile-idle")
}

// profileIdleStop suspends a profile's session, which stops its process,
// when the process still runs and nothing holds its tab.
func (m *Manager) profileIdleStop(pp *profileReservation, interval uint64) {
	m.mu.Lock()
	if m.profiles[pp.name] != pp || pp.idleTimer == nil || pp.idleInterval != interval || pp.stopping || m.holds[pp.tabID] > 0 || m.shutdown {
		m.mu.Unlock()
		return
	}
	pp.stopping = true
	pp.stopIdleTimer()
	s := m.sessions[pp.tabID]
	m.loops.Add(1)
	m.mu.Unlock()
	defer m.loops.Done()
	slog.Info("browser: stopping the idle browser of a profile", "profile", pp.name, "idle_timeout", m.cfg.IdleTimeout)
	if s != nil {
		s.suspendOn(pp.proc, "")
	}
	m.stopProfileAt(pp, m.clock.Now().Add(closeGrace))
}

// ListProfiles lists the named profiles of this Worker: the directories under
// ProfilesDir whose names are profile names, sorted. A Worker with no data
// directory has none.
func (m *Manager) ListProfiles() ([]string, error) {
	if m.cfg.Locate.DataDir == "" {
		return nil, nil
	}
	storage := ProfilesDir(m.cfg.Locate.DataDir)
	info, err := os.Lstat(storage)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list the browser profiles: %w", err)
	}
	if !info.IsDir() {
		return nil, &RefusedError{Message: fmt.Sprintf("list the browser profiles: expected a directory at %s", storage)}
	}
	entries, err := os.ReadDir(storage)
	if err != nil {
		return nil, fmt.Errorf("list the browser profiles: %w", err)
	}
	var names []string
	for _, entry := range entries {
		name := strings.TrimPrefix(entry.Name(), "_")
		if entry.IsDir() && ValidProfileName(name) && profileDirComponent(name) == entry.Name() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// DeleteProfile removes a profile's directory and its sign-ins. inUse reports
// whether a tab's stored payload specifies the profile, which the caller reads
// from the tabs that it stores.
//
// It refuses a name that is no profile name before the name joins a path, and
// a profile in use: one that inUse reports, that a registered session uses,
// or whose process runs. Its deletion reservation covers the payload check
// and removal, so neither session registration nor startup can race deletion.
func (m *Manager) DeleteProfile(name string, inUse func() (bool, error)) error {
	dir, err := ProfileDir(m.cfg.Locate.DataDir, name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.profileInUseLocked(name) {
		m.mu.Unlock()
		return profileDeleteInUseError(name)
	}
	reservation := &profileReservation{name: name, deleting: true, released: make(chan struct{})}
	m.profiles[name] = reservation
	m.mu.Unlock()
	defer m.forgetProfile(reservation)
	inUseByTab, err := inUse()
	if err != nil {
		return err
	}
	if inUseByTab {
		return profileDeleteInUseError(name)
	}
	for _, location := range []string{ProfilesDir(m.cfg.Locate.DataDir), dir} {
		info, err := os.Lstat(location)
		if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
			return &NotFoundError{Message: fmt.Sprintf("no browser profile %s on this Worker", name)}
		}
		if err != nil {
			return fmt.Errorf("inspect the directory of the profile %s: %w", name, err)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("delete the browser profile %s: %w", name, err)
	}
	return nil
}

func profileDeleteInUseError(name string) error {
	return &RefusedError{Message: fmt.Sprintf("the profile %s is in use by a browser tab. Close the tab first", name)}
}
