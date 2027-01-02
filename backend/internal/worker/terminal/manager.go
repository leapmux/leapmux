package terminal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/validate"
)

// TerminalProcesses is what one terminal is running. Total exceeds
// len(Processes) when the cap dropped some.
type TerminalProcesses struct {
	TerminalID string
	Processes  []ProcessInfo
	Total      int
}

// DescendantProcesses reports the processes running beneath each terminal's
// login shell, excluding the shell itself and the shell's own bookkeeping (see
// reportsAsWork). The result holds one entry per terminal that is running
// something, in the order asked.
//
// ONE process-table scan for the whole batch. The scan is the expensive part,
// and closing a tile asks about every terminal it holds at once; scanning per
// terminal cost a full pass per tab and could also disagree with itself, since
// two passes taken milliseconds apart can show a process under one tab and not
// the next.
//
// A terminal that is running nothing is OMITTED, and so is an id the manager
// does not hold. The two are the same answer to a close guard, and the second
// is routine rather than exceptional: the DB row a caller resolves exists for
// the whole async-startup window before the PTY does, and after a worker
// restart. A close-confirmation dialog must not fail because the PTY is 200ms
// from existing.
//
// The lock is RELEASED before the scan, mirroring ScreenSnapshotSince rather
// than SnapshotTerminal: a process-table scan is milliseconds of syscalls, and
// holding m.mu across it would freeze SendInput and Resize for every OTHER tab.
//
// IsExited brackets the scan on BOTH sides. The OS hands a reaped pid to the
// next fork, so a walk that starts -- or finishes -- after a shell exited can
// enumerate a STRANGER's children under that tab's name. The trailing check is
// the one that matters; the leading one only skips work for a shell already
// known to be gone.
func (m *Manager) DescendantProcesses(ctx context.Context, terminalIDs []string) ([]TerminalProcesses, error) {
	if len(terminalIDs) == 0 {
		return nil, nil
	}
	type target struct {
		id string
		t  *Terminal
	}
	// IsExited is a lock-free channel read, so the leading check costs nothing
	// to make here and saves the scan entirely when every id is already gone.
	//
	// Deduplicated: the answer for one terminal is the same however many times
	// the request names it, and each repeat costs a full walk of the process
	// table. The reply is keyed by terminal id, so a duplicate could only
	// produce a duplicate row.
	m.mu.RLock()
	targets := make([]target, 0, len(terminalIDs))
	seen := make(map[string]struct{}, len(terminalIDs))
	for _, id := range terminalIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if t, ok := m.currentTerminalLocked(id); ok && !t.IsExited() {
			targets = append(targets, target{id: id, t: t})
		}
	}
	m.mu.RUnlock()
	if len(targets) == 0 {
		return nil, nil
	}

	scan, err := newProcessScan(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TerminalProcesses, 0, len(targets))
	for _, tg := range targets {
		// The walk itself takes no context, so the caller's deadline reaches it
		// only here. Without this check the scan's own timeout bounds the table
		// read alone, and a wide request keeps walking long after the answer can
		// still be delivered.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		procs, total := scan.descendantsOf(tg.t.ShellPID(), maxReportedProcesses)
		if len(procs) == 0 || tg.t.IsExited() {
			continue
		}
		out = append(out, TerminalProcesses{TerminalID: tg.id, Processes: procs, Total: total})
	}
	return out, nil
}

// ErrTerminalNotFound is returned when a terminal operation targets an ID
// the Manager does not know about. Callers distinguish this from other
// failures with errors.Is so they can decide whether to retry or stash —
// e.g. the ResizeTerminal handler stashes dims for a terminal whose PTY
// is still being spawned in the background startup goroutine.
var ErrTerminalNotFound = errors.New("terminal not found")

// ErrTerminalInstanceChanged reports a resize whose original terminal was
// removed or replaced before its metadata could commit.
var ErrTerminalInstanceChanged = errors.New("terminal closed or restarted during resize")

// ErrTerminalStillRunning is returned by RestartTerminal when its target
// has not exited. Both the service handler (synchronous reject for better
// UX) and the manager (defense-in-depth for direct callers) surface this
// — sharing the sentinel keeps the user-visible message in one place and
// lets callers errors.Is instead of string-matching.
var ErrTerminalStillRunning = errors.New("terminal still running")

// ErrTerminalShellChanged means there is no live shell with the observed ID.
var ErrTerminalShellChanged = errors.New("the terminal no longer has the observed running shell")

// TerminalMeta holds the working directory, title and dimensions for a
// terminal. Shell is intentionally NOT mirrored here: RestartTerminal reads the
// shell from the DB row via GetTerminalForRestart, which is the single
// source of truth (the column is written once at OpenTerminal time and
// never updated thereafter).
type TerminalMeta struct {
	ExitAfterCommand bool
	WorkingDir       string
	ShellStartDir    string
	Title            string
	Cols             uint32
	Rows             uint32
}

// TerminalSnapshot holds a point-in-time copy of a terminal's metadata and screen.
type TerminalSnapshot struct {
	TerminalMeta
	Screen []byte
}

// defaultReadDrainGrace is how long the exit goroutine waits for the reader to
// finish before it runs the exit handler anyway. Reaching it means a process
// this worker could not kill still holds the tty open, and a longer wait does
// not change that.
//
// The value only has to cover the scheduling of a reader the kernel already
// woke, because waitForReadDrainedWithin starts it only after the child side of the
// pty is closed -- the act that wakes that reader. Measured from the exit
// instead, this grace would also have to absorb the Windows console-host
// flush, which happens between the two.
const defaultReadDrainGrace = 2 * time.Second

// terminalRegistration owns one physical incarnation and its metadata. It stays
// in draining until its reader and exit handler return, even after removal or replacement.
type terminalRegistration struct {
	id            string
	shellID       string
	outputSettled atomic.Bool
	terminal      *Terminal
	meta          TerminalMeta
	done          chan struct{}
}

func (r *terminalRegistration) waitForPublishers(canceled <-chan struct{}) bool {
	select {
	case <-r.terminal.readDoneCh:
	case <-canceled:
		return false
	}
	select {
	case <-r.done:
		return true
	case <-canceled:
		return false
	}
}

// Manager tracks current terminals and every unfinished reader or exit handler.
type Manager struct {
	mu       sync.RWMutex
	current  map[string]*terminalRegistration
	draining map[*terminalRegistration]struct{}
	// clock is the one this Manager stamps on every Terminal it spawns, which
	// makes "an installed terminal runs on the Manager's clock" hold by
	// construction. The exit goroutine's two drain timers use it, so
	// a test drives the give-up path on this clock and spends no real time.
	// NewManager installs the real clock; WithClock replaces it.
	clock quartz.Clock

	// pendingTitles holds a rename UpdateTitle accepted before the shell was
	// registered. The shell becomes listable at registration, before
	// StartTerminal returns, so that rename has to be the title installed
	// with the shell. RemoveTerminal drops an entry whose shell is gone.
	pendingTitles map[string]string
}

// ManagerOption changes one NewManager setting.
type ManagerOption func(*Manager)

// WithClock sets the clock that supplies reader-drain timers.
func WithClock(clock quartz.Clock) ManagerOption {
	if clock == nil {
		panic("terminal: clock must not be nil")
	}
	return func(m *Manager) {
		m.clock = clock
	}
}

// NewManager creates a new terminal Manager.
func NewManager(opts ...ManagerOption) *Manager {
	m := &Manager{
		current:  make(map[string]*terminalRegistration),
		draining: make(map[*terminalRegistration]struct{}),
		clock:    quartz.NewReal(),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// currentTerminalLocked resolves the physical terminal of a current registration.
// The caller holds m.mu for reading or writing.
func (m *Manager) currentTerminalLocked(id string) (*Terminal, bool) {
	registration, ok := m.current[id]
	if !ok {
		return nil, false
	}
	return registration.terminal, true
}

// ExitHandler is called when a terminal process exits.
type ExitHandler func(terminalID string, exitCode int)

// StartTerminal creates a new PTY terminal. The supplied context
// governs only the spawn — once StartTerminal returns successfully,
// the terminal's lifetime is managed by RemoveTerminal / Stop.
// Cancelling ctx mid-spawn aborts the PTY fork (returning ctx.Err())
// so a CloseTab that lands during the sync-path phase of
// runTerminalStartup tears the nascent child down instead of leaking it.
//
// The shell is listable as soon as it is registered, which is before this
// method returns. A title UpdateTitle accepted during the spawn is that
// live title. opts.Title is only the fallback for a shell nobody renamed.
func (m *Manager) StartTerminal(ctx context.Context, opts Options, outputFn OutputHandler, exitFn ExitHandler) error {
	m.mu.Lock()
	if _, exists := m.current[opts.ID]; exists {
		m.mu.Unlock()
		return fmt.Errorf("terminal already exists: %s", opts.ID)
	}
	m.mu.Unlock()

	launch, err := spawnTerminal(ctx, opts, m.clock, NewScreenBuffer(), outputFn)
	if err != nil {
		return err
	}
	defer launch.closeBootstrap()
	if err := launch.awaitReady(ctx); err != nil {
		launch.abort()
		return err
	}

	// Hold resizeMu across registration and activate so a concurrent Resize
	// waits until screenOwner and startup geometry are initialized.
	launch.terminal.resizeMu.Lock()
	m.mu.Lock()
	if _, exists := m.current[opts.ID]; exists {
		m.mu.Unlock()
		launch.terminal.resizeMu.Unlock()
		launch.abort()
		return fmt.Errorf("terminal already exists: %s", opts.ID)
	}
	registration := m.addRegistrationLocked(opts.ID, launch.terminal, func(prev TerminalMeta) TerminalMeta {
		// prev.Title is a rename that landed before the shell existed.
		// Publishing opts.Title here would undo it for every ListTerminals
		// that runs before the caller copies the saved title back.
		title := prev.Title
		if title == "" {
			title = validate.CleanName(opts.Title)
		}
		return TerminalMeta{
			ExitAfterCommand: opts.ExitAfterCommand,
			WorkingDir:       opts.WorkingDir,
			ShellStartDir:    opts.ShellStartDir,
			Title:            title,
			Cols:             uint32(opts.Cols),
			Rows:             uint32(opts.Rows),
		}
	})
	m.mu.Unlock()
	launch.activate(false)
	launch.terminal.resizeMu.Unlock()

	if err := launch.releaseAndAck(ctx); err != nil {
		m.rollbackLaunch(opts.ID, registration, nil, launch)
		return err
	}
	launch.finish()
	m.watchTerminalExit(registration, exitFn)
	return nil
}

// installTerminal installs a terminal directly into the manager and watches its exit.
func (m *Manager) installTerminal(id string, t *Terminal, exitFn ExitHandler, composeMeta func(prev TerminalMeta) TerminalMeta) {
	m.mu.Lock()
	registration := m.addRegistrationLocked(id, t, composeMeta)
	m.mu.Unlock()
	m.watchTerminalExit(registration, exitFn)
}

// rollbackLaunch reverses a registration installed before initial-command
// release failed, restoring restoreReg when non-nil and cleaning up draining.
func (m *Manager) rollbackLaunch(terminalID string, registration, restoreReg *terminalRegistration, launch *pendingTerminalLaunch) {
	m.mu.Lock()
	if m.current[terminalID] == registration {
		if restoreReg != nil {
			m.current[terminalID] = restoreReg
		} else {
			delete(m.current, terminalID)
			// The install consumed a pre-start rename. Put it back so a retry
			// does not publish the launch title in its place.
			if title := registration.meta.Title; title != "" {
				m.setPendingTitleLocked(terminalID, title)
			}
		}
	}
	m.mu.Unlock()
	launch.abort()
	close(registration.done)
	m.mu.Lock()
	delete(m.draining, registration)
	m.mu.Unlock()
}

// addRegistrationLocked reads the old metadata under the install lock so a
// concurrent title update can only happen before or after the replacement.
// A title that arrived before any registration is previous.Title, so the
// install applies it under this lock instead of publishing the launch title.
func (m *Manager) addRegistrationLocked(terminalID string, t *Terminal, composeMeta func(TerminalMeta) TerminalMeta) *terminalRegistration {
	var previous TerminalMeta
	if current := m.current[terminalID]; current != nil {
		previous = current.meta
		// The live metadata is the title a concurrent rename already updated.
		delete(m.pendingTitles, terminalID)
	} else if title, ok := m.takePendingTitleLocked(terminalID); ok {
		previous.Title = title
	}
	registration := &terminalRegistration{id: terminalID, shellID: id.Generate(), terminal: t, meta: composeMeta(previous), done: make(chan struct{})}
	m.current[terminalID] = registration
	m.draining[registration] = struct{}{}
	return registration
}

// watchTerminalExit keeps the screen readable until RemoveTerminal. It closes
// registration.done after the exit handler finishes.
func (m *Manager) watchTerminalExit(registration *terminalRegistration, exitFn ExitHandler) {
	t, id := registration.terminal, registration.id
	go func() {
		exitCode := t.Wait()
		// The handler persists the terminal's FINAL screen, so it must not run
		// until the reader applied the shell's last output. t.Wait returns when
		// the child is reaped, and that says nothing about readOutput: the bytes
		// the shell wrote just before it exited can still sit unread in the PTY
		// buffer. A snapshot taken here loses them, and because this is the only
		// persist a natural exit performs, the row keeps that truncated screen
		// for its whole life -- the user reopens an exited tab and the last
		// thing the shell printed is missing.
		//
		// What ends the reader is waitForExit closing the child side of the pty,
		// which it does right after it closes exitCh. The reaped child does not
		// end it: this process holds the child side too, and on Linux a master
		// read ends only when the last descriptor for the tty is gone. The
		// grace covers the holders this worker cannot reach -- see
		// Terminal.waitForReadDrainedWithin, which starts it only once that
		// close finished. A shell that leaves no such holder behind never
		// reaches it.
		readDrained := t.waitForReadDrainedWithin(defaultReadDrainGrace)
		if !readDrained {
			slog.Warn("terminal reader did not drain after the shell exited; "+
				"persisting the screen without its last output",
				"terminal_id", id,
				"grace", defaultReadDrainGrace,
			)
		}
		if exitFn != nil {
			exitFn(id, exitCode)
		} else {
			registration.outputSettled.Store(true)
		}
		close(registration.done)
		if !readDrained {
			<-t.readDoneCh
		}
		m.mu.Lock()
		delete(m.draining, registration)
		m.mu.Unlock()
	}()
}

// WaitForTabPublishers joins the readers and exit handlers of a retired
// tab's incarnations. The caller first stops new startup admission and
// joins any startup that was already admitted.
func (m *Manager) WaitForTabPublishers(ctx context.Context, terminalID string) error {
	m.mu.RLock()
	var registrations []*terminalRegistration
	for registration := range m.draining {
		if registration.id == terminalID {
			registrations = append(registrations, registration)
		}
	}
	m.mu.RUnlock()
	for _, registration := range registrations {
		if !registration.waitForPublishers(ctx.Done()) {
			return ctx.Err()
		}
	}
	return nil
}

// SendInput encodes in for the modes that the program in the terminal enabled,
// and writes the result to the PTY in one write. Input that another client
// sends therefore cannot arrive between the text and the keys of in.
func (m *Manager) SendInput(terminalID string, in terminput.Input) error {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("%w: %s", ErrTerminalNotFound, terminalID)
	}
	return t.sendInput(in)
}

// ScreenEndOffset returns the cumulative offset at the end of a terminal's
// output, or ok=false if the terminal is unknown.
func (m *Manager) ScreenEndOffset(terminalID string) (offset int64, ok bool) {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()
	if !ok {
		return 0, false
	}
	return t.screenBuf.TotalBytes(), true
}

// Resize changes a terminal's dimensions.
func (m *Manager) Resize(terminalID string, cols, rows uint16) error {
	m.mu.RLock()
	registration, ok := m.current[terminalID]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrTerminalNotFound, terminalID)
	}
	t := registration.terminal
	// Keep physical size and metadata in one per-instance operation. Read the
	// dimensions after admission so a queued duplicate sees the preceding commit.
	t.managedResizeMu.Lock()
	defer t.managedResizeMu.Unlock()
	m.mu.RLock()
	current := m.current[terminalID]
	meta := registration.meta
	m.mu.RUnlock()
	if current != registration {
		return fmt.Errorf("%w: %s", ErrTerminalInstanceChanged, terminalID)
	}
	if t.IsExited() {
		return fmt.Errorf("terminal exited: %s", terminalID)
	}
	// Skip if dimensions have not changed to avoid a spurious SIGWINCH
	// that causes shells (e.g. zsh with starship) to redraw the prompt,
	// leaving the old prompt visible on screen.
	if meta.Cols == uint32(cols) && meta.Rows == uint32(rows) {
		return nil
	}
	resizeErr := t.Resize(cols, rows)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current[terminalID] != registration {
		return fmt.Errorf("%w: %s", ErrTerminalInstanceChanged, terminalID)
	}
	if resizeErr != nil {
		return resizeErr
	}
	registration.meta.Cols = uint32(cols)
	registration.meta.Rows = uint32(rows)
	return nil
}

// RestartTerminal respawns a PTY for a terminal that has already exited,
// preserving the cumulative screen-buffer offset so the frontend's
// resume cursor stays valid across the restart. If no in-memory entry
// exists (e.g. after a worker restart), a new ScreenBuffer is created
// with its cumulative counter seeded from fallbackOffset so future
// end_offset broadcasts stay ahead of the client's lastOffset.
//
// The lock is intentionally released across the PTY spawn (Respawn /
// startWithScreenBuffer) and reacquired for the install. This mirrors
// StartTerminal: a slow fork must not block unrelated manager calls
// (SendInput, Resize, GetMeta, …) on the same Manager. Concurrent
// restarts of the same id are serialized one level up by the service
// handler's TerminalStartup.status + HasTerminal/!IsExited gates, so
// the second install's overwrite is a no-op-or-superseding swap rather
// than a race. The Title overlay is read inside installTerminal's
// lock so a concurrent UpdateTitle that lands during the spawn is not
// clobbered.
func (m *Manager) RestartTerminal(
	ctx context.Context,
	opts Options,
	fallbackOffset int64,
	outputFn OutputHandler,
	exitFn ExitHandler,
) error {
	m.mu.Lock()
	prevReg := m.current[opts.ID]
	m.mu.Unlock()

	var screenBuf *ScreenBuffer
	if prevReg != nil {
		if !prevReg.terminal.IsExited() {
			return fmt.Errorf("%w: %s", ErrTerminalStillRunning, opts.ID)
		}
		screenBuf = prevReg.terminal.screenBuf
	} else {
		screenBuf = NewScreenBufferWithOffset(fallbackOffset)
	}

	launch, err := spawnTerminal(ctx, opts, m.clock, screenBuf, outputFn)
	if err != nil {
		return err
	}
	defer launch.closeBootstrap()
	if err := launch.awaitReady(ctx); err != nil {
		launch.abort()
		return err
	}

	if prevReg != nil {
		// Release the pty this restart replaces only after the replacement is
		// ready so a failed spawn or readiness wait leaves prev untouched.
		prevReg.terminal.Stop()
	}

	launch.terminal.resizeMu.Lock()
	m.mu.Lock()
	registration := m.addRegistrationLocked(opts.ID, launch.terminal, func(prev TerminalMeta) TerminalMeta {
		prev.WorkingDir = opts.WorkingDir
		prev.ShellStartDir = opts.ShellStartDir
		if prev.Title == "" {
			prev.Title = validate.CleanName(opts.Title)
		}
		prev.Cols = uint32(opts.Cols)
		prev.Rows = uint32(opts.Rows)
		return prev
	})
	m.mu.Unlock()
	launch.activate(true)
	launch.terminal.resizeMu.Unlock()

	if err := launch.releaseAndAck(ctx); err != nil {
		m.rollbackLaunch(opts.ID, registration, prevReg, launch)
		return err
	}
	launch.finish()
	m.watchTerminalExit(registration, exitFn)
	return nil
}

// StopTerminal stops a specific terminal's process without removing it.
func (m *Manager) StopTerminal(terminalID string) {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if ok {
		t.Stop()
	}
}

// StopShellForRestart stops the observed shell and waits for its exit handler.
// The caller holds startup admission until the replacement is installed.
func (m *Manager) StopShellForRestart(ctx context.Context, terminalID, shellID string) error {
	m.mu.RLock()
	registration := m.current[terminalID]
	matches := registration != nil && registration.shellID == shellID && !registration.terminal.IsExited()
	m.mu.RUnlock()
	if !matches {
		return ErrTerminalShellChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	registration.terminal.Stop()
	select {
	case <-registration.done:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RemoveTerminal stops and removes a terminal from the manager.
func (m *Manager) RemoveTerminal(terminalID string) {
	m.mu.Lock()
	registration, ok := m.current[terminalID]
	delete(m.current, terminalID)
	delete(m.pendingTitles, terminalID)
	m.mu.Unlock()
	if ok {
		registration.terminal.Stop()
	}
}

// HasTerminal returns true if a terminal exists (including exited ones).
func (m *Manager) HasTerminal(terminalID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.current[terminalID]
	return ok
}

// IsRunning returns true iff the terminal exists in the manager AND its
// PTY has not yet exited. Combines HasTerminal + !IsExited into one
// RLock so the RestartTerminal handler can decide synchronously
// whether to reject the request.
func (m *Manager) IsRunning(terminalID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.currentTerminalLocked(terminalID)
	return ok && !t.IsExited()
}

// ShellStatus is what a Manager knows about the shell of one terminal.
type ShellStatus struct {
	// Held reports whether the Manager holds the terminal. The other fields
	// are zero when it does not.
	Held bool
	// Running reports whether the shell runs.
	Running bool
	// InstanceID identifies the held shell, including after exit.
	InstanceID string
	// OutputSettled permits FULL exit delivery after the final output and notice.
	OutputSettled bool
	// ExitCode is the exit code of a shell that ended: -1 for a shell that a
	// signal ended. It is zero while the shell runs.
	ExitCode int
}

// ShellStatus reads the shell of the terminal that the Manager holds now. The
// fields come from one terminal, so they describe one shell even while a
// restart replaces it.
//
// The Manager knows the exit code as soon as the shell ends, before the exit
// handler persists it. A reader that pairs a status with an exit code takes
// both from here.
func (m *Manager) ShellStatus(terminalID string) ShellStatus {
	m.mu.RLock()
	registration := m.current[terminalID]
	m.mu.RUnlock()
	if registration == nil {
		return ShellStatus{}
	}
	code, exited := registration.terminal.ExitCode()
	if exited {
		return ShellStatus{Held: true, InstanceID: registration.shellID, ExitCode: code, OutputSettled: registration.outputSettled.Load()}
	}
	return ShellStatus{Held: true, Running: true, InstanceID: registration.shellID}
}

// MarkExitOutputSettled releases replayed exits only for the shell whose notice was sent.
func (m *Manager) MarkExitOutputSettled(terminalID, shellID string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if r := m.current[terminalID]; r != nil && r.shellID == shellID && r.terminal.IsExited() {
		r.outputSettled.Store(true)
	}
}

// WaitForExit blocks until the terminal's exit-handler goroutine has
// finished (PTY exited AND the install-time ExitHandler returned).
// Returns immediately if no in-memory entry exists. Use this in test
// teardown rather than polling IsExited — the poll only sees the PTY
// state and misses the gap before the exit handler completes, leaving
// callers' assertions racy.
func (m *Manager) WaitForExit(terminalID string) {
	m.mu.RLock()
	registration, ok := m.current[terminalID]
	m.mu.RUnlock()
	if ok {
		<-registration.done
	}
}

// WaitForExitContext joins the current incarnation's reader drain and exit
// callback. It does not restrict callers that intentionally replace an exited
// incarnation before its callback finishes; HangUpAll also joins retired ones.
func (m *Manager) WaitForExitContext(ctx context.Context, terminalID string) error {
	m.mu.RLock()
	registration, ok := m.current[terminalID]
	m.mu.RUnlock()
	if !ok {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-registration.done:
		return nil
	}
}

// ExitHandlerFinished checks every shell that can still publish an exit for
// this tab. A close removes the current registration before it commits the
// database change. If that write fails, the tab can accept a restart.
func (m *Manager) ExitHandlerFinished(terminalID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for registration := range m.draining {
		if registration.id == terminalID {
			select {
			case <-registration.done:
			default:
				return false
			}
		}
	}
	return true
}

// IsExited returns true if the terminal exists and has exited.
func (m *Manager) IsExited(terminalID string) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return false
	}
	return t.IsExited()
}

// ExitCode returns the shell's exit code and true when terminalID is tracked
// and has exited, or (0, false) when unknown or still running.
func (m *Manager) ExitCode(terminalID string) (int, bool) {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return 0, false
	}
	return t.ExitCode()
}

// HangUpRequested reports whether the current terminal received a hang-up
// request before its exit was observed.
func (m *Manager) HangUpRequested(terminalID string) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()
	return ok && t.HangUpRequested()
}

// WaitForReadDrained blocks until the terminal's read goroutine drained (see
// Terminal.waitForReadDone). Returns false if the terminal is unknown.
//
// It waits with NO limit, which is why it is a test-only entry point: every
// caller of it stops the terminal first, so the reader is already ending.
// Production waits through installTerminal, which passes defaultReadDrainGrace.
func (m *Manager) WaitForReadDrained(terminalID string) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return false
	}
	t.waitForReadDone()
	return true
}

// UpdateTitle updates the title of a terminal in the in-memory metadata.
//
// THE CLEAN LIVES HERE, not at each caller, so no path can put a control
// character or a bidirectional override into a tab label. The rename RPC
// cleaned its own title and the post-spawn absorb did not, and the two writers
// are not the whole story: the manager's title is what ListTerminals reports
// while a terminal is live, so any future writer inherits the same duty.
// validate.CleanName is idempotent, so a caller that cleans first -- the rename
// RPC must, because it answers differently when the title cleans to nothing --
// passes its value through unchanged.
//
// A title that cleans to nothing LEAVES THE STORED ONE ALONE, the same answer
// the rename RPC gives: writing "" would leave the tab with no name at all.
// Reports whether the metadata now holds the cleaned title.
//
// A title for a shell that is not registered yet is remembered and becomes
// the installed title. The report stays false until that install: no live
// metadata holds it yet. Remembering it is what keeps a rename that lands
// while the PTY is still spawning — ListTerminals reads the manager title
// as soon as the shell is registered, and the launch title must not replace
// the rename in that window. A title that cleans to nothing does not forget
// one already remembered.
func (m *Manager) UpdateTitle(terminalID, title string) bool {
	clean := validate.CleanName(title)
	if clean == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if registration, ok := m.current[terminalID]; ok {
		registration.meta.Title = clean
		return true
	}
	m.setPendingTitleLocked(terminalID, clean)
	return false
}

// setPendingTitleLocked stores a title that arrived before registration.
// The caller holds m.mu.
func (m *Manager) setPendingTitleLocked(terminalID, title string) {
	if m.pendingTitles == nil {
		m.pendingTitles = make(map[string]string)
	}
	m.pendingTitles[terminalID] = title
}

// takePendingTitleLocked removes and returns a title stored before registration.
// The caller holds m.mu.
func (m *Manager) takePendingTitleLocked(terminalID string) (string, bool) {
	title, ok := m.pendingTitles[terminalID]
	if ok {
		delete(m.pendingTitles, terminalID)
	}
	return title, ok
}

// ScreenSource keeps an admitted screen replay available during Quake
// retirement. It holds only the buffer and its original shell identity.
type ScreenSource struct {
	buffer  *ScreenBuffer
	ShellID string
}

func (m *Manager) ScreenSource(id string) *ScreenSource {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if r := m.current[id]; r != nil {
		return &ScreenSource{buffer: r.terminal.screenBuf, ShellID: r.shellID}
	}
	return nil
}

// DeliverSnapshot serializes a forced replacement with live output so a
// delayed snapshot cannot erase a newer write on an existing watch.
func (s *ScreenSource) DeliverSnapshot(offset int64, force bool, send func([]byte, int64, bool)) {
	if force {
		s.buffer.deliverMu.Lock()
		defer s.buffer.deliverMu.Unlock()
		offset = 0
	}
	send(s.buffer.SnapshotSince(offset))
}

// ScreenSnapshotSince returns the bytes a subscriber needs to advance
// from afterOffset to the current head of the terminal's screen buffer,
// for the watch-event catch-up path. Reports ok=false if the terminal is
// unknown. See Terminal.ScreenSnapshotSince for the isSnapshot contract.
func (m *Manager) ScreenSnapshotSince(terminalID string, afterOffset int64) (data []byte, endOffset int64, isSnapshot bool, ok bool) {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return nil, 0, false, false
	}
	data, endOffset, isSnapshot = t.ScreenSnapshotSince(afterOffset)
	return data, endOffset, isSnapshot, true
}

// ScreenReplaySince reads retained bytes and geometry from one screen buffer.
func (m *Manager) ScreenReplaySince(terminalID, epoch string, offset int64, revision uint64) (ScreenReplay, bool) {
	m.mu.RLock()
	terminal, found := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()
	if !found {
		return ScreenReplay{}, false
	}
	return terminal.screenBuf.ScreenReplaySince(epoch, offset, revision)
}

// ScreenHasSuffix reports whether the live terminal's retained screen
// ends with needle. Returns false if the terminal is unknown.
func (m *Manager) ScreenHasSuffix(terminalID string, needle []byte) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()
	if !ok {
		return false
	}
	return t.ScreenHasSuffix(needle)
}

// AppendOutput injects synthetic output into the tracked terminal's screen
// buffer and output stream.
func (m *Manager) AppendOutput(terminalID string, data []byte) bool {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return false
	}
	t.AppendOutput(data)
	return true
}

// ResetModesAndAppendOutput injects a non-destructive terminal mode reset
// followed by data into the tracked terminal's screen buffer and output stream,
// returning the exact bytes written.
func (m *Manager) ResetModesAndAppendOutput(terminalID string, data []byte) ([]byte, bool) {
	m.mu.RLock()
	t, ok := m.currentTerminalLocked(terminalID)
	m.mu.RUnlock()

	if !ok {
		return nil, false
	}
	written := t.ResetModesAndAppendOutput(data)
	return written, len(written) > 0
}

// SnapshotTerminal returns a point-in-time copy of a single terminal's
// metadata and screen buffer, or ok=false if the terminal doesn't exist
// or has no screen data.
func (m *Manager) SnapshotTerminal(terminalID string) (snap TerminalSnapshot, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	registration, exists := m.current[terminalID]
	if !exists {
		return TerminalSnapshot{}, false
	}
	screen, _ := registration.terminal.ScreenSnapshot()
	if len(screen) == 0 {
		return TerminalSnapshot{}, false
	}
	return TerminalSnapshot{TerminalMeta: registration.meta, Screen: screen}, true
}

// GetMeta returns the current registration's metadata, or false when absent.
func (m *Manager) GetMeta(terminalID string) (TerminalMeta, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	registration, ok := m.current[terminalID]
	if !ok {
		return TerminalMeta{}, false
	}
	return registration.meta, true
}

// RootPIDs returns the PID of each running terminal's login shell, the root of
// the terminal's process tree, keyed by terminal id. A terminal whose shell
// exited is absent: the OS can give an exited shell's PID to a new process.
func (m *Manager) RootPIDs() map[string]int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pids := make(map[string]int32, len(m.current))
	for id, registration := range m.current {
		t := registration.terminal
		if t.IsExited() || t.ShellPID() <= 0 {
			continue
		}
		pids[id] = int32(t.ShellPID())
	}
	return pids
}

// ListTerminalIDs returns the IDs of all currently tracked terminals.
func (m *Manager) ListTerminalIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.current))
	for id := range m.current {
		ids = append(ids, id)
	}
	return ids
}

// TerminalEntry holds the ID, metadata, screen data and exit state for a terminal.
type TerminalEntry struct {
	ID     string
	Meta   TerminalMeta
	Screen []byte
	// ScreenEndOffset is the cumulative PTY byte offset at the end of
	// Screen. It counts PTY bytes only, and Screen leads with the mode
	// tracker's synthesized restore prefix (see ScreenBuffer.Snapshot).
	// Before the ring wraps, len(Screen) is therefore larger than this
	// offset by the length of that prefix; after the ring wraps, this
	// offset is the larger of the two because old bytes fell out of
	// Screen. Subscribers use this to seed their WatchEvents
	// after_offset so resubscribes pick up exactly where the snapshot
	// left off instead of replaying Screen.
	ScreenEndOffset int64
	ScreenTimeline  *ScreenTimeline
	Exited          bool
}

// buildEntryLocked snapshots one coherent current registration. The caller
// holds m.mu for reading or writing.
func (m *Manager) buildEntryLocked(registration *terminalRegistration) TerminalEntry {
	screen, offset, timeline := registration.terminal.screenBuf.snapshotWithTimeline()
	return TerminalEntry{ID: registration.id, Meta: registration.meta, Screen: screen,
		ScreenEndOffset: offset, ScreenTimeline: timeline, Exited: registration.terminal.IsExited()}
}

// ListByIDs returns terminals matching the given IDs.
func (m *Manager) ListByIDs(ids []string) []TerminalEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []TerminalEntry
	for _, id := range ids {
		if registration, ok := m.current[id]; ok {
			result = append(result, m.buildEntryLocked(registration))
		}
	}
	return result
}

// hangUpJoinGrace is the extra budget the whole HangUpAll set gets on top of
// the per-shell grace, so the joins of the exit goroutines can outlast it.
const hangUpJoinGrace = 5 * time.Second

// HangUpAll hangs up every terminal, escalates to Stop for one that is still
// alive after grace, and joins every exit goroutine before it returns.
//
// It is the orderly-shutdown sweep for the terminals that outlive
// Service.Shutdown. The join is what makes it a shutdown primitive rather
// than a stop: an exit goroutine whose handler persists the screen would
// otherwise run past the caller's database close. The current registration
// cannot serve that join: removal and restart replace it. The draining set retains each old
// registration until its own handler finishes.
//
// The sweep snapshots both maps under the read lock and keeps them: a
// terminal row survives the sweep. Service.Shutdown records early notices,
// and the exit handler combines that record with the actual hang-up request
// to preserve natural exits and the final screen.
//
// A grace of zero or less escalates at once. The escalation follows t.exitCh,
// the shell's own exit, and never registration.done: that completion also waits for the
// reader, which can spend defaultReadDrainGrace twice, so a wait on it could
// reach Stop for a shell that already exited, and Stop kills the nohup jobs
// the hang-up leaves alive.
//
// It returns the ids whose join gave up at the deadline, or nil.
func (m *Manager) HangUpAll(grace time.Duration) []string {
	m.mu.RLock()
	terminals := make([]*Terminal, 0, len(m.current))
	for _, registration := range m.current {
		terminals = append(terminals, registration.terminal)
	}
	exits := make([]*terminalRegistration, 0, len(m.draining))
	for registration := range m.draining {
		exits = append(exits, registration)
	}
	m.mu.RUnlock()

	// pending counts, per id, the goroutines whose completion the join is
	// waiting for: one for the shell sweep, one per exit goroutine. A count
	// above zero at the deadline is an id the sweep abandoned.
	var pendingMu sync.Mutex
	pending := make(map[string]int, len(terminals)+len(exits))

	var drain drain.Counter
	beginPending := func(id string) func() {
		pendingMu.Lock()
		pending[id]++
		pendingMu.Unlock()
		drain.Add()
		return func() {
			pendingMu.Lock()
			pending[id]--
			pendingMu.Unlock()
			drain.Done()
		}
	}
	for _, t := range terminals {
		finish := beginPending(t.ID())
		go func(t *Terminal) {
			defer finish()
			// The grace starts before any PTY close can block. A mock clock
			// must advance it before a stubborn shell can reach escalation.
			timer := m.clock.NewTimer(max(grace, 0), terminalHangUpTimerTag)
			defer timer.Stop(terminalHangUpTimerTag)
			hungUp := t.beginHangUp()
			if grace <= 0 {
				t.Stop()
				<-hungUp
				return
			}
			select {
			case <-t.exitCh:
			case <-timer.C:
				if !t.IsExited() {
					t.Stop()
				}
			}
			<-hungUp
		}(t)
	}
	joinFinished := make(chan struct{})
	defer close(joinFinished)
	for _, registration := range exits {
		finish := beginPending(registration.id)
		go func(registration *terminalRegistration) {
			defer finish()
			registration.waitForPublishers(joinFinished)
		}(registration)
	}

	// Keep the join allowance for immediate escalation, and cap the sum at
	// the largest duration so a very large grace cannot overflow it.
	const maxDuration = time.Duration(1<<63 - 1)
	joinTimeout := min(max(grace, 0), maxDuration-hangUpJoinGrace) + hangUpJoinGrace
	if drain.Wait(joinTimeout, "") {
		return nil
	}
	pendingMu.Lock()
	defer pendingMu.Unlock()
	ids := make([]string, 0, len(pending))
	for id, count := range pending {
		if count > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// LifecycleShell keeps process identities local to the two review samples.
type LifecycleShell struct {
	InstanceID string
	Processes  []procutil.ProcessIdentity
}

func (m *Manager) LifecycleProcesses(ctx context.Context) (map[string]LifecycleShell, error) {
	return m.lifecycleProcesses(ctx, procutil.SnapshotProcessTable)
}

func (m *Manager) lifecycleProcesses(ctx context.Context, scan func(context.Context) (*procutil.ProcessTable, error)) (map[string]LifecycleShell, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	live := make(map[string]*terminalRegistration)
	for id, reg := range m.current {
		if !reg.terminal.IsExited() {
			live[id] = reg
		}
	}
	m.mu.RUnlock()
	result := make(map[string]LifecycleShell, len(live))
	if len(live) == 0 {
		return result, nil
	}
	table, err := scan(ctx)
	if err != nil {
		return nil, err
	}
	starts := map[int]int64{}
	for _, r := range table.Records() {
		starts[r.PID] = r.StartTime
	}
	for id, reg := range live {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		shell := reg.terminal.ShellPID()
		if starts[shell] <= 0 || reg.shellID == "" {
			return nil, ErrTerminalShellChanged
		}
		processes, err := lifecycleDescendants(ctx, table, shell, starts)
		if err != nil {
			return nil, err
		}
		result[id] = LifecycleShell{InstanceID: reg.shellID, Processes: processes}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, reg := range m.current {
		if reg.terminal.IsExited() {
			continue
		}
		if reg != live[id] {
			return nil, ErrTerminalShellChanged
		}
		delete(live, id)
	}
	if len(live) > 0 {
		return nil, ErrTerminalShellChanged
	}
	return result, ctx.Err()
}
