package sshworker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestBuildSSHArgs(t *testing.T) {
	t.Parallel()

	t.Run("sets client options for exec and bridge modes", func(t *testing.T) {
		r := &Runner{
			SSHConfigPath:  "/tmp/test_cfg",
			KnownHostsPath: "/tmp/my dir/known%hosts",
		}
		cfg := &leapmuxv1.SshHostConfig{
			Target:          "user@10.0.0.5:2222",
			ForwardAgent:    false,
			ExtraSshOptions: []string{"ConnectTimeout=15"},
		}
		execArgs, err := r.BuildSSHArgs(cfg, ModeExec, "")
		require.NoError(t, err)
		joined := strings.Join(execArgs, " ")
		assert.Contains(t, joined, "-o BatchMode=yes")
		assert.NotContains(t, joined, "StrictHostKeyChecking=", "ModeExec must not override StrictHostKeyChecking from local SSH config")
		assert.Contains(t, joined, "-o ForwardAgent=no")
		assert.Contains(t, joined, "-o ControlMaster=no")
		assert.Contains(t, joined, "-o ControlPath=none")
		assert.Contains(t, joined, `-o UserKnownHostsFile="/tmp/my dir/known%%hosts"`)
		assert.Contains(t, joined, "-l user")
		assert.Contains(t, joined, "-p 2222")
		assert.Equal(t, []string{"--", "10.0.0.5"}, execArgs[len(execArgs)-2:])

		// Bridge mode disables ControlMaster and honors ForwardAgent=true when opted in.
		cfg.ForwardAgent = true
		bridgeArgs, err := r.BuildSSHArgs(cfg, ModeBridge, "")
		require.NoError(t, err)
		bridgeJoined := strings.Join(bridgeArgs, " ")
		assert.Contains(t, bridgeJoined, "-o BatchMode=yes")
		assert.NotContains(t, bridgeJoined, "StrictHostKeyChecking=", "ModeBridge must not override StrictHostKeyChecking from local SSH config")
		assert.Contains(t, bridgeJoined, "-o ControlMaster=no")
		assert.Contains(t, bridgeJoined, "-o ControlPath=none")
		assert.Contains(t, bridgeJoined, "-o ForwardAgent=yes")
	})

	t.Run("handles IPv6 bracket target cleanly", func(t *testing.T) {
		r := &Runner{}
		cfg := &leapmuxv1.SshHostConfig{Target: "[::1]:2222"}
		args, err := r.BuildSSHArgs(cfg, ModeBridge, "")
		require.NoError(t, err)
		assert.Contains(t, strings.Join(args, " "), "-p 2222")
		assert.Equal(t, []string{"--", "::1"}, args[len(args)-2:])
	})

	t.Run("escapes % and quotes space-containing paths while rejecting quotes and newlines", func(t *testing.T) {
		esc, err := EscapeOpenSSHOptionPath("/tmp/my %dir/known hosts")
		require.NoError(t, err)
		assert.Equal(t, `"/tmp/my %%dir/known hosts"`, esc)

		_, err = EscapeOpenSSHOptionPath(`/tmp/bad"quote`)
		assert.Error(t, err)
		_, err = EscapeOpenSSHOptionPath("/tmp/bad\nnewline")
		assert.Error(t, err)

		r := &Runner{KnownHostsPath: `/tmp/bad"kh`}
		_, err = r.BuildSSHArgs(&leapmuxv1.SshHostConfig{Target: "devbox"}, ModeExec, "")
		assert.Error(t, err)
	})

	t.Run("places ProbeHostKey safety options strictly before ExtraSshOptions", func(t *testing.T) {
		r := &Runner{KnownHostsPath: "/should/not/be/used"}
		cfg := &leapmuxv1.SshHostConfig{
			Target:          "devbox",
			ExtraSshOptions: []string{"PreferredAuthentications=publickey"},
		}
		args, err := r.BuildSSHArgs(cfg, ModeProbeHostKey, "/tmp/probe % dir/kh")
		require.NoError(t, err)
		prefNoneIdx := -1
		prefPubIdx := -1
		for i, a := range args {
			if a == "PreferredAuthentications=none" {
				prefNoneIdx = i
			}
			if a == "PreferredAuthentications=publickey" {
				prefPubIdx = i
			}
			assert.NotContains(t, a, "/should/not/be/used")
		}
		require.Greater(t, prefNoneIdx, 0)
		require.Greater(t, prefPubIdx, prefNoneIdx)
		assert.Contains(t, args, "GlobalKnownHostsFile=none")
		assert.NotContains(t, args, "GlobalKnownHostsFile=/dev/null")
	})

	t.Run("allows ExtraSshOptions to override default ServerAliveInterval and ServerAliveCountMax", func(t *testing.T) {
		r := &Runner{}
		cfg := &leapmuxv1.SshHostConfig{
			Target:          "devbox",
			ExtraSshOptions: []string{"ServerAliveInterval=30", "ServerAliveCountMax=5"},
		}
		for _, mode := range []RunMode{ModeExec, ModeBridge} {
			args, err := r.BuildSSHArgs(cfg, mode, "")
			require.NoError(t, err)
			userIntIdx := -1
			defIntIdx := -1
			userCntIdx := -1
			defCntIdx := -1
			for i, a := range args {
				switch a {
				case "ServerAliveInterval=30":
					userIntIdx = i
				case "ServerAliveInterval=15":
					defIntIdx = i
				case "ServerAliveCountMax=5":
					userCntIdx = i
				case "ServerAliveCountMax=3":
					defCntIdx = i
				}
			}
			require.Greater(t, userIntIdx, 0)
			if defIntIdx >= 0 {
				assert.Less(t, userIntIdx, defIntIdx, "user ServerAliveInterval must precede default")
			}
			require.Greater(t, userCntIdx, 0)
			if defCntIdx >= 0 {
				assert.Less(t, userCntIdx, defCntIdx, "user ServerAliveCountMax must precede default")
			}
		}
	})
}

// openSSHChangedHostKeyWarning is the warning that OpenSSH 10.5 prints for a
// host key that differs from its known_hosts entry. OpenSSH prints it under
// every StrictHostKeyChecking policy. Under `no` or `off` it then continues
// the connection.
const openSSHChangedHostKeyWarning = `@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @
@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
IT IS POSSIBLE THAT SOMEONE IS DOING SOMETHING NASTY!
Someone could be eavesdropping on you right now (man-in-the-middle attack)!
It is also possible that a host key has just been changed.
The fingerprint for the ED25519 key sent by the remote host is
SHA256:rCy0o8Kr/BGsR/nIjQTyJC8U9wlwEuAr+QwcaEzzen0.
Please contact your system administrator.
Add correct host key in /home/alice/.ssh/known_hosts to get rid of this message.
Offending ED25519 key in /home/alice/.ssh/known_hosts:3
`

func TestClassifyStderr(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		stderr string
		cause  error
		want   leapmuxv1.SshErrorCode
	}{
		{"missing ssh", "", exec.ErrNotFound, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_SSH_UNAVAILABLE},
		{"deadline", "", context.DeadlineExceeded, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT},
		{"changed key", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nHost key verification failed.", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED},
		{"changed key under strict checking", openSSHChangedHostKeyWarning + "Host key for [10.0.0.5]:2222 has changed and you have requested strict checking.\nHost key verification failed.\n", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED},
		{"changed key that cancels forwarding under ExitOnForwardFailure", openSSHChangedHostKeyWarning + "Password authentication is disabled to avoid man-in-the-middle attacks.\nError: forwarding disabled due to host key check failure\n", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED},
		{"stale key warning then auth failed under StrictHostKeyChecking no", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nPassword authentication is disabled to avoid man-in-the-middle attacks.\nuser@devbox: Permission denied (publickey).", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED},
		{"stale key warning then remote crash under StrictHostKeyChecking no", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nPassword authentication is disabled to avoid man-in-the-middle attacks.\nUpdateHostkeys is disabled because the host key is not trusted.\nremote bridge exited unexpectedly", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
		// With PasswordAuthentication, KbdInteractiveAuthentication, and
		// UpdateHostKeys all off, OpenSSH prints the warning and no notice
		// after it, then continues the connection.
		{"stale key warning without notices then remote crash under StrictHostKeyChecking no", openSSHChangedHostKeyWarning + "remote bridge exited unexpectedly\n", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
		{"stale key warning without notices then dropped connection under StrictHostKeyChecking no", openSSHChangedHostKeyWarning + "Connection to 10.0.0.5 closed by remote host.\n", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
		{"stale key warning without notices then timeout under StrictHostKeyChecking no", openSSHChangedHostKeyWarning + "Timeout, server 10.0.0.5 not responding.\nssh: connect timed out\n", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT},
		{"unknown key", "No ED25519 host key is known for devbox and you have requested strict checking.\nHost key verification failed.", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN},
		{"auth failed", "user@devbox: Permission denied (publickey).", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED},
		{"keychain passphrase not found", "Passphrase not found in the keychain.\nuser@devbox: Permission denied (publickey).", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED},
		{"proxycommand helper not found", "kex_exchange_identification: helper not found in PATH", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
		{"unreachable", "ssh: connect to host 10.0.0.9 port 22: Connection refused", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyStderr(tc.stderr, tc.cause)
			assert.Equal(t, tc.want, got.Code)
		})
	}
}

func TestClassifyStderrMessageUnderDisabledHostKeyChecking(t *testing.T) {
	t.Parallel()

	t.Run("omits the changed host key warning that OpenSSH continued past", func(t *testing.T) {
		stderr := openSSHChangedHostKeyWarning +
			"Password authentication is disabled to avoid man-in-the-middle attacks.\n" +
			"Keyboard-interactive authentication is disabled to avoid man-in-the-middle attacks.\n" +
			"UpdateHostkeys is disabled because the host key is not trusted.\n" +
			"remote bridge exited unexpectedly\n"
		got := ClassifyStderr(stderr, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, got.Code)
		assert.Equal(t, "remote bridge exited unexpectedly", got.Message)
	})

	t.Run("omits the warning before an authentication failure", func(t *testing.T) {
		got := ClassifyStderr(openSSHChangedHostKeyWarning+"alice@10.0.0.5: Permission denied (publickey).\n", nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED, got.Code)
		assert.Equal(t, "alice@10.0.0.5: Permission denied (publickey).", got.Message)
	})

	t.Run("omits the DNS spoofing warning that precedes the changed key warning", func(t *testing.T) {
		stderr := "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n" +
			"@       WARNING: POSSIBLE DNS SPOOFING DETECTED!          @\n" +
			"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n" +
			"The ED25519 host key for devbox has changed,\n" +
			"and the key for the corresponding IP address 10.0.0.5\n" +
			"is unchanged. This could either mean that\n" +
			"DNS SPOOFING is happening or the IP address for the host\n" +
			"and its host key have changed at the same time.\n" +
			"Offending key for IP in /home/alice/.ssh/known_hosts:7\n" +
			openSSHChangedHostKeyWarning +
			"remote bridge exited unexpectedly\n"
		got := ClassifyStderr(stderr, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, got.Code)
		assert.Equal(t, "remote bridge exited unexpectedly", got.Message)
	})

	t.Run("falls back to a generic message when only the warning remains", func(t *testing.T) {
		got := ClassifyStderr(openSSHChangedHostKeyWarning, errors.New("exit status 255"))
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, got.Code)
		assert.NotContains(t, got.Message, "REMOTE HOST IDENTIFICATION HAS CHANGED")
		assert.NotEmpty(t, got.Message)
	})

	t.Run("keeps an unterminated warning, because the end of the block is unknown", func(t *testing.T) {
		stderr := "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n" +
			"@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\n" +
			"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n" +
			"Password authentication is disabled to avoid man-in-the-middle attacks.\n" +
			"remote bridge exited unexpectedly\n"
		got := ClassifyStderr(stderr, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, got.Code)
		assert.Contains(t, got.Message, "remote bridge exited unexpectedly")
	})

	t.Run("keeps the warning when OpenSSH refused the changed key", func(t *testing.T) {
		stderr := openSSHChangedHostKeyWarning + "Host key for devbox has changed and you have requested strict checking.\nHost key verification failed.\n"
		got := ClassifyStderr(stderr, nil)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, got.Code)
		assert.Contains(t, got.Message, "REMOTE HOST IDENTIFICATION HAS CHANGED")
	})
}

func TestBuildSSHArgsConfineIdentityFileToSSHDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))

	keyInSSH := filepath.Join(sshDir, "id_work")
	require.NoError(t, os.WriteFile(keyInSSH, []byte("key"), 0o600))
	outsideKey := filepath.Join(home, "outside.key")
	require.NoError(t, os.WriteFile(outsideKey, []byte("secret"), 0o600))

	confined := &Runner{ConfineIdentityFileToSSHDir: true}
	unconfined := &Runner{ConfineIdentityFileToSSHDir: false}

	// Valid key inside ~/.ssh succeeds in all execution modes.
	cfgInSSH := &leapmuxv1.SshHostConfig{Target: "devbox", IdentityFile: keyInSSH}
	for _, mode := range []RunMode{ModeExec, ModeBridge, ModeCheckHostKey, ModeResolveConfig} {
		args, err := confined.BuildSSHArgs(cfgInSSH, mode, "")
		require.NoError(t, err)
		assert.Contains(t, args, keyInSSH)
	}

	// Path outside ~/.ssh fails when confined and succeeds when unconfined (CLI).
	cfgOutside := &leapmuxv1.SshHostConfig{Target: "devbox", IdentityFile: outsideKey}
	_, err := confined.BuildSSHArgs(cfgOutside, ModeBridge, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside inside")

	args, err := unconfined.BuildSSHArgs(cfgOutside, ModeBridge, "")
	require.NoError(t, err)
	assert.Contains(t, args, outsideKey)

	// Post-save symlink swap of a previously valid ~/.ssh path is caught at execution time.
	require.NoError(t, os.Remove(keyInSSH))
	require.NoError(t, os.Symlink(outsideKey, keyInSSH))
	_, err = confined.BuildSSHArgs(cfgInSSH, ModeBridge, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside inside")
}

// manualDeadlineContext triggers context.DeadlineExceeded deterministically on
// cancel() without relying on wall-clock sleep windows.
type manualDeadlineContext struct {
	context.Context
}

func (m manualDeadlineContext) Err() error {
	if m.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

func TestRunnerMidFlightContextTimeoutAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script")
	}

	makeHangingSSH := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		readyFile := filepath.Join(dir, "ready")
		fakeSSH := filepath.Join(dir, "fake-ssh")
		// Pass through -G for CheckHostKey's config resolution, hang on real SSH calls.
		script := fmt.Sprintf("#!/bin/sh\n"+
			"if [ \"$1\" = \"-G\" ] && [ \"$LEAPMUX_TEST_HANG_ON_G\" != \"1\" ]; then\n"+
			"  printf 'hostname 10.0.0.5\\nport 22\\nuser alice\\n'\n"+
			"  exit 0\n"+
			"fi\n"+
			"echo ready > %s\n"+
			"exec sleep 30\n",
			shellquote.POSIX.Arg(readyFile),
		)
		testutil.WriteExecutable(t, fakeSSH, script)
		return fakeSSH, readyFile
	}

	waitReady := func(t *testing.T, readyFile string) {
		t.Helper()
		require.Eventually(t, func() bool {
			_, err := os.Stat(readyFile)
			return err == nil
		}, 10*time.Second, 5*time.Millisecond)
	}

	cfg := &leapmuxv1.SshHostConfig{Target: "devbox"}

	t.Run("Runner.Exec maps mid-flight DeadlineExceeded to TIMEOUT and propagates Canceled", func(t *testing.T) {
		fakeSSH, ready := makeHangingSSH(t)
		r := &Runner{SSHBinary: fakeSSH}

		baseCtx, cancel := context.WithCancel(context.Background())
		dlCtx := manualDeadlineContext{Context: baseCtx}
		errCh := make(chan error, 1)
		go func() {
			_, _, err := r.Exec(dlCtx, cfg, "echo hi", nil)
			errCh <- err
		}()
		waitReady(t, ready)
		cancel()
		err := <-errCh
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		// Mid-flight cancel propagates context.Canceled without misclassifying as UNREACHABLE.
		require.NoError(t, os.Remove(ready))
		cCtx, cCancel := context.WithCancel(context.Background())
		go func() {
			_, _, err := r.Exec(cCtx, cfg, "echo hi", nil)
			errCh <- err
		}()
		waitReady(t, ready)
		cCancel()
		err = <-errCh
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, ErrorCodeOf(err))
	})

	t.Run("Runner.ResolveSSHConfig maps mid-flight DeadlineExceeded to TIMEOUT and propagates Canceled", func(t *testing.T) {
		fakeSSH, ready := makeHangingSSH(t)
		r := &Runner{
			SSHBinary: fakeSSH,
			Env:       append(os.Environ(), "LEAPMUX_TEST_HANG_ON_G=1"),
		}

		baseCtx, cancel := context.WithCancel(context.Background())
		dlCtx := manualDeadlineContext{Context: baseCtx}
		errCh := make(chan error, 1)
		go func() {
			_, err := r.ResolveSSHConfig(dlCtx, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cancel()
		err := <-errCh
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		require.NoError(t, os.Remove(ready))
		cCtx, cCancel := context.WithCancel(context.Background())
		go func() {
			_, err := r.ResolveSSHConfig(cCtx, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cCancel()
		err = <-errCh
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, ErrorCodeOf(err))
	})

	t.Run("ProbeHostKey and CheckHostKey map mid-flight DeadlineExceeded to TIMEOUT and propagate Canceled", func(t *testing.T) {
		fakeSSH, ready := makeHangingSSH(t)
		r := &Runner{SSHBinary: fakeSSH}

		// ProbeHostKey deadline.
		baseCtx, cancel := context.WithCancel(context.Background())
		dlCtx := manualDeadlineContext{Context: baseCtx}
		errCh := make(chan error, 1)
		go func() {
			_, err := ProbeHostKey(dlCtx, r, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cancel()
		err := <-errCh
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		// ProbeHostKey cancel.
		require.NoError(t, os.Remove(ready))
		cCtx, cCancel := context.WithCancel(context.Background())
		go func() {
			_, err := ProbeHostKey(cCtx, r, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cCancel()
		err = <-errCh
		require.ErrorIs(t, err, context.Canceled)

		// CheckHostKey deadline.
		require.NoError(t, os.Remove(ready))
		baseCtx2, cancel2 := context.WithCancel(context.Background())
		dlCtx2 := manualDeadlineContext{Context: baseCtx2}
		go func() {
			_, err := CheckHostKey(dlCtx2, r, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cancel2()
		err = <-errCh
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT, ErrorCodeOf(err))
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		// CheckHostKey cancel.
		require.NoError(t, os.Remove(ready))
		cCtx2, cCancel2 := context.WithCancel(context.Background())
		go func() {
			_, err := CheckHostKey(cCtx2, r, cfg)
			errCh <- err
		}()
		waitReady(t, ready)
		cCancel2()
		err = <-errCh
		require.ErrorIs(t, err, context.Canceled)
	})
}

const sshTestProcessRoleEnv = "LEAPMUX_TEST_GRANDCHILD_SSH_ROLE"
const sshTestProcessAddressEnv = "LEAPMUX_TEST_GRANDCHILD_SSH_ADDRESS"
const sshTestGrandchildStderr = "SSH test grandchild holds stderr open\n"

func init() {
	role := os.Getenv(sshTestProcessRoleEnv)
	switch role {
	case "parent", "wait-stdin-detached-grandchild":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		child := exec.Command(exe)
		child.Env = append(os.Environ(), sshTestProcessRoleEnv+"=grandchild")
		// In the detached case, the grandchild must hold no bridge pipe open
		// when its parent exits. Only the attached case inherits stderr.
		if role == "parent" {
			child.Stderr = os.Stderr
		}
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		if role == "parent" {
			_ = child.Wait()
		} else {
			_, _ = io.Copy(io.Discard, os.Stdin)
		}
		os.Exit(0)
	case "grandchild":
		connection, err := net.DialTimeout("tcp4", os.Getenv(sshTestProcessAddressEnv), 30*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if _, err := io.WriteString(os.Stderr, sshTestGrandchildStderr); err != nil {
			os.Exit(3)
		}
		if _, err := fmt.Fprintln(connection, os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		// The test keeps this connection open until teardown. Waiting on
		// network input keeps the process alive even with detached stdio.
		_, _ = io.Copy(io.Discard, connection)
		_ = connection.Close()
		os.Exit(0)
	}
}

func listenForSSHTestProcess(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func waitForSSHTestProcess(t *testing.T, listener *net.TCPListener) procutil.ProcessIdentity {
	t.Helper()
	require.NoError(t, listener.SetDeadline(time.Now().Add(30*time.Second)))
	connection, err := listener.AcceptTCP()
	require.NoError(t, err, "the SSH test process must announce its own PID")
	t.Cleanup(func() { _ = connection.Close() })
	require.NoError(t, connection.SetReadDeadline(time.Now().Add(30*time.Second)))
	line, err := bufio.NewReader(connection).ReadString('\n')
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	identity, found := procutil.IdentifyProcess(pid)
	require.True(t, found, "SSH test process PID %d must be identifiable while its connection is open", pid)
	return identity
}

func TestRunnerAndBridgeProcessKillGrandchildrenOnCancelAndClose(t *testing.T) {
	testExe, err := os.Executable()
	require.NoError(t, err)

	makeGrandchildRunner := func(t *testing.T) (*Runner, *net.TCPListener) {
		t.Helper()
		listener := listenForSSHTestProcess(t)
		r := &Runner{
			SSHBinary: testExe,
			Env: append(os.Environ(),
				sshTestProcessRoleEnv+"=parent",
				sshTestProcessAddressEnv+"="+listener.Addr().String(),
			),
		}
		return r, listener
	}

	cfg := &leapmuxv1.SshHostConfig{Target: "devbox"}

	t.Run("Runner.Exec terminates grandchild holding stderr on ctx cancel", func(t *testing.T) {
		r, listener := makeGrandchildRunner(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, _, execErr := r.Exec(ctx, cfg, "noop", nil)
			done <- execErr
		}()
		grandchild := waitForSSHTestProcess(t, listener)
		cancel()

		select {
		case execErr := <-done:
			require.Error(t, execErr)
			assert.NotErrorIs(t, execErr, exec.ErrWaitDelay)
		case <-testutil.WallClockContext(t).Done():
			t.Fatal("Runner.Exec hung waiting on grandchild holding stderr pipe open")
		}
		assert.Eventually(t, func() bool { return !grandchild.Runs() }, 10*time.Second, 10*time.Millisecond,
			"grandchild PID %d must exit when Runner.Exec is canceled", grandchild.PID)
	})

	t.Run("BridgeProcess.Close terminates grandchild holding stderr so Wait returns promptly", func(t *testing.T) {
		r, listener := makeGrandchildRunner(t)

		bp, startErr := r.StartBridge(context.Background(), cfg, "noop")
		require.NoError(t, startErr)
		t.Cleanup(func() {
			_ = bp.Close()
			_ = bp.Wait()
		})
		grandchild := waitForSSHTestProcess(t, listener)

		// Require Wait to drain inherited stderr without the fallback timer.
		bp.Cmd.WaitDelay = 0
		waitDone := make(chan error, 1)
		go func() {
			waitDone <- bp.Wait()
		}()
		require.NoError(t, bp.Close())

		select {
		case waitErr := <-waitDone:
			// The parent can reap its child and exit before teardown reaches it.
			require.NotNil(t, bp.Cmd.ProcessState)
			if bp.Cmd.ProcessState.Success() {
				require.NoError(t, waitErr)
			} else {
				var exitErr *exec.ExitError
				require.ErrorAs(t, waitErr, &exitErr)
				assert.Same(t, bp.Cmd.ProcessState, exitErr.ProcessState)
			}
			assert.Contains(t, bp.Stderr(), sshTestGrandchildStderr)
		case <-testutil.WallClockContext(t).Done():
			t.Fatal("BridgeProcess.Wait hung waiting on grandchild holding stderr pipe open")
		}
		assert.Eventually(t, func() bool { return !grandchild.Runs() }, 10*time.Second, 10*time.Millisecond,
			"grandchild PID %d must exit when BridgeProcess.Close runs", grandchild.PID)
	})
}

func TestRunnerCmdEnvForcesEnglishMessagesAndPreservesCType(t *testing.T) {
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LC_MESSAGES", "fr_FR.UTF-8")
	t.Setenv("LANGUAGE", "fr")

	r := &Runner{}
	env := r.cmdEnv()
	require.NotEmpty(t, env)

	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}
	_, hasLCAll := envMap["LC_ALL"]
	assert.False(t, hasLCAll, "LC_ALL must be removed so it cannot override LC_MESSAGES=C")
	assert.Equal(t, "fr_FR.UTF-8", envMap["LC_CTYPE"], "UTF-8 LC_CTYPE from LC_ALL must be preserved")
	assert.Equal(t, "C", envMap["LC_MESSAGES"])
	assert.Equal(t, "C", envMap["LANGUAGE"])
}

func TestRunnerCmdEnvStrictBatchMode(t *testing.T) {
	t.Parallel()

	r := &Runner{
		Env: []string{
			"PATH=/usr/bin",
			"SSH_ASKPASS=/evil/askpass",
			"SSH_ASKPASS_PROMPT=confirm",
			"SSH_ASKPASS_REQUIRE=force",
			"DISPLAY=:0",
			"LEAPMUX_SSH_ASKPASS_HELPER=1",
			"LEAPMUX_SSH_ASKPASS_TOKEN=tok",
			"LEAPMUX_SSH_ASKPASS_ENDPOINT=/tmp/sock",
		},
	}
	env := r.cmdEnv()
	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	for _, forbidden := range []string{
		"SSH_ASKPASS",
		"SSH_ASKPASS_PROMPT",
		"DISPLAY",
		"LEAPMUX_SSH_ASKPASS_HELPER",
		"LEAPMUX_SSH_ASKPASS_TOKEN",
		"LEAPMUX_SSH_ASKPASS_ENDPOINT",
	} {
		_, present := envMap[forbidden]
		assert.False(t, present, "%s must be stripped in strict batch mode", forbidden)
	}
	assert.Equal(t, "never", envMap["SSH_ASKPASS_REQUIRE"])
}

func TestBridgeProcessCloseAfterWaitNoSignal(t *testing.T) {
	t.Parallel()

	t.Run("Wait closes ProcessOwner immediately before Close", func(t *testing.T) {
		t.Parallel()

		testExe, err := os.Executable()
		require.NoError(t, err)
		listener := listenForSSHTestProcess(t)

		r := &Runner{
			SSHBinary: testExe,
			Env: append(os.Environ(),
				sshTestProcessRoleEnv+"=wait-stdin-detached-grandchild",
				sshTestProcessAddressEnv+"="+listener.Addr().String(),
			),
		}
		bp, err := r.StartBridge(context.Background(), &leapmuxv1.SshHostConfig{Target: "devbox"}, "noop")
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = bp.Close()
			_ = bp.Wait()
		})
		require.NotNil(t, bp.owner)

		var ownerCloses atomic.Int32
		bp.onOwnerClose = func() {
			ownerCloses.Add(1)
		}

		grandchild := waitForSSHTestProcess(t, listener)
		assert.Equal(t, int32(0), ownerCloses.Load())
		require.Eventually(t, func() bool {
			ids, obsErr := bp.owner.ObserveTree(t.Context())
			return obsErr == nil && slices.Contains(ids, grandchild)
		}, 10*time.Second, 10*time.Millisecond, "ProcessOwner must remain open and track children before Wait")

		require.NoError(t, bp.Stdin.Close())
		require.NoError(t, bp.Wait())

		// Wait() must close ProcessOwner immediately without waiting for Close().
		assert.Equal(t, int32(1), ownerCloses.Load(), "Wait must close ProcessOwner immediately")
		idsAfterWait, obsErr := bp.owner.ObserveTree(t.Context())
		require.NoError(t, obsErr)
		assert.Empty(t, idsAfterWait, "ProcessOwner must be closed immediately after Wait")
		assert.Eventually(t, func() bool { return !grandchild.Runs() }, 10*time.Second, 10*time.Millisecond,
			"Wait must terminate surviving children via owner.Close before Close runs")

		// Start an unrelated live process and verify Close() after Wait()
		// returns nil without signaling it or closing ProcessOwner again.
		decoy := exec.CommandContext(t.Context(), testExe)
		decoy.Env = append(os.Environ(), sshTestProcessRoleEnv+"=grandchild", sshTestProcessAddressEnv+"="+listener.Addr().String())
		require.NoError(t, decoy.Start())
		decoyExited := make(chan struct{})
		var decoyWaitErr error
		go func() {
			decoyWaitErr = decoy.Wait()
			close(decoyExited)
		}()
		t.Cleanup(func() {
			_ = decoy.Process.Kill()
			<-decoyExited
		})
		decoyID := waitForSSHTestProcess(t, listener)
		require.Equal(t, decoy.Process.Pid, decoyID.PID)

		bp.Cmd.Process = decoy.Process
		require.NoError(t, bp.Close())
		require.NoError(t, bp.Close())
		assert.Equal(t, int32(1), ownerCloses.Load(), "Close after Wait must not close ProcessOwner again")
		select {
		case <-decoyExited:
			t.Fatalf("Close() after Wait() killed unrelated process: %v", decoyWaitErr)
		default:
			assert.True(t, decoyID.Runs(), "unrelated process must stay alive after Close() following Wait()")
		}
	})

	t.Run("Unix Setsid PID reuse does not signal unrelated process", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix Setsid PID-reuse reproduction")
		}
		t.Parallel()

		dir := t.TempDir()
		shortSSH := filepath.Join(dir, "short-ssh")
		testutil.WriteExecutable(t, shortSSH, "#!/bin/sh\nexit 0\n")

		r := &Runner{SSHBinary: shortSSH}
		bp, err := r.StartBridge(context.Background(), &leapmuxv1.SshHostConfig{Target: "devbox"}, "noop")
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = bp.Close()
			_ = bp.Wait()
		})
		require.NotNil(t, bp.owner)
		var ownerCloses atomic.Int32
		bp.onOwnerClose = func() {
			ownerCloses.Add(1)
		}
		require.NoError(t, bp.Wait())
		assert.Equal(t, int32(1), ownerCloses.Load(), "Wait must close ProcessOwner immediately")
		idsAfterWait, obsErr := bp.owner.ObserveTree(t.Context())
		require.NoError(t, obsErr)
		assert.Empty(t, idsAfterWait)

		// Start an unrelated process in its own session (simulating PID reuse after Wait).
		decoy := exec.CommandContext(t.Context(), "/bin/sh", "-c", "sleep 30")
		configureSSHCommand(decoy)
		require.NoError(t, decoy.Start())
		decoyExited := make(chan struct{})
		var decoyWaitErr error
		go func() {
			decoyWaitErr = decoy.Wait()
			close(decoyExited)
		}()
		t.Cleanup(func() {
			if decoy.Process != nil {
				_ = decoy.Process.Kill()
			}
			<-decoyExited
		})

		// Point bp.Cmd.Process at the decoy to simulate the OS reassigning the reaped PID.
		bp.Cmd.Process = decoy.Process
		require.NoError(t, bp.Close())
		assert.Equal(t, int32(1), ownerCloses.Load(), "Close after Wait must not close ProcessOwner again")

		// Decoy must still be alive: Close() after Wait() must never signal a reaped PID.
		select {
		case <-decoyExited:
			t.Fatalf("Close() after Wait() killed unrelated process (simulated PID reuse): %v", decoyWaitErr)
		case <-time.After(150 * time.Millisecond):
			// Still alive as expected; cleanup kills and reaps it.
		}
	})
}

func TestResolveSSHConfigFullRepeatedIdentityFiles(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	kh1 := filepath.Join(dir, "kh1")
	kh2 := filepath.Join(dir, "kh2")
	gkh := filepath.Join(dir, "global_kh")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"Host multibox\n"+
			"  HostName 10.0.0.42\n"+
			"  User alice\n"+
			"  IdentityFile ~/.ssh/id_first\n"+
			"  IdentityFile ~/.ssh/id_second\n"+
			"  CertificateFile ~/.ssh/id_first-cert.pub\n"+
			"  CertificateFile ~/.ssh/id_second-cert.pub\n"+
			"  UserKnownHostsFile "+kh1+" "+kh2+"\n"+
			"  GlobalKnownHostsFile "+gkh+"\n",
	), 0o600))

	r := &Runner{SSHConfigPath: cfgPath}
	cfg := &leapmuxv1.SshHostConfig{Target: "multibox"}
	full, err := r.ResolveSSHConfigFull(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.42", full.Values["hostname"])
	assert.Equal(t, "~/.ssh/id_first", full.Values["identityfile"])
	assert.Equal(t, []string{"~/.ssh/id_first", "~/.ssh/id_second"}, full.Multi["identityfile"])
	assert.Equal(t, []string{"~/.ssh/id_first-cert.pub", "~/.ssh/id_second-cert.pub"}, full.Multi["certificatefile"])

	khPaths := ResolveKnownHostsPathsFromResolved(r, cfg, full.Values)
	assert.Equal(t, []string{kh1, kh2, gkh}, khPaths)
}

func TestResolveSSHBinaryPrefersWindowsSystem32OpenSSH(t *testing.T) {
	t.Parallel()

	fakeFileInfo := func(t *testing.T) os.FileInfo {
		t.Helper()
		f := filepath.Join(t.TempDir(), "ssh.exe")
		require.NoError(t, os.WriteFile(f, []byte("exe"), 0o600))
		info, err := os.Stat(f)
		require.NoError(t, err)
		return info
	}(t)

	sysRootEnv := func(k string) string {
		if k == "SystemRoot" {
			return `C:\Windows`
		}
		return ""
	}
	sys32Stat := func(p string) (os.FileInfo, error) {
		if p == `C:\Windows\System32\OpenSSH\ssh.exe` {
			return fakeFileInfo, nil
		}
		return nil, os.ErrNotExist
	}
	missingStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	t.Run("honors native Win32 OpenSSH on PATH over legacy System32", func(t *testing.T) {
		got := resolveSSHBinaryWith(
			"windows",
			sysRootEnv,
			sys32Stat,
			func(string) (string, error) { return `C:\Program Files\OpenSSH\ssh.exe`, nil },
		)
		assert.Equal(t, `C:\Program Files\OpenSSH\ssh.exe`, got)
	})

	t.Run("prefers System32 over Git for Windows, MSYS2, and Cygwin ssh.exe on PATH", func(t *testing.T) {
		for _, unixEmuPath := range []string{
			`C:\Program Files\Git\usr\bin\ssh.exe`,
			`C:\msys64\usr\bin\ssh.exe`,
			`C:\cygwin64\bin\ssh.exe`,
		} {
			got := resolveSSHBinaryWith(
				"windows",
				sysRootEnv,
				sys32Stat,
				func(string) (string, error) { return unixEmuPath, nil },
			)
			assert.Equal(t, `C:\Windows\System32\OpenSSH\ssh.exe`, got, unixEmuPath)
		}
	})

	t.Run("falls back to Git for Windows on PATH when System32 OpenSSH is absent", func(t *testing.T) {
		fallback := resolveSSHBinaryWith(
			"windows",
			sysRootEnv,
			missingStat,
			func(string) (string, error) { return `C:\Program Files\Git\usr\bin\ssh.exe`, nil },
		)
		assert.Equal(t, `C:\Program Files\Git\usr\bin\ssh.exe`, fallback)
	})

	t.Run("uses System32 when ssh is not on PATH", func(t *testing.T) {
		got := resolveSSHBinaryWith(
			"windows",
			sysRootEnv,
			sys32Stat,
			func(string) (string, error) { return "", exec.ErrNotFound },
		)
		assert.Equal(t, `C:\Windows\System32\OpenSSH\ssh.exe`, got)
	})
}

func TestParseOpenSSHVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		banner  string
		wantMaj int
		wantMin int
		wantOK  bool
		wantSup bool
	}{
		{"OpenSSH_8.4p1, LibreSSL 3.3.6", 8, 4, true, false},
		{"OpenSSH_8.5p1 Ubuntu-4", 8, 5, true, true},
		{"OpenSSH_9.9p1, LibreSSL 3.3.6", 9, 9, true, true},
		{"OpenSSH_10.5p1, LibreSSL 3.3.6", 10, 5, true, true},
		{"OpenSSH_for_Windows_9.5p1, LibreSSL 3.8.2", 9, 5, true, true},
		{"", 0, 0, false, false},
		{"garbage", 0, 0, false, false},
	}
	for _, tc := range cases {
		maj, minVal, ok := ParseOpenSSHVersion(tc.banner)
		assert.Equal(t, tc.wantOK, ok, tc.banner)
		assert.Equal(t, tc.wantMaj, maj, tc.banner)
		assert.Equal(t, tc.wantMin, minVal, tc.banner)
		assert.Equal(t, tc.wantSup, SupportsInteractiveAuth(tc.banner), tc.banner)
	}
}

func TestStartSessionInteractiveFlags(t *testing.T) {
	t.Parallel()

	r := &Runner{SSHConfigPath: "/tmp/ssh_cfg"}
	cfg := &leapmuxv1.SshHostConfig{Target: "prod-box", ForwardAgent: true}

	// 1. StrictHostKeyCheckingYes=true (when ssh -G resolved ask/unset):
	// omits BatchMode=yes, emits StrictHostKeyChecking=yes, AddKeysToAgent=no,
	// UpdateHostKeys=no, IdentityAgent, ForwardAgentValue, ControlMaster=no/ControlPath=none.
	argsStrict, err := r.BuildSSHArgsWithConfig(cfg, ModeBridge, "", &AttemptExecConfig{
		Interactive:              true,
		StrictHostKeyCheckingYes: true,
		AddKeysToAgentNo:         true,
		UpdateHostKeysNo:         true,
		IdentityAgentPath:        "/tmp/lmx-ag/proxy.sock",
		SSHAuthSock:              "/tmp/lmx-ag/proxy.sock",
		ForwardAgentValue:        `"/tmp/upstream.sock"`,
	})
	require.NoError(t, err)
	joinedStrict := strings.Join(argsStrict, " ")
	assert.NotContains(t, joinedStrict, "BatchMode=yes")
	assert.Contains(t, joinedStrict, "-o StrictHostKeyChecking=yes")
	assert.Contains(t, joinedStrict, "-o AddKeysToAgent=no")
	assert.Contains(t, joinedStrict, "-o UpdateHostKeys=no")
	assert.Contains(t, joinedStrict, `-o IdentityAgent="/tmp/lmx-ag/proxy.sock"`)
	assert.Contains(t, joinedStrict, `-o ForwardAgent="/tmp/upstream.sock"`)
	assert.Contains(t, joinedStrict, "-o ControlMaster=no")
	assert.Contains(t, joinedStrict, "-o ControlPath=none")

	// 2. StrictHostKeyCheckingYes=false (preserves explicit accept-new/no/off from ssh_config):
	argsRelaxed, err := r.BuildSSHArgsWithConfig(cfg, ModeBridge, "", &AttemptExecConfig{
		Interactive:              true,
		StrictHostKeyCheckingYes: false,
		AddKeysToAgentNo:         true,
		UpdateHostKeysNo:         true,
		ForwardAgentValue:        "no",
	})
	require.NoError(t, err)
	joinedRelaxed := strings.Join(argsRelaxed, " ")
	assert.NotContains(t, joinedRelaxed, "StrictHostKeyChecking=yes")
	assert.Contains(t, joinedRelaxed, "-o AddKeysToAgent=no")
	assert.Contains(t, joinedRelaxed, "-o UpdateHostKeys=no")
	assert.NotContains(t, joinedRelaxed, "IdentityAgent=")
	assert.Contains(t, joinedRelaxed, "-o ForwardAgent=no")

	// 3. Verify SSH_AUTH_SOCK and AskpassEnv populate cmd.Env cleanly.
	overrides, interactive := execEnvOverrides(&AttemptExecConfig{
		Interactive: true,
		SSHAuthSock: "/tmp/login-shell.sock",
		AskpassEnv: map[string]string{
			"SSH_ASKPASS":         "/usr/local/bin/leapmux",
			"SSH_ASKPASS_REQUIRE": "force",
		},
	})
	assert.True(t, interactive)
	env := r.cmdEnvWith(overrides, interactive)
	assert.Contains(t, env, "SSH_AUTH_SOCK=/tmp/login-shell.sock")
	assert.Contains(t, env, "SSH_ASKPASS=/usr/local/bin/leapmux")
	assert.Contains(t, env, "SSH_ASKPASS_REQUIRE=force")
	assert.NotContains(t, env, "SSH_ASKPASS_REQUIRE=never")
}
