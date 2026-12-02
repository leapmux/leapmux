package sshtest

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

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
