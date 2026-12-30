// Package trackedproc runs a command together with its whole process tree. It copies the output of the
// command, and it stops each process that the command left behind.
//
// `leapmux worker exec`, the verification of an integration, and the sources of an Automation use it.
package trackedproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/coder/quartz"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/procutil"
)

const processPipeReadTimeout = 5 * time.Second

type commandOutputPipe struct {
	file   *os.File
	mu     sync.Mutex
	exited bool
}

func (p *commandOutputPipe) startDrain() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Apply the deadline to a read already in progress when the child exits.
	if err := p.file.SetReadDeadline(time.Now().Add(processPipeReadTimeout)); err != nil {
		// Windows anonymous pipes are not pollable. Closing the owned Job
		// Object above already closed the child writers. Drain through EOF.
		if errors.Is(err, os.ErrNoDeadline) {
			return nil
		}
		return errors.Join(err, p.file.Close())
	}
	p.exited = true
	return nil
}

func (p *commandOutputPipe) Read(buf []byte) (int, error) {
	p.mu.Lock()
	if p.exited {
		// A write to the destination may have blocked since the previous read.
		if err := p.file.SetReadDeadline(time.Now().Add(processPipeReadTimeout)); err != nil {
			p.mu.Unlock()
			return 0, err
		}
	}
	p.mu.Unlock()
	n, err := p.file.Read(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return n, fmt.Errorf("process output did not drain before the pipe deadline: %w", err)
	}
	return n, err
}

// Command is a started command. It keeps the pipe and process results independent. os/exec
// suppresses its copy error when the native wait also returns an ExitError.
type Command struct {
	owner              *procutil.ProcessOwner
	ownerCanceled      chan struct{}
	readEnds           []*commandOutputPipe
	copyErrors         chan error
	stopTracking       func() error
	cleanupUnconfirmed bool
}

// Start starts cmd and copies its output to stdout and stderr, each from a goroutine of its own. When
// stderr is nil, both outputs go to stdout in the order in which the command wrote them. The caller
// must call Wait.
func Start(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer) (*Command, error) {
	return StartWithHook(cmd, clock, stdout, stderr, nil)
}

// StartWithHook is Start for a test that must act before the cancellation of the context stops the
// command.
func StartWithHook(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer, beforeOwnerCancel func(*exec.Cmd)) (*Command, error) {
	c := &Command{owner: procutil.PrepareProcess(cmd), ownerCanceled: make(chan struct{}), copyErrors: make(chan error, 2)}
	if cancelOwner := cmd.Cancel; cancelOwner != nil {
		// os/exec calls Cancel at most once. Wire any test hook before cmd.Start
		// so os/exec's watchCtx goroutine never races on cmd.Cancel.
		cmd.Cancel = func() error {
			defer close(c.ownerCanceled)
			if beforeOwnerCancel != nil {
				beforeOwnerCancel(cmd)
			}
			return cancelOwner()
		}
	}
	destinations, childEnds := []io.Writer{stdout, stderr}, []*io.Writer{&cmd.Stdout, &cmd.Stderr}
	if stderr == nil {
		destinations, childEnds = destinations[:1], childEnds[:1]
	}
	for _, childEnd := range childEnds {
		readEnd, writeEnd, err := os.Pipe()
		if err != nil {
			c.closeOutput()
			return nil, err
		}
		c.readEnds = append(c.readEnds, &commandOutputPipe{file: readEnd})
		*childEnd = writeEnd
		defer func() { _ = writeEnd.Close() }()
	}
	if stderr == nil {
		cmd.Stderr = cmd.Stdout
	}
	if err := c.owner.Start(); err != nil {
		c.closeOutput()
		return nil, err
	}
	c.stopTracking = observeCommand(clock, c.owner)
	for i, dst := range destinations {
		go func() {
			_, err := io.Copy(dst, c.readEnds[i])
			c.copyErrors <- err
		}()
	}
	return c, nil
}

func observeCommand(clock quartz.Clock, owner *procutil.ProcessOwner) func() error {
	if runtime.GOOS == "windows" {
		// The Job Object retains descendants after the root exits.
		return func() error { return nil }
	}
	ctx, stop := context.WithCancel(context.Background())
	var observationErr error
	observation := clock.TickerFunc(ctx, 250*time.Millisecond, func() error {
		// Capture creation identities while the original process can establish ownership.
		if _, err := owner.ObserveTree(ctx); err != nil && ctx.Err() == nil {
			observationErr = err
		}
		return nil
	})
	return func() error {
		stop()
		_ = observation.Wait()
		return observationErr
	}
}

func (c *Command) closeOutput() {
	for _, readEnd := range c.readEnds {
		_ = readEnd.file.Close()
	}
}

// Owner returns the owner of the process tree, for a signal.
func (c *Command) Owner() *procutil.ProcessOwner { return c.owner }

// OwnerCanceled returns a channel that closes after the owner canceled the command, because the
// context of the command ended. It stays open when the root exits first.
func (c *Command) OwnerCanceled() <-chan struct{} { return c.ownerCanceled }

// CleanupUnconfirmed reports whether a process of the command can still run after Wait returned.
func (c *Command) CleanupUnconfirmed() bool { return c.cleanupUnconfirmed }

// Wait waits for the command, stops what is left of its process tree, and copies the rest of its
// output. It calls stopDeadline as soon as the command itself ended. The second result is the cause
// of the end of ctx when it ended the command, and nil when the command ended first.
func (c *Command) Wait(ctx context.Context, stopDeadline context.CancelFunc) (*pb.ProcessExited, error) {
	waitErr := c.owner.Wait()
	if stopDeadline != nil {
		stopDeadline()
	}
	cause := context.Cause(ctx)
	// When the root exited before owner.Cancel ran, ProcessState holds the
	// child's natural exit (zero, non-zero, or signal); a late deadline or
	// cancellation must not overwrite it.
	if cause != nil && !c.owner.CanceledWhileRunning() && c.owner.ProcessState() != nil {
		cause = nil
	}
	cleanupErr := errors.Join(c.stopTracking(), c.owner.Close())
	defer c.closeOutput()
	var drainErr error
	for _, pipe := range c.readEnds {
		drainErr = errors.Join(drainErr, pipe.startDrain())
	}
	for range c.readEnds {
		drainErr = errors.Join(drainErr, <-c.copyErrors)
	}
	c.cleanupUnconfirmed = cleanupErr != nil || errors.Is(drainErr, os.ErrDeadlineExceeded)
	return commandOutcome(c.owner, cause, waitErr, cleanupErr, drainErr), cause
}

func commandOutcome(owner *procutil.ProcessOwner, cause, waitErr, cleanupErr, drainErr error) *pb.ProcessExited {
	res := &pb.ProcessExited{}
	var problems []error
	if cleanupErr != nil {
		problems = append(problems, fmt.Errorf("process cleanup unconfirmed: %w", cleanupErr))
	}
	if drainErr != nil {
		problems = append(problems, fmt.Errorf("process output or cleanup incomplete: %w", drainErr))
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		res.TimedOut = true
	case cause != nil:
		problems = append(problems, cause)
	case waitErr != nil && !errors.As(waitErr, &exit):
		problems = append(problems, fmt.Errorf("process output or cleanup incomplete: %w", waitErr))
	case len(problems) == 0:
		state := owner.ProcessState()
		code := int32(state.ExitCode())
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			res.Signal = int32(status.Signal())
			code = 128 + res.Signal
		}
		res.ExitCode = &code
	}
	if err := errors.Join(problems...); err != nil {
		res.Failure = err.Error()
	}
	return res
}
