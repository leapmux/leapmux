//go:build windows

package developertools

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const windowsLockHelperEnv = "LEAPMUX_TEST_WINDOWS_LOCK_HELPER"

// TestHelperWindowsLockProcess is invoked as a child executable copy of the
// test binary so Windows holds a real running-image lock on leapmux.exe and
// lmx.exe (denying overwrite/delete while allowing rename-aside).
func TestHelperWindowsLockProcess(t *testing.T) {
	if os.Getenv(windowsLockHelperEnv) != "1" {
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, "ready")
	_, _ = io.ReadAll(os.Stdin)
}

func startLockedWindowsBinary(t *testing.T, exePath string) func() {
	t.Helper()
	cmd := exec.Command(exePath, "-test.run=^TestHelperWindowsLockProcess$")
	cmd.Env = append(os.Environ(), windowsLockHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	t.Cleanup(stop)

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line)
	return stop
}

func countOldAsideEntries(t *testing.T, binDir, stem string) int {
	t.Helper()
	entries, err := os.ReadDir(binDir)
	require.NoError(t, err)
	prefix := "." + strings.ToLower(stem) + "-old-"
	count := 0
	for _, entry := range entries {
		lower := strings.ToLower(entry.Name())
		if strings.HasPrefix(lower, prefix) && strings.HasSuffix(lower, ".exe") {
			count++
		}
	}
	return count
}

func TestCLI_WindowsLockedRenameAside(t *testing.T) {
	selfExe, err := os.Executable()
	require.NoError(t, err)
	selfBytes, err := os.ReadFile(selfExe)
	require.NoError(t, err)

	h, a := newTestHost(t)
	src1 := filepath.Join(a.Home, "leapmux-v1.exe")
	src2 := filepath.Join(a.Home, "leapmux-v2.exe")
	// Appending distinct overlay trailers keeps both files valid runnable Windows PE
	// executables while giving them distinct SHA-256 digests.
	v1Payload := string(selfBytes) + "leapmux-v1-trailer"
	v2Payload := string(selfBytes) + "leapmux-v2-trailer"
	testutil.WriteExecutable(t, src1, v1Payload)
	testutil.WriteExecutable(t, src2, v2Payload)
	h.cfg.CommandSource = src1

	on := true
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)

	binDir := userCommandDir(a)
	leapmuxPath := filepath.Join(binDir, commandFilename("leapmux"))
	lmxPath := filepath.Join(binDir, commandFilename("lmx"))

	// Hold real running-image locks on both leapmux.exe and lmx.exe during upgrade.
	stopLeapmux := startLockedWindowsBinary(t, leapmuxPath)
	stopLmx := startLockedWindowsBinary(t, lmxPath)

	h.cfg.CommandSource = src2
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)

	wantHash, err := fileSHA256(src2)
	require.NoError(t, err)
	gotLeapmuxHash, err := fileSHA256(leapmuxPath)
	require.NoError(t, err)
	assert.Equal(t, wantHash, gotLeapmuxHash)
	gotLmxHash, err := fileSHA256(lmxPath)
	require.NoError(t, err)
	assert.Equal(t, wantHash, gotLmxHash)

	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "leapmux"), 1, "upgrade while locked must rename aside .leapmux-old-*.exe")
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "lmx"), 1, "upgrade while locked must rename aside .lmx-old-*.exe")

	stopLeapmux()
	stopLmx()

	// Next run sweeps all .*-old-*.exe rename-aside files once their processes exit.
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "leapmux"), "stale .leapmux-old-*.exe must be swept")
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "lmx"), "stale .lmx-old-*.exe must be swept")

	// Self-uninstall while both leapmux.exe and lmx.exe are running renames both aside cleanly.
	stopLeapmux2 := startLockedWindowsBinary(t, leapmuxPath)
	stopLmx2 := startLockedWindowsBinary(t, lmxPath)

	off := false
	_, err = h.Set(t.Context(), &pb.SetDeveloperToolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.NoFileExists(t, leapmuxPath)
	assert.NoFileExists(t, lmxPath)
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "leapmux"), 1, "uninstall while locked must rename aside .leapmux-old-*.exe")
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "lmx"), 1, "uninstall while locked must rename aside .lmx-old-*.exe")

	stopLeapmux2()
	stopLmx2()
	sweepOldWindowsBinaries(binDir)
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "leapmux"))
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "lmx"))
}
