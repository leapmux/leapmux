// Package browser runs the Chromium behind a Worker's BROWSER tabs: it
// provisions the browser, starts one shared process per Worker and one
// process per named profile in use, and drives them over the Chrome DevTools
// Protocol. A BROWSER tab is a Session: one browser context with its pages,
// its refs, its console and network rings, and its own egress proxy.
package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/quartz"
	"golang.org/x/sync/singleflight"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/userid"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
)

const (
	// DefaultIdleTimeout is --browser-idle-timeout's default.
	DefaultIdleTimeout = workerconfig.DefaultBrowserIdleTimeout
	// DefaultMaxSessions is --browser-max-sessions' default: 16 sessions take
	// about 1.3 GB (Probe results → Cost).
	DefaultMaxSessions = workerconfig.DefaultBrowserMaxSessions
)

// ManagerConfig configures the browser manager of one Worker.
type ManagerConfig struct {
	// Locate says where the browser comes from.
	Locate LocateConfig
	// IdleTimeout stops the shared browser when no session without a profile
	// is held for this long, and a profile's browser when its session is not.
	IdleTimeout time.Duration
	// MaxSessions caps the sessions that run at once.
	MaxSessions int
	// NoSandbox runs the browser with --no-sandbox.
	NoSandbox bool
	// Window runs the browsers with a window for each page on this machine's
	// display, hidden until the user shows it (--browser-window). They run
	// headless anyway on an OS where the window mode is not verified yet,
	// and when the machine has no display (window.go).
	Window bool
	// platform is the OS that decides the window mode; nil is this machine's.
	// A test gives another OS.
	platform *windowPlatform
	// Clock measures the idle stop, the stop's grace, and the waits. Nil
	// selects the real clock.
	Clock quartz.Clock
	// OnSessionChange runs after any state change of a session, outside every
	// lock of the manager. The service rewrites the tab's payload from it.
	OnSessionChange func(tabID string)
	// OnApproval runs when an agent's call starts to wait for an approval,
	// after the approval joined the session's state, outside every lock of
	// the session. ctx is the waiting call's. The service notifies the user
	// from it.
	OnApproval func(ctx context.Context, tabID string, approval *leapmuxv1.BrowserApproval)
	// OnApprovalEnded runs once for each approval that OnApproval announced,
	// when it ends for any reason: an answer, a timeout, a caller that left,
	// the user's taking control, or the tab's close. It states the tab's
	// user, because a closed tab's session is no longer registered. The
	// service clears the approval's notification from it.
	OnApprovalEnded func(userID userid.UserID, tabID, approvalID string)
	// OnHandoff runs when an agent handed control to the user, after the
	// hand-off joined the session's state, outside every lock of the session.
	// ctx is the agent's call's. The service notifies the user from it.
	OnHandoff func(ctx context.Context, tabID, handoffID string, handoff *leapmuxv1.BrowserHandoff)
	// OnHandoffEnded runs once for each hand-off that OnHandoff announced,
	// when it ends: the user's hand-back, or the tab's close. It states the
	// tab's user, because a closed tab's session is no longer registered.
	// The service clears the hand-off's notification from it.
	OnHandoffEnded func(userID userid.UserID, tabID, handoffID string)
	// Dialer is the one dial of the sessions' egress proxies. Nil selects a
	// dialer with no environment proxy.
	Dialer *EgressDialer
	// OpenRoute opens the route of a session whose tab specifies a network Worker
	// (Route). Nil means that routed sessions are unavailable: such a session
	// reports UNAVAILABLE with MsgNoRoutes.
	OpenRoute OpenRouteFunc
	// LiveTabIDs lists the tabs that have a BROWSER payload row. The start's
	// sweep removes the per-tab directories of every other tab. Nil, or a
	// call that fails, skips that sweep.
	LiveTabIDs func(ctx context.Context) (map[string]struct{}, error)
}

// SessionKey identifies a session and carries what the caller read from the
// tab's payload row.
type SessionKey struct {
	UserID       userid.UserID
	TabID        string
	URL          string
	OwnerTabID   string
	BoundAgentID string
	// NetworkWorkerID is the Worker whose network carries the session's
	// traffic, through a Route; empty dials from this Worker.
	NetworkWorkerID string
	// Profile is the named profile that the session runs in, in a browser
	// process of its own (profiles.go); empty is a fresh, isolated browser
	// context of the shared browser.
	Profile string
	// WorkingDir is the tab's working directory, where a pick's source file
	// must lie; empty reads no source.
	WorkingDir string
	// Restored is true for a tab whose payload row existed before this Worker
	// started: the session then reports SUSPENDED before it opens, so the pane
	// tells the user once that the page was reloaded.
	Restored bool
}

// ErrShutdown is the error of a call after the manager began its shutdown.
var ErrShutdown = &UnavailableError{Reason: "the Worker is shutting down"}

// LimitError is a refusal by a limit of the browser, such as the number of
// sessions or of pages.
type LimitError struct{ Message string }

func (e *LimitError) Error() string { return e.Message }

// Manager owns the browser of one Worker and the sessions of its BROWSER
// tabs.
type Manager struct {
	cfg   ManagerConfig
	clock quartz.Clock

	// ctx is the manager's own context: the download and the process starts
	// run on it, never on a caller's, so a caller that leaves stops neither.
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	sessions map[string]*Session
	// proc is the shared browser, the one of every session without a
	// profile; start is its start in flight, and idleTimer its idle stop.
	proc         *browserProcess
	start        *startFlight
	stopping     *sharedStop
	idleTimer    *quartz.Timer
	idleInterval uint64
	// holds counts the holds of each tab (Hold). The shared browser's idle
	// stop waits for every hold of a tab without a profile, and a profile's
	// for the holds of its tab.
	holds    map[string]int
	shutdown bool
	exe      *Executable
	// profiles reserves each profile through startup, use, and process reap,
	// or through deletion. Each profile has an independent reservation.
	profiles map[string]*profileReservation

	// loops tracks browser launches, event routers, watchers and idle stops.
	// They join under mu before shutdown starts. Shutdown waits for these
	// goroutines within its budget.
	loops sync.WaitGroup

	locate   singleflight.Group
	progress atomic.Int32
	// sweepDone closes when the start's sweep and the load of the recordings
	// on disk end.
	sweepDone chan struct{}
	// recorder owns the recordings of every session and their quota.
	recorder *recorder
	// window decides whether a browser starts with windows (window.go).
	window *windowMode

	// startFn starts a browser process; a test replaces it with an
	// in-process fake.
	startFn        func(ctx context.Context) (*browserProcess, error)
	startProfileFn func(name, proxyURL string) (*browserProcess, error)
}

// startFlight is one start of the browser, shared by every caller that waits
// for it.
type startFlight struct {
	done chan struct{}
	err  error
}

// sharedStop keeps the shared process reserved until it has been reaped
// and its sessions have been suspended.
type sharedStop struct {
	proc *browserProcess
	done chan struct{}
}

// NewManager builds the manager and sweeps what an earlier Worker left: every
// run directory, every staging directory of an interrupted install when no
// install runs, and every per-tab directory of a tab that has no payload row.
// Then it loads the recordings that remain. All of this runs in the
// background; the first start, and every use of the recordings, waits for it.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Clock == nil {
		cfg.Clock = quartz.NewReal()
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.Dialer == nil {
		cfg.Dialer = NewEgressDialer(nil)
	}
	platform := hostWindowPlatform()
	if cfg.platform != nil {
		platform = *cfg.platform
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:       cfg,
		clock:     cfg.Clock,
		ctx:       ctx,
		cancel:    cancel,
		sessions:  map[string]*Session{},
		holds:     map[string]int{},
		profiles:  map[string]*profileReservation{},
		sweepDone: make(chan struct{}),
		window:    newWindowMode(cfg.Window, platform),
	}
	m.recorder = newRecorder(m, cfg.Locate.DataDir)
	go func() {
		defer close(m.sweepDone)
		m.sweep()
		m.sweepTabDirs()
		m.recorder.load()
	}()
	return m
}

// sweepTabDirs removes the per-tab directories (recordings, downloads,
// uploads) of every tab that has no payload row, such as a tab that closed
// while the Worker was down. A failure to list the live tabs skips it.
func (m *Manager) sweepTabDirs() {
	if m.cfg.Locate.DataDir == "" || m.cfg.LiveTabIDs == nil {
		return
	}
	live, err := m.cfg.LiveTabIDs(m.ctx)
	if err != nil {
		slog.Warn("browser: list the live browser tabs; keep every tab's directories", "error", err)
		return
	}
	removeDeadTabDirs(m.cfg.Locate.DataDir, live)
}

// sweep removes what an earlier Worker left under <DataDir>/browser.
func (m *Manager) sweep() {
	dataDir := m.cfg.Locate.DataDir
	if dataDir == "" {
		return
	}
	runDir := RunDir(dataDir)
	if entries, err := os.ReadDir(runDir); err == nil {
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(runDir, entry.Name())); err != nil {
				slog.Warn("browser: remove a leftover run directory", "dir", entry.Name(), "error", err)
			}
		}
	}
	chromeDir := ChromeDir(dataDir)
	lockFile, err := filelock.Open(filepath.Join(chromeDir, installLockName), false)
	if err != nil {
		return
	}
	defer func() { _ = lockFile.Close() }()
	// TryLock, not Lock: an install that holds the lock (a `leapmux daemon
	// worker browser install`) keeps it from the download to the prune, so the
	// start skips the removal at once instead of waiting; the next install
	// removes the leftovers.
	locked, err := filelock.TryLock(lockFile)
	if err != nil || !locked {
		return
	}
	defer func() { _ = filelock.Unlock(lockFile) }()
	removeStagingDirs(chromeDir)
}

// Availability reports what the Worker can run. It never downloads.
func (m *Manager) Availability() Availability {
	return Probe(m.cfg.Locate)
}

// BrowserPIDs returns the PID of each running browser process, the root of its
// process tree: the shared browser's and each profile's. It is empty when no
// browser runs.
func (m *Manager) BrowserPIDs() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	var pids []int
	add := func(proc *browserProcess) {
		if proc != nil && !ended(proc.exited) {
			if pid := proc.owner.PID(); pid != 0 {
				pids = append(pids, pid)
			}
		}
	}
	add(m.proc)
	if m.stopping != nil {
		add(m.stopping.proc)
	}
	for _, pp := range m.profiles {
		add(pp.proc)
	}
	return pids
}

// Session returns the session of a tab, and registers it on first use. It
// starts nothing: the session opens on its first use that needs a page. A
// profile backs one tab at a time, so a session of another tab with the same
// profile is refused.
func (m *Manager) Session(_ context.Context, key SessionKey) (*Session, error) {
	if key.Profile != "" {
		if err := CheckProfileName(key.Profile); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shutdown {
		return nil, ErrShutdown
	}
	if s, ok := m.sessions[key.TabID]; ok {
		return s, nil
	}
	if len(m.sessions) >= m.cfg.MaxSessions {
		return nil, &LimitError{Message: fmt.Sprintf("at most %d browser tabs run at once on this Worker; close one first", m.cfg.MaxSessions)}
	}
	if key.Profile != "" && m.profileInUseLocked(key.Profile) {
		return nil, profileInUseError(key.Profile)
	}
	s := newSession(m, key)
	// Under mu, before the session is registered: nothing can open it and
	// start a download meanwhile, so each partial file is an earlier
	// Worker's.
	s.restoreDownloads()
	m.sessions[key.TabID] = s
	return s, nil
}

// Registered returns a tab's session when one is registered. It registers
// nothing, so it never starts a browser for an unwatched tab.
func (m *Manager) Registered(tabID string) (*Session, bool) {
	s := m.lookup(tabID)
	return s, s != nil
}

// lookup returns a registered session, or nil.
func (m *Manager) lookup(tabID string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[tabID]
}

// CloseSession closes a tab's session and its browser context, and forgets
// it; then it stops the tab's recording and deletes every recording of the
// tab, whether or not a session was registered for it.
func (m *Manager) CloseSession(_ userid.UserID, tabID string) {
	m.mu.Lock()
	s := m.sessions[tabID]
	delete(m.sessions, tabID)
	m.mu.Unlock()
	if s != nil {
		s.close()
	}
	m.recorder.forgetTab(tabID)
}

// SuspendSession closes a tab's browser context and keeps the session, which
// reopens at its stored URL on its next use. It also closes the tab's raw CDP
// endpoint: a raw client reaches the session without the service's checks,
// so one that connected again would reopen the session at once, even in an
// archived workspace. A new endpoint opens only through the service.
func (m *Manager) SuspendSession(tabID string) {
	if s := m.lookup(tabID); s != nil {
		s.CloseCDPEndpoint(cdpReasonSuspended)
		s.suspend("")
	}
}

// Hold marks a tab's session in use until release runs: the idle stop of the
// browser that runs the session waits for every hold of it to end. A viewer,
// a command in flight, a recording, a shown window, and a raw CDP client each
// hold their session.
func (m *Manager) Hold(tabID string) (release func()) {
	m.mu.Lock()
	m.holds[tabID]++
	// A tab whose session runs in a profile holds the profile's browser, and
	// never the shared one.
	if s := m.sessions[tabID]; s != nil && s.key.Profile != "" {
		if pp := m.profiles[s.key.Profile]; pp != nil && pp.tabID == tabID {
			pp.stopIdleTimer()
		}
	} else if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.holds[tabID]--; m.holds[tabID] <= 0 {
				delete(m.holds, tabID)
			}
			m.armIdleLocked()
			for _, pp := range m.profiles {
				m.armProfileIdleLocked(pp)
			}
		})
	}
}

// sharedHeldLocked reports whether a tab that the shared browser serves holds
// its session: a tab whose registered session has no profile, or a tab with
// no registered session.
func (m *Manager) sharedHeldLocked() bool {
	for tabID := range m.holds {
		if s := m.sessions[tabID]; s == nil || s.key.Profile == "" {
			return true
		}
	}
	return false
}

// armIdleLocked starts the shared browser's idle timer when nothing holds it
// and it runs.
func (m *Manager) armIdleLocked() {
	if m.proc == nil || m.shutdown || m.idleTimer != nil || m.sharedHeldLocked() {
		return
	}
	proc := m.proc
	m.idleInterval++
	interval := m.idleInterval
	m.idleTimer = m.clock.AfterFunc(m.cfg.IdleTimeout, func() { m.idleStop(proc, interval) }, "browser", "idle")
}

// idleStop stops the shared browser proc when it still runs and nothing holds
// it. The sessions of the profiles keep their own browsers.
func (m *Manager) idleStop(proc *browserProcess, interval uint64) {
	m.mu.Lock()
	if m.proc != proc || m.idleTimer == nil || m.idleInterval != interval || m.sharedHeldLocked() || m.shutdown {
		m.mu.Unlock()
		return
	}
	stopping := m.beginSharedStopLocked(proc)
	sessions := m.sharedSessionsLocked()
	m.loops.Add(1)
	m.mu.Unlock()
	defer m.loops.Done()
	slog.Info("browser: stopping the idle browser", "idle_timeout", m.cfg.IdleTimeout)
	m.stopSharedProcess(stopping, sessions, "", func() { proc.stop(closeGrace) })
}

func (m *Manager) beginSharedStopLocked(proc *browserProcess) *sharedStop {
	m.proc = nil
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	stopping := &sharedStop{proc: proc, done: make(chan struct{})}
	m.stopping = stopping
	return stopping
}

// stopSharedProcess retires the old session generations before stopping the
// browser. Publish their state only after the process reservation is free.
func (m *Manager) stopSharedProcess(stopping *sharedStop, sessions []*Session, message string, stop func()) {
	type suspension struct {
		session *Session
		release func()
	}
	var suspensions []suspension
	for _, s := range sessions {
		if release := s.detachForSuspension(stopping.proc, message); release != nil {
			suspensions = append(suspensions, suspension{session: s, release: release})
		}
	}
	stop()
	<-stopping.proc.exited
	for _, pending := range suspensions {
		pending.release()
	}
	m.mu.Lock()
	m.stopping = nil
	close(stopping.done)
	m.mu.Unlock()
	for _, pending := range suspensions {
		pending.session.changed()
	}
}

func (m *Manager) sessionsLocked() []*Session {
	out := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

// sharedSessionsLocked are the sessions that the shared browser runs: every
// session without a profile.
func (m *Manager) sharedSessionsLocked() []*Session {
	out := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if s.key.Profile == "" {
			out = append(out, s)
		}
	}
	return out
}

// process returns the running browser, and starts one when none runs. The
// start runs on the manager's own context; a caller waits for it up to its
// own deadline, and then gets an UnavailableError that gives the download's
// progress, while the start goes on.
func (m *Manager) process(ctx context.Context) (*browserProcess, error) {
	for {
		m.mu.Lock()
		if m.shutdown {
			m.mu.Unlock()
			return nil, ErrShutdown
		}
		if m.proc != nil {
			p := m.proc
			m.mu.Unlock()
			return p, nil
		}
		if stopping := m.stopping; stopping != nil {
			m.mu.Unlock()
			select {
			case <-stopping.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-m.ctx.Done():
				return nil, ErrShutdown
			}
		}
		flight := m.start
		if flight == nil {
			flight = &startFlight{done: make(chan struct{})}
			m.start = flight
			m.loops.Go(func() { m.runStart(flight) })
		}
		m.mu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return nil, flight.err
			}
			// Recheck the process. It can end or begin stopping before
			// the waiter runs.
		case <-ctx.Done():
			if percent := m.progress.Load(); percent > 0 && percent < 100 {
				return nil, &UnavailableError{Reason: fmt.Sprintf("the browser is downloading (%d%%); try again in a moment", percent)}
			}
			return nil, &UnavailableError{Reason: "the browser is starting; try again in a moment"}
		}
	}
}

// runStart starts the browser for flight and publishes the result.
func (m *Manager) runStart(flight *startFlight) {
	proc, err := m.startProcess()
	var targetEvents *cdpconn.EventStream
	if err == nil {
		targetEvents, err = discoverTargets(m.ctx, proc)
	}
	if err != nil && proc != nil {
		proc.kill()
		<-proc.exited
		proc = nil
	}
	m.mu.Lock()
	if m.start == flight {
		m.start = nil
	}
	if m.shutdown {
		m.mu.Unlock()
		if proc != nil {
			proc.kill()
			<-proc.exited
		}
		flight.err = ErrShutdown
		close(flight.done)
		return
	}
	if err == nil {
		m.proc = proc
		m.loops.Go(func() { m.watchProcess(proc) })
		m.loops.Go(func() { m.routeTargetEvents(proc, targetEvents, m.sessionOfContext) })
		m.armIdleLocked()
	}
	m.mu.Unlock()
	flight.err = err
	close(flight.done)
}

func (m *Manager) startProcess() (*browserProcess, error) {
	select {
	case <-m.sweepDone:
	case <-m.ctx.Done():
		return nil, ErrShutdown
	}
	if m.startFn != nil {
		return m.startFn(m.ctx)
	}
	exe, err := m.executable(m.ctx)
	if err != nil {
		return nil, err
	}
	return m.window.start(func(windowed bool, ozonePlatform string) (*browserProcess, error) {
		return startBrowser(m.ctx, processConfig{
			exe:           exe,
			dataDir:       m.cfg.Locate.DataDir,
			noSandbox:     m.cfg.NoSandbox,
			clock:         m.clock,
			windowed:      windowed,
			ozonePlatform: ozonePlatform,
		})
	})
}

// executable shares one lookup on the manager's context and lets each
// caller stop waiting on its own context. A failed lookup can run again.
func (m *Manager) executable(ctx context.Context) (Executable, error) {
	m.mu.Lock()
	if m.exe != nil {
		exe := *m.exe
		m.mu.Unlock()
		return exe, nil
	}
	m.mu.Unlock()
	lookup := m.locate.DoChan("locate", func() (any, error) {
		m.mu.Lock()
		if m.exe != nil {
			exe := *m.exe
			m.mu.Unlock()
			return exe, nil
		}
		m.mu.Unlock()
		cfg := m.cfg.Locate
		cfg.OnProgress = func(percent int32) {
			m.progress.Store(percent)
			if m.cfg.Locate.OnProgress != nil {
				m.cfg.Locate.OnProgress(percent)
			}
		}
		exe, err := Locate(m.ctx, cfg)
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		m.exe = &exe
		m.mu.Unlock()
		return exe, nil
	})
	select {
	case result := <-lookup:
		if result.Err != nil {
			return Executable{}, result.Err
		}
		return result.Val.(Executable), nil
	case <-ctx.Done():
		return Executable{}, context.Cause(ctx)
	case <-m.ctx.Done():
		return Executable{}, ErrShutdown
	}
}

// watchProcess handles a shared browser whose CDP connection ended without a
// stop: a crash, or the Go side failing the connection. It terminates the
// process tree, suspends every session that it ran, and removes the run
// directory. It restarts nothing; the next use starts the browser again, so a
// crashing browser does not loop.
func (m *Manager) watchProcess(proc *browserProcess) {
	select {
	case <-m.ctx.Done():
		return
	case <-proc.conn.Done():
	}
	m.mu.Lock()
	if m.proc != proc {
		m.mu.Unlock()
		return
	}
	stopping := m.beginSharedStopLocked(proc)
	sessions := m.sharedSessionsLocked()
	m.mu.Unlock()
	m.stopSharedProcess(stopping, sessions, "The browser stopped unexpectedly. The next use starts it again.", func() {
		proc.kill()
		<-proc.exited
		slog.Warn("browser: the browser ended unexpectedly", "error", proc.conn.Err(), "exit", proc.exitErr)
	})
}

// discoverTargets subscribes before enabling discovery. A browser can only
// serve sessions after Chromium confirms that it reports target changes.
func discoverTargets(ctx context.Context, proc *browserProcess) (*cdpconn.EventStream, error) {
	events := proc.conn.Subscribe("")
	ctx, cancel := context.WithTimeout(ctx, defaultStartTimeout)
	defer cancel()
	if err := proc.conn.Call(ctx, "", target.CommandSetDiscoverTargets, &target.SetDiscoverTargetsParams{Discover: true}, nil); err != nil {
		events.Close()
		return nil, fmt.Errorf("start browser target discovery: %w", err)
	}
	return events, nil
}

// routeTargetEvents hands target and download events to the session of the
// target's browser context. It preserves the browser's event order.
func (m *Manager) routeTargetEvents(proc *browserProcess, events *cdpconn.EventStream, sessionOf func(cdp.BrowserContextID) *Session) {
	defer events.Close()
	for m.ctx.Err() == nil {
		event, ok := events.Next(m.ctx)
		if !ok {
			return
		}
		switch event.Method {
		case "Target.targetCreated":
			var ev target.EventTargetCreated
			if cdpconn.DecodeEvent(event, &ev) == nil && ev.TargetInfo != nil {
				if s := sessionOf(ev.TargetInfo.BrowserContextID); s != nil {
					s.onTargetCreated(proc, ev.TargetInfo)
				}
			}
		case "Target.targetInfoChanged":
			var ev target.EventTargetInfoChanged
			if cdpconn.DecodeEvent(event, &ev) == nil && ev.TargetInfo != nil {
				if s := sessionOf(ev.TargetInfo.BrowserContextID); s != nil {
					s.onTargetInfoChanged(proc, ev.TargetInfo)
				} else if ev.TargetInfo.Type == "page" {
					// The first page can report metadata before its session
					// publishes the browser context.
					for _, s := range m.allSessions() {
						s.onTargetInfoChanged(proc, ev.TargetInfo)
					}
				}
			}
		case "Target.targetDestroyed":
			var ev target.EventTargetDestroyed
			if cdpconn.DecodeEvent(event, &ev) == nil {
				for _, s := range m.allSessions() {
					s.onTargetDestroyed(proc, ev.TargetID, pageClosed)
				}
			}
		case "Target.targetCrashed":
			var ev target.EventTargetCrashed
			if cdpconn.DecodeEvent(event, &ev) == nil {
				for _, s := range m.allSessions() {
					s.onTargetDestroyed(proc, ev.TargetID, pageCrashed)
				}
			}
		case "Browser.downloadWillBegin":
			var ev cdpbrowser.EventDownloadWillBegin
			if cdpconn.DecodeEvent(event, &ev) == nil {
				m.downloadWillBegin(proc, ev, sessionOf)
			}
		case "Browser.downloadProgress":
			var ev cdpbrowser.EventDownloadProgress
			if cdpconn.DecodeEvent(event, &ev) == nil {
				m.downloadProgress(ev)
			}
		}
	}
}

// connEnded reports whether the CDP connection of a browser process ended.
func connEnded(proc *browserProcess) bool {
	select {
	case <-proc.conn.Done():
		return true
	default:
		return false
	}
}

func (m *Manager) allSessions() []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionsLocked()
}

// sessionOfContext is the session of the shared browser whose browser context
// is contextID, or nil.
func (m *Manager) sessionOfContext(contextID cdp.BrowserContextID) *Session {
	for _, s := range m.allSessions() {
		if s.ownsContext(contextID) {
			return s
		}
	}
	return nil
}

// Shutdown closes every session and stops the browsers within budget, then
// waits for the browsers' event loops for what remains of it. After it
// begins, Session and every start of a browser fail with ErrShutdown.
//
// The sessions close in parallel: closing a profile's session stops the
// profile's browser with Browser.close, which waits up to closeGrace for the
// browser to commit its cookies and exit.
func (m *Manager) Shutdown(budget time.Duration) {
	deadline := m.clock.Now().Add(budget)
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return
	}
	m.shutdown = true
	proc := m.proc
	stopping := m.stopping
	var owned []*browserProcess
	if proc != nil {
		owned = append(owned, proc)
	}
	if stopping != nil {
		owned = append(owned, stopping.proc)
	}
	for _, profile := range m.profiles {
		if profile.proc != nil {
			owned = append(owned, profile.proc)
		}
	}
	m.proc = nil
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	sessions := m.sessionsLocked()
	m.sessions = map[string]*Session{}
	m.mu.Unlock()
	m.cancel()
	// Terminate browser processes independently of session callbacks. All
	// joins share the same deadline, including an in-progress start or stop.
	var closing sync.WaitGroup
	if proc != nil {
		closing.Go(func() {
			proc.stopAt(deadline)
			<-proc.exited
		})
	}
	if stopping != nil {
		closing.Go(func() {
			stopping.proc.stopAt(deadline)
			<-stopping.done
		})
	}
	closing.Go(func() { m.stopAllProfiles(deadline) })
	closing.Go(func() {
		m.recorder.stopAll()
		var sessionsClosing sync.WaitGroup
		for _, s := range sessions {
			sessionsClosing.Go(func() { s.closeAt(deadline) })
		}
		sessionsClosing.Wait()
	})
	finished := make(chan struct{})
	go func() {
		closing.Wait()
		m.loops.Wait()
		close(finished)
	}()
	if !m.waitForShutdown(deadline, finished) {
		// Stop every published process before returning. A timer for the
		// same deadline may have made its own stop runnable but not run it yet.
		for _, browser := range owned {
			browser.kill()
		}
		slog.Warn("browser: cleanup still runs after the shutdown deadline")
	}
}

func (m *Manager) waitForShutdown(deadline time.Time, finished <-chan struct{}) bool {
	if ended(finished) {
		return true
	}
	timer := m.clock.NewTimer(max(0, deadline.Sub(m.clock.Now())), "browser", "shutdown-loops")
	defer timer.Stop()
	select {
	case <-finished:
		return true
	case <-timer.C:
		return ended(finished)
	}
}

// sessionStatusOf maps an error of opening a session to the status that the
// session reports. A route that did not open is SUSPENDED, not UNAVAILABLE:
// this Worker can run the browser, and the next use opens the route again.
func sessionStatusOf(err error) leapmuxv1.BrowserSessionStatus {
	var route *RouteError
	if errors.As(err, &route) {
		return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	}
	var unavailable *UnavailableError
	if errors.As(err, &unavailable) {
		return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE
	}
	return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
}
