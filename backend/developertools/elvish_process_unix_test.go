//go:build unix

package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestElvishVerificationReapsItsNativeChild(t *testing.T) {
	// Read the command before replying, as Elvish does. Start the marker
	// on a fresh line even if the editor left output on the current line.
	const reply = "IFS= read -r probe || exit 2\nprintf 'elvish> \\n%s\\n' \"$LEAPMUX_SETUP_CHECK_MARK\"\n"
	for _, tc := range []struct {
		label  string
		body   string
		cancel bool
	}{
		{label: "success", body: reply},
		{label: "failure", body: reply + "exit 7\n"},
		{label: "cancellation", body: "read -r probe; read -r more\n", cancel: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			h, account := newTestHost(t)
			exe := filepath.Join(account.Home, "elvish")
			pidPath := filepath.Join(account.Home, "pid")
			body := "#!/bin/sh\nprintf '%s\\n' \"$$\" > " + quoteSh(pidPath) + "\n"
			target := shellVerification{
				profile: &shellProfile{installation: &pb.SetupShellInstallation{Shell: pb.SetupShell_SETUP_SHELL_ELVISH, Executable: exe}},
				winners: map[string]string{"lmx": "/bin/lmx"},
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var probeErr error
			if tc.cancel {
				readyPath := filepath.Join(account.Home, "ready")
				require.NoError(t, unix.Mkfifo(readyPath, 0o600))
				ready, err := os.OpenFile(readyPath, os.O_RDWR|unix.O_NONBLOCK, 0)
				require.NoError(t, err)
				t.Cleanup(func() { _ = ready.Close() })
				writeElvishVerificationFixture(t, exe, tc.label, body+"printf 1 > "+quoteSh(readyPath)+"\n"+tc.body)
				results := make(chan error, 1)
				go func() { results <- verifySpelling(ctx, h, account, target, "lmx") }()
				received := make(chan error, 1)
				go func() {
					readyRead := []unix.PollFd{{Fd: int32(ready.Fd()), Events: unix.POLLIN}}
					for {
						count, err := unix.Poll(readyRead, 15_000)
						if errors.Is(err, unix.EINTR) {
							continue
						}
						if err == nil && count == 0 {
							err = errors.New("the child did not signal readiness")
						}
						received <- err
						return
					}
				}()
				select {
				case err := <-received:
					require.NoError(t, err)
					cancel()
					probeErr = <-results
				case err := <-results:
					t.Fatalf("the probe exited before cancellation: %v", err)
				}
			} else {
				writeElvishVerificationFixture(t, exe, tc.label, body+tc.body)
				probeErr = verifySpelling(ctx, h, account, target, "lmx")
			}
			child, err := os.ReadFile(pidPath)
			require.NoError(t, err, "the probe must launch its child")
			pid, err := strconv.Atoi(strings.TrimSpace(string(child)))
			require.NoError(t, err)
			var status unix.WaitStatus
			_, err = unix.Wait4(pid, &status, unix.WNOHANG, nil)
			require.ErrorIs(t, err, unix.ECHILD)
			require.ErrorIs(t, unix.Kill(pid, 0), unix.ESRCH)
			switch {
			case tc.cancel:
				require.ErrorIs(t, probeErr, context.Canceled)
			case tc.label == "failure":
				require.EqualError(t, probeErr, "the interactive shell did not confirm command completion")
			default:
				require.NoError(t, probeErr)
			}
		})
	}
}

const testElvishVerificationModeEnv = "LEAPMUX_TEST_ELVISH_VERIFICATION_MODE"

func writeElvishVerificationFixture(t *testing.T, path, mode, script string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		testutil.WriteExecutable(t, path, script)
		return
	}
	// The Darwin launcher verifies a signed Mach-O image. Reuse the signed
	// test binary to record the same process events as the shell fixture.
	executable, err := os.Executable()
	require.NoError(t, err)
	image, err := os.ReadFile(executable)
	require.NoError(t, err)
	testutil.WriteExecutable(t, path, string(image))
	t.Setenv(testElvishVerificationModeEnv, mode)
}
