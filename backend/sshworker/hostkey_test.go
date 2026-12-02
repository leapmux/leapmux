package sshworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

func TestProbeAndTrustHostKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH host-key integration test requires POSIX /bin/sh sshtest server")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	ctx := context.Background()

	t.Run("full TOFU lifecycle, PreferredAuthentications=publickey, active ControlMaster, TOCTOU, rotated key, concurrent writes", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		// Use a directory containing spaces AND '%' to verify escaping of
		// TMPDIR and LEAPMUX_SSH_KNOWN_HOSTS.
		base := t.TempDir()
		spaceDir := filepath.Join(base, "my space % dir")
		require.NoError(t, os.MkdirAll(spaceDir, 0o700))
		cfgPath, _, khPath, err := srv.WriteSSHConfig(spaceDir, "devbox")
		require.NoError(t, err)

		tmpWithSpaces := filepath.Join(base, "tmp with spaces")
		require.NoError(t, os.MkdirAll(tmpWithSpaces, 0o700))
		t.Setenv("TMPDIR", tmpWithSpaces)

		runner := &Runner{
			SSHConfigPath:  cfgPath,
			KnownHostsPath: khPath,
			ControlDir:     filepath.Join(base, "ctl"),
		}
		cfg := &leapmuxv1.SshHostConfig{
			Target:          "devbox",
			ExtraSshOptions: []string{"PreferredAuthentications=publickey"},
		}

		// 1. Initial check reports HOST_KEY_UNKNOWN.
		state, checkErr := CheckHostKey(ctx, runner, cfg)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, state)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, ErrorCodeOf(checkErr))

		// 2. Probe succeeds without hanging even with PreferredAuthentications=publickey.
		probe, err := ProbeHostKey(ctx, runner, cfg)
		require.NoError(t, err)
		assert.Equal(t, srv.HostKeyFingerprint(), probe.Fingerprint)
		assert.Equal(t, srv.HostKeyType(), probe.KeyType)
		assert.NotEmpty(t, probe.KnownHostsLine)

		// 3. Wrong expectedFingerprint fails closed with HOST_KEY_CHANGED and zero writes.
		err = TrustHostKey(ctx, runner, cfg, "SHA256:wrongfingerprint")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
		raw, err := os.ReadFile(khPath)
		require.NoError(t, err)
		assert.Empty(t, strings.TrimSpace(string(raw)))

		// 4. 8 parallel TrustHostKey calls with matching fingerprint succeed
		// under sibling .leapmux.lock and write the entry exactly once (0600).
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- TrustHostKey(ctx, runner, cfg, probe.Fingerprint)
			}()
		}
		wg.Wait()
		close(errs)
		for trustErr := range errs {
			require.NoError(t, trustErr)
		}
		info, err := os.Stat(khPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		raw, err = os.ReadFile(khPath)
		require.NoError(t, err)
		lines := nonEmptyLines(string(raw))
		require.Len(t, lines, 1, "already-trusted key must not be duplicated")

		// 5. CheckHostKey now returns trusted, and stays trusted even with an
		// active ControlMaster socket open.
		out, _, execErr := runner.Exec(ctx, cfg, "echo alive", nil)
		require.NoError(t, execErr)
		assert.Equal(t, "alive\n", string(out))
		t.Cleanup(func() { runner.CloseMaster(ctx, cfg) })

		state, checkErr = CheckHostKey(ctx, runner, cfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)

		// 6. Rotate host key and pass the rotated key's OWN fingerprint to
		// TrustHostKey: must still refuse with HOST_KEY_CHANGED without writing!
		newFP, err := srv.RotateHostKey()
		require.NoError(t, err)
		wantEntry := fmt.Sprintf("[%s]:%d", srv.Host(), srv.Port())
		rotState, rotErr := CheckHostKey(ctx, runner, cfg)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotState)
		var rotSE *SshError
		require.ErrorAs(t, rotErr, &rotSE)
		assert.Equal(t, wantEntry, rotSE.HostKeyKnownHostsEntry)

		err = TrustHostKey(ctx, runner, cfg, newFP)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
		var trustSE *SshError
		require.ErrorAs(t, err, &trustSE)
		assert.Equal(t, wantEntry, trustSE.HostKeyKnownHostsEntry)
		rawAfter, err := os.ReadFile(khPath)
		require.NoError(t, err)
		assert.Equal(t, string(raw), string(rawAfter), "rotated key must never overwrite known_hosts")
	})

	t.Run("portless known_hosts entry on non-22 port returns trusted", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		dir := t.TempDir()
		cfgPath, _, khPath, err := srv.WriteSSHConfig(dir, "portless")
		require.NoError(t, err)

		// Probe to get the exact public key, then write a portless entry
		// ("127.0.0.1 ssh-ed25519 ...") instead of "[127.0.0.1]:PORT ...".
		runner := &Runner{SSHConfigPath: cfgPath, KnownHostsPath: khPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "portless"}
		probe, err := ProbeHostKey(ctx, runner, cfg)
		require.NoError(t, err)

		parts := strings.Fields(probe.KnownHostsLine)
		require.GreaterOrEqual(t, len(parts), 3)
		portlessLine := fmt.Sprintf("%s %s %s\n", srv.Host(), parts[1], parts[2])
		require.NoError(t, os.WriteFile(khPath, []byte(portlessLine), 0o600))

		state, checkErr := CheckHostKey(ctx, runner, cfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)
	})

	t.Run("ProxyJump hop succeeds while target drops KEX never returns trusted", func(t *testing.T) {
		hopSrv, err := sshtest.New(sshtest.Options{AllowDirectTCPForward: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = hopSrv.Close() })

		dropTarget, err := sshtest.New(sshtest.Options{DropBeforeAuth: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = dropTarget.Close() })

		dir := t.TempDir()
		hopKey := filepath.Join(dir, "hop_key")
		require.NoError(t, os.WriteFile(hopKey, hopSrv.ClientKeyPEM(), 0o600))
		khPath := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))

		cfgPath := filepath.Join(dir, "ssh_config")
		cfgText := fmt.Sprintf(
			"Host hop\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  IdentityFile %q\n"+
				"  IdentitiesOnly yes\n"+
				"  UserKnownHostsFile %q\n"+
				"Host behind-hop\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  ProxyJump hop\n"+
				"  UserKnownHostsFile %q\n",
			hopSrv.Host(), hopSrv.Port(), hopSrv.User(), hopKey, khPath,
			dropTarget.Host(), dropTarget.Port(), dropTarget.User(), khPath,
		)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgText), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath, KnownHostsPath: khPath}
		// Trust the jump hop first so the hop authenticates cleanly.
		hopProbe, err := ProbeHostKey(ctx, runner, &leapmuxv1.SshHostConfig{Target: "hop"})
		require.NoError(t, err)
		require.NoError(t, TrustHostKey(ctx, runner, &leapmuxv1.SshHostConfig{Target: "hop"}, hopProbe.Fingerprint))

		// Checking behind-hop must NOT be fooled by the jump hop's host-key match!
		state, checkErr := CheckHostKey(ctx, runner, &leapmuxv1.SshHostConfig{Target: "behind-hop"})
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, state)
		assert.Error(t, checkErr)
	})

	t.Run("failing ProxyJump returns UNREACHABLE/AUTH_FAILED, never trusted", func(t *testing.T) {
		dir := t.TempDir()
		khPath := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		cfgPath := filepath.Join(dir, "ssh_config")
		cfgText := fmt.Sprintf(
			"Host badhop\n" +
				"  HostName 127.0.0.1\n" +
				"  Port 1\n" +
				"Host target\n" +
				"  HostName 127.0.0.1\n" +
				"  Port 22\n" +
				"  ProxyJump badhop\n",
		)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgText), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath, KnownHostsPath: khPath}
		state, checkErr := CheckHostKey(ctx, runner, &leapmuxv1.SshHostConfig{Target: "target"})
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, state)
		assert.Contains(t, []leapmuxv1.SshErrorCode{
			leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
			leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
		}, ErrorCodeOf(checkErr))
	})
}

func TestResolveKnownHostsPath(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}
	ctx := context.Background()

	t.Run("honors LEAPMUX_SSH_KNOWN_HOSTS override", func(t *testing.T) {
		dir := t.TempDir()
		kh := filepath.Join(dir, "my custom kh")
		runner := &Runner{KnownHostsPath: kh}
		got, err := ResolveKnownHostsPath(ctx, runner, &leapmuxv1.SshHostConfig{Target: "devbox"})
		require.NoError(t, err)
		assert.Equal(t, kh, got)
	})

	t.Run("disambiguates quoted space-containing UserKnownHostsFile matching ssh -G verbatim", func(t *testing.T) {
		dir := t.TempDir()
		spaceKH := filepath.Join(dir, "dir with spaces", "known_hosts")
		require.NoError(t, os.MkdirAll(filepath.Dir(spaceKH), 0o700))
		cfgPath := filepath.Join(dir, "ssh_config")
		require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("Host spacebox\n  UserKnownHostsFile %q\n", spaceKH)), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath}
		got, err := ResolveKnownHostsPath(ctx, runner, &leapmuxv1.SshHostConfig{Target: "spacebox"})
		require.NoError(t, err)
		assert.Equal(t, spaceKH, got)
	})

	t.Run("honors ssh -G percent_h token expansion and Match directives", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "ssh_config")
		cfgText := fmt.Sprintf(
			"Match host matchbox\n"+
				"  UserKnownHostsFile %s/kh_%%h\n"+
				"Host matchbox\n"+
				"  HostName 10.9.8.7\n",
			dir,
		)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgText), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath}
		got, err := ResolveKnownHostsPath(ctx, runner, &leapmuxv1.SshHostConfig{Target: "matchbox"})
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "kh_10.9.8.7"), got)
	})

	t.Run("skips /dev/null in multi-path list and picks next writable path", func(t *testing.T) {
		dir := t.TempDir()
		realKH := filepath.Join(dir, "real_known_hosts")
		cfgPath := filepath.Join(dir, "ssh_config")
		require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("Host multib\n  UserKnownHostsFile /dev/null %s\n", realKH)), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath}
		got, err := ResolveKnownHostsPath(ctx, runner, &leapmuxv1.SshHostConfig{Target: "multib"})
		require.NoError(t, err)
		assert.Equal(t, realKH, got)
	})

	t.Run("splits multi-path relative entries cleanly", func(t *testing.T) {
		got := splitKnownHostsPaths("./kh1 ./kh2 ../kh3 /abs/kh4")
		assert.Equal(t, []string{"./kh1", "./kh2", "../kh3", "/abs/kh4"}, got)
		// Never splits on "none" inside a space-containing directory name.
		gotNone := splitKnownHostsPaths("/tmp/my none dir/kh_host /tmp/other")
		assert.Equal(t, []string{"/tmp/my none dir/kh_host", "/tmp/other"}, gotNone)
	})

	t.Run("returns actionable error for standalone none or /dev/null", func(t *testing.T) {
		for _, disabledVal := range []string{"none", "/dev/null"} {
			t.Run(disabledVal, func(t *testing.T) {
				dir := t.TempDir()
				cfgPath := filepath.Join(dir, "ssh_config")
				require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("Host dis\n  UserKnownHostsFile %s\n", disabledVal)), 0o600))

				runner := &Runner{SSHConfigPath: cfgPath}
				_, err := ResolveKnownHostsPath(ctx, runner, &leapmuxv1.SshHostConfig{Target: "dis"})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "disabled")
			})
		}
	})

	t.Run("classifyCheckHostKeyStderr accepts trusted host even when Connection closed follows auth rejection", func(t *testing.T) {
		stderr := strings.Join([]string{
			"debug1: Authenticating to 10.0.0.5:22 as 'alice'",
			"debug1: Host '10.0.0.5' is known and matches the ED25519 host key.",
			"alice@10.0.0.5: Permission denied (publickey).",
			"Connection closed by 10.0.0.5 port 22",
		}, "\n")
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.5", "22", "", "10.0.0.5")
		assert.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)
	})

	t.Run("classifyCheckHostKeyStderr returns UNSPECIFIED on Connection refused", func(t *testing.T) {
		stderr := "ssh: connect to host 10.0.0.9 port 22: Connection refused\n"
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.9", "22", "", "10.0.0.9")
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, state)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, ErrorCodeOf(err))
	})
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestTrustHostKeyDoesNotHoldFileLockAcrossSSHHandshake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH host-key lock test requires POSIX shell")
	}
	realSSH, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := sshtest.New(sshtest.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	dir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(dir, "lockbox")
	require.NoError(t, err)

	enteredSSH := filepath.Join(dir, "entered_ssh")
	releaseSSH := filepath.Join(dir, "release_ssh")
	gCountFile := filepath.Join(dir, "ssh_g_calls")
	wrapperSSH := filepath.Join(dir, "wrapper-ssh")

	// Wrap real ssh: record ssh -G invocations, and pause on the first -v
	// handshake until the test proves known_hosts.leapmux.lock is NOT held.
	script := fmt.Sprintf("#!/bin/sh\n"+
		"if [ \"$1\" = \"-G\" ]; then\n"+
		"  echo g >> %s\n"+
		"fi\n"+
		"if [ \"$1\" = \"-v\" ] && [ ! -f %s ]; then\n"+
		"  echo entered > %s\n"+
		"  while [ ! -f %s ]; do sleep 0.01; done\n"+
		"fi\n"+
		"exec %s \"$@\"\n",
		shellquote.POSIX.Arg(gCountFile),
		shellquote.POSIX.Arg(releaseSSH),
		shellquote.POSIX.Arg(enteredSSH),
		shellquote.POSIX.Arg(releaseSSH),
		shellquote.POSIX.Arg(realSSH),
	)
	testutil.WriteExecutable(t, wrapperSSH, script)

	runner := &Runner{
		SSHBinary:      wrapperSSH,
		SSHConfigPath:  cfgPath,
		KnownHostsPath: khPath,
	}
	cfg := &leapmuxv1.SshHostConfig{Target: "lockbox"}
	wantFP := srv.HostKeyFingerprint()

	trustDone := make(chan error, 1)
	go func() {
		trustDone <- TrustHostKey(context.Background(), runner, cfg, wantFP)
	}()
	t.Cleanup(func() {
		_ = os.WriteFile(releaseSSH, []byte("go"), 0o600)
	})

	// Wait until TrustHostKey is mid-SSH handshake.
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(enteredSSH)
		return statErr == nil
	}, 10*time.Second, 5*time.Millisecond)

	// Acquire the sibling known_hosts lock while the SSH handshake is running:
	// this MUST succeed immediately because filelock must NOT span network I/O.
	lockPath := khPath + ".leapmux.lock"
	lf, openErr := filelock.Open(lockPath, false)
	require.NoError(t, openErr)
	defer func() { _ = lf.Close() }()

	lockCtx, lockCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer lockCancel()
	lockErr := filelock.Lock(lockCtx, lf)
	if lockErr == nil {
		_ = filelock.Unlock(lf)
	}
	require.NoError(t, os.WriteFile(releaseSSH, []byte("go"), 0o600))
	require.NoError(t, <-trustDone)

	require.NoError(t, lockErr, "TrustHostKey must not hold known_hosts.leapmux.lock across network SSH handshakes")

	// Verify ssh -G ran at most once during TrustHostKey (not 3 times).
	rawG, readErr := os.ReadFile(gCountFile)
	require.NoError(t, readErr)
	assert.LessOrEqual(t, len(nonEmptyLines(string(rawG))), 1, "TrustHostKey must resolve ssh -G at most once")
}
