//go:build windows

package devtools

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)

	binDir := userCommandDir(a)
	leapmuxPath := filepath.Join(binDir, commandFilename("leapmux"))
	lmxPath := filepath.Join(binDir, commandFilename("lmx"))

	// Hold real running-image locks on both leapmux.exe and lmx.exe during upgrade.
	stopLeapmux := startLockedWindowsBinary(t, leapmuxPath)
	stopLmx := startLockedWindowsBinary(t, lmxPath)

	h.cfg.CommandSource = src2
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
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

	// A later successful setup removes only verified retired images after their processes exit.
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "leapmux"), "stale .leapmux-old-*.exe must be swept")
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "lmx"), "stale .lmx-old-*.exe must be swept")

	// Self-uninstall while both leapmux.exe and lmx.exe are running renames both aside cleanly.
	stopLeapmux2 := startLockedWindowsBinary(t, leapmuxPath)
	stopLmx2 := startLockedWindowsBinary(t, lmxPath)

	off := false
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.NoFileExists(t, leapmuxPath)
	assert.NoFileExists(t, lmxPath)
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "leapmux"), 1, "uninstall while locked must rename aside .leapmux-old-*.exe")
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "lmx"), 1, "uninstall while locked must rename aside .lmx-old-*.exe")

	stopLeapmux2()
	stopLmx2()
	foreign := filepath.Join(binDir, ".other-old-123.exe")
	testutil.WriteExecutable(t, foreign, "user")
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.FileExists(t, foreign)
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "leapmux"))
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "lmx"))
}

func TestCLIWindowsOwnership(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	source := filepath.Join(a.Home, "source.exe")
	testutil.WriteExecutable(t, source, "bundled")
	h.cfg.CommandSource = source
	on, off := true, false
	_, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	st, err := readAccountState(a)
	require.NoError(t, err)
	require.Len(t, st.ManagedCLIPaths, 2)
	old := st.ManagedCLIPaths[0]
	require.NotEmpty(t, old.ObjectID)
	require.NoError(t, os.Rename(old.Path, old.Path+".saved"))
	testutil.WriteExecutable(t, old.Path, "bundled")
	assert.NoError(t, os.Remove(stateFilePath(a)))
	status, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, cliExternal, status.Status.Terminal.CliCommands[0].State)
	require.NoError(t, saveAccountState(a, st))
	_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	assert.FileExists(t, old.Path)
	for i := range 3 {
		path := filepath.Join(userCommandDir(a), fmt.Sprintf(".lmx-old-%d.exe", i))
		testutil.WriteExecutable(t, path, "old")
		e, err := verifiedImage(path)
		require.NoError(t, err)
		e.Retired = true
		switch i {
		case 0:
			e.ObjectID = ""
		case 1:
			require.NoError(t, os.WriteFile(path, []byte("changed"), 0o600))
		case 2:
			require.NoError(t, os.Rename(path, path+".saved"))
			testutil.WriteExecutable(t, path, "old")
		}
		require.NoError(t, saveAccountState(a, AccountState{ManagedCLIPaths: []ManagedCLIEntry{e}}))
		require.NoError(t, h.RefreshOnStartup(t.Context()))
		assert.FileExists(t, path)
	}
}

func TestCLIWindowsRestore(t *testing.T) {
	t.Parallel()
	for _, upgrade := range []bool{true, false} {
		for _, occupied := range []bool{true, false} {
			t.Run(fmt.Sprintf("upgrade=%t/occupied=%t", upgrade, occupied), func(t *testing.T) {
				t.Parallel()
				h, a := newTestHost(t)
				exe, err := os.Executable()
				require.NoError(t, err)
				h.cfg.CommandSource = exe
				on := true
				_, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
				require.NoError(t, err)
				dest := filepath.Join(userCommandDir(a), "leapmux.exe")
				old, err := verifiedImage(dest)
				require.NoError(t, err)
				_, err = replaceWindowsLockedBinary(old, filepath.Join(a.Home, "missing"))
				require.Error(t, err)
				owned, err := ownsCommand(old)
				require.NoError(t, err)
				require.True(t, owned)
				stop := startLockedWindowsBinary(t, dest)
				h.cfg.CommandSource = filepath.Join(a.Home, "new.exe")
				testutil.WriteExecutable(t, h.cfg.CommandSource, "new")
				var aside string
				h.saveState = func(a Account, st AccountState) error {
					for _, entry := range st.ManagedCLIPaths {
						if entry.Retired {
							aside = entry.Path
							if occupied {
								if upgrade {
									require.NoError(t, os.Remove(dest))
								}
								testutil.WriteExecutable(t, dest, "other")
							}
							return os.ErrPermission
						}
					}
					return saveAccountState(a, st)
				}
				res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &upgrade})
				stop()
				require.NotEmpty(t, aside)
				require.True(t, err != nil || res.GetApplyError() != "")
				if occupied {
					require.Len(t, res.GetRestoreFailures(), 1)
					assert.Equal(t, aside, res.RestoreFailures[0].SourcePath)
					assert.Equal(t, dest, res.RestoreFailures[0].DestinationPath)
					assert.FileExists(t, aside)
					raw, err := os.ReadFile(dest)
					require.NoError(t, err)
					assert.Equal(t, "other", string(raw))
				} else {
					owned, err := ownsCommand(old)
					require.NoError(t, err)
					assert.True(t, owned)
					assert.NoFileExists(t, aside)
				}
				status, err := h.Get(t.Context(), nil)
				require.NoError(t, err)
				assert.Equal(t, a.destinationID(), status.Status.DestinationId)
			})
		}
	}
}

func TestAgentsWindowsRestoreDanglingDirectoryLink(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	target, leaf := filepath.Join(a.Home, "gone"), filepath.Join(a.Home, "link")
	require.NoError(t, os.Mkdir(target, 0o700))
	if err := os.Symlink(target, leaf); err != nil {
		t.Skipf("symlink privilege unavailable: %v", err)
	}
	require.NoError(t, os.Remove(target))
	info, err := os.Lstat(leaf)
	require.NoError(t, err)
	require.True(t, supportedSkillLink(leaf, info))
	backup, err := requiredBackup(a, h.cfg.Now(), leaf)
	require.NoError(t, err)
	require.NoError(t, os.Remove(leaf))
	require.NoError(t, restoreLeaf(backup, leaf, info))
	restored, err := os.Lstat(leaf)
	require.NoError(t, err)
	assert.NotZero(t, restored.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY)
	got, err := os.Readlink(leaf)
	require.NoError(t, err)
	assert.Equal(t, target, got)
}
