// Package browser runs the Chromium behind a Worker's BROWSER tabs: it
// provisions one shared browser process per Worker and drives it over the
// Chrome DevTools Protocol. A BROWSER tab is a Session: one browser context with its pages,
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
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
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
	// IdleTimeout stops the browser when no session is held for this long.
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
	// Transcoder optionally encodes live screencast frames and separate
	// recording streams to H.264/HEVC/AV1. `leapmux-computer-use` supplies it.
	// Nil defaults to direct MEDIA_CODEC_JPEG live streaming and MJPEG recording.
	Transcoder FrameTranscoder
	// Recorder stores the recordings of every tab of the Worker. It is required,
	// because Browser and Computer tabs share one recorder, and so one quota. Its
	// owner loads the recordings on disk before it builds a manager.
	Recorder *mediarecord.Recorder
}

// SessionKey identifies a session and carries what the caller read from the
// tab's payload row.
type SessionKey struct {
	UserID       userid.UserID
	TabID        string
	URL          string
	OwnerTabID   string
	ProfileID    string
	BoundAgentID string
	// NetworkWorkerID is the Worker whose network carries the session's
	// traffic, through a Route; empty dials from this Worker.
	NetworkWorkerID string
	// WorkingDir is the tab's working directory, where a pick's source file
	// must lie; empty reads no source.
	WorkingDir string
	// Restored is true for a tab whose payload row existed before this Worker
	// started: the session then reports SUSPENDED before it opens, so the pane
	// tells the user once that the page was reloaded.
	Restored bool
	// Offline puts the session's EgressProxy into hermetic offline mode,
	// serving only Documents and refusing every network connection.
	Offline bool
	// Documents serves staged HTML/SVG artifacts for an offline browser tab.
	Documents *DocumentStore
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
	// creating holds in-flight Session registrations running restoreDownloads
	// outside mu so concurrent callers for the same tab coalesce and MaxSessions
	// accounts for them.
	creating     map[string]*pendingSession
	profileProcs map[string]*profileProcessSlot
	// proc is the shared browser. start tracks a launch and idleTimer the idle stop.
	proc         *browserProcess
	start        *startFlight
	stopping     *sharedStop
	idleTimer    *quartz.Timer
	idleInterval uint64
	// holds counts the holds of each tab (Hold). The idle stop waits for all holds.
	holds    map[string]int
	shutdown bool
	exe      *Executable

	// loops tracks browser launches, event routers, watchers and idle stops.
	// They join under mu before shutdown starts. Shutdown waits for these
	// goroutines within its budget.
	loops sync.WaitGroup

	locate   singleflight.Group
	progress atomic.Int32
	// sweepDone closes once leftover run, staging, and dead per-tab directories
	// have been removed.
	sweepDone chan struct{}
	// recorder owns the recordings of every session and their quota.
	recorder *recorder
	// dlReads tracks active ReadDownload/ReadDownloadAll file readers per tab so
	// CloseSession waits for open file handles before the caller removes tab dirs.
	dlReads downloadReadTracker
	// window decides whether a browser starts with windows (window.go).
	window *windowMode

	// startFn starts a browser process; a test replaces it with an
	// in-process fake.
	startFn func(ctx context.Context) (*browserProcess, error)
	// profileStartFn starts a dedicated profile browser process; a test
	// replaces it with an in-process fake.
	profileStartFn func(ctx context.Context, dir, proxyURL string) (*browserProcess, error)
	// Test seams for download reader and rename concurrency tests.
	onBeforeDownloadRename func()
	onDownloadRead         func()
}

// SetTranscoder installs or replaces the optional live/recording frame transcoder.
func (m *Manager) SetTranscoder(t FrameTranscoder) {
	m.mu.Lock()
	m.cfg.Transcoder = t
	m.mu.Unlock()
}

func (m *Manager) transcoder() FrameTranscoder {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Transcoder
}

// MediaRecorder returns the underlying mediarecord.Recorder backing Browser recordings.
func (m *Manager) MediaRecorder() *mediarecord.Recorder { return m.cfg.Recorder }

type downloadReadTracker struct {
	mu     sync.Mutex
	active map[string]int
	cond   *sync.Cond
}

func (t *downloadReadTracker) begin(tabID string) {
	t.mu.Lock()
	if t.active == nil {
		t.active = map[string]int{}
	}
	t.active[tabID]++
	t.mu.Unlock()
}

func (t *downloadReadTracker) end(tabID string) {
	t.mu.Lock()
	t.active[tabID]--
	if t.active[tabID] <= 0 {
		delete(t.active, tabID)
		if t.cond != nil {
			t.cond.Broadcast()
		}
	}
	t.mu.Unlock()
}

func (t *downloadReadTracker) wait(tabID string) {
	t.mu.Lock()
	if t.cond == nil {
		t.cond = sync.NewCond(&t.mu)
	}
	for t.active[tabID] > 0 {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

// WaitReady waits until the manager's startup directory sweep finishes so
// newly created tab directories cannot race with removeDeadTabDirs.
func (m *Manager) WaitReady(ctx context.Context) error {
	select {
	case <-m.sweepDone:
		return nil
	case <-m.ctx.Done():
		return ErrShutdown
	case <-ctx.Done():
		return ctx.Err()
	}
}

type pendingSession struct {
	done    chan struct{}
	session *Session
	err     error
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
// All of this runs in the background, and the first start waits for it.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Recorder == nil {
		return nil, errors.New("browser: the configuration has no recorder")
	}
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
		cfg:          cfg,
		clock:        cfg.Clock,
		ctx:          ctx,
		cancel:       cancel,
		sessions:     map[string]*Session{},
		creating:     map[string]*pendingSession{},
		profileProcs: map[string]*profileProcessSlot{},
		holds:        map[string]int{},

		sweepDone: make(chan struct{}),
		window:    newWindowMode(cfg.Window, platform),
	}
	m.recorder = newRecorder(m)
	m.loops.Go(func() {
		defer close(m.sweepDone)
		if m.ctx.Err() != nil {
			return
		}
		m.sweep()
		if m.ctx.Err() != nil {
			return
		}
		m.sweepTabDirs()
	})
	return m, nil
}

// sweepTabDirs removes the per-tab directories of every tab that has no
// payload row, such as a tab that
// closed while the Worker was down. A failure to list the live tabs skips it.
func (m *Manager) sweepTabDirs() {
	if m.cfg.Locate.DataDir == "" || m.cfg.LiveTabIDs == nil {
		return
	}
	live, err := m.cfg.LiveTabIDs(m.ctx)
	if err != nil {
		slog.Warn("browser: list the live browser tabs; keep every tab's directories", "error", err)
		return
	}
	if m.ctx.Err() != nil {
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
			if m.ctx.Err() != nil {
				return
			}
			if err := os.RemoveAll(filepath.Join(runDir, entry.Name())); err != nil {
				slog.Warn("browser: remove a leftover run directory", "dir", entry.Name(), "error", err)
			}
		}
	}
	if m.ctx.Err() != nil {
		return
	}
	chromeDir := ChromeDir(m.cfg.Locate.CacheDir)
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
func (m *Manager) Availability(ctx context.Context) Availability {
	return Probe(ctx, m.cfg.Locate)
}

// BrowserPIDs returns the PID of each running browser process, the root of its
// process tree for the running and stopping browser.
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
	for _, slot := range m.profileProcs {
		add(slot.proc)
	}
	return pids
}

// Session returns the session of a tab, and registers it on first use. It
// starts nothing. The session opens on its first use that needs a page.
func (m *Manager) Session(_ context.Context, key SessionKey) (*Session, error) {
	if key.ProfileID != "" {
		if key.Offline {
			return nil, &RefusedError{Message: "offline browser tabs cannot use a persistent profile"}
		}
		if _, err := ProfileDir(m.cfg.Locate.DataDir, key.ProfileID); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return nil, ErrShutdown
	}
	if s, ok := m.sessions[key.TabID]; ok {
		m.mu.Unlock()
		return s, nil
	}
	if pending, ok := m.creating[key.TabID]; ok {
		m.mu.Unlock()
		<-pending.done
		return pending.session, pending.err
	}
	if len(m.sessions)+len(m.creating) >= m.cfg.MaxSessions {
		m.mu.Unlock()
		return nil, &LimitError{Message: fmt.Sprintf("at most %d browser tabs run at once on this Worker; close one first", m.cfg.MaxSessions)}
	}
	pending := &pendingSession{done: make(chan struct{})}
	m.creating[key.TabID] = pending
	s := newSession(m, key)
	m.mu.Unlock()

	// Run disk I/O outside m.mu; m.creating reserves the tab slot so nothing
	// can open the session or start a download before restoreDownloads finishes.
	s.restoreDownloads()

	m.mu.Lock()
	delete(m.creating, key.TabID)
	if m.shutdown {
		pending.err = ErrShutdown
		close(pending.done)
		m.mu.Unlock()
		return nil, ErrShutdown
	}
	m.sessions[key.TabID] = s
	pending.session = s
	close(pending.done)
	m.mu.Unlock()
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

// CloseSession stops capture and closes the browser context. It also
// deletes the tab’s recordings, including when its session is already gone.
func (m *Manager) CloseSession(_ userid.UserID, tabID string) {
	m.mu.Lock()
	for pending := m.creating[tabID]; pending != nil; pending = m.creating[tabID] {
		m.mu.Unlock()
		<-pending.done
		m.mu.Lock()
	}
	s := m.sessions[tabID]
	delete(m.sessions, tabID)
	m.mu.Unlock()
	if s != nil {
		s.close()
	}
	m.dlReads.wait(tabID)
	m.recorder.forgetTab(tabID)
}

// SuspendSession closes a tab's browser context and keeps the session, which
// reopens at its stored URL on its next use. It also closes the tab's raw CDP
// endpoint: a raw client reaches the session without the service's checks,
// so one that connected again would reopen the session at once, even in an
// archived workspace. A new endpoint opens only through the service.
func (m *Manager) SuspendSession(tabID string) {
	if s := m.lookup(tabID); s != nil {
		s.closeCDPEndpoint(cdpReasonSuspended)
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
	if session := m.sessions[tabID]; session != nil && session.key.ProfileID != "" {
		if slot := m.profileProcs[session.key.ProfileID]; slot != nil {
			slot.cancelIdle()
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
			if session := m.sessions[tabID]; session != nil {
				if slot := m.profileProcs[session.key.ProfileID]; slot != nil {
					m.scheduleProfileIdleLocked(slot)
				}
			}
		})
	}
}

// armIdleLocked starts the shared browser's idle timer when nothing holds it
// and it runs.
func (m *Manager) armIdleLocked() {
	if m.proc == nil || m.shutdown || m.idleTimer != nil || m.sharedBrowserHeldLocked() {
		return
	}
	proc := m.proc
	m.idleInterval++
	interval := m.idleInterval
	m.idleTimer = m.clock.AfterFunc(m.cfg.IdleTimeout, func() { m.idleStop(proc, interval) }, "browser", "idle")
}

// idleStop stops the shared browser proc when it still runs and nothing holds
// it.
func (m *Manager) idleStop(proc *browserProcess, interval uint64) {
	m.mu.Lock()
	if m.proc != proc || m.idleTimer == nil || m.idleInterval != interval || m.sharedBrowserHeldLocked() || m.shutdown {
		m.mu.Unlock()
		return
	}
	stopping := m.beginSharedStopLocked(proc)
	sessions := m.sessionsLocked()
	m.loops.Add(1)
	m.mu.Unlock()
	defer m.loops.Done()
	slog.Info("browser: stopping the idle browser", "idle_timeout", m.cfg.IdleTimeout)
	m.stopSharedProcess(stopping, sessions, "", func() { proc.stop(closeGrace) })
}

func (m *Manager) sharedBrowserHeldLocked() bool {
	for tabID := range m.holds {
		if session := m.sessions[tabID]; session == nil || session.key.ProfileID == "" {
			return true
		}
	}
	return false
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
		m.progress.Store(0)
		cfg.OnProgress = func(percent int32) {
			m.progress.Store(percent)
			if m.cfg.Locate.OnProgress != nil {
				m.cfg.Locate.OnProgress(percent)
			}
		}
		exe, err := Locate(m.ctx, cfg)
		if err != nil {
			m.progress.Store(0)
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
	sessions := m.sessionsLocked()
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
// target's browser context. Target events stay non-blocking while download
// events (which may run CDP lookups and disk I/O) run in arrival order on a
// dedicated worker goroutine.
func (m *Manager) routeTargetEvents(proc *browserProcess, events *cdpconn.EventStream, sessionOf func(cdp.BrowserContextID) *Session) {
	defer events.Close()
	downloads := newDownloadEventQueue()
	m.loops.Go(func() {
		for {
			fn, ok := downloads.pop()
			if !ok {
				return
			}
			if m.ctx.Err() != nil {
				return
			}
			fn()
		}
	})
	defer downloads.close()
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
				downloads.push(func() { m.downloadWillBegin(proc, ev, sessionOf) })
			}
		case "Browser.downloadProgress":
			var ev cdpbrowser.EventDownloadProgress
			if cdpconn.DecodeEvent(event, &ev) == nil {
				downloads.push(func() { m.downloadProgress(ev) })
			}
		}
	}
}

type downloadEventQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []func()
	closed bool
}

func newDownloadEventQueue() *downloadEventQueue {
	q := &downloadEventQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *downloadEventQueue) push(fn func()) {
	q.mu.Lock()
	if !q.closed {
		q.items = append(q.items, fn)
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *downloadEventQueue) pop() (func(), bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if len(q.items) == 0 {
		return nil, false
	}
	fn := q.items[0]
	q.items[0] = nil
	q.items = q.items[1:]
	if len(q.items) == 0 {
		q.items = nil
	}
	return fn, true
}

func (q *downloadEventQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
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
	var profiles []*profileProcessSlot
	for _, slot := range m.profileProcs {
		slot.cancelIdle()
		if slot.proc != nil {
			owned = append(owned, slot.proc)
			profiles = append(profiles, slot)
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
	for _, slot := range profiles {
		closing.Go(func() { m.releaseProfileProcess(slot, deadline) })
	}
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
	if _, ok := errors.AsType[*RouteError](err); ok {
		return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	}
	if _, ok := errors.AsType[*UnavailableError](err); ok {
		return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE
	}
	return leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
}

// LifecycleSessions refuses a partial snapshot while registration is in flight.
func (m *Manager) LifecycleSessions() ([]*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.creating) != 0 || m.shutdown {
		return nil, errors.New("the browser session list is changing")
	}
	return m.sessionsLocked(), nil
}
