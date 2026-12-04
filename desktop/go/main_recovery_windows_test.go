//go:build setup_e2e

package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMainReportsSetupRecoveryFailureOnStderr(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, executable)
	cmd.Env = append(os.Environ(),
		runMainEnv+"=1", envDevEndpoint+"=", envBinaryHash+"=desktop-recovery-fixture", contracts.EnvAgentHelper+"=",
		"HOME="+home, "USERPROFILE="+home, "LOCALAPPDATA="+home, "APPDATA="+home, "XDG_CONFIG_HOME="+home,
		"LEAPMUX_SETUP_TEST_ROOT=", "LEAPMUX_SETUP_TEST_HOME=", "LEAPMUX_SETUP_TEST_ACCOUNT=",
	)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill() }()
	require.NoError(t, WriteFrame(stdin, &desktoppb.Frame{Message: &desktoppb.Frame_Request{Request: &desktoppb.Request{
		Id:     1,
		Method: &desktoppb.Request_GetSidecarInfo{GetSidecarInfo: &desktoppb.GetSidecarInfoRequest{}},
	}}}))
	reply, err := ReadFrame(bufio.NewReader(stdout))
	require.NoError(t, err, "stdout must start with a valid sidecar frame")
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait(), "%s", stderr.String())
	assert.Equal(t, uint64(1), reply.GetResponse().GetId())
	assert.Equal(t, "desktop-recovery-fixture", reply.GetResponse().GetSidecarInfo().GetBinaryHash())
	assert.Contains(t, stderr.String(), "interrupted developer tools recovery failed")
	assert.Contains(t, stderr.String(), "the setup acceptance account is missing")
}
