package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/procutil"
)

const lifecycleOrphanParentEnv = "LEAPMUX_TEST_LIFECYCLE_ORPHAN_PARENT"

// TestHelperProcessLifecycleOrphanParent stands in for a test binary that dies before its
// t.Cleanup runs. It starts one lifecycle CLI helper with the arguments after "--", writes
// the helper's pid to stdout, and waits for the helper until the test kills this process.
func TestHelperProcessLifecycleOrphanParent(t *testing.T) {
	if os.Getenv(lifecycleOrphanParentEnv) != "1" {
		return
	}
	for index, arg := range os.Args {
		if arg == "--" && index+1 < len(os.Args) {
			helper := exec.Command(os.Args[0], append([]string{"-test.run=^TestHelperProcessLifecycleCLI$", "--"}, os.Args[index+1:]...)...)
			helper.Stdout, helper.Stderr = os.Stderr, os.Stderr
			if err := helper.Start(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			fmt.Println(helper.Process.Pid)
			// Wait in a system call. A bare `select {}` would make the runtime report a deadlock.
			_ = helper.Wait()
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func TestLifecycleCLIHelperExitsWhenTheTestBinaryEnds(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	dataDir := mustCanonicalDir(t, t.TempDir())
	// The parent and the helper write to one file, never to a pipe: a helper that outlives
	// the parent would hold the pipe open, and Wait would never return.
	logPath := filepath.Join(t.TempDir(), "orphan.log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = logFile.Close() })

	parent := exec.Command(os.Args[0], "-test.run=^TestHelperProcessLifecycleOrphanParent$", "--",
		"daemon", "hub", "run", "--data-dir", dataDir, "--listen", locallistentest.UniqueListenURL(t, "lmx-orphan"))
	parent.Env = append(lifecycleCLIEnvironment(t.TempDir()), lifecycleOrphanParentEnv+"=1")
	parent.Stderr = logFile
	stdout, err := parent.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, parent.Start())
	parentDone := make(chan struct{})
	go func() {
		_ = parent.Wait()
		close(parentDone)
	}()
	t.Cleanup(func() {
		_ = parent.Process.Kill()
		<-parentDone
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	// The parent waits for the helper, so the helper still holds this pid here.
	helper, ok := procutil.IdentifyProcess(pid)
	require.True(t, ok, "identify the helper %d", pid)
	t.Cleanup(func() { _, _ = helper.Kill() })

	requireLifecycleTestStatus(t, dataDir, parentDone, "the orphan candidate to serve", func(status lifecycle.Status) bool {
		return status.Process.PID != nil && *status.Process.PID == pid && status.Readiness != nil &&
			(*status.Readiness == lifecycle.ReadinessReady || *status.Readiness == lifecycle.ReadinessReadyForSetup)
	})

	// A SIGKILL ends the parent as a -test.timeout panic or a killed `go test` would: no cleanup runs.
	require.NoError(t, parent.Process.Kill())
	<-parentDone
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for helper.Runs() {
		select {
		case <-ctx.Done():
			output, _ := os.ReadFile(logPath)
			t.Fatalf("the helper %d still runs after the test binary that started it ended\n%s", pid, output)
		case <-poll.C:
		}
	}
}
