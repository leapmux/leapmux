//go:build darwin || linux

package wakelock

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
)

// helperLock holds the sleep lock through a helper process. The operating system
// drops the lock when that process ends, so three rules follow:
//
//   - Release ends the helper, and waits until it is gone.
//   - Acquire starts a new helper when the last one ended by itself.
//   - The helper must end when this process dies, also after a SIGKILL. Its
//     standard input is a pipe that this process never writes to. The kernel
//     closes the pipe with this process, and the helper reads the end of the
//     file. A helper that does not read its input needs a way of its own, such
//     as `caffeinate -w`.
//
// A parent-death signal (Pdeathsig) cannot replace the pipe: Linux sends it when
// the OS THREAD that started the child ends, and the Go runtime can end that
// thread while this process still runs.
type helperLock struct {
	name   string
	args   []string
	helper *lockHelper
	// lossReported limits the warnings of a helper that ends each time to one.
	lossReported bool
}

// lockHelper is one started helper process.
type lockHelper struct {
	cmd   *exec.Cmd
	stdin io.Closer
	// exited closes after the process ended. waitErr is readable from then on.
	exited  chan struct{}
	waitErr error
}

func (l *helperLock) Acquire() error {
	if l.helper != nil {
		select {
		case <-l.helper.exited:
			l.reportLoss(l.helper.waitErr)
			l.helper = nil
		default:
			return nil
		}
	}
	cmd := exec.Command(l.name, l.args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("prepare %s: %w", l.name, err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", l.name, err)
	}
	helper := &lockHelper{cmd: cmd, stdin: stdin, exited: make(chan struct{})}
	go func() {
		helper.waitErr = cmd.Wait()
		close(helper.exited)
	}()
	l.helper = helper
	slog.Debug("sleep lock acquired", "helper", l.name, "pid", cmd.Process.Pid)
	return nil
}

// reportLoss logs that the helper ended although nobody released the lock.
func (l *helperLock) reportLoss(waitErr error) {
	level := slog.LevelWarn
	if l.lossReported {
		level = slog.LevelDebug
	}
	l.lossReported = true
	slog.Log(context.Background(), level, "the helper process of the sleep lock ended too early, so the computer could sleep",
		"helper", l.name, "error", waitErr)
}

func (l *helperLock) Release() error {
	helper := l.helper
	if helper == nil {
		return nil
	}
	l.helper = nil
	// The pipe first: a child of the helper reads it, and nothing kills that
	// child. Wait closes the pipe too, so a second close is no failure.
	_ = helper.stdin.Close()
	if err := helper.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("end %s: %w", l.name, err)
	}
	<-helper.exited
	slog.Debug("sleep lock released", "helper", l.name)
	return nil
}
