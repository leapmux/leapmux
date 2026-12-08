//go:build !windows

package procutil

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestExitHoldDeliversHangUpBeforeNormalExit(t *testing.T) {
	const helperEnv = "LEAPMUX_TEST_EXIT_HOLD_HANG_UP"
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()

	if os.Getenv(helperEnv) == "1" {
		release, ok := HoldExit()
		require.True(t, ok)

		// Observe the same signal as the hold, then remove the observer so
		// only the hold intercepts SIGHUP until release.
		observed := make(chan os.Signal, 1)
		signal.Notify(observed, syscall.SIGHUP)
		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGHUP))
		select {
		case <-observed:
		case <-ctx.Done():
			t.Fatal("the helper did not receive SIGHUP during the hold")
		}
		signal.Stop(observed)

		go release()
		SealExit()
		os.Exit(42)
	}

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExitHoldDeliversHangUpBeforeNormalExit$")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	output, err := cmd.CombinedOutput()

	require.NoError(t, ctx.Err(), "%s", output)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "%s", output)
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	require.True(t, status.Signaled(), "normal exit code %d overtook SIGHUP: %s", status.ExitStatus(), output)
	assert.Equal(t, syscall.SIGHUP, status.Signal())
}
