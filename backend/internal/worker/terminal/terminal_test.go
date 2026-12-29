package terminal

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type writeCountingPTY struct {
	pty.Pty
	writes atomic.Int64
}

func TestHangUpAllKeepsJoinBudgetForImmediateAndLargeGrace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		grace time.Duration
	}{
		{name: "negative", grace: -time.Hour},
		{name: "zero"},
		{name: "maximum", grace: time.Duration(1<<63 - 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager()
				exited := make(chan struct{})
				reader := make(chan struct{})
				close(reader)
				m.draining[&terminalRegistration{id: "draining", done: exited, terminal: &Terminal{readDoneCh: reader}}] = struct{}{}
				release := sync.OnceFunc(func() { close(exited) })
				defer release()
				joined := make(chan []string, 1)
				go func() { joined <- m.HangUpAll(tc.grace) }()
				synctest.Wait()
				var ids []string
				returnedEarly := false
				select {
				case ids = <-joined:
					returnedEarly = true
				default:
				}
				release()
				if !returnedEarly {
					ids = <-joined
				}
				assert.False(t, returnedEarly, "the grace must not remove or overflow the exit-handler join budget")
				assert.Empty(t, ids)
			})
		})
	}
}

func TestHangUpAllJoinsAReaderAfterItsExitHandlerReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		exitDone := make(chan struct{})
		close(exitDone)
		readDone := make(chan struct{})
		release := sync.OnceFunc(func() { close(readDone) })
		defer release()
		m.draining[&terminalRegistration{
			id: "draining", done: exitDone, terminal: &Terminal{readDoneCh: readDone},
		}] = struct{}{}
		joined := make(chan []string, 1)
		go func() { joined <- m.HangUpAll(0) }()
		synctest.Wait()
		select {
		case <-joined:
			t.Fatal("shutdown finished before the reader returned")
		default:
		}
		release()
		assert.Empty(t, <-joined)
	})
}

func (p *writeCountingPTY) Write([]byte) (int, error) {
	p.writes.Add(1)
	return 0, assert.AnError
}

func TestManagerWithClockRejectsNil(t *testing.T) {
	t.Parallel()
	assert.Panics(t, func() { WithClock(nil) })
}

func TestNewManagerUsesRealClockByDefault(t *testing.T) {
	t.Parallel()
	m := NewManager()
	require.IsType(t, quartz.NewReal(), m.clock,
		"NewManager must wire the real clock, not a seeded mock a WithinDuration check would accept")
}

// TestStartRejectsNilClock pins the constructor guard. Start is the only route
// to a Terminal that the drain path can reach, so refusing a nil clock here is
// what makes "an installed terminal always has a clock" true by construction --
// the alternative is a nil dereference inside the exit goroutine, far from the
// call that omitted it.
func TestStartRejectsNilClock(t *testing.T) {
	t.Parallel()
	assert.Panics(t, func() {
		// The panic is the assertion; Start never returns here.
		_, _ = Start(t.Context(), Options{
			ID:         "nil-clock",
			Shell:      testutil.TestShell(),
			WorkingDir: t.TempDir(),
			Cols:       80,
			Rows:       24,
		}, nil, func(Output) {})
	})
}

// TestWaitForReadDrainedWithinRejectsANonPositiveLimit pins the other half of
// the split. A non-positive limit fires both timers at once, on the real clock
// and on a mock alike, so the "grace" becomes no wait at all and the caller
// silently loses the shell's last output. waitForReadDone is the unlimited
// wait; this method refuses to impersonate it.
func TestWaitForReadDrainedWithinRejectsANonPositiveLimit(t *testing.T) {
	t.Parallel()
	for _, within := range []time.Duration{0, -time.Second} {
		term := newDrainTestTerminal("nonpositive-limit", testutil.NewQuartzMock(t))
		assert.Panicsf(t, func() { term.waitForReadDrainedWithin(within) },
			"a limit of %s must be refused, not treated as an unlimited wait", within)
	}
}

// armCountingClock is the Quartz mock plus a count of the drain timers armed on
// it. Every other method routes to the embedded mock, so a test drives it
// exactly as it drives a plain *quartz.Mock. It holds no time of its own, so it
// is a decorator rather than a second fake clock.
//
// The count is what a trap cannot supply. A trap holds each NewTimer call until
// the test collects it, and quartz matches the trap BEFORE it registers the
// timer -- so an EXTRA arm parks inside the trap and registers no event, Peek
// reports an empty clock, and every "both stages stopped their timers"
// assertion passes on the very regression it exists to catch. arms counts the
// call itself, before the trap sees it.
type armCountingClock struct {
	*quartz.Mock
	arms sync.Map // tag -> *atomic.Int64
}

func (c *armCountingClock) NewTimer(d time.Duration, tags ...string) *quartz.Timer {
	for _, tag := range tags {
		counter, _ := c.arms.LoadOrStore(tag, &atomic.Int64{})
		counter.(*atomic.Int64).Add(1)
	}
	return c.Mock.NewTimer(d, tags...)
}

// armCount reports how many timers carrying tag the code armed so far.
func (c *armCountingClock) armCount(tag string) int {
	counter, ok := c.arms.Load(tag)
	if !ok {
		return 0
	}
	return int(counter.(*atomic.Int64).Load())
}

type terminalDrainHarness struct {
	clock      *armCountingClock
	manager    *Manager
	ctx        context.Context
	childTimer *quartz.Trap
	childStop  *quartz.Trap
	drainTimer *quartz.Trap
	drainStop  *quartz.Trap
}

func newTerminalDrainHarness(t *testing.T) terminalDrainHarness {
	t.Helper()
	clock := &armCountingClock{Mock: testutil.NewQuartzMock(t)}
	h := terminalDrainHarness{
		clock:      clock,
		manager:    NewManager(WithClock(clock)),
		ctx:        testutil.DeadlineContext(t),
		childTimer: clock.Trap().NewTimer(terminalChildCloseTimerTag),
		childStop:  clock.Trap().TimerStop(terminalChildCloseTimerTag),
		drainTimer: clock.Trap().NewTimer(terminalReadDrainTimerTag),
		drainStop:  clock.Trap().TimerStop(terminalReadDrainTimerTag),
	}
	t.Cleanup(func() {
		h.childTimer.Close()
		h.childStop.Close()
		h.drainTimer.Close()
		h.drainStop.Close()
	})
	return h
}

// assertStagesArmed states BOTH halves of "the timers are accounted for": no
// event is left on the clock, AND each stage armed exactly the number of timers
// the code is supposed to arm. Peek alone cannot see an extra arm that is still
// parked in a trap, so the counts are what make the negative real.
func (h terminalDrainHarness) assertStagesArmed(t *testing.T, childArms, drainArms int, msg string) {
	t.Helper()
	_, running := h.clock.Peek()
	assert.False(t, running, msg)
	assert.Equal(t, childArms, h.clock.armCount(terminalChildCloseTimerTag),
		"child-close stage arm count")
	assert.Equal(t, drainArms, h.clock.armCount(terminalReadDrainTimerTag),
		"reader-drain stage arm count")
}

// newDrainTestTerminal builds the bare Terminal the drain tests install. It
// takes the harness clock because a Terminal built outside startWithScreenBuffer
// skips the constructor's nil guard, and the drain path dereferences the clock.
func newDrainTestTerminal(id string, clock quartz.Clock) *Terminal {
	return &Terminal{
		id:                id,
		clock:             clock,
		exitCh:            make(chan struct{}),
		readDoneCh:        make(chan struct{}),
		childSideClosedCh: make(chan struct{}),
		screenBuf:         NewScreenBuffer(),
	}
}

func TestTerminal_StartAndStop(t *testing.T) {
	var mu sync.Mutex
	var output []byte

	term, err := Start(context.Background(), Options{
		ID:         "test-1",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, quartz.NewReal(), func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		output = append(output, data...)
		mu.Unlock()
	})
	require.NoError(t, err, "Start")

	// Send a command.
	require.NoError(t, term.SendInput([]byte("echo hello"+testutil.TestShellEnter())), "SendInput")

	// Wait for output.
	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(string(output), "hello")
	}, "expected output to contain 'hello'")

	// Stop the terminal.
	term.Stop()
	exitCode := term.Wait()
	t.Logf("exit code: %d", exitCode)

	// Double stop is safe.
	term.Stop()
}

// When the desktop app runs as a Linux AppImage, the runtime exports
// ARGV0 (= AppImage filename), and zsh interprets that env var as the
// argv[0] to use when execing every external command (AppImageKit#852).
// Terminal tabs spawn the user's login shell directly; if ARGV0 leaks
// through, mise's shim sees argv[0] = the AppImage filename and bails
// with "<file>.AppImage is not a valid shim" (jdx/mise#3537) — the same
// failure mode commit 5d430a3 fixed for agent shells. Scrub APPIMAGE,
// APPDIR, ARGV0, and OWD whenever APPIMAGE is set on the parent.
func TestTerminal_AppImage_ScrubsEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("AppImage is a Linux runtime; POSIX-only test")
	}

	t.Setenv("APPIMAGE", "/path/to/leapmux-desktop_0.0.1-dev_amd64.AppImage")
	t.Setenv("APPDIR", "/tmp/.mount_xxxxxx")
	t.Setenv("ARGV0", "leapmux-desktop_0.0.1-dev_amd64.AppImage")
	t.Setenv("OWD", "/home/user")

	var mu sync.Mutex
	var output []byte

	term, err := Start(context.Background(), Options{
		ID:         "test-appimage-scrub",
		Shell:      "/bin/sh",
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, quartz.NewReal(), func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		defer mu.Unlock()
		output = append(output, data...)
	})
	require.NoError(t, err, "Start")
	defer func() {
		term.Stop()
		term.Wait()
	}()

	// Sentinel-bracket the value so we can disambiguate the echoed line
	// from any prompt / banner / set-x output the shell may emit. An
	// interactive PTY echoes the raw input *and* the shell's readline
	// prints it back, both with the literal `${ARGV0}` text. Only the
	// executed output produces a `<S>…<E>` block free of `$`, so wait
	// for that to appear before reading the last block.
	require.NoError(t, term.SendInput([]byte("echo \"<S>${ARGV0}<E>\""+testutil.TestShellEnter())), "SendInput")

	executedBlock := func(s string) (between string, ok bool) {
		rest := s
		for {
			i := strings.Index(rest, "<S>")
			if i == -1 {
				return between, ok
			}
			rest = rest[i+len("<S>"):]
			j := strings.Index(rest, "<E>")
			if j == -1 {
				return between, ok
			}
			candidate := rest[:j]
			if !strings.Contains(candidate, "$") {
				between = candidate
				ok = true
			}
			rest = rest[j+len("<E>"):]
		}
	}

	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := executedBlock(string(output))
		return ok
	}, "expected executed echo output (a <S>…<E> block without `$`)")

	mu.Lock()
	got := string(output)
	mu.Unlock()
	// After the scrub: ARGV0 is unset → echo prints "<S><E>".
	// Without the scrub: ARGV0 leaks → echo prints "<S>leapmux-…AppImage<E>".
	between, ok := executedBlock(got)
	require.True(t, ok, "no executed-output sentinel in PTY buffer: %q", got)
	assert.Empty(t, between, "ARGV0 should be scrubbed inside an AppImage launch; leaked %q", between)
}

func TestTerminal_Resize(t *testing.T) {
	term, err := Start(context.Background(), Options{
		ID:         "test-resize",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, quartz.NewReal(), func(Output) {})
	require.NoError(t, err, "Start")
	defer func() {
		term.Stop()
		term.Wait()
	}()

	assert.NoError(t, term.Resize(120, 40), "Resize")
}

func TestTerminal_SendInputAfterStop(t *testing.T) {
	term, err := Start(context.Background(), Options{
		ID:         "test-stopped",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, quartz.NewReal(), func(Output) {})
	require.NoError(t, err, "Start")

	term.Stop()
	term.Wait()

	assert.Error(t, term.SendInput([]byte("echo fail"+testutil.TestShellEnter())), "expected error sending input after stop")
}

// TestTerminal_StopAfterANaturalExitIsSafe pins the second teardown of a pty
// this worker already tore down once.
//
// A shell that exits on its own closes the child side of its pty, and the tab
// stays in the manager until the user closes it -- so the close that follows
// runs Stop on a terminal whose child side is already gone. On Windows that
// side is the pseudoconsole, whose handle go-pty does not clear, and a second
// ClosePseudoConsole closes a handle this process no longer owns.
func TestTerminal_StopAfterANaturalExitIsSafe(t *testing.T) {
	term, err := Start(context.Background(), Options{
		ID:         "test-natural-exit-stop",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, quartz.NewReal(), func(Output) {})
	require.NoError(t, err, "Start")
	t.Cleanup(term.Stop)

	require.NoError(t, term.SendInput([]byte("exit"+testutil.TestShellEnter())), "SendInput")
	term.Wait()
	select {
	case <-term.readDoneCh:
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the reader never ended after the shell exited on its own")
	}

	assert.NotPanics(t, func() {
		term.Stop()
		term.Stop()
	}, "a close after a natural exit tore the pty down a second time")
	assert.True(t, term.IsExited())
}

func TestTerminal_SendInputSkipsEmptyData(t *testing.T) {
	t.Parallel()

	ptmx := &writeCountingPTY{}
	term := &Terminal{ptmx: ptmx}

	assert.NoError(t, term.SendInput(nil))
	assert.Zero(t, ptmx.writes.Load(), "empty input must not enter the PTY write path")
}

// TestTerminal_ResizeRacingANaturalExitIsSafe drives the window the pty lock
// exists for.
//
// A shell that exits on its own tears its pty down from waitForExit, and that
// path holds neither t.mu nor the `stopped` flag Resize and SendInput check --
// only Stop sets `stopped`, and a naturally-exited tab stays in the manager
// until the user closes it. So a resize the user fires as the shell ends runs
// against a pty another goroutine is closing. On Windows that is
// ClosePseudoConsole against ResizePseudoConsole on ONE raw handle, and go-pty
// takes its own mutex around that pair for exactly this reason -- which the
// per-platform close bypasses, so Terminal.ptyMu is what serializes them.
//
// WHERE IT BITES is Windows, and this says so because the test passes on Unix
// either way: there the close takes the slave and the resize takes the master,
// two different descriptors and no shared state, so even `-race` reports
// nothing with the lock removed. On the Windows CI job the same run
// drives two console APIs at one handle. Read a Unix pass as a smoke test --
// no panic, no hang, and the exit still lands -- and the Windows job as the
// assertion.
func TestTerminal_ResizeRacingANaturalExitIsSafe(t *testing.T) {
	term, err := Start(context.Background(), Options{
		ID:         "test-resize-race-natural-exit",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, quartz.NewReal(), func(Output) {})
	require.NoError(t, err, "Start")
	t.Cleanup(term.Stop)

	// Start a finite resize burst with the exit command. An unbounded burst can
	// starve a Darwin shell with SIGWINCH before it processes the command. That
	// tests signal throughput instead of the teardown race.
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			assert.NotPanics(t, func() {
				<-start
				for n := range 8 {
					_ = term.Resize(uint16(80+(n+i)%20), 24)
				}
			}, "a pty call that straddled the natural-exit teardown panicked")
		}(i)
	}

	require.NoError(t, term.SendInput([]byte("exit"+testutil.TestShellEnter())), "SendInput")
	close(start)
	term.Wait()
	wg.Wait()
	select {
	case <-term.readDoneCh:
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the reader never ended after the shell exited on its own")
	}

	assert.True(t, term.IsExited())
	// And the close that follows still runs, on a pty one of those calls may
	// have been inside.
	assert.NotPanics(t, term.Stop)
}

func TestTerminal_IsExited(t *testing.T) {
	term, err := Start(context.Background(), Options{
		ID:         "test-exited",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, quartz.NewReal(), func(Output) {})
	require.NoError(t, err, "Start")

	assert.False(t, term.IsExited(), "expected IsExited = false before stop")

	term.Stop()
	term.Wait()

	assert.True(t, term.IsExited(), "expected IsExited = true after stop")
}

func TestManager_StartAndRemove(t *testing.T) {
	m := NewManager()

	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-1",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, func(Output) {}, nil)
	require.NoError(t, err, "StartTerminal")

	assert.True(t, m.HasTerminal("tm-1"), "expected HasTerminal = true")

	// Duplicate should fail.
	err = m.StartTerminal(context.Background(), Options{
		ID:         "tm-1",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, func(Output) {}, nil)
	assert.Error(t, err, "expected error for duplicate terminal")

	// StopTerminal keeps it in the map (exited but not removed).
	m.StopTerminal("tm-1")
	assertShellEventually(t, func() bool {
		return m.IsExited("tm-1")
	}, "expected IsExited = true after StopTerminal")

	assert.True(t, m.HasTerminal("tm-1"), "expected HasTerminal = true after StopTerminal (kept in map)")

	// RemoveTerminal removes from the map.
	m.RemoveTerminal("tm-1")

	assert.False(t, m.HasTerminal("tm-1"), "expected HasTerminal = false after RemoveTerminal")
}

func TestManager_ExitedTerminalRejectsInput(t *testing.T) {
	m := NewManager()

	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-exit",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, func(Output) {}, nil)
	require.NoError(t, err, "StartTerminal")

	// Stop and wait for exit.
	m.StopTerminal("tm-exit")
	assertShellEventually(t, func() bool {
		return m.IsExited("tm-exit")
	}, "expected terminal to exit")

	// Input should fail on exited terminal.
	assert.Error(t, m.SendInput("tm-exit", terminput.Input{Data: []byte("test")}), "expected error sending input to exited terminal")

	// Resize should also fail.
	assert.Error(t, m.Resize("tm-exit", 80, 24), "expected error resizing exited terminal")

	m.RemoveTerminal("tm-exit")
}

func TestManager_ExitNotification(t *testing.T) {
	m := NewManager()
	exitCh := make(chan struct{})
	var gotID string
	var gotCode int

	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-notify",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
	}, func(Output) {}, func(id string, code int) {
		gotID = id
		gotCode = code
		close(exitCh)
	})
	require.NoError(t, err, "StartTerminal")

	m.StopTerminal("tm-notify")

	select {
	case <-exitCh:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for exit notification")
	}

	assert.Equal(t, "tm-notify", gotID, "exit notification ID")
	// Exit code from kill is typically -1 or non-zero.
	t.Logf("exit code: %d", gotCode)

	m.RemoveTerminal("tm-notify")
}

// TestInstallTerminal_ExitHandlerWaitsForTheReaderToDrain pins the order the
// exit handler depends on. That handler persists the terminal's final screen,
// and the child being reaped says nothing about the reader: readOutput runs on
// its own goroutine, and readDoneCh is the signal that it stopped writing. A
// handler that runs first snapshots a screen the reader can still grow, and a
// natural exit persists only once, so the row keeps the truncated copy.
//
// The two signals are driven by hand rather than by a real shell, so the order
// is asserted rather than raced for. What ENDS a real reader is the subject of
// TestManager_NaturalExitRunsTheExitHandler; this test covers only the wait.
func TestInstallTerminal_ExitHandlerWaitsForTheReaderToDrain(t *testing.T) {
	h := newTerminalDrainHarness(t)
	const id = "tm-exit-order"

	// No PTY: only the channels installTerminal orders against.
	term := newDrainTestTerminal(id, h.clock)
	ran := make(chan struct{})
	h.manager.installTerminal(id, term, func(string, int) {
		shell := h.manager.ShellStatus(id)
		assert.NotEmpty(t, shell.InstanceID)
		assert.False(t, shell.OutputSettled)
		h.manager.MarkExitOutputSettled(id, "other")
		assert.False(t, h.manager.ShellStatus(id).OutputSettled)
		h.manager.MarkExitOutputSettled(id, shell.InstanceID)
		assert.True(t, h.manager.ShellStatus(id).OutputSettled)
		close(ran)
	},
		func(TerminalMeta) TerminalMeta { return TerminalMeta{} })

	// waitForExit reaps the child. The handler first waits for the child side to close.
	close(term.exitCh)
	assert.False(t, h.manager.ShellStatus(id).OutputSettled)
	call := h.childTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	select {
	case <-ran:
		require.FailNow(t, "the exit handler ran before the child side closed")
	default:
	}

	close(term.childSideClosedCh)
	h.childStop.MustWait(h.ctx).MustRelease(h.ctx)
	call = h.drainTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	select {
	case <-ran:
		require.Fail(t, "the exit handler ran while the reader could still write the screen it persists")
	default:
	}

	close(term.readDoneCh)
	h.drainStop.MustWait(h.ctx).MustRelease(h.ctx)
	select {
	case <-ran:
	case <-h.ctx.Done():
		require.Fail(t, "the exit handler never ran after the reader drained")
	}
	h.manager.WaitForExit(id)
	h.assertStagesArmed(t, 1, 1, "both completed stages must stop their timers")
}

// TestInstallTerminal_ExitHandlerGivesUpOnAReaderThatNeverDrains pins the limit
// on that wait. A tty can outlive the kill group that this worker can reach --
// a setsid descendant that inherited it keeps every descriptor for it open --
// and the reader for such a pty never returns. The handler is the only persist
// a natural exit performs, so waiting for ever would lose the exit code and the
// screen outright. A screen one chunk short is the better answer.
func TestInstallTerminal_ExitHandlerGivesUpOnAReaderThatNeverDrains(t *testing.T) {
	h := newTerminalDrainHarness(t)
	const id = "tm-exit-stuck-reader"

	term := newDrainTestTerminal(id, h.clock)
	ran := make(chan struct{})
	h.manager.installTerminal(id, term, func(string, int) {
		shell := h.manager.ShellStatus(id)
		assert.NotEmpty(t, shell.InstanceID)
		assert.False(t, shell.OutputSettled)
		h.manager.MarkExitOutputSettled(id, "other")
		assert.False(t, h.manager.ShellStatus(id).OutputSettled)
		h.manager.MarkExitOutputSettled(id, shell.InstanceID)
		assert.True(t, h.manager.ShellStatus(id).OutputSettled)
		close(ran)
	},
		func(TerminalMeta) TerminalMeta { return TerminalMeta{} })

	// waitForExit reaps the child, the child side closes, and the reader never finishes.
	close(term.exitCh)
	assert.False(t, h.manager.ShellStatus(id).OutputSettled)
	call := h.childTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	close(term.childSideClosedCh)
	h.childStop.MustWait(h.ctx).MustRelease(h.ctx)
	call = h.drainTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	advance := h.clock.Advance(defaultReadDrainGrace)
	h.drainStop.MustWait(h.ctx).MustRelease(h.ctx)
	advance.MustWait(h.ctx)
	select {
	case <-ran:
	case <-h.ctx.Done():
		require.Fail(t, "the exit handler never ran for a reader that never drained")
	}
	h.manager.WaitForExit(id)
	h.assertStagesArmed(t, 1, 1, "the expired drain timer must leave no event")
}

func TestInstallTerminal_ExitHandlerAbsent(t *testing.T) {
	t.Parallel()
	m := NewManager()
	term := newDrainTestTerminal("no-handler", testutil.NewQuartzMock(t))
	m.installTerminal(term.id, term, nil, func(TerminalMeta) TerminalMeta { return TerminalMeta{} })
	id := m.ShellStatus(term.id).InstanceID
	m.MarkExitOutputSettled(term.id, id)
	assert.False(t, m.ShellStatus(term.id).OutputSettled)
	close(term.exitCh)
	close(term.childSideClosedCh)
	close(term.readDoneCh)
	m.WaitForExit(term.id)
	assert.True(t, m.ShellStatus(term.id).OutputSettled)
	assert.Equal(t, id, m.ShellStatus(term.id).InstanceID)
}

// TestInstallTerminal_TheGraceStartsAtTheChildSideClose pins WHERE the drain
// grace begins, which is the difference between the grace measuring what its
// own comment claims and measuring something else entirely.
//
// waitForExit closes exitCh FIRST and the child side of the pty after it, and
// installTerminal's goroutine wakes on exitCh. On Windows the close between the
// two blocks until the console host flushes -- so a grace started at the exit
// would spend itself on that flush and give up before the reader was ever
// scheduled, losing the shell's last output on the one platform this whole path
// exists for.
func TestInstallTerminal_TheGraceStartsAtTheChildSideClose(t *testing.T) {
	h := newTerminalDrainHarness(t)
	const id = "tm-exit-late-child-close"

	term := newDrainTestTerminal(id, h.clock)
	drained := make(chan bool, 1)
	h.manager.installTerminal(id, term, func(string, int) { drained <- readerEnded(h.manager, id) },
		func(TerminalMeta) TerminalMeta { return TerminalMeta{} })

	// waitForExit reaps the child. The close that ends the reader takes a while --
	// stand in for the console-host flush.
	close(term.exitCh)
	call := h.childTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	h.clock.Advance(defaultReadDrainGrace - 1).MustWait(h.ctx)
	close(term.childSideClosedCh)
	h.childStop.MustWait(h.ctx).MustRelease(h.ctx)
	call = h.drainTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)

	// The second stage receives a full grace period from its own start.
	h.clock.Advance(defaultReadDrainGrace - 1).MustWait(h.ctx)
	select {
	case <-drained:
		require.FailNow(t, "the first stage consumed the reader-drain grace")
	default:
	}
	close(term.readDoneCh)
	h.drainStop.MustWait(h.ctx).MustRelease(h.ctx)

	select {
	case ok := <-drained:
		assert.True(t, ok,
			"the flush before the child-side close spent the reader's own grace; the two need separate budgets")
	case <-h.ctx.Done():
		require.Fail(t, "the exit handler never ran")
	}
	h.manager.WaitForExit(id)
	h.assertStagesArmed(t, 1, 1, "both stage timers must stop after early completion")
}

func TestInstallTerminal_ExitHandlerGivesUpWhenChildSideNeverCloses(t *testing.T) {
	h := newTerminalDrainHarness(t)
	const id = "tm-exit-stuck-child-close"
	term := newDrainTestTerminal(id, h.clock)
	ran := make(chan struct{})
	h.manager.installTerminal(id, term, func(string, int) { close(ran) },
		func(TerminalMeta) TerminalMeta { return TerminalMeta{} })

	close(term.exitCh)
	call := h.childTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	advance := h.clock.Advance(defaultReadDrainGrace)
	h.childStop.MustWait(h.ctx).MustRelease(h.ctx)
	advance.MustWait(h.ctx)
	select {
	case <-ran:
	case <-h.ctx.Done():
		require.FailNow(t, "the exit handler waited past the child-close grace")
	}
	h.manager.WaitForExit(id)
	h.assertStagesArmed(t, 1, 0, "the expired child-close timer must leave no event")
}

func TestInstallTerminal_EarlyReaderCompletionSkipsDrainStage(t *testing.T) {
	h := newTerminalDrainHarness(t)
	const id = "tm-exit-reader-already-done"
	term := newDrainTestTerminal(id, h.clock)
	ran := make(chan struct{})
	h.manager.installTerminal(id, term, func(string, int) { close(ran) },
		func(TerminalMeta) TerminalMeta { return TerminalMeta{} })

	close(term.exitCh)
	call := h.childTimer.MustWait(h.ctx)
	assert.Equal(t, defaultReadDrainGrace, call.Duration)
	call.MustRelease(h.ctx)
	close(term.readDoneCh)
	h.childStop.MustWait(h.ctx).MustRelease(h.ctx)
	select {
	case <-ran:
	case <-h.ctx.Done():
		require.FailNow(t, "the exit handler did not observe the completed reader")
	}
	h.manager.WaitForExit(id)
	h.assertStagesArmed(t, 1, 0, "early reader completion must stop the child-close timer")
}

// readerEnded reports whether the terminal's read goroutine returned. It
// reaches into the manager because the drain signal is what the assertion is
// about and no exported call answers it without blocking.
func readerEnded(m *Manager, id string) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(id)
	m.mu.RUnlock()
	if !ok {
		return false
	}
	select {
	case <-t.readDoneCh:
		return true
	default:
		return false
	}
}

// TestManager_NaturalExitRunsTheExitHandler pins that a shell which exits on
// its own reaches the exit handler, carrying the output it wrote last, with no
// caller stopping the terminal first.
//
// Nothing about the child ends the reader. This process holds the child side of
// the pty open for the pty's whole life -- go-pty's slave descriptor on Unix,
// the pseudoconsole on Windows -- and a master read ends only when the last
// descriptor for the tty is gone, so the reaped shell leaves the reader blocked
// on a pty that can never produce another byte. waitForExit closing that side
// is what ends it. Darwin is the one platform that hides the defect, because it
// revokes the tty when the session leader exits.
func TestManager_NaturalExitRunsTheExitHandler(t *testing.T) {
	// A Quartz mock this test NEVER advances, so neither drain stage can expire.
	// That makes the give-up path unreachable. Reaching the exit handler at all
	// is therefore the proof that the child-side close ended the reader. The
	// defect this test covers now fails as the deadline below. The shell and its
	// pty are real, so nothing else here is mocked.
	//
	// The production grace is 2s, and a real timer would decide this test on a
	// loaded runner rather than on the code. That is why the test used to raise
	// the grace by hand. TestInstallTerminal_ExitHandlerGivesUpOnAReaderThatNeverDrains
	// asserts the exact grace each stage arms.
	m := NewManager(WithClock(testutil.NewQuartzMock(t)))
	const id = "tm-natural-exit"
	const marker = "natural_exit_marker"
	const lastMarker = "natural_exit_last_write"

	type exitReport struct {
		code   int
		screen []byte
	}
	exited := make(chan exitReport, 1)
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       200,
		Rows:       24,
	}, func(Output) {}, func(tid string, code int) {
		// Snapshot the way the service's exit handler does: this is the only
		// persist a natural exit performs, so what is on the screen HERE is
		// what the tab keeps.
		screen, _, _, _ := m.ScreenSnapshotSince(tid, 0)
		exited <- exitReport{code: code, screen: screen}
	}))
	t.Cleanup(func() { m.RemoveTerminal(id) })

	// Wait for an executed marker that input echo cannot contain, so the shell
	// finishes its init scripts before the exit command arrives.
	command, err := testutil.TestShellOutputCommand(marker)
	require.NoError(t, err)
	require.NoError(t, m.SendInput(id, terminput.Input{Data: []byte(command + testutil.TestShellEnter())}))
	assertShellEventually(t, func() bool {
		screen, _, _, _ := m.ScreenSnapshotSince(id, 0)
		return bytes.Contains(screen, []byte(marker))
	}, "expected the shell to execute the marker command")

	// cmd.exe under ConPTY does not propagate `exit N` to its OS exit code on
	// the GitHub runner, so ask for a bare exit there and assert only that the
	// handler ran. The persisted-code contract is covered cross-platform by the
	// service's own tests.
	exitArg := " 7"
	if runtime.GOOS == "windows" {
		exitArg = ""
	}
	// The LAST thing the shell writes, sent back to back with the exit and
	// deliberately NOT waited for. Those bytes are the ones the drain is about:
	// they can still sit unread in the pty when the child is reaped, and a
	// handler that snapshots without them persists a screen missing the last
	// thing the user saw. Two writes rather than one line, so no shell's
	// command separator (`;` against cmd.exe's `&`) gets in the way.
	lastCommand, err := testutil.TestShellOutputCommand(lastMarker)
	require.NoError(t, err)
	require.NoError(t, m.SendInput(id, terminput.Input{Data: []byte(lastCommand + testutil.TestShellEnter())}))
	require.NoError(t, m.SendInput(id, terminput.Input{Data: []byte("exit" + exitArg + testutil.TestShellEnter())}))

	var got exitReport
	select {
	case got = <-exited:
	case <-time.After(30 * time.Second):
		require.Fail(t, "the exit handler never ran for a shell that exited on its own; "+
			"no grace can expire on this clock, so the reader never ended")
	}

	if runtime.GOOS != "windows" {
		assert.Equal(t, 7, got.code, "the handler must carry the shell's own exit code")
		// The drain is what puts these here: the shell wrote them before it
		// exited, and the handler snapshots after the reader applied them.
		assert.Contains(t, string(got.screen), marker,
			"the screen the handler persists must carry the shell's output")
		assert.Contains(t, string(got.screen), lastMarker,
			"the shell's LAST write was lost; the handler snapshotted before the reader applied it")
	}

	// The child side of the pty is closed twice on this path: once by the
	// natural exit above, once by this close. On Windows an unguarded second
	// close would close a pseudoconsole handle this process no longer owns.
	m.RemoveTerminal(id)
}

func TestManager_StopAll(t *testing.T) {
	m := NewManager()

	for _, id := range []string{"a", "b"} {
		err := m.StartTerminal(context.Background(), Options{
			ID:         id,
			Shell:      testutil.TestShell(),
			WorkingDir: t.TempDir(),
		}, func(Output) {}, nil)
		require.NoError(t, err, "StartTerminal(%s)", id)
	}

	m.HangUpAll(0)

	// HangUpAll joins every shell it hung up, and keeps the map (the exit
	// handler decides what the row says), so the terminals read exited at the
	// return.
	entries := m.ListByIDs([]string{"a", "b"})
	require.Len(t, entries, 2)
	for _, entry := range entries {
		assert.True(t, entry.Exited, "terminal %s must be exited after HangUpAll", entry.ID)
	}
}

func TestManager_StopUnknown(t *testing.T) {
	m := NewManager()
	// Should not panic.
	m.StopTerminal("nonexistent")
	m.RemoveTerminal("nonexistent")
}

func TestManager_SendInput_UnknownTerminal(t *testing.T) {
	m := NewManager()
	err := m.SendInput("nonexistent", terminput.Input{Data: []byte("hello")})
	assert.Error(t, err, "expected error for unknown terminal")
	assert.ErrorIs(t, err, ErrTerminalNotFound, "error should wrap ErrTerminalNotFound")
}

func TestManager_Resize_UnknownTerminal(t *testing.T) {
	m := NewManager()
	err := m.Resize("nonexistent", 80, 24)
	assert.Error(t, err, "expected error for unknown terminal")
	assert.ErrorIs(t, err, ErrTerminalNotFound, "error should wrap ErrTerminalNotFound")
}

func TestManager_Resize_SameDimensions(t *testing.T) {
	m := NewManager()
	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-resize-noop",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil)
	require.NoError(t, err)
	defer m.HangUpAll(0)

	// Resize to same dimensions should be a no-op (no spurious SIGWINCH).
	assert.NoError(t, m.Resize("tm-resize-noop", 80, 24))

	// Resize to different dimensions should succeed.
	assert.NoError(t, m.Resize("tm-resize-noop", 120, 40))

	// Resize to same (new) dimensions should be a no-op again.
	assert.NoError(t, m.Resize("tm-resize-noop", 120, 40))
}

func TestManager_ScreenSnapshotSince(t *testing.T) {
	m := NewManager()
	var mu sync.Mutex
	var output []byte

	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-snap",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		output = append(output, data...)
		mu.Unlock()
	}, nil)
	require.NoError(t, err, "StartTerminal")
	require.True(t, m.AppendOutput("tm-snap", []byte(conPTYStyleModeBytes)))

	// Send a command to produce output.
	require.NoError(t, m.SendInput("tm-snap", terminput.Input{Data: []byte("echo snapshot_test" + testutil.TestShellEnter())}), "SendInput")

	// Wait for the output to arrive.
	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(string(output), "snapshot_test")
	}, "expected output to contain 'snapshot_test'")

	// Verify a cold subscribe (afterOffset=0) returns the retained bytes
	// and a matching offset. The shell stays live, so assert only what a
	// single atomic read of the buffer states — a second read could see
	// more bytes.
	snap, offset, isSnap, ok := m.ScreenSnapshotSince("tm-snap", 0)
	assert.True(t, ok, "expected ok = true for tracked terminal")
	assert.NotEmpty(t, snap, "expected non-empty screen snapshot")
	assert.Contains(t, string(snap), "snapshot_test", "snapshot should contain the echoed text")
	assert.True(t, isSnap, "afterOffset 0 is a forced resync, not an incremental delta")
	require.Less(t, offset, int64(screenBufferSize), "test output must stay inside the ring")
	// The snapshot is the tracker's synthesized mode prefix followed by
	// the retained PTY bytes, and the offset counts those PTY bytes
	// alone. So the snapshot is strictly LONGER than the offset once any
	// sticky mode is set — cmd.exe sets a window title and hides the
	// cursor at startup, /bin/sh sets neither, and the injection above
	// makes the case identical on both. Equating len(snap) with the
	// offset asserts an empty prefix, which is what broke on Windows;
	// inflating the offset by the prefix breaks this too, in the other
	// direction.
	assert.Greater(t, int64(len(snap)), offset,
		"the injected mode bytes must produce a restore prefix on top of the counted bytes")

	m.StopTerminal("tm-snap")
	assertShellEventually(t, func() bool {
		return m.IsExited("tm-snap")
	}, "expected terminal to exit")
	m.RemoveTerminal("tm-snap")
}

func TestManager_ScreenSnapshotSince_UnknownTerminal(t *testing.T) {
	m := NewManager()
	snap, offset, isSnap, ok := m.ScreenSnapshotSince("nonexistent", 0)
	assert.Nil(t, snap, "expected nil snapshot for unknown terminal")
	assert.Zero(t, offset, "expected zero offset for unknown terminal")
	assert.False(t, isSnap)
	assert.False(t, ok, "expected ok = false for unknown terminal")
}

func TestManager_ScreenSnapshotSince_TrackedWithZeroBufferedBytes(t *testing.T) {
	t.Parallel()
	m := NewManager()
	const id = "tm-empty-live"
	term := newDrainTestTerminal(id, testutil.NewQuartzMock(t))
	m.mu.Lock()
	m.current[id] = &terminalRegistration{id: id, terminal: term, done: make(chan struct{})}
	m.mu.Unlock()

	data, endOffset, isSnapshot, ok := m.ScreenSnapshotSince(id, 0)
	assert.Nil(t, data)
	assert.Zero(t, endOffset)
	assert.False(t, isSnapshot)
	assert.True(t, ok, "a tracked terminal with zero buffered bytes must report ok=true")
}

// TestManager_SnapshotAfterExit: after the shell exits, the Terminal
// stays in the Manager until RemoveTerminal is called, so snapshots must
// continue to return the final screen state + offset. The exit notice
// is appended to the buffer on exit by the service layer, and
// subscribers that reconnect need those bytes.
func TestManager_SnapshotAfterExit(t *testing.T) {
	m := NewManager()
	var mu sync.Mutex
	var output []byte
	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-exit",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		output = append(output, data...)
		mu.Unlock()
	}, nil)
	require.NoError(t, err)

	require.NoError(t, m.SendInput("tm-exit", terminput.Input{Data: []byte("echo before_exit" + testutil.TestShellEnter())}))
	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(string(output), "before_exit")
	}, "expected output before exit")

	// Freeze the PTY, THEN inject the mode bytes. After the freeze the
	// test goroutine is the only writer, so the handler receives the
	// injection last and `output` holds the byte stream in buffer order.
	// Injecting while the shell still runs would leave that order to a
	// race: the ring write and the handler call are not one atomic step.
	testutil.FreezeTerminalOutput(t, m, "tm-exit")
	require.True(t, m.IsExited("tm-exit"), "expected terminal to exit")
	require.True(t, m.AppendOutput("tm-exit", []byte(conPTYStyleModeBytes)))

	mu.Lock()
	seen := append([]byte(nil), output...)
	mu.Unlock()

	// Snapshot must still work between exit and RemoveTerminal; this is
	// the window where a reconnecting client asks for the final screen.
	snap, offset, _, ok := m.ScreenSnapshotSince("tm-exit", 0)
	require.True(t, ok)
	assert.NotEmpty(t, snap, "post-exit snapshot must be retained until RemoveTerminal")
	assert.Contains(t, string(snap), "before_exit")
	require.Less(t, offset, int64(screenBufferSize), "test output must stay inside the ring")
	// Nothing writes any more, so the counts are exact: the offset counts
	// every byte of the stream — the shell's output and the injection —
	// and the snapshot puts only the synthesized restore prefix in front
	// of them.
	assert.Equal(t, int64(len(seen)), offset,
		"offset counts stream bytes only, never the synthesized mode prefix")
	assert.True(t, bytes.HasSuffix(snap, seen),
		"snapshot must end with every retained stream byte")
	assert.Greater(t, int64(len(snap)), offset,
		"the injected mode bytes must produce a restore prefix on top of the counted bytes")

	// SnapshotSince(offset) must also return empty (caught up) even after exit.
	data, endOffset, isSnap, ok := m.ScreenSnapshotSince("tm-exit", offset)
	assert.True(t, ok)
	assert.Empty(t, data)
	assert.Equal(t, offset, endOffset)
	assert.False(t, isSnap)

	m.RemoveTerminal("tm-exit")

	// After removal, the entry is gone and snapshots return zero-value with ok=false.
	gone, goneOffset, goneSnap, goneOK := m.ScreenSnapshotSince("tm-exit", 0)
	assert.Nil(t, gone)
	assert.Zero(t, goneOffset)
	assert.False(t, goneSnap)
	assert.False(t, goneOK)
}

// TestManager_AppendOutput_AdvancesOffset: synthetic output injected via
// AppendOutput (used for the "terminal disconnected" notice when the
// shell exits) must advance the cumulative byte counter so subscribers
// deltaing past the exit see the notice in their incremental catch-up.
func TestManager_AppendOutput_AdvancesOffset(t *testing.T) {
	m := NewManager()
	err := m.StartTerminal(context.Background(), Options{
		ID:         "tm-append",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil)
	require.NoError(t, err)
	testutil.RegisterTerminalCleanup(t, m, "tm-append")

	// Wait for the shell's initial prompt to *finish* writing before
	// capturing baseline. `/bin/sh -i -l` (and pwsh, zsh, etc.) emit
	// the prompt as several PTY chunks — hostname, working dir, $PS1,
	// trailing space — and on a loaded test host the gap between the
	// first chunk landing and the last one can exceed the
	// AssertEventually poll interval. The previous baseline-capture
	// triggered on the first non-zero offset, so any chunk arriving
	// after baseline but before AppendOutput inflated the delta by
	// the prompt remainder and tripped the assertion below.
	//
	// Probing two samples 50ms apart and only accepting when they
	// agree pins baseline to a quiescent terminal; an interactive
	// shell only writes again in response to stdin we never send.
	var baseline int64
	assertShellEventually(t, func() bool {
		_, off1, _, _ := m.ScreenSnapshotSince("tm-append", 0)
		if off1 == 0 {
			return false
		}
		time.Sleep(50 * time.Millisecond)
		_, off2, _, _ := m.ScreenSnapshotSince("tm-append", 0)
		if off1 != off2 {
			return false
		}
		baseline = off2
		return true
	}, "shell prompt settled")

	notice := []byte("\r\n[terminal disconnected]\r\n")
	require.True(t, m.AppendOutput("tm-append", notice))

	_, afterAppend, _, _ := m.ScreenSnapshotSince("tm-append", 0)
	assert.Equal(t, baseline+int64(len(notice)), afterAppend,
		"AppendOutput must advance the cumulative byte counter by len(data)")

	// A subscriber at `baseline` must receive exactly the appended bytes
	// as an incremental delta — the catch-up contract for the disconnect
	// notice.
	data, endOffset, isSnap, ok := m.ScreenSnapshotSince("tm-append", baseline)
	assert.True(t, ok)
	assert.Equal(t, notice, data)
	assert.Equal(t, afterAppend, endOffset)
	assert.False(t, isSnap)
}

// TestManager_ScreenSnapshotSince_ModePrefixOnFallenBehind: the manager
// wrapper must propagate the mode-restore prefix produced inside the
// ScreenBuffer when a subscriber has fallen out of the retained ring.
// Tests the seam between Manager and Terminal — easy to break by
// swapping the ScreenSnapshotSince implementation.
func TestManager_ScreenSnapshotSince_ModePrefixOnFallenBehind(t *testing.T) {
	m := newTestManagerWithTerminal(t, Options{
		ID:         "tm-prefix",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	})
	pushAltScreenPastRing(t, m, "tm-prefix")

	data, _, isSnap, ok := m.ScreenSnapshotSince("tm-prefix", 0)
	require.True(t, ok)
	require.True(t, isSnap, "fallen-behind subscriber must get a snapshot")
	require.GreaterOrEqual(t, len(data), len("\x1b[?1049h"))
	assert.Equal(t, []byte("\x1b[?1049h"), data[:len("\x1b[?1049h")],
		"manager.ScreenSnapshotSince must propagate the alt-screen restore prefix")
}

// TestManager_ScreenSnapshot_PrefixesPersistedScreen: ScreenSnapshot is
// the entry point for the DB-persistence and ListTerminals paths. The
// prefix MUST appear here too, otherwise alt-screen state is lost
// across worker restarts even when the bug-fix landed for resubscribe.
func TestManager_ScreenSnapshot_PrefixesPersistedScreen(t *testing.T) {
	m := newTestManagerWithTerminal(t, Options{
		ID:         "tm-snapshot",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	})
	pushAltScreenPastRing(t, m, "tm-snapshot")

	snap, ok := m.SnapshotTerminal("tm-snapshot")
	require.True(t, ok)
	require.GreaterOrEqual(t, len(snap.Screen), len("\x1b[?1049h"))
	assert.Equal(t, []byte("\x1b[?1049h"), snap.Screen[:len("\x1b[?1049h")],
		"SnapshotTerminal must include the mode-restore prefix so DB-persisted screens survive worker restarts")
}

// newTestManagerWithTerminal starts a Manager + one terminal and wires
// up the standard cleanup so callers don't repeat the StartTerminal +
// t.Cleanup boilerplate. The Options are passed through verbatim (so
// callers can vary Cols / Rows).
func newTestManagerWithTerminal(t *testing.T, opts Options) *Manager {
	t.Helper()
	id := opts.ID
	m := NewManager()
	err := m.StartTerminal(context.Background(), opts, func(Output) {}, nil)
	require.NoError(t, err)
	testutil.RegisterTerminalCleanup(t, m, id)
	return m
}

// pushAltScreenPastRing injects the alt-screen toggle and then enough
// filler bytes to overwrite the retained ring, so a subsequent snapshot
// must reach for the modeTracker prefix to recover alt-screen state.
// AppendOutput goes through the same Write path as live PTY output, so
// the tracker observes the toggle exactly as it would in production.
func pushAltScreenPastRing(t *testing.T, m *Manager, id string) {
	t.Helper()
	require.True(t, m.AppendOutput(id, []byte("\x1b[?1049h")))
	require.True(t, m.AppendOutput(id, ringOverflowFiller()))
}

// TestTerminal_AppendOutputCannotOvertakeLiveOutput reproduces the pair
// of writers the shutdown sweep creates: broadcastTerminalsDisconnected
// appends the disconnect notice to terminals whose PTY it does NOT stop,
// so that AppendOutput runs while the reader goroutine still delivers
// shell output. Both reach the handler through wrappedOutput, and a
// watcher drops any chunk whose range sits below the offset it already
// holds — so an out-of-order delivery loses those bytes from the screen
// until the next full resync.
func TestTerminal_AppendOutputCannotOvertakeLiveOutput(t *testing.T) {
	notice := []byte("\r\n\r\n[Worker disconnected]\r\n")
	var (
		mu          sync.Mutex
		last        int64
		wrong       []int64
		shellChunks int
	)
	term, err := Start(context.Background(), Options{
		ID:         "t-order",
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, quartz.NewReal(), func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data
		endOffset := observation.EndOffset

		mu.Lock()
		defer mu.Unlock()
		if !bytes.Equal(data, notice) {
			shellChunks++
		}
		if endOffset < last {
			wrong = append(wrong, endOffset)
			return
		}
		last = endOffset
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		term.Stop()
		term.Wait()
		<-term.readDoneCh
	})

	// Flood the PTY the way a build or a `tail -f` would, then inject the
	// notices while the reader delivers it. Both the start and the end of
	// the injection are tied to the reader's own progress, so the overlap
	// that this test is about does not depend on the scheduler: the
	// injectors keep going until several more PTY chunks have landed
	// among them. 200000 lines outlast that by far.
	require.NoError(t, term.SendInput([]byte("seq 1 200000"+testutil.TestShellEnter())))
	chunksSeen := func() int {
		mu.Lock()
		defer mu.Unlock()
		return shellChunks
	}
	assertShellEventually(t, func() bool { return chunksSeen() > 0 },
		"expected the shell to start producing output")

	const injectors, maxPerInjector, overlapChunks = 8, 500, 5
	target := chunksSeen() + overlapChunks
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range injectors {
		wg.Go(func() {
			for range maxPerInjector {
				select {
				case <-stop:
					return
				default:
				}
				term.AppendOutput(notice)
			}
		})
	}
	assertShellEventually(t, func() bool { return chunksSeen() >= target },
		"expected PTY chunks to land while the notices were going in")
	close(stop)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, wrong,
		"a watcher would receive these offsets after a higher one and drop the bytes")
}

// conPTYStyleModeBytes is what cmd.exe under ConPTY writes soon after it
// starts: a window-title OSC and a cursor hide. A test that injects them
// leaves the modeTracker non-default, so its snapshots carry a restore
// prefix on every platform, exactly as they do on a Windows runner. The
// POSIX test shell (/bin/sh) sets no sticky mode at all, so without the
// injection a Linux or macOS run only ever sees the empty-prefix case
// and cannot catch a regression in the prefix-versus-offset arithmetic.
const conPTYStyleModeBytes = "\x1b]0;leapmux test\x07\x1b[?25l"

func TestManager_IsExited_UnknownTerminal(t *testing.T) {
	m := NewManager()
	assert.False(t, m.IsExited("nonexistent"), "expected IsExited = false for unknown terminal")
}

func TestManager_HasTerminal_UnknownTerminal(t *testing.T) {
	m := NewManager()
	assert.False(t, m.HasTerminal("nonexistent"), "expected HasTerminal = false for unknown terminal")
}

// newTestDB creates an in-memory SQLite database with migrations applied.
func newTestDB(t *testing.T) *db.Queries {
	t.Helper()
	sqlDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err, "open in-memory DB")
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(context.Background(), sqlDB), "migrate DB")
	return db.New(sqlDB)
}

func TestSnapshotTerminal(t *testing.T) {
	m := NewManager()
	var mu sync.Mutex
	var output []byte

	termID := "tm-snap-single"

	err := m.StartTerminal(context.Background(), Options{
		ID:         termID,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		output = append(output, data...)
		mu.Unlock()
	}, nil)
	require.NoError(t, err, "StartTerminal")

	require.NoError(t, m.SendInput(termID, terminput.Input{Data: []byte("echo snapshot_single" + testutil.TestShellEnter())}), "SendInput")
	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(string(output), "snapshot_single")
	}, "expected output to contain 'snapshot_single'")

	snap, ok := m.SnapshotTerminal(termID)
	require.True(t, ok, "SnapshotTerminal should return ok=true")
	assert.Equal(t, uint32(80), snap.Cols)
	assert.Equal(t, uint32(24), snap.Rows)
	assert.Contains(t, string(snap.Screen), "snapshot_single")

	// Unknown terminal returns ok=false.
	_, ok = m.SnapshotTerminal("nonexistent")
	assert.False(t, ok, "SnapshotTerminal should return ok=false for unknown terminal")

	m.HangUpAll(0)
}

func TestUpsertAndGetTerminal(t *testing.T) {
	ctx := context.Background()
	queries := newTestDB(t)

	termID := "tm-db"

	// Upsert a terminal. The table has no workspace_id column.
	screenData := []byte("hello terminal")
	require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         termID,
		WorkingDir: "/tmp",
		Cols:       120,
		Rows:       40,
		Screen:     screenData,
	}), "UpsertTerminal")

	// Get it back.
	row, err := queries.GetTerminal(ctx, termID)
	require.NoError(t, err, "GetTerminal")
	assert.Equal(t, termID, row.ID)
	assert.Equal(t, "/tmp", row.WorkingDir)
	assert.Equal(t, int64(120), row.Cols)
	assert.Equal(t, int64(40), row.Rows)
	assert.Equal(t, screenData, row.Screen)

	// Soft-delete and verify closed_at is set.
	require.NoError(t, closeErr(queries.CloseTerminal(ctx, termID)), "CloseTerminal")
	row, err = queries.GetTerminal(ctx, termID)
	require.NoError(t, err, "GetTerminal after close")
	assert.True(t, row.ClosedAt.Valid, "closed_at should be set")
}

func TestUpdateTitle(t *testing.T) {
	m := NewManager()

	termID := "tm-title"
	err := m.StartTerminal(context.Background(), Options{
		ID:         termID,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil)
	require.NoError(t, err)

	// Initially empty title via ListByIDs.
	entries := m.ListByIDs([]string{termID})
	require.Len(t, entries, 1)
	assert.Equal(t, "", entries[0].Meta.Title)

	// Update title.
	assert.True(t, m.UpdateTitle(termID, "my terminal"))
	entries = m.ListByIDs([]string{termID})
	require.Len(t, entries, 1)
	assert.Equal(t, "my terminal", entries[0].Meta.Title)

	// Unknown terminal returns false: nothing holds the title yet. The value is
	// kept and applied if that id is installed later.
	assert.False(t, m.UpdateTitle("nonexistent", "nope"))

	// THE CLEAN LIVES HERE, so no writer can put a control character or a
	// bidirectional override in a tab label. The rename RPC cleaned its own
	// title and the post-spawn absorb did not, and the manager's title is what
	// ListTerminals reports while a terminal is live.
	assert.True(t, m.UpdateTitle(termID, "safe\u202ereversed\x00"))
	entries = m.ListByIDs([]string{termID})
	require.Len(t, entries, 1)
	assert.Equal(t, "safereversed", entries[0].Meta.Title)

	// A title that cleans to nothing leaves the stored one alone, the same
	// answer the rename RPC gives: writing "" leaves the tab with no name.
	assert.False(t, m.UpdateTitle(termID, "  \u200b\ufeff  "))
	entries = m.ListByIDs([]string{termID})
	require.Len(t, entries, 1)
	assert.Equal(t, "safereversed", entries[0].Meta.Title, "an empty clean must not blank the tab")

	m.HangUpAll(0)
}

// A rename that lands before the shell is registered has to be the title the
// shell is installed with. StartTerminal publishes that title as soon as it
// registers the shell, which is before it returns, and ListTerminals reads it
// from that moment. Installing opts.Title instead puts the launch name back
// for the whole window until the caller copies the saved title.
func TestStartTerminal_InstallsATitleUpdatedBeforeTheShellExists(t *testing.T) {
	t.Parallel()

	// TempDir's cleanup is registered first, so HangUpAll runs before the
	// directory is removed. The other order fails on Windows: cmd.exe still
	// has the directory open when RemoveAll runs.
	dir := t.TempDir()
	m := NewManager()
	t.Cleanup(func() { m.HangUpAll(0) })

	const renamed = "tm-renamed-before-install"
	require.False(t, m.UpdateTitle(renamed, "First"))
	require.False(t, m.UpdateTitle(renamed, "Quake Renamed"))
	require.False(t, m.UpdateTitle(renamed, " \u200b\ufeff "), "an empty clean must not forget the remembered title")
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID: renamed, Shell: testutil.TestShell(), WorkingDir: dir,
		Title: "Terminal Knox", Cols: 80, Rows: 24,
	}, func(Output) {}, nil))
	meta, ok := m.GetMeta(renamed)
	require.True(t, ok)
	assert.Equal(t, "Quake Renamed", meta.Title)
	require.True(t, m.UpdateTitle(renamed, "After install"))
	meta, ok = m.GetMeta(renamed)
	require.True(t, ok)
	assert.Equal(t, "After install", meta.Title)

	const fresh = "tm-launch-title"
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID: fresh, Shell: testutil.TestShell(), WorkingDir: dir,
		Title: "Terminal Knox", Cols: 80, Rows: 24,
	}, func(Output) {}, nil))
	meta, ok = m.GetMeta(fresh)
	require.True(t, ok)
	assert.Equal(t, "Terminal Knox", meta.Title, "a shell nobody renamed keeps the launch title")
}

func TestRemoveTerminal_DropsATitleRememberedBeforeInstall(t *testing.T) {
	t.Parallel()

	m := NewManager()
	require.False(t, m.UpdateTitle("gone", "Quake Renamed"))
	m.RemoveTerminal("gone")

	m.mu.Lock()
	_, ok := m.pendingTitles["gone"]
	m.mu.Unlock()
	assert.False(t, ok, "removing a shell that was never installed must forget its remembered title")
}

func TestUpsertTerminalTitle(t *testing.T) {
	ctx := context.Background()
	queries := newTestDB(t)

	termID := "tm-title-db"
	require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         termID,
		WorkingDir: "/tmp",
		Title:      "Terminal 1",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))

	row, err := queries.GetTerminal(ctx, termID)
	require.NoError(t, err)
	assert.Equal(t, "Terminal 1", row.Title)

	// Update title via upsert.
	require.NoError(t, queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         termID,
		WorkingDir: "/tmp",
		Title:      "My Shell",
		Cols:       80,
		Rows:       24,
		Screen:     []byte{},
	}))

	row, err = queries.GetTerminal(ctx, termID)
	require.NoError(t, err)
	assert.Equal(t, "My Shell", row.Title)
}

// resetShellCache swaps in a fresh sync.OnceValues so ListAvailableShells
// recomputes after env-var mutations.
func resetShellCache() {
	resolveShells = newShellsResolver()
}

func TestListAvailableShells_ReturnsAtLeastOne(t *testing.T) {
	resetShellCache()
	shells, _ := ListAvailableShells()
	assert.NotEmpty(t, shells, "expected at least one shell to be found")
}

func TestListAvailableShells_DefaultShellSet(t *testing.T) {
	resetShellCache()
	_, defaultShell := ListAvailableShells()
	assert.NotEmpty(t, defaultShell, "expected default shell to be non-empty")
}

func TestListAvailableShells_DefaultShellFirst(t *testing.T) {
	resetShellCache()
	shells, defaultShell := ListAvailableShells()
	require.NotEmpty(t, shells, "expected at least one shell")
	assert.Equal(t, defaultShell, shells[0], "default shell should be the first entry")
}

func TestListAvailableShells_DefaultShellFirst_NonStandardPath(t *testing.T) {
	// Simulate $SHELL pointing to a path not found by LookPath (e.g.
	// /bin/zsh vs /opt/homebrew/bin/zsh).
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "")
	t.Setenv("SHELL", "/usr/local/fake/zsh")
	resetShellCache()
	shells, defaultShell := ListAvailableShells()
	assert.Equal(t, "/usr/local/fake/zsh", defaultShell)
	require.NotEmpty(t, shells)
	assert.Equal(t, "/usr/local/fake/zsh", shells[0], "non-standard default shell should be first")
}

func TestListAvailableShells_NoDuplicateDefaultShell(t *testing.T) {
	resetShellCache()
	shells, defaultShell := ListAvailableShells()
	count := 0
	for _, s := range shells {
		if s == defaultShell {
			count++
		}
	}
	assert.Equal(t, 1, count, "default shell should appear exactly once")
}

func TestListAvailableShells_Cached(t *testing.T) {
	resetShellCache()
	shells1, default1 := ListAvailableShells()
	shells2, default2 := ListAvailableShells()
	assert.Equal(t, shells1, shells2, "cached shells should be identical")
	assert.Equal(t, default1, default2, "cached default shell should be identical")
}

func TestResolveDefaultShell_LeapMuxEnvInvalidBareName(t *testing.T) {
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "nonexistent-shell-xyz")
	t.Setenv("SHELL", "/bin/fallback-shell")
	resetShellCache()
	shell := ResolveDefaultShell()
	assert.Equal(t, "/bin/fallback-shell", shell, "should fall back to $SHELL when LEAPMUX_DEFAULT_SHELL is unresolvable")
}

func TestResolveDefaultShell_FallsBackWhenEnvUnset(t *testing.T) {
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "")
	t.Setenv("SHELL", "")
	resetShellCache()
	shell := ResolveDefaultShell()
	assert.NotEmpty(t, shell, "ResolveDefaultShell should return a shell even without $SHELL")
	assert.True(t, filepath.IsAbs(shell), "ResolveDefaultShell should return an absolute path, got %q", shell)
}

// TestRestart_PreservesScreenBufferOffset exercises the live-exit path:
// the previous *Terminal struct is still in the manager when restart
// runs, so the new spawn reuses its *ScreenBuffer (same pointer) and the
// cumulative byte counter continues across the PTY boundary.
func TestRestart_PreservesScreenBufferOffset(t *testing.T) {
	m := NewManager()
	const id = "tm-restart-preserve"
	opts := Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}

	require.NoError(t, m.StartTerminal(context.Background(), opts, func(Output) {}, nil), "StartTerminal")

	require.NoError(t, m.SendInput(id, terminput.Input{Data: []byte("echo first" + testutil.TestShellEnter())}))
	assertShellEventually(t, func() bool {
		s, _ := m.SnapshotTerminal(id)
		return strings.Contains(string(s.Screen), "first")
	}, "expected first command output")

	// Tear down the shell to mirror the post-exit state, then snapshot the
	// pre-restart cumulative offset (the value the frontend has cached as
	// its resume cursor).
	m.StopTerminal(id)
	assertShellEventually(t, func() bool { return m.IsExited(id) }, "exit")
	preTerm, _ := m.currentTerminalLocked(id)
	_, preTotal, _, _ := m.ScreenSnapshotSince(id, 0)
	require.Positive(t, preTotal, "should have written some bytes pre-restart")

	require.NoError(t, m.RestartTerminal(context.Background(), opts, 0, func(Output) {}, nil), "RestartTerminal")
	testutil.RegisterTerminalCleanup(t, m, id)

	newTerm, _ := m.currentTerminalLocked(id)
	require.NotSame(t, preTerm, newTerm, "manager should swap in a fresh *Terminal on restart")
	// The restart's new pid falls out of that swap, which is the whole reason
	// shellPID is captured in the constructor and mirrored nowhere else. This
	// fails loudly if anyone ever caches the pid in TerminalMeta or
	// TerminalEntry, where a restart path could forget to update it and the
	// descendant walk would enumerate a dead shell's recycled pid.
	assert.NotEqual(t, preTerm.ShellPID(), newTerm.ShellPID(), "a restart forks a new shell")
	assert.NotZero(t, newTerm.ShellPID())
	// Observable contract: cumulative offset doesn't regress across the
	// restart, and the retained bytes from the prior session remain
	// visible. Together these prove the ScreenBuffer was carried over —
	// without relying on a private accessor.
	postScreen, postTotal, _, _ := m.ScreenSnapshotSince(id, 0)
	assert.GreaterOrEqual(t, postTotal, preTotal,
		"cumulative byte counter must not regress across restart")
	assert.Contains(t, string(postScreen), "first",
		"retained ring contents from the prior session must survive the restart")
}

func TestRestartTerminal_ResetsStickyModes(t *testing.T) {
	t.Parallel()

	m := NewManager()
	const id = "tm-restart-reset-modes"
	opts := Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}

	require.NoError(t, m.StartTerminal(context.Background(), opts, func(Output) {}, nil), "StartTerminal")
	testutil.RegisterTerminalCleanup(t, m, id)

	// Simulate an abruptly terminated TUI that enabled alt screen, mouse
	// tracking, SGR mouse encoding, bracketed paste, and app cursor keys.
	require.True(t, m.AppendOutput(id, []byte("before\r\n\x1b[?1049h\x1b[?1000h\x1b[?1006h\x1b[?2004h\x1b[?1h")))
	m.StopTerminal(id)
	assertShellEventually(t, func() bool { return m.IsExited(id) }, "exit")

	var mu sync.Mutex
	var restartedStream []byte
	require.NoError(t, m.RestartTerminal(context.Background(), opts, 0, func(out Output) {
		mu.Lock()
		restartedStream = append(restartedStream, out.Data...)
		mu.Unlock()
	}, nil), "RestartTerminal")

	mu.Lock()
	got := string(restartedStream)
	mu.Unlock()
	assert.Contains(t, got, "\x1b[?1049l", "restart must leave alt screen when active")
	assert.Contains(t, got, "\x1b[?9;1000;1002;1003;1004;1006;1015;1016;2004;2026l", "restart must disable mouse and sticky modes")
	assert.Contains(t, got, "\x1b[!p", "restart must emit DECSTR")
	assert.Contains(t, got, "\x1b[<99u", "restart must pop Kitty keyboard flags")

	snap, _, _, ok := m.ScreenSnapshotSince(id, 0)
	require.True(t, ok)
	assert.Contains(t, string(snap), "before", "prior output must survive restart")
	assert.False(t, strings.HasPrefix(string(snap), "\x1b[?1049h"), "snapshot prefix must not re-enter alt screen")
	assert.False(t, strings.HasPrefix(string(snap), "\x1b[?1000h"), "snapshot prefix must not re-enable mouse tracking")
}

// TestRestart_NewBufferWithFallbackOffset exercises the worker-restart
// path: the prior *Terminal is gone (e.g. removed during Shutdown), so
// RestartTerminal must create a new ScreenBuffer seeded with the
// fallback offset so the frontend's cached lastOffset stays consistent.
func TestRestart_NewBufferWithFallbackOffset(t *testing.T) {
	m := NewManager()
	const id = "tm-restart-fallback"
	const fallback = int64(4096)
	opts := Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}

	require.NoError(t, m.RestartTerminal(context.Background(), opts, fallback, func(Output) {}, nil), "RestartTerminal")
	testutil.RegisterTerminalCleanup(t, m, id)

	newTerm, _ := m.currentTerminalLocked(id)
	require.NotNil(t, newTerm, "manager should have a *Terminal after restart")
	_, total, _, _ := m.ScreenSnapshotSince(id, 0)
	assert.GreaterOrEqual(t, total, fallback,
		"new screen buffer must start at >= fallback offset")
}

// TestRestart_FailsIfStillRunning rejects restarts on a live terminal:
// the previous shell hasn't exited, so accepting the restart would
// orphan it (or worse, hand two PTYs the same id).
func TestRestart_FailsIfStillRunning(t *testing.T) {
	m := NewManager()
	const id = "tm-restart-running"
	opts := Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}
	require.NoError(t, m.StartTerminal(context.Background(), opts, func(Output) {}, nil), "StartTerminal")
	testutil.RegisterTerminalCleanup(t, m, id)

	original, _ := m.currentTerminalLocked(id)
	err := m.RestartTerminal(context.Background(), opts, 0, func(Output) {}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still running")
	assert.Same(t, original, m.current[id].terminal, "failed restart must not swap out the live *Terminal")
}

// closeErr discards the affected-row count from an :execresult tab close and
// returns just the error, so tests that only need the side effect can keep using
// require.NoError. CloseAgent / CloseTerminal report that count because
// closeTabCommon uses it to tell a live close from a re-close of an
// already-closed row.
func closeErr(_ sql.Result, err error) error { return err }

type observedResizePTY struct {
	pty.Pty
	mu          sync.Mutex
	cols        int
	rows        int
	calls       int
	afterResize func(int)
	resizeErr   error
}

func (p *observedResizePTY) Resize(cols, rows int) error {
	p.mu.Lock()
	p.calls++
	call := p.calls
	if p.resizeErr == nil {
		p.cols, p.rows = cols, rows
	}
	p.mu.Unlock()
	if p.afterResize != nil {
		p.afterResize(call)
	}
	return p.resizeErr
}

func (p *observedResizePTY) dimensions() (int, int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cols, p.rows, p.calls
}

func installResizeTestTerminal(m *Manager, id string, device *observedResizePTY) *Terminal {
	term := newDrainTestTerminal(id, quartz.NewReal())
	term.ptmx = device
	cols, rows, _ := device.dimensions()
	m.mu.Lock()
	m.current[id] = &terminalRegistration{id: id, terminal: term, meta: TerminalMeta{Cols: uint32(cols), Rows: uint32(rows)}, done: make(chan struct{})}
	m.mu.Unlock()
	return term
}

func TestManagerResizePreservesReplacementMetadata(t *testing.T) {
	for _, tc := range []struct {
		name        string
		remove      bool
		nativeError bool
	}{
		{name: "replacement"},
		{name: "removal", remove: true},
		{name: "replacement after native error", nativeError: true},
		{name: "removal after native error", remove: true, nativeError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager()
				entered := make(chan struct{})
				released := make(chan struct{})
				release := sync.OnceFunc(func() { close(released) })
				defer release()
				oldDevice := &observedResizePTY{cols: 80, rows: 24, afterResize: func(int) { close(entered); <-released }}
				if tc.nativeError {
					oldDevice.resizeErr = assert.AnError
				}
				installResizeTestTerminal(m, "resized", oldDevice)
				resized := make(chan error, 1)
				go func() { resized <- m.Resize("resized", 120, 40) }()
				<-entered
				// Replace the registration while native I/O has succeeded but its manager
				// metadata has not committed. This models the verified restart window.
				replacement := &observedResizePTY{cols: 80, rows: 24}
				if tc.remove {
					m.mu.Lock()
					delete(m.current, "resized")
					m.mu.Unlock()
				} else {
					installResizeTestTerminal(m, "resized", replacement)
				}
				release()
				assert.ErrorIs(t, <-resized, ErrTerminalInstanceChanged, "an obsolete completion must not expose an old native error")
				if tc.remove {
					_, exists := m.GetMeta("resized")
					assert.False(t, exists)
					return
				}
				meta, exists := m.GetMeta("resized")
				require.True(t, exists)
				assert.Equal(t, uint32(80), meta.Cols)
				assert.Equal(t, uint32(24), meta.Rows)
				require.NoError(t, m.Resize("resized", 120, 40))
				cols, rows, calls := replacement.dimensions()
				assert.Equal(t, 120, cols)
				assert.Equal(t, 40, rows)
				assert.Equal(t, 1, calls, "stale metadata must not suppress the replacement's native resize")
			})
		})
	}
}

func TestManagerResizeSerializesNativeAndMetadataUpdates(t *testing.T) {
	for _, secondCols := range []uint16{100, 120} {
		t.Run(fmt.Sprint(secondCols), func(t *testing.T) {
			m := NewManager()
			entered := make(chan struct{})
			released := make(chan struct{})
			release := sync.OnceFunc(func() { close(released) })
			var term *Terminal
			device := &observedResizePTY{cols: 80, rows: 24, afterResize: func(call int) {
				unlocked := term.managedResizeMu.TryLock()
				if unlocked {
					term.managedResizeMu.Unlock()
				}
				assert.False(t, unlocked, "the per-instance resize lock must cover native I/O")
				if call == 1 {
					close(entered)
					<-released
				}
			}}
			term = installResizeTestTerminal(m, "ordered", device)
			firstDone, secondDone := make(chan error, 1), make(chan error, 1)
			var operations sync.WaitGroup
			operations.Go(func() { firstDone <- m.Resize("ordered", 120, 40) })
			defer func() { release(); operations.Wait() }()
			select {
			case <-entered:
			case <-time.After(30 * time.Second):
				t.Fatal("the first resize never reached native I/O")
			}
			operations.Go(func() { secondDone <- m.Resize("ordered", secondCols, 40) })
			release()
			require.NoError(t, <-firstDone)
			require.NoError(t, <-secondDone)
			cols, rows, calls := device.dimensions()
			meta, exists := m.GetMeta("ordered")
			require.True(t, exists)
			assert.Equal(t, int(secondCols), cols)
			assert.Equal(t, 40, rows)
			assert.Equal(t, uint32(cols), meta.Cols, "metadata must describe the last native resize")
			assert.Equal(t, uint32(rows), meta.Rows)
			expectedCalls := 2
			if secondCols == 120 {
				expectedCalls = 1
			}
			assert.Equal(t, expectedCalls, calls, "a queued duplicate must compare against committed dimensions")
		})
	}
}

func TestManagerResizeKeepsIndependentTerminalsConcurrent(t *testing.T) {
	m := NewManager()
	entered := make(chan struct{})
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	blocked := &observedResizePTY{cols: 80, rows: 24, afterResize: func(int) { close(entered); <-released }}
	installResizeTestTerminal(m, "blocked", blocked)
	installResizeTestTerminal(m, "independent", &observedResizePTY{cols: 80, rows: 24})
	blockedDone, independentDone := make(chan error, 1), make(chan error, 1)
	independentExited := make(chan struct{})
	go func() { blockedDone <- m.Resize("blocked", 120, 40) }()
	independentStarted := false
	defer func() {
		release()
		assert.NoError(t, <-blockedDone)
		if independentStarted {
			<-independentExited
		}
	}()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the blocked resize never reached native I/O")
	}
	independentStarted = true
	go func() { defer close(independentExited); independentDone <- m.Resize("independent", 100, 30) }()
	select {
	case err := <-independentDone:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("a blocked terminal resize serialized an unrelated terminal")
	}
}

func TestManagerResizeKeepsMetadataAfterNativeFailure(t *testing.T) {
	m := NewManager()
	device := &observedResizePTY{cols: 80, rows: 24, resizeErr: assert.AnError}
	installResizeTestTerminal(m, "failed", device)
	require.ErrorIs(t, m.Resize("failed", 120, 40), assert.AnError)
	meta, exists := m.GetMeta("failed")
	require.True(t, exists)
	assert.Equal(t, uint32(80), meta.Cols)
	assert.Equal(t, uint32(24), meta.Rows)
}

func TestTerminalAndManagerExitCode(t *testing.T) {
	t.Parallel()

	mgr := NewManager()
	code, ok := mgr.ExitCode("missing")
	assert.False(t, ok)
	assert.Zero(t, code)

	const id = "test-exit-code"
	require.NoError(t, mgr.StartTerminal(context.Background(), Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       200,
		Rows:       24,
	}, func(Output) {}, nil))
	t.Cleanup(func() { mgr.RemoveTerminal(id) })

	mgr.mu.RLock()
	term, ok := mgr.currentTerminalLocked(id)
	mgr.mu.RUnlock()
	require.True(t, ok)
	require.NotNil(t, term)

	code, ok = term.ExitCode()
	assert.False(t, ok, "running terminal has no exit code yet")
	assert.Zero(t, code)
	code, ok = mgr.ExitCode(id)
	assert.False(t, ok, "manager reports no exit code while terminal is running")
	assert.Zero(t, code)

	wantCode := 42
	exitCmd := "exit 42"
	if runtime.GOOS == "windows" {
		wantCode = 0
		exitCmd = "exit"
	}
	require.NoError(t, mgr.SendInput(id, terminput.Input{Data: []byte(exitCmd + testutil.TestShellEnter())}))
	require.NoError(t, mgr.WaitForExitContext(realShellContext(t), id))

	code, ok = term.ExitCode()
	assert.True(t, ok)
	assert.Equal(t, wantCode, code)
	code, ok = mgr.ExitCode(id)
	assert.True(t, ok)
	assert.Equal(t, wantCode, code)
}

func TestManagerRootPIDs(t *testing.T) {
	m := NewManager()
	assert.Empty(t, m.RootPIDs(), "no terminal runs")

	const id = "tm-root-pids"
	require.NoError(t, m.StartTerminal(context.Background(), Options{
		ID:         id,
		Shell:      testutil.TestShell(),
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	}, func(Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, m, id)
	shellPID := terminalOf(t, m, id).ShellPID()
	require.Positive(t, shellPID)
	assert.Equal(t, map[string]int32{id: int32(shellPID)}, m.RootPIDs())

	m.StopTerminal(id)
	require.NoError(t, m.WaitForExitContext(testutil.DeadlineContext(t), id))
	assert.True(t, m.HasTerminal(id), "the exited terminal stays registered")
	assert.Empty(t, m.RootPIDs(), "an exited shell's PID can belong to another process")
}

func TestRemovedTerminalExitStillBlocksRestart(t *testing.T) {
	t.Parallel()
	m := NewManager()
	done := make(chan struct{})
	// A failed close has removed the current shell but left its tab open.
	m.draining[&terminalRegistration{id: "tab", done: done}] = struct{}{}
	assert.False(t, m.ExitHandlerFinished("tab"))
	assert.True(t, m.ExitHandlerFinished("other"))
	close(done)
	assert.True(t, m.ExitHandlerFinished("tab"))
}
