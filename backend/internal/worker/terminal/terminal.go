package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/launch"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/repopaths"
)

const screenBufferSize = 100 * 1024 // 100KB ring buffer for screen restore

const (
	terminalChildCloseTimerTag = "terminal-child-close"
	terminalReadDrainTimerTag  = "terminal-read-drain"
	terminalHangUpTimerTag     = "terminal-hang-up-grace"
)

// ScreenBuffer is a thread-safe ring buffer that stores recent PTY output.
// It also tracks a cumulative byte counter so callers can resume from a
// known offset instead of re-reading the full buffer on every subscribe.
//
// Snapshot replies (the bytes a fallen-behind or page-refreshing
// subscriber needs to reset its xterm and replay) are prefixed with the
// output of an internal modeTracker that observes a small set of sticky
// xterm modes — alt-screen toggle, cursor visibility, autowrap, app
// cursor keys, bracketed paste, mouse tracking/encoding, window title.
// Programs that entered alt screen well before the retained window
// still render correctly after a reconnect because the prefix
// re-establishes the mode before the body bytes replay.
//
// What's still out of reach by byte-replay alone (and why the tracker
// stops where it does): SGR colors / bold / italic, scrolling regions
// (DECSTBM), saved cursor (DECSC/DECRC), character-set designations,
// origin mode (DECOM), and the cell content of bytes that fell out of
// the retained window. SGR self-heals on the next color change. The
// cell content beyond the ring is irrecoverable in any byte-replay
// design — only a parsed cell grid (tmux-style emulation) can
// reconstruct it, which is deliberately out of scope.
type ScreenBuffer struct {
	// deliverMu serializes WriteAndDeliver, so that the ring write and
	// the delivery to the OutputHandler are one step for every writer of
	// this buffer. Forced resync also holds it while sending. Lock order is deliverMu
	// then mu; nothing takes them the other way round, and the delivery
	// runs with mu released so a handler can read the buffer.
	deliverMu sync.Mutex

	mu       sync.Mutex
	buf      []byte
	pos      int
	full     bool
	total    int64 // Total bytes ever written (monotonic within a PTY session).
	tracker  modeTracker
	geometry screenGeometryHistory
}

// NewScreenBuffer creates a new screen buffer.
func NewScreenBuffer() *ScreenBuffer {
	return &ScreenBuffer{buf: make([]byte, screenBufferSize)}
}

// NewScreenBufferWithOffset creates a new screen buffer whose cumulative
// byte counter starts at initialOffset. Used by RestartTerminal when no
// in-memory *Terminal exists (e.g. after a worker restart): seeding the
// counter with len(persistedScreen) keeps the cumulative offset above
// the frontend's hydrated lastOffset, so newly-emitted end_offset values
// stay monotonically ahead and don't trip the snapshot-replay path on
// the next WatchEvents resubscribe.
func NewScreenBufferWithOffset(initialOffset int64) *ScreenBuffer {
	return &ScreenBuffer{buf: make([]byte, screenBufferSize), total: initialOffset}
}

// Write appends data to the ring buffer and returns the cumulative byte
// offset at the end of the write plus any notification-class signals the
// tracker observed in this chunk. Watchers persist that offset as their
// resume cursor, so a caller that forwards it to one must use
// WriteAndDeliver instead: this method assigns the offset under the lock
// but leaves the delivery that follows it to the scheduler.
func (sb *ScreenBuffer) Write(data []byte) (int64, []Signal) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.writeLocked(data)
}

func (sb *ScreenBuffer) writeLocked(data []byte) (int64, []Signal) {
	// Observe the bytes for sticky-mode tracking before the ring copy.
	// Order is irrelevant for correctness (feed is a pure function of
	// data), but feeding first reads naturally and keeps the tracker
	// state consistent with what a fresh xterm receiving these same
	// bytes would hold.
	sb.tracker.beginChunk()
	sb.tracker.feed(data)
	signals := sb.tracker.drainSignals()
	sb.total += int64(len(data))
	// Writes larger than the ring would overwrite themselves; only the
	// final len(buf) bytes can survive, so skip ahead to them.
	if len(data) >= len(sb.buf) {
		copy(sb.buf, data[len(data)-len(sb.buf):])
		sb.pos = 0
		sb.full = true
		return sb.total, signals
	}
	for len(data) > 0 {
		n := copy(sb.buf[sb.pos:], data)
		data = data[n:]
		sb.pos += n
		if sb.pos >= len(sb.buf) {
			sb.pos = 0
			sb.full = true
		}
	}
	return sb.total, signals
}

// WriteAndDeliver writes data and hands the resulting cumulative offset
// and signals to deliver, with the two steps serialized against every
// other writer of this buffer. Use it for any write whose offset reaches
// a subscriber; plain Write assigns the offset correctly but leaves the
// delivery order to the scheduler.
//
// The order matters because a subscriber treats the offsets as
// authoritative. A PTY read and an AppendOutput run on separate
// goroutines: without this serialization the later chunk's offset can
// reach the subscriber first, and the earlier chunk then arrives with a
// range wholly below the subscriber's cursor, which reads as already
// rendered. Those bytes are dropped and never appear.
//
// deliver runs with mu released, so it may read this buffer (Snapshot,
// SnapshotSince). It must not write to it again — WriteAndDeliver is not
// reentrant.
//
// deliver does run under deliverMu, so a handler that parks (the worker's
// handler broadcasts, and SendStream can block on a stalled transport)
// holds up the other writers for that time. This costs one extra wait,
// not a new way to block: the PTY reader already calls its handler
// synchronously between reads, and AppendOutput already ran the same
// handler on its own goroutine.
func (sb *ScreenBuffer) WriteAndDeliver(owner uint64, data []byte, deliver OutputHandler) {
	sb.deliverMu.Lock()
	defer sb.deliverMu.Unlock()

	sb.mu.Lock()
	if owner != sb.geometry.owner {
		sb.mu.Unlock()
		return
	}
	endOffset, signals := sb.writeLocked(data)
	geometry := sb.geometry.current()
	sb.mu.Unlock()
	if deliver != nil {
		deliver(Output{Data: data, EndOffset: endOffset, Signals: signals, Geometry: geometry})
	}
}

// ResetModesAndDeliver prepends a non-destructive terminal mode reset (tailored
// to the tracker's current alt-screen state) to suffix, writes the combined
// bytes into the screen buffer, and delivers them atomically under deliverMu.
// Returns the exact bytes written, or nil if owner no longer owns this buffer.
func (sb *ScreenBuffer) ResetModesAndDeliver(owner uint64, suffix []byte, deliver OutputHandler) []byte {
	sb.deliverMu.Lock()
	defer sb.deliverMu.Unlock()

	sb.mu.Lock()
	if owner != sb.geometry.owner {
		sb.mu.Unlock()
		return nil
	}
	reset := sb.tracker.modeResetSequence()
	data := make([]byte, len(reset)+len(suffix))
	copy(data, reset)
	copy(data[len(reset):], suffix)
	endOffset, signals := sb.writeLocked(data)
	geometry := sb.geometry.current()
	sb.mu.Unlock()
	if deliver != nil {
		deliver(Output{Data: data, EndOffset: endOffset, Signals: signals, Geometry: geometry})
	}
	return data
}

// InputModes returns the modes that the program in the terminal enabled and
// that change the bytes of an input: the application cursor key mode and
// bracketed paste. The tracker reads them from the output, so they miss a mode
// change that the PTY has not delivered yet. The modes of the browser's
// xterm.js have the same delay.
func (sb *ScreenBuffer) InputModes() terminput.Modes {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return terminput.Modes{
		ApplicationCursorKeys: sb.tracker.appCursorKeys,
		BracketedPaste:        sb.tracker.bracketedPaste,
	}
}

// TotalBytes returns the cumulative byte count ever written to this buffer.
// Monotonic within a single PTY session; a new Terminal starts at 0.
func (sb *ScreenBuffer) TotalBytes() int64 {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.total
}

// Snapshot returns a copy of every retained byte in chronological order
// (prefixed with the mode tracker's snapshotPrefix so xterm reset+replay
// still lands the program in the right mode), and the cumulative offset
// at the end of the body bytes. The prefix is synthesized — it does NOT
// count toward the offset.
func (sb *ScreenBuffer) Snapshot() ([]byte, int64) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.snapshotBytesLocked(sb.tracker.snapshotPrefix(), sb.retainedLocked()), sb.total
}

// snapshotBytesLocked copies prefix and the trailing n retained bytes into one
// freshly allocated slice. Caller must hold sb.mu.
func (sb *ScreenBuffer) snapshotBytesLocked(prefix []byte, n int) []byte {
	head, wrap := sb.tailLocked(n)
	out := make([]byte, len(prefix)+len(head)+len(wrap))
	off := copy(out, prefix)
	off += copy(out[off:], head)
	copy(out[off:], wrap)
	return out
}

// HasSuffix reports whether the retained bytes end with needle. Used by
// the disconnect-notice path to check idempotency without allocating a
// copy of the full buffer.
func (sb *ScreenBuffer) HasSuffix(needle []byte) bool {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if len(needle) == 0 {
		return true
	}
	head, wrap := sb.tailLocked(len(needle))
	if len(head)+len(wrap) < len(needle) {
		return false
	}
	return bytes.Equal(head, needle[:len(head)]) &&
		bytes.Equal(wrap, needle[len(head):])
}

// retainedLocked reports the number of bytes currently in the ring: pos
// before the first wrap, the full buffer length after. Caller must hold
// sb.mu.
func (sb *ScreenBuffer) retainedLocked() int {
	if sb.full {
		return len(sb.buf)
	}
	return sb.pos
}

// tailLocked returns the trailing n retained bytes as two ring segments
// — head then wrap in chronological order, head+wrap == last n bytes.
// If fewer than n bytes are retained, returns what's available. Caller
// must hold sb.mu.
func (sb *ScreenBuffer) tailLocked(n int) (head, wrap []byte) {
	if retained := sb.retainedLocked(); n > retained {
		n = retained
	}
	start := sb.pos - n
	if start >= 0 {
		return nil, sb.buf[start:sb.pos]
	}
	headLen := -start
	return sb.buf[len(sb.buf)-headLen:], sb.buf[:sb.pos]
}

// tailBytesLocked returns the trailing n retained bytes as a freshly
// allocated, flattened slice. Zero-length when n <= 0 or the buffer is
// empty. Caller must hold sb.mu.
func (sb *ScreenBuffer) tailBytesLocked(n int) []byte {
	head, wrap := sb.tailLocked(n)
	out := make([]byte, len(head)+len(wrap))
	copy(out, head)
	copy(out[len(head):], wrap)
	return out
}

// SnapshotSince returns the bytes the caller needs in order to advance
// from afterOffset to the current head, the cumulative offset at the end
// of those bytes, and whether the returned bytes should be treated as a
// full-state replacement (caller must reset its terminal buffer before
// writing) rather than an incremental append.
//
//   - afterOffset == total: caller is caught up. Returns (nil, total, false).
//   - afterOffset within the retained window: returns the incremental
//     delta since afterOffset. isSnapshot is false.
//   - afterOffset <= 0 (a forced-resync subscribe: the caller knows it
//     lost bytes and an incremental delta cannot fill the hole), afterOffset
//     has fallen out of the retained window, or is larger than total (PTY
//     recreated beneath a stale client): returns the full retained buffer
//     with isSnapshot=true so the caller drops any stale state.
func (sb *ScreenBuffer) SnapshotSince(afterOffset int64) (data []byte, endOffset int64, isSnapshot bool) {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	total := sb.total
	if afterOffset == total {
		return nil, total, false
	}
	// Retained window is [total-retained, total).
	windowStart := total - int64(sb.retainedLocked())

	// Incremental catch-up: afterOffset is inside the retained window,
	// so copy only the missing suffix directly from the ring. afterOffset 0
	// is excluded on purpose: it is the forced-resync subscribe, and when the
	// whole history is still retained an incremental-from-zero delta would
	// come back instead of the snapshot the caller asked for.
	if afterOffset > 0 && afterOffset >= windowStart && afterOffset < total {
		return sb.tailBytesLocked(int(total - afterOffset)), total, false
	}

	// Cold subscribe, forced resync (afterOffset <= 0), stale offset > total,
	// or caller has fallen behind the retained window: send everything we
	// have with the snapshot flag, prefixed with the tracker's mode-restore
	// bytes so a TUI in alt screen still renders correctly after the
	// xterm reset+replay.
	return sb.snapshotBytesLocked(sb.tracker.snapshotPrefix(), sb.retainedLocked()), total, true
}

// OutputHandler is called for each chunk of output from the PTY. The
// endOffset is the cumulative byte counter *after* this chunk; callers
// forward it to watchers as the resume cursor for this event. Signals
// carry notification-class escape sequences (bell, title, notification,
// progress) interpreted worker-side from this chunk.
type OutputHandler func(Output)

// Output is one observation from the screen buffer. A resize has no PTY bytes.
type Output struct {
	Data      []byte
	EndOffset int64
	Signals   []Signal
	// Geometry is the geometry in effect when the Worker read Data.
	Geometry ScreenGeometry
	Resize   *ScreenGeometry
}

// Terminal manages a single PTY session.
type Terminal struct {
	id string
	// shellPID is the login shell this terminal forked, captured as a plain int
	// at spawn and never written again.
	//
	// A COPY, not a read of cmd.Process.Pid: that field belongs to the
	// os.Process the waitForExit goroutine is inside Wait() on, and
	// (*os.Process).Release sets it to -1 on every non-Windows target. os/exec
	// does not call Release today, so reading it would be correct today -- but
	// "correct because of what the standard library happens not to do" is not a
	// property this file can hold, and the read would race the exit goroutine
	// besides.
	//
	// Not mirrored into TerminalMeta or TerminalEntry. Respawn forks a NEW
	// *Terminal and installTerminal swaps the map entry, so this one capture
	// site covers every spawn path and a restart's new pid falls out of the
	// swap. A mirrored copy is a second source of truth a future restart path
	// can forget to update.
	shellPID int
	owner    *procutil.ProcessOwner
	ptmx     pty.Pty
	// clock supplies the two timers waitForReadDrainedWithin arms. The
	// constructor requires it, so a Terminal cannot exist without one and a
	// timer added later in this file finds the right clock already in scope.
	// The alternative is a caller that forgets to thread it and falls back to
	// the `time` package, which is the drift a mock clock cannot see.
	//
	// Respawn passes t.clock through, so a restarted terminal inherits it
	// instead of depending on its caller to remember.
	clock quartz.Clock
	// outputFn is the internal dispatch for both live PTY reads and
	// AppendOutput. It writes into screenBuf and forwards the resulting
	// cumulative offset to the user-provided OutputHandler, through
	// ScreenBuffer.WriteAndDeliver so those two writers cannot deliver
	// their chunks out of offset order.
	outputFn     func(data []byte)
	screenBuf    *ScreenBuffer
	screenOwner  uint64
	screenOutput OutputHandler
	// startupMu serializes pre-activation startup bytes against activate().
	// Before activation, readOutput buffers into startupBuf instead of mutating
	// screenBuf so a failed spawn or restart never corrupts a shared buffer.
	startupMu  sync.Mutex
	activated  bool
	startupBuf []byte
	mu         sync.Mutex
	// resizeMu serializes direct Terminal.Resize calls so native PTY resize
	// and geometry recording stay ordered even though ptmx.Resize runs outside
	// screenBuf.deliverMu.
	resizeMu sync.Mutex
	// managedResizeMu serializes the manager's dimension comparison, native
	// resize, and metadata commit for this instance. Other terminals stay independent.
	managedResizeMu sync.Mutex
	stopped         bool
	// hangUpRequested records a request that preceded the observed exit.
	// mu protects this field and the close of exitCh.
	hangUpRequested bool
	exitCode        int
	exitCh          chan struct{}
	// readDoneCh is closed when readOutput returns. exitCh tracks
	// owner.Wait() in a separate goroutine, so a closed exitCh does NOT
	// imply screenBuf writes have stopped — wait on this instead.
	readDoneCh chan struct{}
	// childSideClosedCh is closed once the natural-exit path finished closing
	// the child side of the pty, which is the act that ends the reader.
	//
	// It exists so a caller that waits for the drain measures only the
	// READER's own scheduling, as the drain grace claims to. exitCh closes
	// first, and on Windows the close between the two blocks until the console
	// host flushes -- so a grace started at exitCh would spend itself on that
	// flush and give up before the reader ever ran.
	//
	// Only waitForExit closes it. Stop's own close does not, because Stop
	// discards the unread output by design and nothing waits for its drain.
	childSideClosedCh chan struct{}
	// childSideOnce guards closePTYChildSide. Both the natural-exit path and
	// Stop reach it, and on Windows it must run exactly once — see the Windows
	// implementation for what a second call closes.
	childSideOnce sync.Once
	// workerSideOnce guards closePTYWorkerSide, because Stop and HangUp both
	// reach it, and the worker side closes once, as the child side does.
	workerSideOnce sync.Once
	// ptyMu serializes a pty TEARDOWN against a pty CALL. Resize and SendInput
	// take it for reading; closeChildSide and closeWorkerSide take it for
	// writing.
	//
	// It exists because a natural exit now tears the pty down, and that path
	// holds neither t.mu nor the `stopped` flag those two methods check: only
	// Stop sets `stopped`, and a terminal that exits on its own stays in the
	// manager until the user closes the tab. On Windows the teardown is
	// ClosePseudoConsole on a raw handle that go-pty never clears, and go-pty's
	// conPty takes its OWN mutex around both Close and Resize for exactly this
	// reason -- so a resize that straddles the close would call
	// ResizePseudoConsole on a handle another goroutine is closing.
	//
	// readOutput stays OUTSIDE it. Its Read blocks until the teardown ends it,
	// so a reader holding this lock would deadlock the writer that must run to
	// wake it. That is safe: on Windows Read uses the output pipe, which
	// ClosePseudoConsole does not touch.
	ptyMu sync.RWMutex
}

// Options configures a new Terminal.
type Options struct {
	LaunchVerification *launch.Verification
	ID                 string
	Shell              string
	WorkingDir         string
	ShellStartDir      string
	Title              string
	Cols               uint16
	Rows               uint16
	// ExtraEnv holds the LEAPMUX_CONTROL_* variables of the spawn. The
	// service.Service mints them so scripts inside the shell can drive LeapMux
	// via `leapmux control`. spawnEnv applies them through controlenv.Apply:
	// they land last, after TERM and LEAPMUX_DIR are set, and the directory of
	// LEAPMUX_CONTROL_CLI goes first on PATH. LEAPMUX_DIR comes from
	// WorkingDir, not from ExtraEnv, so a spawn without remote control has it
	// too.
	ExtraEnv []string
	// InitialCommand is evaluated by the original shell after its startup
	// files run. Empty starts an ordinary interactive shell.
	//
	// The service's RestartTerminal handler builds its Options from the
	// terminal's row, which holds no command, so a restart that the user asks
	// for does not run the command again.
	InitialCommand string
	// ExitAfterCommand makes the shell exit with the command status.
	ExitAfterCommand bool
	// InitialCommandDir is the private Worker parent for launch files.
	InitialCommandDir string
	// ReleaseInitialCommand authorizes a durable launch and calls expose
	// while the same Worker owner still controls it.
	ReleaseInitialCommand func(context.Context, func() error) error
}

// spawnEnv builds the environment a terminal's login shell is started with,
// from the worker's own environ plus the caller's extras.
//
// GitOptionalLocksOff for the same reason the worker's own git commands carry
// it: the user's shell is the third contender for .git/index.lock in a repo
// LeapMux is driving, and an interactive `git status` taking the lock purely to
// write back a refreshed index can kill a concurrent worker checkout. The cost
// is local to this shell -- status still reports correctly, it just leaves the
// stat cache unrefreshed.
//
// PinEnv, not append: TERM is exported by essentially every shell this worker
// could have been started from, and GIT_OPTIONAL_LOCKS is inherited whenever
// that shell was itself a LeapMux terminal -- appending would hand the child
// two entries for each.
//
// A named function rather than inline construction because it is the only part
// of the spawn a test can assert on: `exec.Cmd` resolves duplicates last-wins,
// so a layered pin is invisible to the child process and visible only here.
//
// LEAPMUX_DIR holds the LeapMux directory of workingDir (see
// repopaths.ApplyDirVariable). An inherited value never passes: a Worker
// started from a LeapMux tab carries the directory of that tab.
//
// The shell is a login shell, so its profile runs after it receives this
// environment, and the profile can move the PATH entry of the Worker's CLI or
// drop it (see controlenv.Apply). LEAPMUX_CONTROL_CLI still gives the exact
// executable.
func spawnEnv(environ []string, workingDir string, extraEnv []string) []string {
	// Strip any inherited initial-command bootstrap variables so a Worker
	// started inside another terminal cannot pass stale handoff paths down.
	cleaned := envutil.StripByPrefix(environ, initialCommandEnvPrefix)
	cleaned = envutil.StripByPrefix(cleaned, cshInitialCommandEnvPrefix)
	env := envutil.ScrubAppImageEnvSlice(envutil.PinEnv(cleaned,
		"TERM=xterm-256color",
		gitutil.GitOptionalLocksOff,
	))
	env = repopaths.ApplyDirVariable(env, workingDir)
	// Apply strips the LEAPMUX_CONTROL_* context that a Worker started from a
	// LeapMux tab inherits, also when extraEnv is empty because the spawn has
	// no remote control: a shell that kept it would act as the tab of the
	// parent Worker. It then appends extraEnv and puts the directory of the
	// Worker's CLI first on PATH.
	return controlenv.Apply(env, extraEnv)
}

// Start creates a new PTY terminal session. The supplied context
// governs the spawn itself: if it is already cancelled Start returns
// ctx.Err() without forking, and a later cancellation sends the child
// process the usual exec.CommandContext kill signal. The caller still
// owns the long-running Terminal — its lifetime is independent of ctx
// once Start returns successfully.
func Start(ctx context.Context, opts Options, clock quartz.Clock, outputFn OutputHandler) (*Terminal, error) {
	return startWithScreenBuffer(ctx, opts, clock, NewScreenBuffer(), false, outputFn)
}

// startWithScreenBuffer is the actual spawn implementation, parameterized
// over the ScreenBuffer so RestartTerminal can carry the cumulative
// offset (and any retained bytes) across PTY incarnations.
func startWithScreenBuffer(
	ctx context.Context,
	opts Options,
	clock quartz.Clock,
	screenBuf *ScreenBuffer,
	resetModes bool,
	outputFn OutputHandler,
) (*Terminal, error) {
	launch, err := spawnTerminal(ctx, opts, clock, screenBuf, outputFn)
	if err != nil {
		return nil, err
	}
	defer launch.closeBootstrap()
	if err := launch.awaitReady(ctx); err != nil {
		launch.abort()
		return nil, err
	}
	launch.activate(resetModes)
	if err := launch.releaseAndAck(ctx); err != nil {
		launch.abort()
		return nil, err
	}
	return launch.finish(), nil
}

// pendingTerminalLaunch separates PTY spawn and shell readiness from screen
// activation, manager installation, and initial-command release so callers
// install linearly without mutating a shared ScreenBuffer before readiness.
type pendingTerminalLaunch struct {
	opts      Options
	shell     string
	terminal  *Terminal
	bootstrap *initialCommandBootstrap
	cols      uint16
	rows      uint16
}

func spawnTerminal(
	ctx context.Context,
	opts Options,
	clock quartz.Clock,
	screenBuf *ScreenBuffer,
	outputFn OutputHandler,
) (*pendingTerminalLaunch, error) {
	if clock == nil {
		panic("terminal: clock must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	shell := opts.Shell
	if shell == "" {
		shell = ResolveDefaultShell()
	}

	args := LoginShellArgs(shell)
	program := shell
	// Best effort: Git keeps showing the LeapMux directory when the exclude
	// file cannot be written, and the shell still works.
	verification := opts.LaunchVerification
	opts.LaunchVerification = nil
	excludeErr, verifyErr := verification.EnsureExcluded(opts.WorkingDir)
	if verifyErr != nil {
		return nil, verifyErr
	}
	if excludeErr != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.",
			"terminal_id", opts.ID, "working_dir", opts.WorkingDir, "error", excludeErr)
	}
	env := spawnEnv(os.Environ(), opts.WorkingDir, opts.ExtraEnv)
	var bootstrap *initialCommandBootstrap
	if opts.ExitAfterCommand {
		if opts.InitialCommand == "" || opts.ReleaseInitialCommand == nil {
			return nil, errors.New("a terminal run needs a command and a launch authorization")
		}
		args = CommandArgs(shell, true, opts.InitialCommand)
	} else if opts.InitialCommand != "" {
		if err := CheckInitialCommand(shell, opts.InitialCommand); err != nil {
			return nil, err
		}
		if !strings.ContainsAny(shell, `/\`) {
			resolved, err := exec.LookPath(shell)
			if err != nil {
				return nil, err
			}
			program = resolved
		}
		var err error
		bootstrap, err = newInitialCommandBootstrap(opts.InitialCommandDir)
		if err != nil {
			return nil, err
		}
		program, args, env, err = bootstrap.launch(ctx, program, opts.WorkingDir, args, env)
		if err != nil {
			bootstrap.close()
			return nil, err
		}
	}

	ptmx, err := pty.New()
	if err != nil {
		if bootstrap != nil {
			bootstrap.close()
		}
		return nil, fmt.Errorf("new pty: %w", err)
	}

	owner, err := procutil.PreparePTYProcess(ctx, ptmx, procutil.PTYLaunch{Program: program, Args: args, Dir: opts.WorkingDir, Env: env})
	if err != nil {
		_ = ptmx.Close()
		if bootstrap != nil {
			bootstrap.close()
		}
		return nil, fmt.Errorf("prepare pty process: %w", err)
	}
	// No procutil.HideConsoleWindow here: on Windows, CREATE_NO_WINDOW is
	// incompatible with ConPTY — the pseudo console already serves as the
	// child's console, and the flag would leave it with none.

	cols, rows := opts.Cols, opts.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 25
	}
	if err := ptmx.Resize(int(cols), int(rows)); err != nil {
		_ = ptmx.Close()
		if bootstrap != nil {
			bootstrap.close()
		}
		return nil, fmt.Errorf("resize pty: %w", err)
	}

	if err := verification.Verify(ctx); err != nil {
		_ = ptmx.Close()
		if bootstrap != nil {
			bootstrap.close()
		}
		return nil, err
	}
	start := owner.Start
	if opts.ExitAfterCommand {
		// The command is part of the launch itself. Claim it before the process
		// can start so recovery never repeats a command with an unknown outcome.
		start = func() error { return opts.ReleaseInitialCommand(ctx, owner.Start) }
	}
	if err := start(); err != nil {
		_ = ptmx.Close()
		if bootstrap != nil {
			bootstrap.close()
		}
		return nil, fmt.Errorf("start pty: %w", err)
	}

	t := &Terminal{
		id:                opts.ID,
		shellPID:          owner.PID(),
		clock:             clock,
		owner:             owner,
		ptmx:              ptmx,
		screenBuf:         screenBuf,
		screenOutput:      outputFn,
		exitCh:            make(chan struct{}),
		readDoneCh:        make(chan struct{}),
		childSideClosedCh: make(chan struct{}),
	}
	t.outputFn = t.deliverOutput

	go func() {
		t.readOutput()
		close(t.readDoneCh)
	}()
	go t.waitForExit()

	return &pendingTerminalLaunch{
		opts:      opts,
		shell:     shell,
		terminal:  t,
		bootstrap: bootstrap,
		cols:      cols,
		rows:      rows,
	}, nil
}

func (l *pendingTerminalLaunch) closeBootstrap() {
	if l.bootstrap != nil {
		l.bootstrap.close()
		l.bootstrap = nil
	}
}

func (l *pendingTerminalLaunch) awaitReady(ctx context.Context) error {
	if l.bootstrap == nil {
		return nil
	}
	return l.bootstrap.awaitReady(ctx, l.terminal, l.terminal.clock)
}

// activate claims screenBuf geometry ownership and flushes any startup output
// buffered before activation, keeping output chronological and preventing a
// failed spawn or restart from mutating a shared ScreenBuffer. When resetModes
// is true (on restart), a non-destructive mode reset precedes the new shell's
// output so sticky modes from an abruptly terminated TUI cannot leak into the
// replacement shell.
func (l *pendingTerminalLaunch) activate(resetModes bool) {
	t := l.terminal
	t.startupMu.Lock()
	if t.activated {
		t.startupMu.Unlock()
		return
	}
	owner := t.screenBuf.beginGeometry(l.cols, l.rows, t.screenOutput)
	t.screenOwner = owner
	if resetModes {
		t.screenBuf.ResetModesAndDeliver(owner, t.startupBuf, t.screenOutput)
		t.startupBuf = nil
	} else if len(t.startupBuf) > 0 {
		t.screenBuf.WriteAndDeliver(owner, t.startupBuf, t.screenOutput)
		t.startupBuf = nil
	}
	t.activated = true
	t.startupMu.Unlock()
}

func (l *pendingTerminalLaunch) releaseAndAck(ctx context.Context) error {
	if l.bootstrap == nil {
		return nil
	}
	if err := l.bootstrap.release(ctx, l.terminal, l.opts); err != nil {
		return err
	}
	if l.bootstrap.awaitArmed {
		if err := l.bootstrap.await(ctx, l.terminal, l.terminal.clock, l.bootstrap.armedPath(), errInitialCommandUnproved); err != nil {
			return err
		}
		if err := l.terminal.SendInput([]byte("\r")); err != nil {
			return fmt.Errorf("%w: %w", errInitialCommandUnproved, err)
		}
	}
	return l.bootstrap.await(ctx, l.terminal, l.terminal.clock, l.bootstrap.ackPath(), errInitialCommandUnproved)
}

func (l *pendingTerminalLaunch) abort() {
	l.closeBootstrap()
	l.terminal.Stop()
	l.terminal.Wait()
	<-l.terminal.readDoneCh
}

func (l *pendingTerminalLaunch) finish() *Terminal {
	slog.Info("terminal started",
		"terminal_id", l.opts.ID,
		"shell", l.shell,
		"args", LoginShellArgs(l.shell),
		"pid", l.terminal.shellPID,
	)
	return l.terminal
}

func (t *Terminal) deliverOutput(data []byte) {
	t.startupMu.Lock()
	if !t.activated {
		t.appendStartupBytesLocked(data)
		t.startupMu.Unlock()
		return
	}
	owner := t.screenOwner
	t.startupMu.Unlock()
	t.screenBuf.WriteAndDeliver(owner, data, t.screenOutput)
}

func (t *Terminal) appendStartupBytesLocked(data []byte) {
	if len(data) >= screenBufferSize {
		t.startupBuf = append(t.startupBuf[:0], data[len(data)-screenBufferSize:]...)
		return
	}
	if excess := len(t.startupBuf) + len(data) - screenBufferSize; excess > 0 {
		copy(t.startupBuf, t.startupBuf[excess:])
		t.startupBuf = t.startupBuf[:len(t.startupBuf)-excess]
	}
	t.startupBuf = append(t.startupBuf, data...)
}

// SendInput writes data to the PTY.
func (t *Terminal) SendInput(data []byte) error {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return fmt.Errorf("terminal is stopped")
	}
	t.mu.Unlock()
	if len(data) == 0 {
		return nil
	}

	// ptyMu, not t.mu: `stopped` covers only a Stop, and a terminal that exited
	// on its own tore its child side down without setting it. See ptyMu.
	t.ptyMu.RLock()
	defer t.ptyMu.RUnlock()
	_, err := t.ptmx.Write(data)
	return err
}

// Resize changes the terminal dimensions.
func (t *Terminal) Resize(cols, rows uint16) error {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return fmt.Errorf("terminal is stopped")
	}
	t.mu.Unlock()

	t.resizeMu.Lock()
	defer t.resizeMu.Unlock()

	t.startupMu.Lock()
	owner := t.screenOwner
	t.startupMu.Unlock()

	return t.screenBuf.resizeWithGeometry(owner, cols, rows, func() error {
		t.ptyMu.RLock()
		defer t.ptyMu.RUnlock()
		return t.ptmx.Resize(int(cols), int(rows))
	}, t.screenOutput)
}

// Stop terminates the terminal session and every process spawned beneath
// the shell before closing the PTY. A blocked input write or console flush
// must not prevent verified process termination.
//
// Both pty ends close here, child side first. A forced stop discards whatever
// the child wrote and nobody read yet, which is the point: the caller wants the
// session gone, not drained.
//
// `stopped` is claimed under t.mu and the lock is RELEASED before the closes.
// On Windows the child-side close blocks until the console host flushes, and a
// natural exit can already be inside that call -- so holding t.mu across it
// would stall every SendInput and Resize for the length of a flush this
// terminal is not even performing. The claim is what makes the early return
// above correct; the closes need only ptyMu, which they take themselves.
func (t *Terminal) Stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	t.mu.Unlock()

	if err := t.owner.CaptureBeforeStop(); err != nil {
		slog.Warn("capture terminal process ownership", "terminal_id", t.id, "error", err)
	}
	if err := t.owner.Terminate(); err != nil {
		slog.Warn("terminate owned terminal processes",
			"terminal_id", t.id,
			"error", err,
		)
	}
	t.closePTY()
}

// Wait blocks until the terminal process exits.
func (t *Terminal) Wait() int {
	<-t.exitCh
	return t.exitCode
}

// HangUp delivers the hang-up that a process exit delivers and closes both
// pty sides, and nothing more.
//
// It is the orderly-shutdown stop for a terminal whose jobs may outlive the
// worker. The SIGNAL is the point, not the close: on macOS creack/pty opens a
// blocking master, so os.File.Close defers the real close while readOutput is
// parked in read(2), and the kernel delivers no hang-up -- a close alone hangs
// up nothing and every shell reaches the caller's escalation, which kills the
// nohup jobs that a hang-up leaves alive. The signal reaches the shell's
// process group, the close then ends the reader, and a shell that ignores the
// hang-up still runs when this returns so the caller can escalate through
// Stop after its grace.
//
// It runs neither Capture nor Terminate, and it claims no `stopped`, so a
// later Stop still escalates. A signal the platform refuses -- Windows
// delivers no graceful signals; its ConPTY close ends the console's processes
// -- logs at Debug, because the close below is that platform's hang-up.
func (t *Terminal) HangUp() {
	<-t.beginHangUp()
}

// beginHangUp sends the signal before starting PTY teardown and returns its
// completion channel. The shutdown sweep can escalate while a close waits
// behind input or a console flush, then join that close before returning.
func (t *Terminal) beginHangUp() <-chan struct{} {
	t.mu.Lock()
	live := !t.IsExited()
	if live {
		t.hangUpRequested = true
	}
	t.mu.Unlock()
	if live {
		if err := t.owner.SignalGroup(syscall.SIGHUP); err != nil {
			slog.Debug("signal terminal process group",
				"terminal_id", t.id,
				"error", err,
			)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.closePTY()
	}()
	return done
}

// HangUpRequested reports whether a hang-up request preceded the observed exit.
func (t *Terminal) HangUpRequested() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hangUpRequested
}

// closePTY closes the child side before the worker side. Both closes retain
// their own once guard and serialization with input and resize calls.
func (t *Terminal) closePTY() {
	t.closeChildSide()
	t.closeWorkerSide()
}

// waitForReadDone blocks with no limit until readOutput returns, after which
// the screen buffer's cumulative offset is stable.
//
// Only a caller that already stopped the terminal uses this. Stop closes the
// worker side of the pty, which ends the reader at once.
// waitForReadDrainedWithin serves the caller that stopped nothing, where a
// descendant that escaped the shell's kill group can hold the reader open for
// ever.
func (t *Terminal) waitForReadDone() {
	<-t.readDoneCh
}

// childCloseOutcome says what ended the first stage of the drain wait.
type childCloseOutcome int

const (
	// childSideClosed means the close that ends the reader finished. The
	// reader-drain stage runs next.
	childSideClosed childCloseOutcome = iota
	// readerFinishedFirst means readOutput returned before the close, so the
	// screen is already stable and no drain wait remains.
	readerFinishedFirst
	// childCloseGaveUp means the close did not finish inside the grace.
	childCloseGaveUp
)

// waitForChildSideClose blocks until the natural-exit path closes the child
// side of the pty -- the act that ends the reader -- or `within` runs out.
//
// A method of its own, so the deferred stop ends with THIS stage. A defer in
// the caller runs when the caller returns. It would leave this timer armed for
// the whole of the reader-drain stage, and the code would then hold two live
// timers for one budget.
func (t *Terminal) waitForChildSideClose(within time.Duration) childCloseOutcome {
	timer := t.clock.NewTimer(within, terminalChildCloseTimerTag)
	defer timer.Stop(terminalChildCloseTimerTag)
	select {
	case <-t.childSideClosedCh:
		return childSideClosed
	case <-t.readDoneCh:
		// Already finished, by Stop's close or by the child's own EOF.
		return readerFinishedFirst
	case <-timer.C:
		return childCloseGaveUp
	}
}

// waitForReadDrainedWithin blocks until readOutput returns, after which the
// screen buffer's cumulative offset is stable, and reports whether the reader
// finished inside `within`.
//
// The limit exists for a pty this worker cannot end. The natural-exit path
// closes the child side, and on a Unix tty that ends the reader only once the
// LAST descriptor for it is gone -- so a descendant that escaped the shell's
// kill group (a setsid daemon that inherited the tty) holds the reader open,
// and this process cannot reach that descendant. A wait with no limit would
// strand the caller for ever. Giving up returns a screen that can be one chunk
// short of the shell's last write, which is what the caller received before the
// drain wait existed at all.
//
// `within` is spent TWICE at most: once waiting for the child side to close --
// the act that ends the reader, and not instant on Windows -- and once waiting
// for the reader itself. Measured as one budget from the exit, the flush would
// consume the grace and it would expire before the reader was ever scheduled.
// Stop never closes childSideClosedCh, so a caller that stopped the terminal
// calls waitForReadDone instead -- it discards the unread output by design.
//
// `within` must be positive. A non-positive limit fires both timers at once on
// the real clock and on a mock, which turns the grace into no wait at all.
func (t *Terminal) waitForReadDrainedWithin(within time.Duration) bool {
	if within <= 0 {
		panic("terminal: waitForReadDrainedWithin needs a positive limit; use waitForReadDone")
	}
	// TWO waits, each with its OWN budget of `within`, because each can hang for
	// a different reason and neither may spend the other's budget.
	//
	// The close is itself a wait: on Windows ClosePseudoConsole blocks until the
	// console host drains the output pipe, which a parked output handler can
	// hold up for ever. One shared timer would put that flush inside the
	// reader's grace and give up before the reader was ever scheduled -- on the
	// one platform this whole path exists for. No timer at all would strand the
	// caller there instead, which loses the exit outright.
	switch t.waitForChildSideClose(within) {
	case readerFinishedFirst:
		return true
	case childCloseGaveUp:
		return false
	case childSideClosed:
		// The reader is ending now. It gets its own budget below.
	}
	drained := t.clock.NewTimer(within, terminalReadDrainTimerTag)
	defer drained.Stop(terminalReadDrainTimerTag)
	select {
	case <-t.readDoneCh:
		return true
	case <-drained.C:
		return false
	}
}

// closeChildSide closes the pty end the child process wrote through, at most
// once per terminal. The reader then drains what the child left behind and
// returns; see closePTYChildSide for the per-platform mechanism.
//
// Under ptyMu, so no Resize or SendInput is inside a pty call while the handle
// under it closes. The Once is INSIDE the lock, so a second caller waits for
// the first close rather than returning while it is still in flight.
func (t *Terminal) closeChildSide() {
	if t.ptmx == nil {
		return
	}
	t.ptyMu.Lock()
	defer t.ptyMu.Unlock()
	t.childSideOnce.Do(func() { closePTYChildSide(t.ptmx) })
}

// closeWorkerSide closes the ends this process reads and writes through.
// Stop and HangUp call it; a terminal that exited on its own keeps them open so
// ScreenSnapshot and a later restart still work off the same instance.
func (t *Terminal) closeWorkerSide() {
	if t.ptmx == nil {
		return
	}
	t.ptyMu.Lock()
	defer t.ptyMu.Unlock()
	t.workerSideOnce.Do(func() { closePTYWorkerSide(t.ptmx) })
}

// IsExited returns true if the terminal process has exited.
func (t *Terminal) IsExited() bool {
	select {
	case <-t.exitCh:
		return true
	default:
		return false
	}
}

// ExitCode returns the exit code of the shell and true once the shell exited:
// -1 for a shell that a signal ended. It returns false while the shell runs.
//
// waitForExit writes exitCode before it closes exitCh, so a read after the
// close sees the final value.
func (t *Terminal) ExitCode() (int, bool) {
	select {
	case <-t.exitCh:
		return t.exitCode, true
	default:
		return 0, false
	}
}

// sendInput encodes in for the modes that the program in the terminal enabled,
// and writes the result to the PTY in one write.
func (t *Terminal) sendInput(in terminput.Input) error {
	if t.IsExited() {
		return fmt.Errorf("terminal exited: %s", t.id)
	}
	return t.SendInput(in.Encode(t.screenBuf.InputModes()))
}

// ID returns the terminal's ID.
func (t *Terminal) ID() string {
	return t.id
}

// ShellPID returns the pid of the login shell this terminal spawned. Stable for
// the terminal's whole life, the period after the shell exits included: a
// restart forks a NEW *Terminal (see Respawn) instead of re-pointing this one.
//
// No mutex, for the same reason ID() needs none: written before the *Terminal
// escapes its constructor and never written again.
func (t *Terminal) ShellPID() int {
	return t.shellPID
}

// ScreenSnapshot returns the full retained PTY output and the cumulative
// byte offset at its end.
func (t *Terminal) ScreenSnapshot() ([]byte, int64) {
	return t.screenBuf.Snapshot()
}

// Respawn forks a fresh PTY for this terminal, transferring the existing
// ScreenBuffer to the new instance so the cumulative byte counter and any
// retained ring bytes survive across PTY incarnations. Returns the new
// *Terminal; the caller (Manager.RestartTerminal) is responsible for
// swapping this terminal out of the manager's map.
//
// The caller must stop the old terminal after it exits before sharing its
// screen buffer with Respawn. Manager.RestartTerminal checks IsExited and calls
// Stop before Respawn. Other callers must enforce that ordering.
func (t *Terminal) Respawn(ctx context.Context, opts Options, outputFn OutputHandler) (*Terminal, error) {
	return startWithScreenBuffer(ctx, opts, t.clock, t.screenBuf, true, outputFn)
}

// ScreenSnapshotSince returns the bytes a subscriber needs to advance
// from afterOffset to the current head of the screen buffer, the
// cumulative offset at the end of those bytes, and whether the returned
// bytes are a full-state replacement (subscriber must reset its
// terminal) rather than an append. See ScreenBuffer.SnapshotSince for
// the detailed contract.
func (t *Terminal) ScreenSnapshotSince(afterOffset int64) (data []byte, endOffset int64, isSnapshot bool) {
	return t.screenBuf.SnapshotSince(afterOffset)
}

// ScreenHasSuffix reports whether the retained screen buffer ends with
// needle. Avoids the allocation of ScreenSnapshot for callers that only
// need to check a trailing marker.
func (t *Terminal) ScreenHasSuffix(needle []byte) bool {
	return t.screenBuf.HasSuffix(needle)
}

// AppendOutput injects synthetic output into the terminal stream and screen
// buffer without writing to the PTY. This is used for system notices that
// should be restorable like normal terminal output. Runs through the same
// wrappedOutput path as live PTY data so the cumulative offset advances,
// and takes its place in the one delivery order that path keeps. Safe to
// call while the shell still runs: the shutdown sweep appends the
// disconnect notice to terminals it does not stop.
func (t *Terminal) AppendOutput(data []byte) {
	if len(data) == 0 {
		return
	}
	t.outputFn(data)
}

// ResetModesAndAppendOutput injects a non-destructive terminal mode reset
// followed by suffix into the screen buffer and output stream without writing
// to the PTY, returning the exact bytes written.
func (t *Terminal) ResetModesAndAppendOutput(suffix []byte) []byte {
	t.startupMu.Lock()
	if !t.activated {
		reset := DefaultModeResetSequence()
		data := make([]byte, len(reset)+len(suffix))
		copy(data, reset)
		copy(data[len(reset):], suffix)
		t.appendStartupBytesLocked(data)
		t.startupMu.Unlock()
		return data
	}
	owner := t.screenOwner
	t.startupMu.Unlock()
	return t.screenBuf.ResetModesAndDeliver(owner, suffix, t.screenOutput)
}

func (t *Terminal) readOutput() {
	buf := make([]byte, 32*1024)
	for {
		n, err := t.ptmx.Read(buf)
		if n > 0 {
			data := make([]byte, n)
			copy(data, buf[:n])
			t.outputFn(data)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Debug("terminal read error",
					"terminal_id", t.id,
					"error", err,
				)
			}
			return
		}
	}
}

func (t *Terminal) waitForExit() {
	err := t.owner.Wait()
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			t.exitCode = exitErr.ExitCode()
		} else {
			t.exitCode = -1
		}
	}
	if closeErr := t.owner.Close(); closeErr != nil {
		slog.Warn("close owned terminal processes",
			"terminal_id", t.id,
			"error", closeErr,
		)
	}
	t.mu.Lock()
	close(t.exitCh)
	t.mu.Unlock()

	// End the reader after the owner cleans up the verified process tree. Nothing
	// else will: the pty stays open for a terminal that exited on its own --
	// the manager keeps the entry so restart-via-Enter can respawn into the
	// same screen buffer -- and this process holds the child side of it, so
	// readOutput would block on a pty that can never produce another byte.
	// Buffered output survives: both platforms hand the reader what is already
	// there before they end the read.
	//
	// It runs AFTER exitCh, so nothing that waits on the exit has to wait for
	// it. On Windows this closes the pseudoconsole, which blocks until the
	// console host flushes; a handler that parks the reader mid-chunk therefore
	// parks this call too. Exiting is the fact the child established, and it is
	// reported either way -- only the drain waits, and that wait has a limit.
	//
	// childSideClosedCh is what keeps that limit measuring what it claims to.
	// installTerminal's exit goroutine wakes on exitCh, so without this signal
	// its grace would start HERE and the console-host flush would run inside
	// it -- on the one platform this whole path exists for.
	t.closeChildSide()
	close(t.childSideClosedCh)

	slog.Info("terminal exited",
		"terminal_id", t.id,
		"exit_code", t.exitCode,
	)
}
