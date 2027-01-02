package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/procutil"
)

// testBinary is this test binary, which TestMain turns into a fake browser
// when the manager starts it with Chromium's arguments.
func testBinary(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	require.NoError(t, err)
	return path
}

type managerFixture struct {
	t       *testing.T
	m       *Manager
	dataDir string
	record  string
	clock   quartz.Clock
}

func newManagerFixture(t *testing.T, behavior fakeBehavior, clock quartz.Clock, mutate func(*ManagerConfig)) *managerFixture {
	t.Helper()
	dataDir := t.TempDir()
	record := filepath.Join(dataDir, "runs.jsonl")
	behavior.Record = record
	writeFakeBehavior(t, dataDir, behavior)
	cfg := ManagerConfig{
		Locate:      LocateConfig{ExplicitPath: testBinary(t), DataDir: dataDir},
		IdleTimeout: time.Minute,
		Clock:       clock,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	m := startManager(t, cfg)
	t.Cleanup(func() { m.Shutdown(5 * time.Second) })
	return &managerFixture{t: t, m: m, dataDir: dataDir, record: record, clock: clock}
}

func (f *managerFixture) session(tabID string) *Session {
	f.t.Helper()
	s, err := f.m.Session(f.t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: tabID, URL: AboutBlank, OwnerTabID: "agent-tab"})
	require.NoError(f.t, err)
	return s
}

func (f *managerFixture) open(s *Session) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 60*time.Second)
	defer cancel()
	require.NoError(f.t, s.EnsureOpen(ctx))
}

func (f *managerFixture) runs() []fakeRun { return readFakeRuns(f.t, f.record) }

func (f *managerFixture) process() *browserProcess {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	return f.m.proc
}

// eventually waits for cond, polling, within a generous deadline.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond) // Polls a state that a real process changes
	}
}

func TestManagerStartsOneProcessForConcurrentFirstUses(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	a, b := f.session("tab-a"), f.session("tab-b")
	var wg sync.WaitGroup
	for _, s := range []*Session{a, b} {
		wg.Go(func() {
			f.open(s)
		})
	}
	wg.Wait()
	assert.Len(t, f.runs(), 1, "two first uses share one start")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, a.State().GetStatus())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, b.State().GetStatus())
}

func TestManagerBrowserPIDs(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	assert.Empty(t, f.m.BrowserPIDs(), "no browser runs before the first use")

	f.open(f.session("tab-pid"))
	runs := f.runs()
	require.Len(t, runs, 1)
	assert.Equal(t, []int{runs[0].PID}, f.m.BrowserPIDs(), "the PID of the process that the manager started")

	f.m.Shutdown(5 * time.Second)
	assert.Empty(t, f.m.BrowserPIDs(), "no browser runs after the shutdown")
}

func TestManagerIdleStopAndHold(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newManagerFixture(t, fakeBehavior{}, clock, nil)
	s := f.session("tab-idle")

	release := f.m.Hold("tab-idle")
	f.open(s)
	clock.Advance(time.Minute).MustWait(ctx)
	assert.NotNil(t, f.process(), "a held session keeps the browser running")

	release()
	clock.Advance(59 * time.Second).MustWait(ctx)
	assert.NotNil(t, f.process(), "the idle stop waits the whole timeout")
	clock.Advance(time.Second).MustWait(ctx)
	eventually(t, "the idle stop", func() bool { return f.process() == nil })
	eventually(t, "the session to suspend", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.Empty(t, s.State().GetPages())

	f.open(s)
	assert.Len(t, f.runs(), 2, "the next use starts the browser again")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
}

func TestManagerCrashSuspendsAndDoesNotRestart(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	s := f.session("tab-crash")
	f.open(s)
	proc := f.process()
	runDir := proc.runDir

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_ = proc.conn.Call(ctx, "", "Fake.crash", nil, nil)
	eventually(t, "the crash to suspend the session", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.Contains(t, s.State().GetStatusMessage(), "stopped unexpectedly")
	assert.Nil(t, f.process())
	eventually(t, "the run directory to go", func() bool {
		_, err := os.Stat(runDir)
		return os.IsNotExist(err)
	})
	// The crash's handling ends with the crashed browser's event loops; a
	// restart would have begun by then.
	loopsEnded := make(chan struct{})
	go func() {
		f.m.loops.Wait()
		close(loopsEnded)
	}()
	testutil.Receive(t, loopsEnded, "the event loops of the crashed browser to end")
	f.m.mu.Lock()
	restarting := f.m.start != nil || f.m.proc != nil
	f.m.mu.Unlock()
	assert.False(t, restarting, "a crashed browser does not restart by itself")
	assert.Len(t, f.runs(), 1)

	f.open(s)
	assert.Len(t, f.runs(), 2, "the next use starts it again")
}

func TestManagerTerminatesABrowserWhosePipeTheWorkerFailed(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	s := f.session("tab-garbage")
	f.open(s)
	proc := f.process()
	pid := f.runs()[0].PID
	require.True(t, procutil.ProcessRuns(pid))

	// The fake answers, then writes a message that breaks the framing, and
	// keeps running: the Go side fails the connection.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_ = proc.conn.Call(ctx, "", "Fake.garbage", nil, nil)
	eventually(t, "the process to be terminated", func() bool { return !procutil.ProcessRuns(pid) })
	eventually(t, "the run directory to go", func() bool {
		_, err := os.Stat(proc.runDir)
		return os.IsNotExist(err)
	})
	// The Worker removes the run directory first, and suspends the sessions
	// of the process after it.
	eventually(t, "the session to be suspended", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
}

func TestManagerShutdownKillsABrowserThatIgnoresClose(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	trap := clock.Trap().NewTimer("browser", "close")
	defer trap.Close()
	f := newManagerFixture(t, fakeBehavior{Mode: "ignore-close"}, clock, nil)
	s := f.session("tab-stubborn")
	f.open(s)
	proc := f.process()
	pid := f.runs()[0].PID

	done := make(chan struct{})
	go func() {
		f.m.Shutdown(10 * time.Second)
		close(done)
	}()
	call := trap.MustWait(ctx)
	assert.Equal(t, closeGrace, call.Duration)
	call.MustRelease(ctx)
	assert.True(t, procutil.ProcessRuns(pid), "the browser ignored Browser.close")
	clock.Advance(closeGrace).MustWait(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Shutdown did not return after the grace")
	}
	eventually(t, "the tree to be killed", func() bool { return !procutil.ProcessRuns(pid) })
	_, err := os.Stat(proc.runDir)
	assert.True(t, os.IsNotExist(err), "the run directory is removed even when the stop timed out")
}

// processWaitObservation reports when a caller reaches process's wait.
type processWaitObservation struct {
	context.Context
	waiting func()
}

func (c processWaitObservation) Done() <-chan struct{} {
	c.waiting()
	return c.Context.Done()
}

func TestManagerWaitsForSharedReapBeforeStartingAnotherBrowser(t *testing.T) {
	t.Parallel()
	for _, ending := range []string{"idle", "crash"} {
		t.Run(ending, func(t *testing.T) {
			f := newSessionFixture(t, nil)
			ctx := testutil.DeadlineContext(t)
			reaped := make(chan struct{})
			release := sync.OnceFunc(func() { close(reaped) })
			defer release()
			old := inProcessBrowser(t, f.server, nil)
			old.exited = reaped
			f.m.startFn = func(context.Context) (*browserProcess, error) {
				return inProcessBrowser(t, newFakeCDPServer(), nil), nil
			}
			f.m.mu.Lock()
			f.m.proc = old
			f.m.armIdleLocked()
			interval := f.m.idleInterval
			f.m.loops.Go(func() { f.m.watchProcess(old) })
			f.m.mu.Unlock()
			switch ending {
			case "idle":
				go f.m.idleStop(old, interval)
			case "crash":
				require.NoError(t, old.conn.Close())
			}
			<-old.conn.Done()
			eventually(t, "the old process to leave service", func() bool {
				f.m.mu.Lock()
				defer f.m.mu.Unlock()
				return f.m.proc == nil
			})
			waiting := make(chan struct{})
			watch := processWaitObservation{Context: ctx, waiting: sync.OnceFunc(func() { close(waiting) })}
			newBrowser := make(chan *browserProcess, 1)
			go func() {
				proc, err := f.m.process(watch)
				assert.NoError(t, err)
				newBrowser <- proc
			}()
			<-waiting
			f.m.mu.Lock()
			assert.Nil(t, f.m.start, "the replacement must wait for the old process to be reaped")
			assert.Nil(t, f.m.proc)
			f.m.mu.Unlock()
			release()
			assert.NotSame(t, old, <-newBrowser)
		})
	}
}

func TestManagerShutdownUsesOneBudgetWhenTheBrowserDoesNotAnswerClose(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-unanswered-close", "")
	f.open(s)
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	proc.runDir = filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.MkdirAll(proc.runDir, 0o700))
	received, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("Browser.close", func(json.RawMessage) (any, error) {
		close(received)
		<-release
		return nil, nil
	})
	const budget = 20 * time.Millisecond
	grace := clock.Trap().NewTimer("browser", "close")
	defer grace.Close()
	done := make(chan struct{})
	go func() {
		f.m.Shutdown(budget)
		close(done)
	}()
	// The budget measures the entire exchange, including the missing reply.
	timer := grace.MustWait(ctx)
	assert.Equal(t, budget, timer.Duration)
	assert.Zero(t, f.server.called("Browser.close"), "the grace starts before sending the close")
	timer.MustRelease(ctx)
	<-received
	clock.Advance(budget).MustWait(ctx)
	<-done
	assert.True(t, ended(proc.conn.Done()))
	assert.NoDirExists(t, proc.runDir)
}

func TestManagerFiltersTheBrowserEnvironment(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_SOCK", "/tmp/control.sock")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	t.Setenv("LEAPMUX_DELEGATION_TOKEN", "secret-token")
	t.Setenv("LANG", "en_US.UTF-8")
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	f.open(f.session("tab-env"))
	runs := f.runs()
	require.Len(t, runs, 1)
	for _, entry := range runs[0].Env {
		name, _, _ := strings.Cut(entry, "=")
		assert.NotContains(t, []string{"LEAPMUX_CONTROL_SOCK", "HTTPS_PROXY", "LEAPMUX_DELEGATION_TOKEN"}, name)
		if runtime.GOOS != "windows" {
			assert.True(t, browserEnvNames[name] || strings.HasPrefix(name, "LC_") || strings.HasPrefix(name, "FONTCONFIG_"), "a variable outside the allowlist: %s", name)
		}
	}
	assert.Contains(t, runs[0].Env, "LANG=en_US.UTF-8")
}

func TestManagerLaunchFlags(t *testing.T) {
	t.Parallel()
	for _, noSandbox := range []bool{false, true} {
		f := newManagerFixture(t, fakeBehavior{}, nil, func(cfg *ManagerConfig) { cfg.NoSandbox = noSandbox })
		f.open(f.session("tab-flags"))
		args := f.runs()[0].Args
		assert.Equal(t, noSandbox, slices.Contains(args, "--no-sandbox"))
		assert.Contains(t, args, "--no-startup-window")
		assert.Contains(t, args, "--headless")
		assert.Contains(t, args, "--remote-debugging-pipe")
		assert.Contains(t, args, "--disable-features="+disabledFeatures)
		assert.Contains(t, args, "--proxy-bypass-list=<-loopback>")
		var proxy string
		for _, arg := range args {
			if v, ok := strings.CutPrefix(arg, "--proxy-server=socks5://"); ok {
				proxy = v
			}
		}
		require.NotEmpty(t, proxy, "the browser-wide proxy is the refusing listener")
		assert.Equal(t, f.process().refuse.Addr().String(), proxy)
		conn, err := net.DialTimeout("tcp", proxy, 5*time.Second)
		require.NoError(t, err)
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		_, err = conn.Read(make([]byte, 1))
		assert.ErrorIs(t, err, io.EOF, "the refusing listener closes every connection at once")
		_ = conn.Close()
		f.m.Shutdown(5 * time.Second)
		requirePortRefuses(t, "socks5://"+proxy)
	}
}

func TestManagerExplainsASandboxFailure(t *testing.T) {
	t.Parallel()
	for _, stderr := range []string{"[0101/000000.000:FATAL:zygote_host_impl_linux.cc(127)] Running as root without --no-sandbox is not supported.", "No usable sandbox! You are probably running in a container."} {
		f := newManagerFixture(t, fakeBehavior{Mode: "exit-at-start", Stderr: stderr}, nil, nil)
		s := f.session("tab-sandbox")
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		err := s.EnsureOpen(ctx)
		cancel()
		var unavailable *UnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Contains(t, unavailable.Reason, "--browser-no-sandbox")
		assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, s.State().GetStatus())
		assert.NotContains(t, s.State().GetStatusMessage(), "--browser-no-sandbox")
		assert.Contains(t, s.State().GetStatusMessage(), "https://leapmux.dev/docs/self-hosting/worker-browser/#other-ways-to-run-the-browser")
		assert.Contains(t, err.Error(), "`--browser-no-sandbox`")
	}
}

func TestManagerSharesOneDownloadAcrossCallers(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the downloaded fake browser is a shell script")
	}
	binary := testBinary(t)
	archive := buildArchive(t, []zipEntry{
		{name: "chrome-linux64/chrome", body: "#!/bin/sh\nexec '" + binary + "' \"$@\"\n", mode: 0o755},
	})
	server := newArchiveServer(t, archive)
	server.gate = make(chan struct{})
	// Registered after the server's Close, so it runs first: a failed
	// assertion must not leave the handler blocked on the gate.
	openGate := sync.OnceFunc(func() { close(server.gate) })
	t.Cleanup(openGate)
	dataDir := t.TempDir()
	writeFakeBehavior(t, dataDir, fakeBehavior{})
	var progressMu sync.Mutex
	var progress []int32
	m := startManager(t, ManagerConfig{Locate: LocateConfig{
		DataDir: dataDir, CacheDir: dataDir, AllowDownload: true, HTTPClient: server.Client(), pin: pinFor(server, archive, "158.0.8127.107"),
		OnProgress: func(percent int32) {
			progressMu.Lock()
			progress = append(progress, percent)
			progressMu.Unlock()
		},
	}})
	t.Cleanup(func() { m.Shutdown(5 * time.Second) })
	s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-dl", URL: AboutBlank})
	require.NoError(t, err)

	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	err = s.EnsureOpen(short)
	cancel()
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable, "a caller that leaves gets Unavailable")
	assert.Contains(t, unavailable.Reason, "try again")

	joined := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		joined <- s.EnsureOpen(ctx)
	}()
	openGate()
	require.NoError(t, <-joined)
	assert.Equal(t, int32(1), server.requests.Load(), "the second call joined the first download")
	assert.DirExists(t, filepath.Join(ChromeDir(dataDir), "158.0.8127.107-linux64"))
	progressMu.Lock()
	defer progressMu.Unlock()
	require.NotEmpty(t, progress, "the configured OnProgress hears the download")
	assert.Equal(t, int32(100), progress[len(progress)-1])
	assert.Equal(t, int32(100), m.progress.Load(), "the manager keeps the last percentage for a caller that leaves")
}

func TestManagerStartSweepsLeftovers(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	leftoverRun := filepath.Join(RunDir(dataDir), "abc123")
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Join(leftoverRun, "Default")))
	staging := filepath.Join(ChromeDir(dataDir), "leapmux-chrome-staging-abcdefghij012345")
	require.NoError(t, os.MkdirAll(staging, 0o755))
	keep := []string{
		filepath.Join(ChromeDir(dataDir), "158.0.8127.107-linux64"),
		filepath.Join(dataDir, "browser", "profiles", "work"),
		filepath.Join(dataDir, "browser", "other"),
	}
	for _, dir := range keep {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: dataDir, CacheDir: dataDir}})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	<-m.sweepDone
	assert.NoDirExists(t, leftoverRun)
	assert.NoDirExists(t, staging)
	for _, dir := range keep {
		assert.DirExists(t, dir)
	}
}

func TestManagerStartSkipsTheStagingSweepWhileAnInstallRuns(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	staging := filepath.Join(ChromeDir(dataDir), "leapmux-chrome-staging-abcdefghij012345")
	require.NoError(t, os.MkdirAll(staging, 0o755))
	lock, err := filelock.Open(filepath.Join(ChromeDir(dataDir), installLockName), false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	locked, err := filelock.TryLock(lock)
	require.NoError(t, err)
	require.True(t, locked)
	t.Cleanup(func() { _ = filelock.Unlock(lock) })

	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: dataDir, CacheDir: dataDir}})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	testutil.Receive(t, m.sweepDone, "the start not to wait for the install's lock")
	assert.DirExists(t, staging, "an install in progress keeps its staging directory")
}

func TestManagerAfterShutdownRefusesEverything(t *testing.T) {
	t.Parallel()
	var starts atomic.Int32
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
	m.startFn = func(context.Context) (*browserProcess, error) {
		starts.Add(1)
		return nil, &UnavailableError{Reason: "no start expected"}
	}
	m.Shutdown(time.Second)
	m.Shutdown(time.Second)
	_, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "late"})
	require.ErrorIs(t, err, ErrShutdown)
	_, err = m.process(t.Context())
	require.ErrorIs(t, err, ErrShutdown)
	assert.Zero(t, starts.Load(), "nothing starts the browser after the shutdown began")
}

func TestManagerRefusesASessionPastTheLimit(t *testing.T) {
	t.Parallel()
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}, MaxSessions: 2})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	for _, id := range []string{"a", "b"} {
		_, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: id})
		require.NoError(t, err)
	}
	_, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "c"})
	var limit *LimitError
	require.ErrorAs(t, err, &limit)
	assert.Equal(t, "at most 2 browser tabs run at once on this Worker; close one first", limit.Message)
	_, registered := m.Registered("c")
	assert.False(t, registered, "a refused tab is not registered")
	same, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "a"})
	require.NoError(t, err, "a registered tab still resolves at the limit")
	assert.Equal(t, "a", same.TabID())

	m.CloseSession(userid.MustNew("user-1"), "a")
	_, registered = m.Registered("a")
	assert.False(t, registered)
	c, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "c"})
	require.NoError(t, err, "a close frees its tab's place")
	got, registered := m.Registered("c")
	assert.True(t, registered)
	assert.Same(t, c, got)
}

// browserLoopsRunning reports whether a goroutine of this test binary reads a
// browser's events or watches a browser's process.
func browserLoopsRunning() bool {
	text := testutil.AllGoroutineStacks()
	return strings.Contains(text, "(*Manager).routeTargetEvents") || strings.Contains(text, "(*Manager).watchProcess")
}

// A shutdown that comes while the browser's target discovery still waits
// ends that wait: it is no failure to warn about, and no event loop of the
// browser runs or logs after Shutdown returns.
//
// Not parallel: it captures the process-wide logger.
func TestManagerShutdownWhileTargetDiscoveryWaitsLogsNothing(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	f := newSessionFixture(t, nil)
	asked := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	f.server.hook("Target.setDiscoverTargets", func(json.RawMessage) (any, error) {
		once.Do(func() { close(asked) })
		<-release
		return nil, nil
	})
	s := f.session("tab-shutdown", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(testutil.DeadlineContext(t)) }()
	testutil.Receive(t, asked, "the manager to turn target discovery on")
	f.m.Shutdown(5 * time.Second)
	require.ErrorIs(t, testutil.Receive(t, opened, "the canceled session open"), ErrShutdown)
	assert.NotContains(t, logs.String(), "discover targets", "a shutdown is no failure of the discovery")
	assert.False(t, browserLoopsRunning(), "Shutdown waits for the browser's event loops")
}

func TestManagerRefusesABrowserThatCannotDiscoverTargets(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Target.setDiscoverTargets", func(json.RawMessage) (any, error) {
		return nil, &fakeCDPError{"Discovery refused"}
	})
	s := f.session("tab-refused", "")
	require.ErrorContains(t, s.EnsureOpen(testutil.DeadlineContext(t)), "Discovery refused")
	assert.Zero(t, f.server.called("Target.createBrowserContext"))
	assert.Empty(t, s.Pages())
}

func TestManagerAvailabilityReportsTheExplicitExecutable(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	availability := f.m.Availability(t.Context())
	assert.True(t, availability.Available, availability.Reason)
	assert.Equal(t, testBinary(t), availability.Executable)
	assert.Equal(t, "158.0.0.1", availability.Version, "the version comes from --version")
	assert.Empty(t, availability.Reason)
	assert.Empty(t, f.runs(), "the report starts no browser")

	missing := startManager(t, ManagerConfig{Locate: LocateConfig{ExplicitPath: filepath.Join(t.TempDir(), "absent"), DataDir: t.TempDir()}})
	t.Cleanup(func() { missing.Shutdown(time.Second) })
	availability = missing.Availability(t.Context())
	assert.False(t, availability.Available)
	assert.Contains(t, availability.Reason, "does not exist")
}

// A caller that leaves while the browser starts learns whether it downloads,
// and the start goes on for the next call.
func TestManagerTellsACallerThatLeavesWhetherTheBrowserDownloads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		percent int32
		want    string
	}{
		{0, "the browser is starting; try again in a moment"},
		{1, "the browser is downloading (1%); try again in a moment"},
		{99, "the browser is downloading (99%); try again in a moment"},
		{100, "the browser is starting; try again in a moment"},
	} {
		t.Run(strconv.Itoa(int(tc.percent)), func(t *testing.T) {
			t.Parallel()
			server := newFakeCDPServer()
			gate := make(chan struct{})
			started := make(chan struct{})
			onStart := sync.OnceFunc(func() { close(started) })
			var starts atomic.Int32
			m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
			t.Cleanup(func() { m.Shutdown(5 * time.Second) })
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			m.startFn = func(context.Context) (*browserProcess, error) {
				starts.Add(1)
				onStart()
				<-gate
				return inProcessBrowser(t, server, nil), nil
			}
			m.progress.Store(tc.percent)
			s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-leaves"})
			require.NoError(t, err)

			left, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			first := make(chan error, 1)
			go func() { first <- s.EnsureOpen(left) }()
			testutil.Receive(t, started, "the browser start to begin")
			cancel()
			err = testutil.Receive(t, first, "the first caller to leave")
			var unavailable *UnavailableError
			require.ErrorAs(t, err, &unavailable)
			assert.Equal(t, tc.want, unavailable.Reason)
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, s.State().GetStatus())
			assert.Equal(t, tc.want, s.State().GetStatusMessage())

			release()
			ctx, cancelOpen := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancelOpen()
			require.NoError(t, s.EnsureOpen(ctx))
			assert.Equal(t, int32(1), starts.Load(), "the next call joined the start that went on")
		})
	}
}

// A start waits for the sweep of what an earlier Worker left; the shutdown
// ends that wait, and nothing starts.
func TestManagerStartThatWaitsForTheSweepEndsAtTheShutdown(t *testing.T) {
	t.Parallel()
	listed := make(chan struct{})
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	m := startManager(t, ManagerConfig{
		Locate: LocateConfig{DataDir: t.TempDir()},
		LiveTabIDs: func(context.Context) (map[string]struct{}, error) {
			close(listed)
			<-gate
			return nil, nil
		},
	})
	var starts atomic.Int32
	m.startFn = func(context.Context) (*browserProcess, error) {
		starts.Add(1)
		return nil, &UnavailableError{Reason: "no start expected"}
	}
	<-listed
	s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-sweep"})
	require.NoError(t, err)
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	eventually(t, "the start to wait for the sweep", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.start != nil
	})
	m.Shutdown(5 * time.Second)
	require.ErrorIs(t, testutil.Receive(t, opened, "shutdown to end the start's wait for the sweep"), ErrShutdown)
	assert.Zero(t, starts.Load())
}

// A browser whose start ends after the shutdown began is killed at once:
// nothing may run once the shutdown began.
func TestManagerKillsABrowserThatStartedDuringTheShutdown(t *testing.T) {
	t.Parallel()
	server := newFakeCDPServer()
	called := make(chan struct{})
	gate := make(chan struct{})
	started := make(chan *browserProcess, 1)
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	m.startFn = func(context.Context) (*browserProcess, error) {
		close(called)
		<-gate
		proc := inProcessBrowser(t, server, nil)
		started <- proc
		return proc, nil
	}
	s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-late-start"})
	require.NoError(t, err)
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-called
	closed := make(chan struct{})
	go func() {
		m.Shutdown(5 * time.Second)
		close(closed)
	}()
	testutil.Receive(t, m.ctx.Done(), "shutdown to cancel the browser manager")
	select {
	case <-closed:
		t.Fatal("shutdown returned while a browser launch still owned its resources")
	default:
	}
	close(gate)
	require.ErrorIs(t, <-opened, ErrShutdown)
	testutil.Receive(t, closed, "shutdown to join the late browser launch")
	proc := <-started
	testutil.Receive(t, proc.conn.Done(), "the browser that started during shutdown to stop")
	m.mu.Lock()
	running := m.proc
	m.mu.Unlock()
	assert.Nil(t, running)
	assert.Zero(t, server.called("Target.setDiscoverTargets"), "no event loop started for the killed browser")
	assert.Zero(t, server.called("Target.createBrowserContext"))
}

// A failed locate is not remembered: the next use locates again, and finds
// the browser that the user installed meanwhile.
func TestManagerLocatesAgainAfterAFailedLocate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	dataDir := t.TempDir()
	writeFakeBehavior(t, dataDir, fakeBehavior{})
	explicit := filepath.Join(t.TempDir(), "chrome")
	m := startManager(t, ManagerConfig{Locate: LocateConfig{ExplicitPath: explicit, DataDir: dataDir}, IdleTimeout: time.Minute})
	t.Cleanup(func() { m.Shutdown(5 * time.Second) })
	s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-install", URL: AboutBlank})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	err = s.EnsureOpen(ctx)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "does not exist")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, s.State().GetStatus())

	require.NoError(t, os.Symlink(testBinary(t), explicit))
	require.NoError(t, s.EnsureOpen(ctx))
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.Empty(t, s.State().GetStatusMessage())
}

// An idle stop whose timer fired before a hold, or for a browser that no
// longer runs, stops nothing.
func TestManagerIdleStopThatFiresLateStopsNothing(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-late-idle", "")
	release := f.m.Hold("tab-late-idle")
	defer release()
	f.open(s)
	f.m.mu.Lock()
	proc := f.m.proc
	f.m.mu.Unlock()
	require.NotNil(t, proc)

	f.m.idleStop(proc, 0)
	f.m.idleStop(&browserProcess{}, 0)
	f.m.mu.Lock()
	running := f.m.proc
	f.m.mu.Unlock()
	assert.Same(t, proc, running)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.Equal(t, 1, f.server.liveContexts())
	assert.Zero(t, f.server.called("Browser.close"))
}

// A hold of an open session stops the idle timer that the open started, and
// its release restarts the timeout.
func TestManagerHoldOfAnOpenSessionStartsTheIdleTimeoutAgain(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newManagerFixture(t, fakeBehavior{}, clock, nil)
	s := f.session("tab-hold")
	running := func() bool { return f.process() != nil }
	f.open(s)

	clock.Advance(30 * time.Second).MustWait(ctx)
	release := f.m.Hold("tab-hold")
	release()
	clock.Advance(30 * time.Second).MustWait(ctx)
	assert.True(t, running(), "the timeout runs from the release, not from the open")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())

	clock.Advance(30 * time.Second).MustWait(ctx)
	eventually(t, "the idle stop", func() bool { return !running() })
	eventually(t, "the session to suspend", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
}

// Each hold ends once, however often its release runs; a hold of a tab with no
// registered session holds the shared browser too.
func TestManagerHoldReleaseRunsOnce(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	idle := f.m.cfg.IdleTimeout
	s := f.session("tab-holds", "")
	f.open(s)
	running := func() bool {
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		return f.m.proc != nil
	}

	first := f.m.Hold("tab-holds")
	second := f.m.Hold("tab-holds")
	first()
	first()
	clock.Advance(idle).MustWait(ctx)
	assert.True(t, running(), "the second hold still holds the browser")

	unregistered := f.m.Hold("tab-unregistered")
	second()
	clock.Advance(idle).MustWait(ctx)
	assert.True(t, running(), "a hold of a tab with no session holds the shared browser")

	unregistered()
	clock.Advance(idle).MustWait(ctx)
	eventually(t, "the idle stop", func() bool { return !running() })
	eventually(t, "the session to suspend", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
}

// The shutdown waits for the browsers' event loops only for what remains of
// its budget, so a loop that hangs does not hold the Worker's exit.
func TestManagerShutdownEndsAtItsBudgetWhileALoopStillRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		budget time.Duration
		wait   time.Duration
	}{
		{10 * time.Second, 10 * time.Second},
		{0, 0},
		{-time.Second, 0},
	} {
		t.Run(tc.budget.String(), func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}, Clock: clock})
			hung := make(chan struct{})
			t.Cleanup(func() { close(hung) })
			// A loop starts as the manager's own do: under mu, before the
			// shutdown.
			m.mu.Lock()
			m.loops.Go(func() { <-hung })
			m.mu.Unlock()
			trap := clock.Trap().NewTimer("browser", "shutdown-loops")
			defer trap.Close()

			done := make(chan struct{})
			go func() {
				m.Shutdown(tc.budget)
				close(done)
			}()
			call := trap.MustWait(ctx)
			assert.Equal(t, tc.wait, call.Duration)
			call.MustRelease(ctx)
			if tc.wait > 0 {
				select {
				case <-done:
					t.Fatal("the shutdown returned before its budget passed")
				default:
				}
				clock.Advance(tc.wait).MustWait(ctx)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("the shutdown waited past its budget")
			}
		})
	}
}

// Two recorders on one directory would break the shared quota.
func TestNewManagerNeedsTheRecorderOfTheWorker(t *testing.T) {
	t.Parallel()
	m, err := NewManager(ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
	require.EqualError(t, err, "browser: the configuration has no recorder")
	assert.Nil(t, m)
}

// A zero or negative limit in the configuration takes the default.
func TestNewManagerTakesTheDefaultsForAZeroOrNegativeLimit(t *testing.T) {
	t.Parallel()
	for _, cfg := range []ManagerConfig{{}, {IdleTimeout: -time.Second, MaxSessions: -1}} {
		cfg.Locate.DataDir = t.TempDir()
		m := startManager(t, cfg)
		t.Cleanup(func() { m.Shutdown(time.Second) })
		assert.Equal(t, DefaultIdleTimeout, m.cfg.IdleTimeout)
		assert.Equal(t, DefaultMaxSessions, m.cfg.MaxSessions)
		assert.NotNil(t, m.cfg.Dialer)
		assert.NotNil(t, m.clock)
		for i := range DefaultMaxSessions {
			_, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-" + strconv.Itoa(i)})
			require.NoError(t, err)
		}
		_, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-over"})
		var limit *LimitError
		require.ErrorAs(t, err, &limit)
		assert.Equal(t, fmt.Sprintf("at most %d browser tabs run at once on this Worker; close one first", DefaultMaxSessions), limit.Message)
	}
}

// A route that did not open leaves the session SUSPENDED, even when its cause
// is an UnavailableError: this Worker can run the browser, and the next use
// opens the route again.
func TestSessionStatusOfAnOpenError(t *testing.T) {
	t.Parallel()
	unavailable := &UnavailableError{Reason: "no browser"}
	for _, tc := range []struct {
		name string
		err  error
		want leapmuxv1.BrowserSessionStatus
	}{
		{"an unavailable browser", unavailable, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE},
		{"a wrapped unavailable browser", fmt.Errorf("open: %w", unavailable), leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE},
		{"a route", &RouteError{NetworkWorkerID: "w-2", Cause: errors.New("offline")}, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED},
		{"a route whose cause is an unavailable browser", &RouteError{NetworkWorkerID: "w-2", Cause: unavailable}, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED},
		{"any other failure", errors.New("Target creation failed"), leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED},
	} {
		assert.Equal(t, tc.want, sessionStatusOf(tc.err), tc.name)
	}
}

type idleCallbackClock struct {
	quartz.Clock
	callbacks chan func()
}

func (c idleCallbackClock) AfterFunc(d time.Duration, fn func(), tags ...string) *quartz.Timer {
	if slices.Equal(tags, []string{"browser", "idle"}) {
		c.callbacks <- fn
	}
	return c.Clock.AfterFunc(d, fn, tags...)
}

func TestManagerExpiredIdleCallbackCannotClaimReplacementInterval(t *testing.T) {
	t.Parallel()
	clock := idleCallbackClock{Clock: testutil.NewQuartzMock(t), callbacks: make(chan func(), 4)}
	f := newManagerFixture(t, fakeBehavior{}, clock, nil)
	const tab = "tab-replaced-idle"
	s := f.session(tab)
	f.open(s)
	expired := <-clock.callbacks
	// The timer callback already started but has yet to acquire the lock.
	f.m.Hold(tab)()
	replacement := <-clock.callbacks
	expired()
	require.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	replacement()
	require.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
}

func TestManagerShutdownBudgetIncludesAStoppedBrowserNotification(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	var session atomic.Pointer[Session]
	var reported atomic.Bool
	notifying, releaseNotification := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseNotification) })
	defer release()
	f := newManagerFixture(t, fakeBehavior{}, clock, func(cfg *ManagerConfig) {
		cfg.OnSessionChange = func(string) {
			s := session.Load()
			if s != nil && s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED && reported.CompareAndSwap(false, true) {
				close(notifying)
				<-releaseNotification
			}
		}
	})
	s := f.session("tab-shutdown-notification")
	session.Store(s)
	f.open(s)
	proc := f.process()
	// The stopped browser is already reaped. The only remaining work is its
	// session change callback, which must not hold shutdown past its budget.
	require.NoError(t, proc.conn.Close())
	testutil.Receive(t, notifying, "the stopped browser to publish suspension")
	trap := clock.Trap().NewTimer("browser", "shutdown-loops")
	defer trap.Close()
	const budget = time.Second
	done := make(chan struct{})
	go func() {
		f.m.Shutdown(budget)
		close(done)
	}()
	timer := trap.MustWait(ctx)
	assert.Equal(t, budget, timer.Duration)
	timer.MustRelease(ctx)
	clock.Advance(budget).MustWait(ctx)
	testutil.Receive(t, done, "shutdown to stop waiting at its budget")
	assert.True(t, ended(proc.exited))
}

func TestManagerRestartsWhileASuspensionNotificationIsRunning(t *testing.T) {
	t.Parallel()
	for _, crash := range []bool{false, true} {
		name := "idle"
		if crash {
			name = "crash"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			var session atomic.Pointer[Session]
			var reported atomic.Bool
			callbackStarted, releaseCallback := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseCallback) })
			defer release()
			f := newManagerFixture(t, fakeBehavior{}, clock, func(cfg *ManagerConfig) {
				cfg.OnSessionChange = func(tabID string) {
					s := session.Load()
					if s != nil && s.TabID() == tabID && s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED && reported.CompareAndSwap(false, true) {
						close(callbackStarted)
						<-releaseCallback
					}
				}
			})
			first := f.session("tab-first-suspension")
			second := f.session("tab-second-suspension")
			session.Store(first)
			f.open(first)
			old := f.process()
			if crash {
				require.NoError(t, old.conn.Close())
			} else {
				idle := clock.Advance(f.m.cfg.IdleTimeout)
				defer func() { idle.MustWait(ctx) }()
				// Release the callback before waiting for the timer callback
				// to finish, including when a regression assertion fails.
				defer release()
			}
			testutil.Receive(t, callbackStarted, "the old session's suspension notification")
			require.NoError(t, second.EnsureOpen(ctx))
			assert.NotSame(t, old, f.process())
			assert.True(t, ended(old.exited))
		})
	}
}

// Shutdown must wait for the startup sweep/load goroutine (m.sweepDone) before
// returning, so callers closing the DB or removing DataDir do not race it.
func TestManagerShutdownWaitsForStartupSweepGoroutine(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	m := startManager(t, ManagerConfig{
		Locate: LocateConfig{DataDir: t.TempDir()},
		LiveTabIDs: func(context.Context) (map[string]struct{}, error) {
			enterOnce.Do(func() { close(entered) })
			<-release
			return map[string]struct{}{}, nil
		},
	})
	<-entered

	shutdownDone := make(chan struct{})
	go func() {
		m.Shutdown(5 * time.Second)
		close(shutdownDone)
	}()
	// Give Shutdown a brief moment: it must NOT return before release closes.
	select {
	case <-shutdownDone:
		close(release)
		t.Fatal("Shutdown returned before startup sweep goroutine finished")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-shutdownDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not finish after startup sweep goroutine exited")
	}
	assert.True(t, ended(m.sweepDone), "m.sweepDone must be closed before Shutdown returns")
}

// A locate failure that reported partial download progress must reset
// m.progress to 0 so later start timeouts do not report stale percentages.
func TestManagerResetsProgressAfterLocateFailure(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	pin := pinFor(server, archive, "158.0.8127.107")
	// Wrong SHA-256 makes Locate fail after reporting download progress.
	pin.SHA256 = strings.Repeat("0", 64)
	m := startManager(t, ManagerConfig{
		Locate: LocateConfig{
			DataDir: t.TempDir(),
			// Without its own cache, Locate finds a Chrome of this version that
			// the account already installed, and does not fail.
			CacheDir:      t.TempDir(),
			AllowDownload: true,
			HTTPClient:    server.Client(),
			pin:           pin,
		},
	})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	// Simulate partial progress recorded before Locate fails.
	m.progress.Store(42)
	_, err := m.executable(t.Context())
	require.Error(t, err)
	assert.Zero(t, m.progress.Load(), "m.progress must reset to 0 after Locate fails")
}
