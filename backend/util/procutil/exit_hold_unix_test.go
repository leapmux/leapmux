//go:build !windows

package procutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// raiseHangUpHelperEnv makes this test binary a process that calls
// raiseHangUp and then reports that the call returned. Its value says whether
// the process subscribes to SIGHUP first.
const raiseHangUpHelperEnv = "LEAPMUX_TEST_PROCUTIL_RAISE_HANG_UP"

// TestHelperProcessRaisesAHangUp is the process that
// TestRaiseHangUpEndsTheProcessBeforeItReturns starts. It does nothing in the
// test process itself.
func TestHelperProcessRaisesAHangUp(t *testing.T) {
	mode := os.Getenv(raiseHangUpHelperEnv)
	if mode == "" {
		return
	}
	if mode == "subscribed" {
		signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	}
	raiseHangUp()
	// Only a raise that returned with the process still running reaches here,
	// as main reaches its own exit with the status of the command.
	fmt.Println("returned")
	os.Exit(3)
}

// The last exit hold raises the hang-up that arrived during the hold, and the
// process must then end by SIGHUP before any later code runs. A raise that
// returned let main go on to exit with the status of the command, such as 1,
// so a caller read a failure where a hang-up ended the process: the kernel can
// deliver a signal that a process sends to itself to another of its threads
// after kill returns, and a SIGHUP subscriber takes the signal and leaves the
// process running.
func TestRaiseHangUpEndsTheProcessBeforeItReturns(t *testing.T) {
	if signal.Ignored(syscall.SIGHUP) {
		t.Skip("this process ignores SIGHUP, as under nohup, and a child inherits that, so no hang-up can end it")
	}
	for _, mode := range []string{"alone", "subscribed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessRaisesAHangUp$")
			cmd.Env = append(os.Environ(), raiseHangUpHelperEnv+"="+mode)
			var stdout, stderr testutil.LogBuffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()

			var exitErr *exec.ExitError
			require.True(t, errors.As(err, &exitErr), "the process must end by the signal, got: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
			status, ok := exitErr.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			assert.True(t, status.Signaled(), "the process exited with status %d, not by a signal; stdout: %q", status.ExitStatus(), stdout.String())
			assert.Equal(t, syscall.SIGHUP, status.Signal())
			assert.NotContains(t, stdout.String(), "returned", "raiseHangUp must not return")
		})
	}
}
