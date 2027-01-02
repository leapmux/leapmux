package computer

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// supervisorHarness records each start of the companion on a clock of the test.
type supervisorHarness struct {
	m        *Manager
	clock    *quartz.Mock
	launches chan *fakeSupervisedProc
	// timers gives each timer that the supervisor sets for a later start. The supervisor
	// waits until somebody releases it, so the clock cannot move before the timer exists.
	timers chan *quartz.Call
	// next is a timer that awaitLaunchAfter received for the start after its own.
	next *quartz.Call

	mu   sync.Mutex
	fail error
}

func (h *supervisorHarness) failWith(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fail = err
}

func newSupervisorHarness(t *testing.T, fail error) *supervisorHarness {
	t.Helper()
	h := &supervisorHarness{clock: quartz.NewMock(t), launches: make(chan *fakeSupervisedProc, 16), timers: make(chan *quartz.Call), fail: fail}
	trap := h.clock.Trap().NewTimer()
	trapped := make(chan struct{})
	go func() {
		defer close(trapped)
		for {
			timer, err := trap.Wait(t.Context())
			if err != nil {
				return
			}
			select {
			case h.timers <- timer:
			case <-t.Context().Done():
				_ = timer.Release(context.Background())
			}
		}
	}()
	m, err := startManager(ManagerConfig{
		SocketURL: locallistentest.UniqueListenURL(t, "comp-sup"), Clock: h.clock, Queries: openTestQueries(t),
		CompanionRestartDelay: 2 * time.Second,
		CompanionLauncher: func(context.Context, CompanionLaunchSpec) (CompanionProcess, error) {
			h.mu.Lock()
			fail := h.fail
			h.mu.Unlock()
			proc := newFakeSupervisedProc()
			h.launches <- proc
			if fail != nil {
				return nil, fail
			}
			return proc, nil
		},
	})
	require.NoError(t, err)
	h.m = m
	t.Cleanup(func() { shutDown(m) })
	t.Cleanup(func() {
		// It runs before the shutdown, because a supervisor that waits for a release cannot end.
		<-trapped
		if h.next != nil {
			h.next.MustRelease(context.Background())
		}
		trap.Close()
	})
	return h
}

// awaitDelay returns the time until the next start. The timer of that start exists then, so
// the clock can move.
func (h *supervisorHarness) awaitDelay(t *testing.T) time.Duration {
	t.Helper()
	timer := h.next
	if h.next = nil; timer == nil {
		timer = await(t, h.timers)
	}
	timer.MustRelease(t.Context())
	return timer.Duration
}

func (h *supervisorHarness) enable(t *testing.T) {
	t.Helper()
	err := setLocalPolicy(t, h.m, policyControl)
	require.NoError(t, err)
}

// pass moves the clock second by second, because the Manager has a tick each second.
func (h *supervisorHarness) pass(t *testing.T, duration time.Duration) {
	t.Helper()
	for ; duration > 0; duration -= time.Second {
		h.clock.Advance(time.Second).MustWait(t.Context())
	}
}

// awaitLaunchAfter moves the clock over the delay that awaitDelay returned, and returns
// the process. No start may come before the end of the delay.
func (h *supervisorHarness) awaitLaunchAfter(t *testing.T, delay time.Duration) *fakeSupervisedProc {
	t.Helper()
	h.pass(t, delay-time.Second)
	assert.Empty(t, h.launches, "no start before the delay ends")
	h.pass(t, time.Second)
	for deadline := time.After(testWait); ; {
		select {
		case proc := <-h.launches:
			return proc
		case timer := <-h.timers:
			if len(h.launches) > 0 {
				h.next = timer // The start failed already, and this is the timer of the next one.
				continue
			}
			// A wake replaced the timer after the clock moved.
			timer.MustRelease(t.Context())
			h.pass(t, timer.Duration)
		case <-deadline:
			require.FailNow(t, "the companion did not start again")
		}
	}
}

func TestDelayBetweenFailedStartsGrows(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, errors.New("exec format error"))
	h.enable(t)
	await(t, h.launches)
	for _, seconds := range []int{2, 4, 8, 16, 32, 60, 60} {
		want := time.Duration(seconds) * time.Second
		assert.Equal(t, want, h.awaitDelay(t))
		assert.Contains(t, h.problem(), "could not start (exec format error)")
		h.awaitLaunchAfter(t, want)
	}

	// A change of the policy starts at once, and with the first delay again.
	assert.Equal(t, time.Minute, h.awaitDelay(t))
	h.enable(t)
	await(t, h.launches)
	assert.Equal(t, 2*time.Second, h.awaitDelay(t))
}

func TestDelayOfACompanionThatConnectedStartsAgain(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	h.enable(t)
	proc := await(t, h.launches)
	for _, seconds := range []int{2, 4, 8} {
		want := time.Duration(seconds) * time.Second
		proc.crash()
		assert.Equal(t, want, h.awaitDelay(t))
		proc = h.awaitLaunchAfter(t, want)
	}
	assert.Contains(t, h.problem(), "context canceled")
	connectTestCompanion(t, h.m)
	assert.Empty(t, h.problem())
	proc.crash()
	require.Eventually(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return h.m.managedProc == nil }, testWait, time.Millisecond)
	h.m.mu.Lock()
	companion := h.m.companion
	h.m.mu.Unlock()
	h.m.detachCompanion(companion)
	assert.Equal(t, 2*time.Second, h.awaitDelay(t))
}

func (h *supervisorHarness) problem() string {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	return h.m.supervision.problem
}

// logLines collects what the package logs. slog has one default logger, so a test that
// uses it cannot run beside another one.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buffer := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

type syncBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func TestImpossibleStartIsReportedOnceAndWaitsForAChange(t *testing.T) {
	log := captureLog(t)
	const reason = "LeapMux Computer Use cannot run in Session 0"
	h := newSupervisorHarness(t, &launchImpossibleError{reason})
	h.enable(t)
	await(t, h.launches)
	require.Eventually(t, func() bool { return h.problem() == reason }, testWait, time.Millisecond)
	h.pass(t, 5*time.Second)
	assert.Empty(t, h.launches)

	// Check Again looks again, also after the user changed the host.
	h.m.Availability(t.Context())
	await(t, h.launches)
	require.Eventually(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return h.m.supervision.blocked }, testWait, time.Millisecond)
	assert.Equal(t, 1, strings.Count(log.String(), reason))
	h.failWith(nil)
	h.m.Availability(t.Context())
	await(t, h.launches)
	connectTestCompanion(t, h.m)
	assert.Empty(t, h.problem())
}

func TestInstalledCompanionStartsAfterAReloadOfThePolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake companion is a shell script")
	}
	// The binary appears where the Worker looks for it.
	path := filepath.Join(t.TempDir(), "leapmux-computer-use")
	started := make(chan string, 4)
	queries := openTestQueries(t)
	m, err := startManager(ManagerConfig{
		SocketURL: locallistentest.UniqueListenURL(t, "comp-installed"), Queries: queries, CompanionBinaryPath: path,
		CompanionLauncher: func(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
			if _, err := os.Stat(spec.BinaryPath); err != nil {
				return nil, &launchImpossibleError{"LeapMux Computer Use is not installed"}
			}
			started <- spec.BinaryPath
			return newFakeSupervisedProc(), nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(m) })
	err = setLocalPolicy(t, m, policyControl)
	require.NoError(t, err)
	require.Eventually(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.supervision.blocked }, testWait, time.Millisecond)
	assert.Empty(t, started)

	testutil.WriteExecutable(t, path, "#!/bin/sh\nexit 0\n")
	// `leapmux daemon worker computer install` sends this to a running Worker.
	_, err = SendReloadPolicy(t.Context(), m.SocketURL(), false)
	require.NoError(t, err)
	assert.Equal(t, path, await(t, started))
}

func TestWorkerStartsItsOwnCompanionAfterAnExternalOneLeft(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	external := connectTestCompanion(t, h.m)
	h.enable(t)
	assert.Empty(t, h.launches, "a companion is there already")
	_ = external.conn.Close()
	assert.Equal(t, 10*time.Second, h.awaitDelay(t))
	h.awaitLaunchAfter(t, 10*time.Second)
}

func TestExternalCompanionThatReplacedTheManagedOneGetsTimeToRestart(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	h.enable(t)
	proc := await(t, h.launches)
	require.Eventually(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return h.m.managedProc != nil }, testWait, time.Millisecond)
	connectTestCompanion(t, h.m)
	external := connectTestCompanion(t, h.m)
	assert.EqualValues(t, 1, proc.attached.Load(), "the process gets only the ID of its own companion")
	proc.crash() // The end of its connection ends the replaced companion.
	require.Eventually(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return h.m.managedProc == nil }, testWait, time.Millisecond)
	h.pass(t, 3*time.Second)
	_ = external.conn.Close()
	require.Eventually(t, func() bool { return presentCompanion(h.m) == nil }, testWait, time.Millisecond)
	assert.Equal(t, 10*time.Second, h.awaitDelay(t), "its service manager can start it again")
	assert.Empty(t, h.launches)
}

func TestCompanionThatStaysAfterItsConnectionEndedIsStopped(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	h.enable(t)
	proc := await(t, h.launches)
	connectTestCompanion(t, h.m)
	h.m.mu.Lock()
	companion := h.m.companion
	h.m.mu.Unlock()
	h.m.detachCompanion(companion) // The Worker does this when the companion does not confirm a release.
	require.Eventually(t, proc.stopped.Load, testWait, time.Millisecond, "the process can still hold an input")
	assert.Equal(t, 2*time.Second, h.awaitDelay(t))
	h.awaitLaunchAfter(t, 2*time.Second)
}

func TestDisabledPolicyEndsTheRetries(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, errors.New("exec format error"))
	h.enable(t)
	await(t, h.launches)
	assert.Equal(t, 2*time.Second, h.awaitDelay(t))
	err := setLocalPolicy(t, h.m, policyOff)
	require.NoError(t, err)
	h.pass(t, 5*time.Second)
	assert.Empty(t, h.launches)
}

func TestFailedProcessTellsItsReason(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the program is a shell script")
	}
	run := func(script string) error {
		t.Helper()
		path := filepath.Join(t.TempDir(), "leapmux-computer-use")
		testutil.WriteExecutable(t, path, "#!/bin/sh\n"+script+"\n")
		proc, err := startOSCompanionProcess(CompanionLaunchSpec{BinaryPath: path, SocketEndpoint: "/unused.sock"}, os.Environ())
		require.NoError(t, err)
		return await(t, inBackground(proc.Wait))
	}
	err := run("echo starting >&2; echo 'cannot open the display :9' >&2; exit 3")
	require.ErrorContains(t, err, "exit status 3")
	require.ErrorContains(t, err, "starting; cannot open the display :9")
	require.NoError(t, run("echo ready >&2"))

	long := run("i=0; while [ $i -lt 400 ]; do echo 0123456789 >&2; i=$((i+1)); done; echo last >&2; exit 1")
	assert.LessOrEqual(t, len(long.Error()), 2*maxLastOutput)
	assert.True(t, strings.HasSuffix(long.Error(), "last"))

	// A child keeps the error output open after the companion ended.
	began := time.Now()
	require.ErrorContains(t, run("sleep 30 & echo gone >&2; exit 4"), "exit status 4")
	assert.Less(t, time.Since(began), 10*time.Second)
}

// flakyListener fails the first calls of Accept.
type flakyListener struct {
	net.Listener
	mu       sync.Mutex
	failures int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	failing := l.failures > 0
	if failing {
		l.failures--
	}
	l.mu.Unlock()
	if failing {
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestCompanionConnectsAfterAFailedAccept(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	listener := &flakyListener{Listener: inner, failures: 3}
	m.wg.Add(1)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		m.acceptLoop(listener)
	}()
	conn, err := net.Dial("tcp", inner.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(testWait)))
	require.NoError(t, writeIPCEnvelope(conn, &computeripcv1.IpcEnvelope{RequestId: 1, Body: &computeripcv1.IpcEnvelope_CompanionHello{
		CompanionHello: &computeripcv1.CompanionHello{Availability: &leapmuxv1.ComputerAvailability{Os: "linux"}},
	}}))
	ack, err := readIPCEnvelope(conn)
	require.NoError(t, err)
	require.NotNil(t, ack.GetWorkerHelloAck())
	require.NoError(t, inner.Close())
	await(t, ended)
}

func TestAvailabilityIsTheOneThatTheCompanionReportsNow(t *testing.T) {
	t.Parallel()
	m := newTestManager(t, ManagerConfig{})
	c := connectTestCompanion(t, m, testHello{&leapmuxv1.ComputerAvailability{Os: "darwin"}})
	assert.False(t, m.Availability(t.Context()).GetAccessibilityGranted())
	assert.False(t, m.CompanionDecoder().Available())

	c.mu.Lock()
	c.availability = &leapmuxv1.ComputerAvailability{Os: "darwin", AccessibilityGranted: true, H264DecodeAvailable: true}
	c.mu.Unlock()
	assert.True(t, m.Availability(t.Context()).GetAccessibilityGranted(), "the user gave the permission after the companion started")
	assert.True(t, m.CompanionDecoder().Available())

	isAvailability := func(e *computeripcv1.IpcEnvelope) bool { return e.GetGetAvailability() != nil }
	c.refuse(isAvailability)
	assert.True(t, m.Availability(t.Context()).GetAccessibilityGranted(), "the last value applies without an answer")
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		return nil, isAvailability(request)
	})
	began := time.Now()
	available := m.Availability(t.Context())
	assert.Less(t, time.Since(began), testWait)
	assert.True(t, available.GetAccessibilityGranted())
	assert.True(t, available.GetCompanionConnected())
}

func TestCompanionNeedsMacOS14(t *testing.T) {
	t.Parallel()
	for version, supported := range map[string]bool{
		"13.6.9": false, "12.0": false, "11": false, "9.0": false, "14.0": true, "14.0.1": true, "15.2": true, "26.1": true, "27.3": true, "": true, "beta": true,
	} {
		problem := macOSVersionProblem(version)
		assert.Equal(t, supported, problem == "", "%q: %s", version, problem)
		if !supported {
			assert.Equal(t, "Computer Use needs macOS 14 or later. This Mac has macOS "+version+".", problem)
		}
	}
}

func TestMissingCompanionHelpGivesTheSourceOfEachSystem(t *testing.T) {
	t.Parallel()
	for goos, want := range map[string]string{"darwin": "LeapMux Desktop", "linux": "https://leapmux.dev/download/", "windows": "https://leapmux.dev/download/"} {
		help := MissingCompanionHelp(goos)
		assert.Contains(t, help, want, goos)
		// Without --source or --url, the command only looks for a companion, so it does not help here.
		assert.NotContains(t, help, "computer install", goos)
	}
}

func TestCompanionCandidatesOfEachSystem(t *testing.T) {
	t.Parallel()
	root := string(filepath.Separator)
	join := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	bundle := func(dir string) string {
		return filepath.Join(dir, "LeapMux Computer Use.app", "Contents", "MacOS", "leapmux-computer-use")
	}
	contents := join("Applications", "LeapMux Desktop.app", "Contents")
	for _, tc := range []struct {
		name, goos, exe string
		extra           []string
		development     bool
		want            []string
	}{
		{name: "macOS", goos: "darwin", exe: filepath.Join(contents, "MacOS", "sidecar"), extra: []string{join("extra"), " "}, want: []string{
			bundle(join("extra")),
			bundle(filepath.Join(contents, "Helpers")),
			bundle(filepath.Join(filepath.Join(contents, "Helpers"), "LeapMux Service.app", "Contents", "Helpers")),
			filepath.Join(contents, "Helpers", "LeapMuxComputerUse.app", "Contents", "MacOS", "leapmux-computer-use"),
			bundle(filepath.Join(contents, "MacOS")),
			bundle(join("cache")),
		}},
		{name: "macOS development", goos: "darwin", exe: join("repo", "desktop", "go", "bin", "sidecar"), development: true, want: []string{
			bundle(join("repo", "desktop", "go", "Helpers")),
			bundle(filepath.Join(join("repo", "desktop", "go", "Helpers"), "LeapMux Service.app", "Contents", "Helpers")),
			join("repo", "desktop", "go", "Helpers", "LeapMuxComputerUse.app", "Contents", "MacOS", "leapmux-computer-use"),
			bundle(join("repo", "desktop", "go", "bin")),
			bundle(join("cache")),
		}},
		{name: "Linux package", goos: "linux", exe: join("usr", "lib", "leapmux-desktop", "sidecar"), want: []string{
			join("usr", "lib", "leapmux-desktop", "leapmux-computer-use"), join("usr", "bin", "leapmux-computer-use"), join("cache", "leapmux-computer-use"),
		}},
		{name: "Linux near the root", goos: "linux", exe: join("usr", "bin", "leapmux"), development: true, want: []string{
			join("usr", "bin", "leapmux-computer-use"), join("cache", "leapmux-computer-use"),
		}},
		{name: "Linux development", goos: "linux", exe: join("home", "u", "repo", "desktop", "go", "bin", "sidecar"), development: true, want: []string{
			join("home", "u", "repo", "desktop", "go", "bin", "leapmux-computer-use"), join("home", "u", "repo", "desktop", "bin", "leapmux-computer-use"),
			join("home", "u", "repo", "leapmux-computer-use"), join("cache", "leapmux-computer-use"),
		}},
		{name: "Windows", goos: "windows", exe: join("Programs", "LeapMux", "sidecar.exe"), extra: []string{join("extra")}, want: []string{
			join("extra", "leapmux-computer-use.exe"), join("Programs", "LeapMux", "leapmux-computer-use.exe"),
			join("Programs", "LeapMux", "cli", "leapmux-computer-use.exe"), join("cache", "leapmux-computer-use.exe"),
		}},
		{name: "Windows command line", goos: "windows", exe: join("Programs", "LeapMux", "cli", "leapmux.exe"), want: []string{
			join("Programs", "LeapMux", "cli", "leapmux-computer-use.exe"), join("Programs", "LeapMux", "cli", "cli", "leapmux-computer-use.exe"),
			join("Programs", "LeapMux", "leapmux-computer-use.exe"), join("cache", "leapmux-computer-use.exe"),
		}},
		{name: "unknown executable", goos: "linux", extra: []string{join("extra")}, development: true, want: []string{
			join("extra", "leapmux-computer-use"), join("cache", "leapmux-computer-use"),
		}},
		{name: "unsupported", goos: "freebsd", exe: join("usr", "bin", "leapmux")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, companionCandidates(tc.goos, tc.exe, tc.extra, join("cache"), tc.development))
		})
	}
}

func TestLookupPrefersACompanionThatTheSystemCanStart(t *testing.T) {
	t.Parallel()
	inBundle := func(path string) bool { return strings.Contains(path, ".app") }
	assert.Equal(t, "/b/LeapMux Computer Use.app/x", firstStartable([]string{"/a/bare", "/b/LeapMux Computer Use.app/x", "/c/bare"}, inBundle))
	assert.Equal(t, "/a/bare", firstStartable([]string{"/a/bare", "/c/bare"}, inBundle), "the caller tells the user about it")
	assert.Empty(t, firstStartable(nil, inBundle))

	dir := t.TempDir()
	bare := filepath.Join(dir, DefaultCompanionBinaryName())
	testutil.WriteExecutable(t, bare, "#!/bin/sh\nexit 0\n")
	assert.Equal(t, runtime.GOOS != "darwin", CanStartCompanion(bare))
	if runtime.GOOS == "darwin" {
		bundled, err := StageMacOSCompanionAppBundle(dir, bare)
		require.NoError(t, err)
		assert.True(t, CanStartCompanion(bundled))
	}
}

func TestDisconnectedSessionExplainsTheNextCompanionStart(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	h.enable(t)
	proc := await(t, h.launches)
	_, err := h.m.OpenSession(t.Context(), SessionOptions{TabID: "tab"})
	require.NoError(t, err)
	proc.exitCh <- errors.New("exit status 0xc0000005")
	require.Equal(t, 2*time.Second, h.awaitDelay(t))
	msg := h.m.SessionState("tab").GetBlockedMessage()
	assert.Contains(t, msg, "0xC0000005")
	assert.Contains(t, msg, "access violation")
	assert.Contains(t, msg, "2 seconds")
	h.pass(t, time.Second)
	assert.Contains(t, h.m.SessionState("tab").GetBlockedMessage(), "1 second.")
	h.pass(t, time.Second)
	proc = await(t, h.launches)
	assert.Contains(t, h.m.SessionState("tab").GetBlockedMessage(), "starts it again now")
	proc.exitCh <- errors.New("signal: killed")
	require.Equal(t, 4*time.Second, h.awaitDelay(t))
	msg = h.m.SessionState("tab").GetBlockedMessage()
	assert.Contains(t, msg, "signal: killed")
	assert.Contains(t, msg, "4 seconds")
	assert.NotContains(t, msg, "access violation")
}

// awaitProblem returns the next message of an open tab that differs from last.
func awaitProblem(t *testing.T, w *Watcher, last string) string {
	t.Helper()
	for {
		state := await(t, w.Events()).GetState()
		if message := state.GetBlockedMessage(); state != nil && message != last {
			return message
		}
	}
}

func TestOpenTabLearnsOfEachStepOfARestart(t *testing.T) {
	t.Parallel()
	h := newSupervisorHarness(t, nil)
	h.enable(t)
	proc := await(t, h.launches)
	_, err := h.m.OpenSession(t.Context(), SessionOptions{TabID: "tab"})
	require.NoError(t, err)
	w, err := h.m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: "tab", ViewerId: "viewer"}, true)
	require.NoError(t, err)
	t.Cleanup(w.Close)
	message := await(t, w.Events()).GetState().GetBlockedMessage()

	proc.exitCh <- errors.New("signal: killed")
	require.Equal(t, 2*time.Second, h.awaitDelay(t))
	message = awaitProblem(t, w, message)
	assert.Equal(t, "LeapMux Computer Use ended (signal: killed). The Worker starts it again in 2 seconds. See the log of the Worker for details.", message)

	// The start takes its time, and the tab must not promise it for later any more.
	proc = h.awaitLaunchAfter(t, 2*time.Second)
	message = awaitProblem(t, w, message)
	assert.Equal(t, "LeapMux Computer Use ended (signal: killed). The Worker starts it again now.", message)

	h.failWith(&launchImpossibleError{"synthetic reason"})
	proc.exitCh <- errors.New("signal: killed")
	require.Equal(t, 4*time.Second, h.awaitDelay(t))
	message = awaitProblem(t, w, message)
	assert.Contains(t, message, "4 seconds")
	h.awaitLaunchAfter(t, 4*time.Second)
	message = awaitProblem(t, w, message)
	assert.Contains(t, message, "starts it again now")
	assert.Equal(t, "synthetic reason", awaitProblem(t, w, message))
}
