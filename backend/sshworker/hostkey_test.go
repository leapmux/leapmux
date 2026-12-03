package sshworker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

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

		// 5. CheckHostKey now returns trusted after a real Exec command.
		out, _, execErr := runner.Exec(ctx, cfg, "echo alive", nil)
		require.NoError(t, execErr)
		assert.Equal(t, "alive\n", string(out))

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
		assert.Equal(t, filepath.Join(dir, "kh_10.9.8.7"), filepath.Clean(got))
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
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.5", "22", "", "10.0.0.5", HostKeyCheckingStrict)
		assert.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)
	})

	t.Run("classifyCheckHostKeyStderr returns UNSPECIFIED on Connection refused", func(t *testing.T) {
		stderr := "ssh: connect to host 10.0.0.9 port 22: Connection refused\n"
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.9", "22", "", "10.0.0.9", HostKeyCheckingStrict)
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

func TestStrictHostKeyCheckingConfigPolicies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH host-key integration test requires POSIX /bin/sh sshtest server")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	ctx := context.Background()

	writeHostConfig := func(t *testing.T, srv *sshtest.Server, alias, extraDirectives string) (cfgPath, keyPath string) {
		t.Helper()
		dir := t.TempDir()
		keyPath = filepath.Join(dir, "id_ed25519")
		require.NoError(t, os.WriteFile(keyPath, srv.ClientKeyPEM(), 0o600))
		cfgPath = filepath.Join(dir, "ssh_config")
		text := fmt.Sprintf(
			"Host %s\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  IdentityFile %q\n"+
				"  IdentitiesOnly yes\n"+
				"%s",
			alias, srv.Host(), srv.Port(), srv.User(), keyPath, extraDirectives,
		)
		require.NoError(t, os.WriteFile(cfgPath, []byte(text), 0o600))
		return cfgPath, keyPath
	}

	for _, directive := range []string{"no", "off"} {
		t.Run("StrictHostKeyChecking "+directive+" with UserKnownHostsFile /dev/null skips TOFU and survives key rotation", func(t *testing.T) {
			srv, err := sshtest.New(sshtest.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Close() })

			cfgPath, _ := writeHostConfig(t, srv, "awsbox", fmt.Sprintf("  StrictHostKeyChecking %s\n  UserKnownHostsFile /dev/null\n", directive))
			runner := &Runner{
				SSHConfigPath: cfgPath,
			}
			cfg := &leapmuxv1.SshHostConfig{Target: "awsbox"}

			state, checkErr := CheckHostKey(ctx, runner, cfg)
			require.NoError(t, checkErr)
			assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)

			// TrustHostKey must not fail on UserKnownHostsFile /dev/null when verification is disabled.
			require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

			out, _, execErr := runner.Exec(ctx, cfg, "echo aws-ok", nil)
			require.NoError(t, execErr)
			assert.Equal(t, "aws-ok\n", string(out))

			sup, err := NewSupervisor(SupervisorConfig{Runner: runner})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

			res, err := sup.Test(ctx, cfg, TestOptions{})
			require.NoError(t, err)
			assert.True(t, res.GetReachable(), "error: %s", res.GetErrorMessage())

			// Rotate the host key (simulating EC2 instance replacement on the same IP/alias).
			_, err = srv.RotateHostKey()
			require.NoError(t, err)

			stateAfter, checkErrAfter := CheckHostKey(ctx, runner, cfg)
			require.NoError(t, checkErrAfter)
			assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, stateAfter)

			resAfter, err := sup.Test(ctx, cfg, TestOptions{})
			require.NoError(t, err)
			assert.True(t, resAfter.GetReachable(), "error: %s", resAfter.GetErrorMessage())
		})
	}

	t.Run("StrictHostKeyChecking no succeeds even when known_hosts holds a stale key", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		dir := t.TempDir()
		khPath := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		cfgPath, _ := writeHostConfig(t, srv, "ec2stale", fmt.Sprintf("  StrictHostKeyChecking no\n  UserKnownHostsFile %q\n", khPath))

		// Seed known_hosts with the initial key, then rotate the server key.
		runner := &Runner{SSHConfigPath: cfgPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "ec2stale"}
		probe, err := ProbeHostKey(ctx, runner, cfg)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(khPath, []byte(probe.KnownHostsLine+"\n"), 0o600))

		_, err = srv.RotateHostKey()
		require.NoError(t, err)

		state, checkErr := CheckHostKey(ctx, runner, cfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)

		out, _, execErr := runner.Exec(ctx, cfg, "echo stale-ok", nil)
		require.NoError(t, execErr)
		assert.Equal(t, "stale-ok\n", string(out))

		// If auth fails on a StrictHostKeyChecking no host with a stale known_hosts
		// entry, ClassifyStderr must report AUTH_FAILED, not HOST_KEY_CHANGED.
		badCfgPath := filepath.Join(dir, "ssh_config_bad_auth")
		badCfgText := fmt.Sprintf(
			"Host ec2stale-badauth\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  IdentitiesOnly yes\n"+
				"  StrictHostKeyChecking no\n"+
				"  UserKnownHostsFile %q\n",
			srv.Host(), srv.Port(), srv.User(), khPath,
		)
		require.NoError(t, os.WriteFile(badCfgPath, []byte(badCfgText), 0o600))
		badRunner := &Runner{SSHConfigPath: badCfgPath}
		_, _, badExecErr := badRunner.Exec(ctx, &leapmuxv1.SshHostConfig{Target: "ec2stale-badauth"}, "echo nope", nil)
		require.Error(t, badExecErr)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED, ErrorCodeOf(badExecErr))
	})

	t.Run("StrictHostKeyChecking no on target does not bypass strict ProxyJump hop", func(t *testing.T) {
		hopSrv, err := sshtest.New(sshtest.Options{AllowDirectTCPForward: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = hopSrv.Close() })

		targetSrv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = targetSrv.Close() })

		dir := t.TempDir()
		hopKey := filepath.Join(dir, "hop_key")
		targetKey := filepath.Join(dir, "target_key")
		khPath := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(hopKey, hopSrv.ClientKeyPEM(), 0o600))
		require.NoError(t, os.WriteFile(targetKey, targetSrv.ClientKeyPEM(), 0o600))
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))

		cfgPath := filepath.Join(dir, "ssh_config")
		cfgText := fmt.Sprintf(
			"Host bastion\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  IdentityFile %q\n"+
				"  IdentitiesOnly yes\n"+
				"  UserKnownHostsFile %q\n"+
				"Host aws-behind-bastion\n"+
				"  HostName %s\n"+
				"  Port %d\n"+
				"  User %s\n"+
				"  IdentityFile %q\n"+
				"  IdentitiesOnly yes\n"+
				"  ProxyJump bastion\n"+
				"  StrictHostKeyChecking no\n"+
				"  UserKnownHostsFile /dev/null\n",
			hopSrv.Host(), hopSrv.Port(), hopSrv.User(), hopKey, khPath,
			targetSrv.Host(), targetSrv.Port(), targetSrv.User(), targetKey,
		)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgText), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath}
		targetCfg := &leapmuxv1.SshHostConfig{Target: "aws-behind-bastion"}

		// Untrusted bastion must still fail closed with HOST_KEY_UNKNOWN.
		state, checkErr := CheckHostKey(ctx, runner, targetCfg)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, state)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, ErrorCodeOf(checkErr))

		// Once bastion is trusted, the StrictHostKeyChecking=no target succeeds without trusting target.
		hopCfg := &leapmuxv1.SshHostConfig{Target: "bastion"}
		hopProbe, err := ProbeHostKey(ctx, runner, hopCfg)
		require.NoError(t, err)
		require.NoError(t, TrustHostKey(ctx, runner, hopCfg, hopProbe.Fingerprint))

		state, checkErr = CheckHostKey(ctx, runner, targetCfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)

		out, _, execErr := runner.Exec(ctx, targetCfg, "echo hop-ok", nil)
		require.NoError(t, execErr)
		assert.Equal(t, "hop-ok\n", string(out))
	})

	t.Run("StrictHostKeyChecking accept-new auto-trusts unknown keys, refuses changed keys, and keeps explicit TrustHostKey fingerprint check strict", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		dir := t.TempDir()
		khPath := filepath.Join(dir, "known_hosts")
		require.NoError(t, os.WriteFile(khPath, nil, 0o600))
		cfgPath, _ := writeHostConfig(t, srv, "acceptbox", fmt.Sprintf("  StrictHostKeyChecking accept-new\n  UserKnownHostsFile %q\n", khPath))

		runner := &Runner{SSHConfigPath: cfgPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "acceptbox"}

		// Explicit TrustHostKey with a mismatched fingerprint must STILL fail closed without writing.
		err = TrustHostKey(ctx, runner, cfg, "SHA256:wrongfingerprint")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
		raw, err := os.ReadFile(khPath)
		require.NoError(t, err)
		assert.Empty(t, strings.TrimSpace(string(raw)), "mismatched TrustHostKey must not write known_hosts")

		// CheckHostKey honors accept-new and records the key automatically.
		state, checkErr := CheckHostKey(ctx, runner, cfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)
		raw, err = os.ReadFile(khPath)
		require.NoError(t, err)
		assert.NotEmpty(t, strings.TrimSpace(string(raw)), "accept-new must record key in known_hosts")

		sup, err := NewSupervisor(SupervisorConfig{Runner: runner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Test(ctx, cfg, TestOptions{})
		require.NoError(t, err)
		assert.True(t, res.GetReachable(), "error: %s", res.GetErrorMessage())

		// Rotating the host key must STILL fail closed with HOST_KEY_CHANGED under accept-new!
		_, err = srv.RotateHostKey()
		require.NoError(t, err)

		rotState, rotErr := CheckHostKey(ctx, runner, cfg)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotState)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(rotErr))

		resAfter, err := sup.Test(ctx, cfg, TestOptions{})
		require.NoError(t, err)
		assert.False(t, resAfter.GetReachable())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, resAfter.GetErrorCode())
	})

	t.Run("StrictHostKeyChecking accept-new with UserKnownHostsFile /dev/null connects cleanly", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgPath, _ := writeHostConfig(t, srv, "acceptnull", "  StrictHostKeyChecking accept-new\n  UserKnownHostsFile /dev/null\n")
		runner := &Runner{SSHConfigPath: cfgPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "acceptnull"}

		state, checkErr := CheckHostKey(ctx, runner, cfg)
		require.NoError(t, checkErr)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, state)

		sup, err := NewSupervisor(SupervisorConfig{Runner: runner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Test(ctx, cfg, TestOptions{})
		require.NoError(t, err)
		assert.True(t, res.GetReachable(), "error: %s", res.GetErrorMessage())
	})

	for _, directive := range []string{"no", "accept-new"} {
		t.Run("StrictHostKeyChecking "+directive+" with UserKnownHostsFile none fails closed as OpenSSH does", func(t *testing.T) {
			srv, err := sshtest.New(sshtest.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { _ = srv.Close() })

			cfgPath, _ := writeHostConfig(t, srv, "khnone", fmt.Sprintf("  StrictHostKeyChecking %s\n  UserKnownHostsFile none\n", directive))
			runner := &Runner{SSHConfigPath: cfgPath}
			cfg := &leapmuxv1.SshHostConfig{Target: "khnone"}

			state, checkErr := CheckHostKey(ctx, runner, cfg)
			assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, state)
			assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, ErrorCodeOf(checkErr))
		})
	}

	t.Run("StrictHostKeyChecking no does not treat pre-target auth rejection as trusted", func(t *testing.T) {
		stderr := "bastion@10.0.0.1: Permission denied (publickey).\n"
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.5", "22", "", "10.0.0.5", HostKeyCheckingDisabled)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, state)
		assert.Error(t, err)
	})

	t.Run("StrictHostKeyChecking no does not report a changed key when the target closes the connection", func(t *testing.T) {
		// OpenSSH warns about the stale known_hosts entry, continues past the
		// host key check, and then loses the connection before authentication.
		stderr := "debug1: Authenticating to 10.0.0.5:22 as 'alice'\n" +
			"debug1: Server host key: ssh-ed25519 SHA256:rCy0o8Kr/BGsR/nIjQTyJC8U9wlwEuAr+QwcaEzzen0\n" +
			openSSHChangedHostKeyWarning +
			"debug1: SSH2_MSG_NEWKEYS sent\n" +
			"Connection closed by 10.0.0.5 port 22\n"
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.5", "22", "", "10.0.0.5", HostKeyCheckingDisabled)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, state)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, ErrorCodeOf(err))
		assert.NotContains(t, err.Error(), "REMOTE HOST IDENTIFICATION HAS CHANGED")
	})

	t.Run("strict checking still reports a changed key", func(t *testing.T) {
		stderr := "debug1: Authenticating to 10.0.0.5:22 as 'alice'\n" +
			"debug1: Server host key: ssh-ed25519 SHA256:rCy0o8Kr/BGsR/nIjQTyJC8U9wlwEuAr+QwcaEzzen0\n" +
			openSSHChangedHostKeyWarning +
			"Host key for 10.0.0.5 has changed and you have requested strict checking.\n" +
			"Host key verification failed.\n"
		state, err := classifyCheckHostKeyStderr(stderr, errors.New("exit status 255"), "10.0.0.5", "22", "", "10.0.0.5", HostKeyCheckingStrict)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, state)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
	})
}

func TestIsDefaultKnownHostsPairAndConfigWalkSkip(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "alice")
	p1 := filepath.Join(home, ".ssh", "known_hosts")
	p2 := filepath.Join(home, ".ssh", "known_hosts2")

	assert.True(t, isDefaultKnownHostsPair("~/.ssh/known_hosts ~/.ssh/known_hosts2", home))
	assert.True(t, isDefaultKnownHostsPair("~/.ssh/known_hosts ~/.ssh/known_hosts2", ""))
	assert.True(t, isDefaultKnownHostsPair(p1+" "+p2, home))
	assert.True(t, isDefaultKnownHostsPair(filepath.ToSlash(p1)+" "+filepath.ToSlash(p2), home))

	assert.False(t, isDefaultKnownHostsPair(p1+" "+p2, ""))
	assert.False(t, isDefaultKnownHostsPair("/home/my user/.ssh/known_hosts /home/my user/.ssh/known_hosts2", "/home/my user"))
	assert.False(t, isDefaultKnownHostsPair("~/.ssh/known_hosts2 ~/.ssh/known_hosts", home))
	assert.False(t, isDefaultKnownHostsPair("~/.ssh/known_hosts", home))
	assert.False(t, isDefaultKnownHostsPair("/custom/known_hosts /custom/known_hosts2", home))

	// Confirm resolveUserKnownHostsCandidates skips walking SSHConfigPath when
	// userknownhostsfile matches the default two-file pair. Even if the config
	// file points to an unreadable directory or has custom quoted tokens, the
	// default pair resolves directly to [p1, p2].
	unreadableCfgDir := t.TempDir()
	runner := &Runner{SSHConfigPath: unreadableCfgDir}
	cfg := &leapmuxv1.SshHostConfig{Target: "devbox"}
	paths, rawUser, disabled := resolveUserKnownHostsCandidates(
		runner,
		cfg,
		map[string]string{"userknownhostsfile": "~/.ssh/known_hosts ~/.ssh/known_hosts2"},
		home,
	)
	assert.False(t, disabled)
	assert.Equal(t, "~/.ssh/known_hosts ~/.ssh/known_hosts2", rawUser)
	assert.Equal(t, []string{p1, p2}, paths)
}

func TestScanKnownHostsFingerprintsForTargets(t *testing.T) {
	t.Parallel()

	newPub := func(t *testing.T) (ssh.PublicKey, string, string) {
		t.Helper()
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		sshPub, err := ssh.NewPublicKey(pub)
		require.NoError(t, err)
		fp := ssh.FingerprintSHA256(sshPub)
		wire := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
		return sshPub, fp, wire
	}

	_, fpAlpha1, wireAlpha1 := newPub(t)
	_, fpAlpha2, wireAlpha2 := newPub(t)
	_, fpPort, wirePort := newPub(t)
	_, fpWild, wireWild := newPub(t)
	_, fpHashed, wireHashed := newPub(t)
	_, fpRevoked, wireRevoked := newPub(t)
	_, _, wireCA := newPub(t)

	dir := t.TempDir()
	kh1 := filepath.Join(dir, "known_hosts")
	kh2 := filepath.Join(dir, "known_hosts2")
	missing := filepath.Join(dir, "does_not_exist")

	hashedHost := knownhosts.HashHostname("hashed.example.test")

	file1 := strings.Join([]string{
		"# comment line",
		"not a valid known_hosts line",
		"alpha.example.test " + wireAlpha1,
		"alpha.example.test " + wireAlpha1, // duplicate must deduplicate
		"[portbox.example.test]:2222 " + wirePort,
		"*.wild.example.test,!blocked.wild.example.test " + wireWild,
		hashedHost + " " + wireHashed,
		"alpha.example.test " + wireRevoked,
		"@cert-authority *.example.test " + wireCA,
	}, "\n") + "\n"

	file2 := strings.Join([]string{
		"alpha.example.test " + wireAlpha2,
		"@revoked * " + wireRevoked, // revokes wireRevoked globally across files
	}, "\n") + "\n"

	require.NoError(t, os.WriteFile(kh1, []byte(file1), 0o600))
	require.NoError(t, os.WriteFile(kh2, []byte(file2), 0o600))

	// Empty inputs return nil.
	assert.Nil(t, ScanKnownHostsFingerprintsForTargets(nil, []string{"alpha.example.test"}))
	assert.Nil(t, ScanKnownHostsFingerprintsForTargets([]string{kh1}, nil))
	assert.Nil(t, ScanKnownHostsFingerprintsForTargets([]string{kh1}, []string{"   "}))

	got := ScanKnownHostsFingerprintsForTargets(
		[]string{kh1, missing, kh1, kh2},
		[]string{
			" ALPHA.EXAMPLE.TEST ",
			"[portbox.example.test]:2222",
			"ok.wild.example.test",
			"blocked.wild.example.test",
			"hashed.example.test",
			"unknown.example.test",
		},
	)

	wantAlpha := []string{fpAlpha1, fpAlpha2}
	slices.Sort(wantAlpha)
	assert.Equal(t, wantAlpha, got["alpha.example.test"], "alpha must include sorted unique non-revoked keys across both files")
	assert.Equal(t, []string{fpPort}, got["[portbox.example.test]:2222"])
	assert.Equal(t, []string{fpWild}, got["ok.wild.example.test"])
	assert.Empty(t, got["blocked.wild.example.test"], "negated wildcard host must not match")
	assert.Equal(t, []string{fpHashed}, got["hashed.example.test"], "salted |1| hashed hostname must match")
	assert.Empty(t, got["unknown.example.test"])
	assert.NotContains(t, got["alpha.example.test"], fpRevoked, "globally @revoked key must be excluded")
}
