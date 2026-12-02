package sshtest

import (
	"io"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerExecAndKeyRotation(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH sshtest integration test requires POSIX /bin/sh")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := New(Options{
		ExtraEnv: map[string]string{
			"TEST_VAR": "leapmux-ok",
			"HOME":     "/must-be-ignored",
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "testbox")
	require.NoError(t, err)

	// First exec accepts the initial host key into our isolated known_hosts
	// and confirms ExtraEnv and isolated RemoteHome.
	cmd := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "testbox",
		"printf '%s|%s' \"$TEST_VAR\" \"$HOME\"",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "leapmux-ok|"+srv.RemoteHome(), string(out))

	// Rotate host key: fingerprint changes and subsequent StrictHostKeyChecking=yes
	// fails with host key verification failure.
	oldFP := srv.HostKeyFingerprint()
	newFP, err := srv.RotateHostKey()
	require.NoError(t, err)
	assert.NotEqual(t, oldFP, newFP)
	assert.Equal(t, newFP, srv.HostKeyFingerprint())
	assert.True(t, strings.HasPrefix(newFP, "SHA256:"))

	cmd2 := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "testbox",
		"echo should-not-run",
	)
	out2, err := cmd2.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out2), "REMOTE HOST IDENTIFICATION HAS CHANGED")
}

func TestServerPacingAndDisconnectAll(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH sshtest integration test requires POSIX /bin/sh")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	srv, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	// Negative durations clamp to zero.
	srv.SetPacing(Pacing{HandshakeDelay: -time.Second, ExecDelay: -time.Millisecond})
	assert.Equal(t, Pacing{}, srv.Pacing())

	cfgDir := t.TempDir()
	cfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "pacebox")
	require.NoError(t, err)

	// Handshake + exec pacing adds at least the configured latency.
	srv.SetPacing(Pacing{
		HandshakeDelay: 120 * time.Millisecond,
		ExecDelay:      120 * time.Millisecond,
	})
	start := time.Now()
	cmd := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "pacebox",
		"printf ok",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, "ok", string(out))
	assert.GreaterOrEqual(t, time.Since(start), 200*time.Millisecond)

	// Clearing pacing resets stored values to zero.
	srv.SetPacing(Pacing{})
	assert.Equal(t, Pacing{}, srv.Pacing())

	// DisconnectAll closes active TCP connections while keeping the listener accepting new ones.
	rawConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawConn.Close() })

	// Wait until acceptLoop has registered the connection before disconnecting.
	require.Eventually(t, func() bool {
		srv.mu.RLock()
		defer srv.mu.RUnlock()
		return len(srv.conns) > 0
	}, 5*time.Second, 10*time.Millisecond)

	srv.DisconnectAll()

	// Drain any SSH banner already buffered on the socket and confirm EOF before the deadline.
	_ = rawConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, readErr := io.Copy(io.Discard, rawConn)
	require.NoError(t, readErr)

	// Listener still accepts fresh SSH execs after DisconnectAll.
	cmdAfter := exec.Command("ssh",
		"-F", cfgPath,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"--", "pacebox",
		"printf alive",
	)
	outAfter, err := cmdAfter.Output()
	require.NoError(t, err)
	assert.Equal(t, "alive", string(outAfter))
}
