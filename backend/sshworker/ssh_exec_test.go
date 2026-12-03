package sshworker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestBuildSSHArgs(t *testing.T) {
	t.Parallel()

	t.Run("sets client options for exec and bridge modes", func(t *testing.T) {
		r := &Runner{
			SSHConfigPath:  "/tmp/test_cfg",
			KnownHostsPath: "/tmp/my dir/known%hosts",
			ControlDir:     t.TempDir(),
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
		if runtime.GOOS == "windows" {
			assert.NotContains(t, joined, "-o ControlMaster=")
			assert.NotContains(t, joined, "-o ControlPersist=")
			assert.NotContains(t, joined, "-o ControlPath=")
		} else {
			assert.Contains(t, execArgs, "ControlMaster=auto")
			assert.Contains(t, execArgs, "ControlPersist=60")
			assert.Contains(t, joined, "-o ControlPath=")
		}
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
		r := &Runner{ControlDir: t.TempDir()}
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

		r := &Runner{KnownHostsPath: `/tmp/bad"kh`, ControlDir: t.TempDir()}
		_, err = r.BuildSSHArgs(&leapmuxv1.SshHostConfig{Target: "devbox"}, ModeExec, "")
		assert.Error(t, err)
	})

	t.Run("quotes the exec control path and escapes its percent signs", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Win32 OpenSSH cannot multiplex exec connections")
		}
		shortCtlDir, err := os.MkdirTemp("/tmp", "lmx-% ")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(shortCtlDir) })
		require.NoError(t, os.Chmod(shortCtlDir, 0o700))

		r2 := &Runner{ControlDir: shortCtlDir}
		args, err := r2.BuildSSHArgs(&leapmuxv1.SshHostConfig{Target: "devbox"}, ModeExec, "")
		require.NoError(t, err)
		var foundCtl string
		for _, a := range args {
			if strings.HasPrefix(a, "ControlPath=") {
				foundCtl = a
			}
		}
		require.NotEmpty(t, foundCtl)
		escapedDir := strings.ReplaceAll(shortCtlDir, "%", "%%")
		assert.True(t, strings.HasPrefix(foundCtl, `ControlPath="`+escapedDir+string(filepath.Separator)))
		assert.True(t, strings.HasSuffix(foundCtl, `"`))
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
		r := &Runner{ControlDir: t.TempDir()}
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

func TestControlPathLength(t *testing.T) {
	t.Parallel()
	r := &Runner{}
	longTarget := strings.Repeat("a", 200) + ".example.com"
	cfgOff := &leapmuxv1.SshHostConfig{Target: longTarget, ForwardAgent: false}
	cfgOn := &leapmuxv1.SshHostConfig{Target: longTarget, ForwardAgent: true}

	pOff, err := r.ControlPath(cfgOff)
	require.NoError(t, err)
	pOn, err := r.ControlPath(cfgOn)
	require.NoError(t, err)

	assert.Less(t, len(pOff), 104)
	assert.Less(t, len(pOn), 104)
	assert.NotEqual(t, pOff, pOn, "ControlPath must vary when ForwardAgent flips")
}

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
		{"stale key warning then auth failed under StrictHostKeyChecking no", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nPassword authentication is disabled to avoid man-in-the-middle attacks.\nuser@devbox: Permission denied (publickey).", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED},
		{"stale key warning then remote crash under StrictHostKeyChecking no", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nPassword authentication is disabled to avoid man-in-the-middle attacks.\nUpdateHostkeys is disabled because the host key is not trusted.\nremote bridge exited unexpectedly", nil, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE},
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

	confined := &Runner{ControlDir: t.TempDir(), ConfineIdentityFileToSSHDir: true}
	unconfined := &Runner{ControlDir: t.TempDir(), ConfineIdentityFileToSSHDir: false}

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
		r := &Runner{SSHBinary: fakeSSH, ControlDir: t.TempDir()}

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
			SSHBinary:  fakeSSH,
			ControlDir: t.TempDir(),
			Env:        append(os.Environ(), "LEAPMUX_TEST_HANG_ON_G=1"),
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
		r := &Runner{SSHBinary: fakeSSH, ControlDir: t.TempDir()}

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

func TestRunnerAndBridgeProcessKillGrandchildrenOnCancelAndClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process-group grandchild isolation test")
	}

	makeGrandchildSSH := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "grandchild.pid")
		fakeSSH := filepath.Join(dir, "fake-ssh")
		// Spawn a background grandchild inheriting stderr, record its PID, and block.
		script := fmt.Sprintf("#!/bin/sh\n"+
			"sleep 60 &\n"+
			"GPID=$!\n"+
			"echo \"$GPID\" > %s\n"+
			"wait\n",
			shellquote.POSIX.Arg(pidFile),
		)
		testutil.WriteExecutable(t, fakeSSH, script)
		t.Cleanup(func() {
			if raw, err := os.ReadFile(pidFile); err == nil {
				if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
					if p, findErr := os.FindProcess(pid); findErr == nil {
						_ = p.Kill()
					}
				}
			}
		})
		return fakeSSH, pidFile
	}

	waitPID := func(t *testing.T, pidFile string) {
		t.Helper()
		require.Eventually(t, func() bool {
			raw, err := os.ReadFile(pidFile)
			return err == nil && strings.TrimSpace(string(raw)) != ""
		}, 10*time.Second, 5*time.Millisecond)
	}

	cfg := &leapmuxv1.SshHostConfig{Target: "devbox"}

	t.Run("Runner.Exec terminates grandchild holding stderr on ctx cancel", func(t *testing.T) {
		fakeSSH, pidFile := makeGrandchildSSH(t)
		r := &Runner{SSHBinary: fakeSSH, ControlDir: t.TempDir()}

		testCtx := testutil.DeadlineContext(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, _, err := r.Exec(ctx, cfg, "noop", nil)
			done <- err
		}()
		waitPID(t, pidFile)
		cancel()

		select {
		case err := <-done:
			require.Error(t, err)
		case <-testCtx.Done():
			t.Fatal("Runner.Exec hung waiting on grandchild holding stderr pipe open")
		}
	})

	t.Run("BridgeProcess.Close terminates grandchild holding stderr so Wait returns promptly", func(t *testing.T) {
		fakeSSH, pidFile := makeGrandchildSSH(t)
		r := &Runner{SSHBinary: fakeSSH, ControlDir: t.TempDir()}

		testCtx := testutil.DeadlineContext(t)
		bp, err := r.StartBridge(context.Background(), cfg, "noop")
		require.NoError(t, err)
		waitPID(t, pidFile)

		waitDone := make(chan error, 1)
		go func() {
			waitDone <- bp.Wait()
		}()
		require.NoError(t, bp.Close())

		select {
		case err := <-waitDone:
			require.Error(t, err)
		case <-testCtx.Done():
			t.Fatal("BridgeProcess.Wait hung waiting on grandchild holding stderr pipe open")
		}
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
