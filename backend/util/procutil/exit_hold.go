package procutil

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// exitHolds lets a process finish work that it must not leave half done
// before it ends. A caller holds the exit around such work, and the process
// then survives the two signals that end a short-lived command without a
// handler: SIGHUP and SIGPIPE.
//
// The work that this exists for is a token rotation of the CLI. The hub
// retires the old refresh secret when it answers, so a process that ends
// between that answer and the write of the credential file leaves a secret
// that the hub rotated away. The next refresh presents it, the hub reads that
// as a reuse, and it revokes the credential.
//
// While a hold is active, the process subscribes to SIGPIPE, and to SIGHUP
// unless it started with SIGHUP ignored. A closing terminal, the end of an ssh
// that ran the command as its ProxyCommand, and a closed standard output then
// do not end the process. The first SIGHUP of a hold prints a notice that the
// process ends after the work. When the last hold ends, the process
// unsubscribes. If a SIGHUP arrived, the process then ends by SIGHUP before
// any later code runs, so that the hang-up takes effect after the work, and
// main cannot exit with the status of the command first.
//
// The kernel delivers a signal some time after it is sent: on macOS, a
// millisecond or more. A SIGHUP that arrives after the last hold ends has the
// effect that it has without a hold, and the process may exit with its own
// status before it arrives. The notice tells a caller that the hang-up
// arrived during the hold.
//
// A hold never takes SIGINT or SIGTERM. The first one already ends a command
// in order (cli.WithInterrupt), and the rotation continues, because it is
// detached from that cancellation. A hold that took them could not be stopped
// with Ctrl-C while a request to the hub hangs.
type exitHolds struct {
	// hangUp is the signals of a hang-up to take during a hold. It is empty
	// when the process started with SIGHUP ignored.
	hangUp      []os.Signal
	subscribe   func(chan<- os.Signal, ...os.Signal)
	unsubscribe func(chan<- os.Signal)
	// noticeHangUp states that a hang-up arrived during a hold. It runs at
	// most once a period, on a goroutine of its own, so a notice that blocks,
	// as a write to a full pipe does, delays no release.
	noticeHangUp func()
	// raiseHangUp ends the process by SIGHUP. The production function never
	// returns (see raiseHangUp of exit_hold_unix.go).
	raiseHangUp func()

	mu sync.Mutex
	// idle wakes seal when active drops to zero.
	idle   *sync.Cond
	active int
	sealed bool
	// hangUps, hungUp and pipes are the channels of the current period: from
	// the first hold to the last release. Each period makes new ones, so a
	// signal of one period never reaches the next. hangUps and hungUp are nil
	// when hangUp is empty.
	hangUps chan os.Signal
	// hungUp receives, once the release closes hangUps, whether a hang-up
	// arrived during the period (see watchHangUps).
	hungUp chan bool
	pipes  chan os.Signal
}

// newExitHolds returns an exitHolds on the given signal functions. Production
// passes signal.Notify, signal.Stop, a notice on standard error, and
// raiseHangUp. A test records the calls.
func newExitHolds(
	hangUp []os.Signal,
	subscribe func(chan<- os.Signal, ...os.Signal),
	unsubscribe func(chan<- os.Signal),
	noticeHangUp func(),
	raiseHangUp func(),
) *exitHolds {
	h := &exitHolds{hangUp: hangUp, subscribe: subscribe, unsubscribe: unsubscribe, noticeHangUp: noticeHangUp, raiseHangUp: raiseHangUp}
	h.idle = sync.NewCond(&h.mu)
	return h
}

// hold marks the start of work that the process must finish before it ends,
// and returns the function that marks its end. release is idempotent.
//
// ok is false after seal: the process is ending, and the caller must not
// start the work. release then does nothing.
func (h *exitHolds) hold() (release func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return func() {}, false
	}
	if h.active == 0 {
		// The first hold of a period subscribes. A further one finds the
		// subscription in place.
		if len(h.hangUp) > 0 {
			// Capacity one: a closing terminal sends SIGHUP more than once,
			// and the hold needs to know only that one arrived.
			h.hangUps = make(chan os.Signal, 1)
			h.hungUp = make(chan bool, 1)
			h.subscribe(h.hangUps, h.hangUp...)
			go watchHangUps(h.hangUps, h.hungUp, h.noticeHangUp)
		}
		// A subscription is what turns SIGPIPE into a failed write. Nothing
		// reads this channel.
		h.pipes = make(chan os.Signal, 1)
		h.subscribe(h.pipes, syscall.SIGPIPE)
	}
	h.active++
	var once sync.Once
	return func() { once.Do(h.release) }, true
}

// watchHangUps reads the hang-ups of one period until the release closes
// hangUps. It starts the notice at the first one, and then sends on hungUp
// whether one arrived.
func watchHangUps(hangUps <-chan os.Signal, hungUp chan<- bool, notice func()) {
	arrived := false
	for range hangUps {
		if !arrived {
			arrived = true
			go notice()
		}
	}
	hungUp <- arrived
}

// release ends one hold. The last one of a period unsubscribes both channels
// first, and then raises one SIGHUP when one arrived during the period. It
// raises while it holds mu, so seal cannot return, and main cannot exit with
// another status, before the hang-up ends the process.
func (h *exitHolds) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.active--
	if h.active > 0 {
		return
	}
	hungUp := false
	if h.hangUps != nil {
		// signal.Stop delivers each hang-up that the runtime received before
		// it returns, and none after, so the channel can close: the watcher
		// then reads the rest and answers.
		h.unsubscribe(h.hangUps)
		close(h.hangUps)
		hungUp = <-h.hungUp
		h.hangUps, h.hungUp = nil, nil
	}
	h.unsubscribe(h.pipes)
	h.pipes = nil
	h.idle.Broadcast()
	if hungUp {
		h.raiseHangUp()
	}
}

// seal waits until no hold is active, and then refuses every later hold. It
// tests the count and sets the mark under one lock, so no hold can start
// between the two.
func (h *exitHolds) seal() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for h.active > 0 {
		h.idle.Wait()
	}
	h.sealed = true
}

// HangUpNotice is the line that a process writes to standard error when a
// SIGHUP arrives while it holds its exit.
const HangUpNotice = "notice: received SIGHUP; exiting after the work in progress completes"

// noticeHangUpOnStderr writes HangUpNotice to standard error. A failed write
// changes nothing: the terminal that hung up may be the standard error.
func noticeHangUpOnStderr() {
	_, _ = io.WriteString(os.Stderr, HangUpNotice+"\n")
}

// processExitHolds is the holds of this process.
var processExitHolds = newExitHolds(hangUpSignals(), signal.Notify, signal.Stop, noticeHangUpOnStderr, raiseHangUp)

// HoldExit marks the start of work that this process must finish before it
// ends, such as a token rotation, and returns the function that marks its end.
// See exitHolds for what a hold does.
//
// ok is false after SealExit: the process is ending, and the caller must not
// start the work.
func HoldExit() (release func(), ok bool) {
	return processExitHolds.hold()
}

// SealExit waits for every hold of this process to end, and then refuses
// every later one. main calls it before it exits, so a command that returns
// while another goroutine still holds the exit does not cut that work off.
//
// Only main calls it. A sealed process starts no held work again.
func SealExit() {
	processExitHolds.seal()
}
