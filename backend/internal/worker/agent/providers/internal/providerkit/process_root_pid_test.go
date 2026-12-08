package providerkit

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/procutil"
)

const rootPIDChildEnv = "LEAPMUX_TEST_ROOT_PID_CHILD"

// TestHelperRootPIDChild is the child of TestProcessRootPID: it runs until its
// stdin closes.
func TestHelperRootPIDChild(t *testing.T) {
	if os.Getenv(rootPIDChildEnv) != "1" {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestProcessRootPID(t *testing.T) {
	t.Parallel()
	assert.Zero(t, (&Process{}).RootPID(), "a Process with no owner has no PID")

	executable, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestHelperRootPIDChild$")
	procutil.DetachFromTerminal(cmd)
	cmd.Env = append(os.Environ(), rootPIDChildEnv+"=1")
	pipes, err := SetupProcessPipes(cmd, cancel)
	require.NoError(t, err)
	stdout, stderr := pipes.Stdout(), pipes.Stderr()
	process := NewProcess(agent.Options{AgentID: "root-pid"}, ProcessLaunch{ProviderName: "probe"}, pipes, ctx, cancel)
	assert.Zero(t, process.RootPID(), "a process that did not start has no PID")

	require.NoError(t, process.StartCmd())
	process.DrainStderr(stderr)
	go process.ReadLines(bufio.NewScanner(stdout), func([]byte) {})
	t.Cleanup(func() { process.Stop(); _ = process.Wait() })
	pid := process.RootPID()
	assert.Equal(t, process.Cmd().Process.Pid, pid, "the PID of the started process")
	assert.True(t, procutil.ProcessRuns(pid))

	process.Stop()
	select {
	case <-process.ProcessDone():
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the process did not exit")
	}
	assert.Zero(t, process.RootPID(), "an exited process's PID can belong to another process")
}
