package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/terminput"
)

func newTerminalAttachLeaf() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use:              "attach [terminal]",
		Short:            "Attach interactively to a remote terminal over E2EE (detach with Ctrl-])",
		QuietUnsupported: true,
		Long: `Attach this terminal interactively to a LeapMux terminal over the encrypted
Worker channel. Keystrokes travel straight to the remote PTY, output streams
live to stdout, and local window resizes forward automatically.

Press Ctrl-] (ASCII 0x1d, or the key set by --detach) to detach cleanly
without closing the remote shell.

To open a new terminal on a Worker and attach immediately in one step, use
"leapmux worker shell".`,
		Examples: []cli.Example{
			{Command: "leapmux terminal attach 4cbb3f34"},
			{Comment: "Attach with Ctrl-b as the detach key.", Command: "leapmux terminal attach 4cbb3f34 --detach ctrl-b"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("detach", "ctrl-]", "key sequence that detaches without closing the remote shell (e.g. ctrl-], ctrl-b, ctrl-a)")
			addTargetWorkspaceFlag(fs)
		},
		Complete: completeTargets,
		Run:      runTerminalAttach,
	})
	cli.DisallowInheritedFlags(cmd, "json", "format", "fields")
	return cmd
}

// parseDetachByte parses a single-byte control-key name like "ctrl-]" or
// "ctrl-b" using terminput and returns its raw byte.
func parseDetachByte(raw string) (byte, error) {
	trimmed := strings.TrimSpace(raw)
	key, err := terminput.ParseKey(trimmed)
	if err != nil {
		return 0, cli.Usagef("--detach must be a single-byte ctrl-<key> sequence such as ctrl-], ctrl-a, or ctrl-b; got %q", raw)
	}
	encoded := terminput.Input{Keys: []terminput.Key{key}}.Encode(terminput.Modes{})
	if !strings.HasPrefix(key.String(), "ctrl-") || len(encoded) != 1 {
		return 0, cli.Usagef("--detach must be a single-byte ctrl-<key> sequence such as ctrl-], ctrl-a, or ctrl-b; got %q", raw)
	}
	return encoded[0], nil
}

// terminalSizeFD selects the file descriptor to query for terminal dimensions.
// Checking stdout first ensures Windows GetConsoleScreenBufferInfo receives a
// console output handle rather than a stdin input handle.
func terminalSizeFD(out io.Writer, fallbackFD int) int {
	if f, ok := out.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return int(f.Fd())
	}
	if term.IsTerminal(int(os.Stdout.Fd())) {
		return int(os.Stdout.Fd())
	}
	return fallbackFD
}

// resetLocalTerminalModes resets sticky DEC private modes and SGR attributes on
// a local TTY before termios restoration so detaching from a full-screen TUI
// never leaves the host terminal app in alternate-screen, mouse-reporting, or
// bracketed-paste mode. CSI ? 1047 l exits the alternate screen buffer without
// running DECRC, so it is safe even when the session stayed on the normal screen.
const resetLocalTerminalModes = "\x1b[?1047l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1015l\x1b[?1004l\x1b[?2004l\x1b[?1l\x1b[?7h\x1b[?25h\x1b[0m"

// attachOutcome describes why an interactive attach session ended.
type attachOutcome uint8

const (
	attachOutcomeDetached attachOutcome = iota
	attachOutcomeExited
	attachOutcomeStartupFailed
	attachOutcomeEOF
	attachOutcomeCanceled
)

// attachResult reports how runTerminalAttachSession ended and the remote
// shell's exit code when known.
type attachResult struct {
	Outcome  attachOutcome
	ExitCode *int32
}

func copyInt32Ptr(v *int32) *int32 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func invocationOutWriter(inv *cli.Invocation) io.Writer {
	if inv.Printer != nil && inv.Printer.Out != nil {
		return inv.Printer.Out
	}
	return inv.Command.OutOrStdout()
}

func invocationErrWriter(inv *cli.Invocation) io.Writer {
	if inv.Printer != nil && inv.Printer.Err != nil {
		return inv.Printer.Err
	}
	return inv.Command.ErrOrStderr()
}

// queryLocalTTYSize reads the local terminal's dimensions when in is a TTY.
func queryLocalTTYSize(in io.Reader, out io.Writer) (cols, rows int, ok bool) {
	f, isFile := in.(*os.File)
	if !isFile || !term.IsTerminal(int(f.Fd())) {
		return 0, 0, false
	}
	sizeFD := terminalSizeFD(out, int(f.Fd()))
	cols, rows, err := term.GetSize(sizeFD)
	return cols, rows, err == nil && cols > 0 && rows > 0
}

// prepareLocalTTY puts a local TTY into raw mode, installs a SIGWINCH listener,
// and returns an idempotent cleanup function that resets sticky terminal modes
// (when out is a TTY) and restores termios.
func prepareLocalTTY(in io.Reader, out io.Writer) (func(), func() (int, int, bool), <-chan os.Signal, error) {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return func() {}, nil, nil, nil
	}
	ttyFD := int(f.Fd())
	oldState, rawErr := term.MakeRaw(ttyFD)
	if rawErr != nil {
		return nil, nil, nil, cli.Wrap(cli.CodeInternal, rawErr, "put the local terminal into raw mode")
	}
	sizeFD := terminalSizeFD(out, ttyFD)
	outIsTTY := isTerminalWriter(out)
	winch, stopWinch := notifyResizeSignals()
	cleanup := sync.OnceFunc(func() {
		stopWinch()
		if outIsTTY {
			_, _ = io.WriteString(out, resetLocalTerminalModes)
		}
		_ = term.Restore(ttyFD, oldState)
	})
	getSize := func() (int, int, bool) {
		cols, rows, err := term.GetSize(sizeFD)
		return cols, rows, err == nil && cols > 0 && rows > 0
	}
	return cleanup, getSize, winch, nil
}

// writeDetachHint prints a short re-attach command to stderr after detaching
// from an interactive terminal session.
func writeDetachHint(errOut io.Writer, terminalID string, ephemeral bool) {
	if errOut == nil || terminalID == "" {
		return
	}
	shortID := cli.ShortID(terminalID)
	if ephemeral {
		_, _ = fmt.Fprintf(errOut, "\nDetached from ephemeral terminal %s. The temporary SSH Hub is shutting down.\n", shortID)
		return
	}
	_, _ = fmt.Fprintf(errOut, "\nDetached from terminal %s. Re-attach with: leapmux terminal attach %s\n", shortID, shortID)
}

type attachRPCCall func(ctx context.Context, method string, req, resp proto.Message) error

func sendAttachResize(ctx context.Context, call attachRPCCall, terminalID string, cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	rCtx, rCancel := rpcDeadline(ctx)
	_ = call(rCtx, leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{
		TerminalId: terminalID,
		Cols:       uint32(cols),
		Rows:       uint32(rows),
	}, nil)
	rCancel()
}

func syncAttachSize(ctx context.Context, call attachRPCCall, terminalID string, getSize func() (cols, rows int, ok bool)) {
	cols, rows, ok := getSize()
	if !ok || cols <= 0 || rows <= 0 {
		return
	}
	sendAttachResize(ctx, call, terminalID, cols, rows)
}

func sendAttachInput(ctx context.Context, call attachRPCCall, terminalID string, data []byte) error {
	sendCtx, sendCancel := rpcDeadline(ctx)
	defer sendCancel()
	return call(sendCtx, leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{
		TerminalId: terminalID,
		Data:       data,
	}, nil)
}

type readDeadliner interface {
	SetReadDeadline(time.Time) error
}

type attachSessionDeps struct {
	openTransport func(ctx context.Context) (*workerWatchTransport, error)
	// initialTransport optionally supplies an already-open Worker transport
	// (such as the channel used for OpenTerminal) so attach reuses it without a
	// second E2EE handshake. runTerminalAttachSession takes ownership and closes
	// it on exit or reconnect.
	initialTransport *workerWatchTransport
	// initialInfo optionally supplies the terminal's starting state (such as a
	// freshly opened terminal at offset 0), skipping the initial ListTerminals RPC.
	initialInfo *leapmuxv1.TerminalInfo
	// initialCols and initialRows record dimensions already sent to the Worker
	// (for example in OpenTerminalRequest) so an unchanged initial ResizeTerminal
	// RPC can be skipped.
	initialCols  int
	initialRows  int
	fallbackCall attachRPCCall
	clock        quartz.Clock
	// prepareLocalTerminal optionally puts a local TTY into raw mode once the
	// remote terminal is confirmed live, and returns cleanup, a size reader,
	// and a resize notification channel.
	prepareLocalTerminal func() (cleanup func(), getSize func() (cols, rows int, ok bool), winch <-chan os.Signal, err error)
	// beforeClose optionally runs after the local TTY is restored and before
	// the active transport closes, allowing callers (such as `leapmux worker shell`)
	// to reuse the open E2EE channel for teardown RPCs like CloseTab.
	beforeClose func(ctx context.Context, res attachResult, runErr error, call attachRPCCall)
}

func runTerminalAttach(inv *cli.Invocation) (any, error) {
	detachByte, err := parseDetachByte(stringFlag(inv, "detach"))
	if err != nil {
		return nil, err
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	callSession := s.timed()
	got, err := callSession.resolveTab(resolve.KindTerminal, inv.Arg("terminal"), resolve.Need{WorkerID: true})
	if err == nil {
		err = maybePreflightWorker(callSession.ctx, s.c, got.WorkerID)
	}
	callSession.Close()
	if err != nil {
		return nil, err
	}

	out := invocationOutWriter(inv)
	errOut := invocationErrWriter(inv)
	in := inv.Stdin
	if in == nil {
		in = os.Stdin
	}

	deps := attachSessionDeps{
		openTransport: func(ctx context.Context) (*workerWatchTransport, error) {
			return newWorkerWatchTransport(ctx, s.c, got.WorkerID)
		},
		fallbackCall: func(ctx context.Context, method string, req, resp proto.Message) error {
			return callInnerRPC(ctx, s.c, got.WorkerID, method, req, resp)
		},
		clock: quartz.NewReal(),
		prepareLocalTerminal: func() (func(), func() (int, int, bool), <-chan os.Signal, error) {
			return prepareLocalTTY(in, out)
		},
	}
	res, err := runTerminalAttachSession(s.ctx, got.ID, detachByte, in, out, deps)
	if err == nil && res.Outcome == attachOutcomeDetached {
		writeDetachHint(errOut, got.ID, s.ephemeral)
	}
	return nil, err
}

// runTerminalAttachSession runs an interactive attach session over ONE shared
// workerWatchTransport tracked in activeTransport so ListTerminals,
// WatchEvents, ResizeTerminal, SendInput, and optional beforeClose teardown
// share a single E2EE channel and survive watch reconnects.
func runTerminalAttachSession(
	parentCtx context.Context,
	terminalID string,
	detachByte byte,
	in io.Reader,
	out io.Writer,
	deps attachSessionDeps,
) (attachResult, error) {
	clock := deps.clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	initialWT := deps.initialTransport
	if initialWT == nil {
		var err error
		initialWT, err = deps.openTransport(parentCtx)
		if err != nil {
			return attachResult{}, err
		}
	}
	var activeTransport atomic.Pointer[workerWatchTransport]
	activeTransport.Store(initialWT)

	// firstOpen tracks ownership of initialWT. Once the feed claims it on its
	// first openTransport call, the feed's release callback closes initialWT.
	// If this function returns before the feed claims it, the defer below
	// closes initialWT.
	var firstOpen atomic.Bool
	firstOpen.Store(true)
	defer func() {
		if firstOpen.Swap(false) {
			activeTransport.CompareAndSwap(initialWT, nil)
			initialWT.close()
		}
	}()

	info := deps.initialInfo
	if info == nil {
		infoCtx, infoCancel := rpcDeadline(parentCtx)
		var err error
		info, err = readTerminalInfo(infoCtx, initialWT.Call, terminalID)
		infoCancel()
		if err != nil {
			return attachResult{}, err
		}
	}

	// Inspect status before entering raw mode or subscribing so an exited
	// or failed shell never puts the local terminal in raw mode or replays
	// its screen twice.
	switch info.GetStatus() {
	case leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED:
		return attachResult{Outcome: attachOutcomeStartupFailed}, terminalStartupFailedError(terminalID, info.GetStartupError())
	case leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED:
		if len(info.GetScreen()) > 0 {
			if _, err := out.Write(info.GetScreen()); err != nil {
				return attachResult{}, err
			}
		}
		return attachResult{Outcome: attachOutcomeExited, ExitCode: exitCodeOf(info)}, nil
	default:
	}

	var (
		getSize     func() (cols, rows int, ok bool)
		winch       <-chan os.Signal
		cleanupOnce = func() {}
	)
	if deps.prepareLocalTerminal != nil {
		cleanup, sz, wch, err := deps.prepareLocalTerminal()
		if err != nil {
			return attachResult{}, err
		}
		getSize, winch = sz, wch
		if cleanup != nil {
			cleanupOnce = sync.OnceFunc(cleanup)
			defer cleanupOnce()
		}
	}

	callRPC := func(callCtx context.Context, method string, req, resp proto.Message) error {
		if wt := activeTransport.Load(); wt != nil {
			return wt.Call(callCtx, method, req, resp)
		}
		if deps.fallbackCall != nil {
			return deps.fallbackCall(callCtx, method, req, resp)
		}
		return errWatchEnded
	}

	ctx, cancel := context.WithCancel(parentCtx)
	var auxWG sync.WaitGroup
	if getSize != nil {
		if cols, rows, ok := getSize(); ok && cols > 0 && rows > 0 && (cols != deps.initialCols || rows != deps.initialRows) {
			sendAttachResize(ctx, callRPC, terminalID, cols, rows)
		}
		if winch != nil {
			auxWG.Go(func() {
				for {
					select {
					case <-ctx.Done():
						return
					case <-winch:
						syncAttachSize(ctx, callRPC, terminalID, getSize)
					}
				}
			})
		}
	}

	feedSource := screenFeedSource{
		openTransport: func(openCtx context.Context) (streamevents.Transport, func(), error) {
			var wt *workerWatchTransport
			if firstOpen.Swap(false) {
				wt = initialWT
			} else {
				var openErr error
				wt, openErr = deps.openTransport(openCtx)
				if openErr != nil {
					return nil, nil, openErr
				}
				activeTransport.Store(wt)
			}
			release := func() {
				activeTransport.CompareAndSwap(wt, nil)
				wt.close()
			}
			return wt.transport, release, nil
		},
		clock: clock,
	}

	var feedWG sync.WaitGroup
	items := make(chan screenFeedItem, 32)
	startTerminalOutputFeed(ctx, &feedWG, feedSource, terminalID, info.GetScreenEndOffset(), items)

	defer func() {
		cancel()
		feedWG.Wait()
		auxWG.Wait()
	}()

	sendFn := func(sendCtx context.Context, data []byte) error {
		return sendAttachInput(sendCtx, callRPC, terminalID, data)
	}
	res, runErr := runAttachLoop(ctx, terminalID, info, detachByte, in, out, items, sendFn)
	// Restore the local TTY before running beforeClose so any teardown notice
	// prints in cooked mode, while activeTransport stays open for teardown RPCs.
	cleanupOnce()
	if deps.beforeClose != nil {
		deps.beforeClose(parentCtx, res, runErr, callRPC)
	}
	return res, runErr
}

// clearScreenAndHome clears the local viewport and resets the cursor before
// writing a reconnect snapshot so old bytes do not bleed through.
const clearScreenAndHome = "\x1b[2J\x1b[H"

// runAttachLoop streams PTY output from items to out while forwarding stdin
// keystrokes asynchronously via sendInput in strict FIFO order until detach,
// shell exit, EOF, or context cancellation.
func runAttachLoop(
	parentCtx context.Context,
	terminalID string,
	info *leapmuxv1.TerminalInfo,
	detachByte byte,
	in io.Reader,
	out io.Writer,
	items <-chan screenFeedItem,
	sendInput func(context.Context, []byte) error,
) (attachResult, error) {
	sawInitialScreen := len(info.GetScreen()) > 0
	initialEndOffset := info.GetScreenEndOffset()
	if sawInitialScreen {
		if _, err := out.Write(info.GetScreen()); err != nil {
			return attachResult{}, err
		}
	}

	ctx, cancel := context.WithCancel(parentCtx)

	// Send keystrokes on an ordered background goroutine so SendInput round-trip
	// latency never stalls incoming PTY output rendering.
	inputQueue := make(chan []byte, 64)
	inputErrCh := make(chan error, 1)
	var senderWG sync.WaitGroup
	senderWG.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case data, ok := <-inputQueue:
				if !ok {
					return
				}
				if err := sendInput(ctx, data); err != nil {
					select {
					case inputErrCh <- err:
					default:
					}
					return
				}
			}
		}
	})

	// Decouple blocking stdin reads from the select loop. Interrupting a real
	// TTY os.Stdin read is not portable because SetReadDeadline returns
	// os.ErrNoDeadline on TTY devices, so the stdin goroutine is not joined on
	// teardown; pollable pipes, sockets, and test readers unblock promptly when
	// SetReadDeadline(time.Now()) fires below.
	type stdinChunk struct {
		data []byte
		err  error
	}
	stdinCh := make(chan stdinChunk, 16)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, rerr := in.Read(buf)
			if n > 0 {
				select {
				case stdinCh <- stdinChunk{data: bytes.Clone(buf[:n])}:
				case <-ctx.Done():
					return
				}
			}
			if rerr != nil {
				if ctx.Err() != nil && errors.Is(rerr, os.ErrDeadlineExceeded) {
					return
				}
				select {
				case stdinCh <- stdinChunk{err: rerr}:
				case <-ctx.Done():
				}
				return
			}
		}
	}()

	defer func() {
		cancel()
		if dl, ok := in.(readDeadliner); ok {
			_ = dl.SetReadDeadline(time.Now())
		}
		senderWG.Wait()
	}()

	initialSnapshotPending := sawInitialScreen
	receivedOutput := sawInitialScreen
	for {
		select {
		case <-ctx.Done():
			return attachResult{Outcome: attachOutcomeCanceled}, nil
		case sendErr := <-inputErrCh:
			return attachResult{}, sendErr
		case sc := <-stdinCh:
			if len(sc.data) > 0 {
				chunk := sc.data
				if idx := bytes.IndexByte(chunk, detachByte); idx >= 0 {
					if idx > 0 {
						select {
						case inputQueue <- chunk[:idx]:
						case sendErr := <-inputErrCh:
							return attachResult{}, sendErr
						case <-ctx.Done():
							return attachResult{Outcome: attachOutcomeCanceled}, nil
						}
					}
					// Drain queued keystrokes in order before canceling ctx on detach.
					close(inputQueue)
					senderWG.Wait()
					select {
					case sendErr := <-inputErrCh:
						return attachResult{}, sendErr
					default:
						return attachResult{Outcome: attachOutcomeDetached}, nil
					}
				}
				select {
				case inputQueue <- chunk:
				case sendErr := <-inputErrCh:
					return attachResult{}, sendErr
				case <-ctx.Done():
					return attachResult{Outcome: attachOutcomeCanceled}, nil
				}
			}
			if sc.err != nil {
				if errors.Is(sc.err, io.EOF) {
					close(inputQueue)
					senderWG.Wait()
					select {
					case sendErr := <-inputErrCh:
						return attachResult{}, sendErr
					default:
						return attachResult{Outcome: attachOutcomeEOF}, nil
					}
				}
				return attachResult{}, sc.err
			}
		case item := <-items:
			if done, feedErr := terminalFeedItemStatus(terminalID, item); done {
				return attachResult{}, feedErr
			}
			if data := item.event.GetData(); data != nil {
				chunk := data.GetData()
				if data.GetIsSnapshot() {
					skipDuplicate := initialSnapshotPending && data.GetEndOffset() == initialEndOffset
					initialSnapshotPending = false
					if !skipDuplicate {
						if receivedOutput {
							if _, err := io.WriteString(out, clearScreenAndHome); err != nil {
								return attachResult{}, err
							}
						}
						if len(chunk) > 0 {
							if _, err := out.Write(chunk); err != nil {
								return attachResult{}, err
							}
						}
						receivedOutput = true
					}
				} else {
					if data.GetReplayComplete() || len(chunk) > 0 {
						initialSnapshotPending = false
					}
					if len(chunk) > 0 {
						receivedOutput = true
						if _, err := out.Write(chunk); err != nil {
							return attachResult{}, err
						}
					}
				}
			}
			if sc := item.event.GetStatusChange(); sc != nil {
				switch sc.GetStatus() {
				case leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED:
					return attachResult{Outcome: attachOutcomeExited, ExitCode: copyInt32Ptr(sc.ExitCode)}, nil
				case leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED:
					return attachResult{Outcome: attachOutcomeStartupFailed}, terminalStartupFailedError(terminalID, sc.GetStartupError())
				default:
				}
			}
			if closed := item.event.GetClosed(); closed != nil {
				return attachResult{Outcome: attachOutcomeExited, ExitCode: copyInt32Ptr(closed.ExitCode)}, nil
			}
		}
	}
}
