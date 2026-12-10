//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// A long-lived command must finish its shutdown even when its stderr peer has
// died: a lost stderr must return EPIPE from the log writes, not raise the
// runtime's fatal SIGPIPE. These tests close the stderr read end while the
// command runs, then signal it, and require a clean exit.

// childTimeout is the generous ceiling for one readiness wait. Only a failure
// path waits for it.
const childTimeout = 60 * time.Second

// lostStderrProcess is a running command whose stderr the test can revoke the
// way a dead pipe peer does.
type lostStderrProcess struct {
	cmd        *exec.Cmd
	stderr     *os.File
	output     testutil.LogBuffer
	exited     chan error
	waited     chan struct{}
	reaped     chan struct{}
	stderrDone chan struct{}
}

// isolatedChildEnv returns a copy of os.Environ() with a per-test sandboxed
// HOME, XDG directories, and unique LEAPMUX_HUB_LISTEN so parallel subprocess
// tests never mutate process-wide environment variables or collide on sockets.
func isolatedChildEnv(t *testing.T) []string {
	t.Helper()
	home := filepath.Clean(testutil.ShortTempDir(t, "lm"))
	skip := map[string]bool{
		"HOME":               true,
		"XDG_CONFIG_HOME":    true,
		"XDG_DATA_HOME":      true,
		"XDG_STATE_HOME":     true,
		"XDG_CACHE_HOME":     true,
		"XDG_RUNTIME_DIR":    true,
		"LEAPMUX_HUB_LISTEN": true,
	}
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if ok && skip[name] {
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		runMainEnv+"=1",
		"HOME="+home,
		"XDG_RUNTIME_DIR="+filepath.Join(home, "r"),
		"LEAPMUX_HUB_LISTEN="+locallistentest.UniqueListenURL(t, "leapmux-cmd-test"),
	)
}

// startWithStderrPipe starts this test binary on args through runMainEnv, with
// stderr on a pipe the test holds the read end of.
func startWithStderrPipe(t *testing.T, extraEnv []string, args ...string) *lostStderrProcess {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	if extraEnv != nil {
		cmd.Env = extraEnv
	} else {
		cmd.Env = append(os.Environ(), runMainEnv+"=1")
	}
	return startCommandWithStderrPipe(t, cmd, nil)
}

func startCommandWithStderrPipe(t *testing.T, cmd *exec.Cmd, wrapReader func(io.Reader) io.Reader) *lostStderrProcess {
	t.Helper()
	stderrR, stderrW, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stderrR.Close(); _ = stderrW.Close() })
	cmd.Stdout = &bytes.Buffer{}
	cmd.Stderr = stderrW
	require.NoError(t, cmd.Start())
	// The child holds its inherited writer copy; drop ours.
	_ = stderrW.Close()
	p := &lostStderrProcess{
		cmd:        cmd,
		stderr:     stderrR,
		exited:     make(chan error, 1),
		waited:     make(chan struct{}),
		reaped:     make(chan struct{}),
		stderrDone: make(chan struct{}),
	}
	var src io.Reader = stderrR
	if wrapReader != nil {
		src = wrapReader(src)
	}
	reader := bufio.NewReader(src)
	go func() {
		defer close(p.stderrDone)
		for {
			line, readErr := reader.ReadString('\n')
			_, _ = p.output.Write([]byte(line))
			if readErr != nil {
				return
			}
		}
	}()
	go func() {
		waitErr := cmd.Wait()
		close(p.waited)
		// cmd.Wait does not join our stderrR reader goroutine when cmd.Stderr is
		// an *os.File. Wait for EOF (or loseStderr closing stderrR) before
		// signaling exited so callers reading p.output observe every final log.
		<-p.stderrDone
		p.exited <- waitErr
		close(p.reaped)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = stderrR.Close()
		// reaped, not exited: the exit value may already be consumed, and
		// cleanup must not wait for a second one.
		<-p.reaped
	})
	return p
}

// waitReadiness waits until stderr holds line, which marks the point where the
// command can run a graceful shutdown.
func (p *lostStderrProcess) waitReadiness(t *testing.T, line string) {
	t.Helper()
	timer := time.NewTimer(childTimeout)
	defer timer.Stop()
	for {
		if strings.Contains(p.output.String(), line) {
			return
		}
		select {
		case err := <-p.exited:
			t.Fatalf("the command exited before it became ready: %v\noutput:\n%s", err, p.output.String())
		case <-timer.C:
			t.Fatalf("the command never logged %q\noutput:\n%s", line, p.output.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// loseStderr closes the read end. The command's next log write reports EPIPE.
func (p *lostStderrProcess) loseStderr(t *testing.T) {
	t.Helper()
	require.NoError(t, p.stderr.Close())
}

// signalThenRequireCleanExit sends sig and requires exit 0 with no signal.
func (p *lostStderrProcess) signalThenRequireCleanExit(t *testing.T, sig os.Signal) {
	t.Helper()
	require.NoError(t, p.cmd.Process.Signal(sig))
	select {
	case err := <-p.exited:
		require.NoError(t, err, "the command must exit 0, not die by signal\noutput:\n%s", p.output.String())
	case <-time.After(childTimeout):
		t.Fatalf("the command did not exit after the signal\noutput:\n%s", p.output.String())
	}
}

// An earlier log line does not prove application readiness. Solo reports
// readiness after its Worker starts; "hub listening" appears during bring-up.
// Cancellation before bring-up completes can still fail the startup.
func TestCommandsSurviveALostStderrDuringShutdown(t *testing.T) {
	t.Parallel()
	t.Run("solo", func(t *testing.T) {
		t.Parallel()
		p := startWithStderrPipe(t, isolatedChildEnv(t), "daemon", "solo", "run")
		p.waitReadiness(t, "leapmux solo listening")
		p.loseStderr(t)
		p.signalThenRequireCleanExit(t, syscall.SIGTERM)
	})

	t.Run("hub", func(t *testing.T) {
		t.Parallel()
		p := startWithStderrPipe(t, isolatedChildEnv(t), "daemon", "hub", "run")
		p.waitReadiness(t, "hub listening")
		p.loseStderr(t)
		p.signalThenRequireCleanExit(t, syscall.SIGTERM)
	})

	t.Run("worker", func(t *testing.T) {
		t.Parallel()
		// The fake Hub's first received frame proves that the registered
		// Worker reached its connection loop.
		hubURL, connected := startReceivingHub(t)
		cfg := writeRegisteredStateAgainst(t, hubURL)
		p := startWithStderrPipe(t, nil, "daemon", "worker", "run", "--data-dir", cfg.DataDir, "--log-level", "info")
		select {
		case <-connected:
		case err := <-p.exited:
			t.Fatalf("the worker exited before it connected: %v", err)
		case <-time.After(childTimeout):
			t.Fatalf("the worker never connected")
		}
		p.loseStderr(t)
		p.signalThenRequireCleanExit(t, syscall.SIGTERM)
	})
}

type gatedReader struct {
	r       io.Reader
	release <-chan struct{}
	once    func()
}

func (g *gatedReader) Read(p []byte) (int, error) {
	g.once()
	<-g.release
	return g.r.Read(p)
}

func TestStartWithStderrPipeDrainsOutputBeforeExited(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	cmd := exec.Command("/bin/sh", "-c", `printf 'final-stderr-line\n' >&2`)
	p := startCommandWithStderrPipe(t, cmd, func(r io.Reader) io.Reader {
		return &gatedReader{
			r:       r,
			release: release,
			once:    func() { enteredOnce.Do(func() { close(entered) }) },
		}
	})

	<-entered
	// Wait until cmd.Wait has returned while the stderr reader is still blocked.
	select {
	case <-p.waited:
	case <-time.After(childTimeout):
		t.Fatal("child command did not exit")
	}
	select {
	case exitErr := <-p.exited:
		t.Fatalf("exited delivered (%v) before stderr reader finished draining; output=%q", exitErr, p.output.String())
	default:
	}

	unblock()
	select {
	case exitErr := <-p.exited:
		require.NoError(t, exitErr)
	case <-time.After(childTimeout):
		t.Fatal("child command did not report exit after releasing stderr reader")
	}
	require.Contains(t, p.output.String(), "final-stderr-line",
		"exited must wait until buffered stderr lines reach p.output")
}
