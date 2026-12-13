//go:build windows

package devtools

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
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

	earlierPath := filepath.Join(binDir, ".lmx-old-123.exe")
	testutil.WriteExecutable(t, earlierPath, "previous retirement")
	earlier, err := verifiedImage(earlierPath)
	require.NoError(t, err)
	earlier.Retired = true
	state, err := readAccountState(a)
	require.NoError(t, err)
	state.ManagedCLIPaths = append(state.ManagedCLIPaths, earlier)
	require.NoError(t, saveAccountState(a, state))

	// Self-uninstall renames both running commands aside and preserves earlier retirements.
	stopLeapmux2 := startLockedWindowsBinary(t, leapmuxPath)
	stopLmx2 := startLockedWindowsBinary(t, lmxPath)

	off := false
	removed, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
	require.NoError(t, err)
	require.Empty(t, removed.ApplyError)
	require.Empty(t, removed.Warnings)
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Contains(t, state.ManagedCLIPaths, earlier)
	assert.FileExists(t, earlierPath)
	assert.NoFileExists(t, leapmuxPath)
	assert.NoFileExists(t, lmxPath)
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "leapmux"), 1, "uninstall while locked must rename aside .leapmux-old-*.exe")
	assert.GreaterOrEqual(t, countOldAsideEntries(t, binDir, "lmx"), 2, "uninstall must preserve the earlier retirement and rename the running image aside")
	require.Len(t, state.ManagedCLIPaths, 3)
	for _, entry := range state.ManagedCLIPaths {
		assert.True(t, entry.Retired)
		assert.FileExists(t, entry.Path)
	}

	stopLeapmux2()
	stopLmx2()
	foreign := filepath.Join(binDir, ".other-old-123.exe")
	testutil.WriteExecutable(t, foreign, "user")
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.FileExists(t, foreign)
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "leapmux"))
	assert.Equal(t, 0, countOldAsideEntries(t, binDir, "lmx"))
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.ManagedCLIPaths)
	assert.False(t, state.TerminalEnabled)
	assert.NoFileExists(t, leapmuxPath)
	assert.NoFileExists(t, lmxPath)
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

func TestCLIWindowsPublicationWithoutSupportedIdentity(t *testing.T) {
	t.Parallel()
	t.Run("install without taking ownership", func(t *testing.T) {
		t.Parallel()
		h, a := newTestHost(t)
		source := filepath.Join(a.Home, "source.exe")
		testutil.WriteExecutable(t, source, "bundled")
		h.cfg.CommandSource = source
		h.cfg.Getenv = func(key string) string {
			if key == "PATH" {
				return userCommandDir(a)
			}
			return ""
		}
		stale := ManagedCLIEntry{
			Path:     filepath.Join(userCommandDir(a), "lmx.exe"),
			ObjectID: "old-object",
			SHA256:   "old-digest",
		}
		require.NoError(t, saveAccountState(a, AccountState{ManagedCLIPaths: []ManagedCLIEntry{stale}}))
		h.writeCLI = func(bin, name, source string, old ManagedCLIEntry, requireVacant bool) (cliWriteResult, error) {
			assert.True(t, requireVacant)
			return installCLIBinaryWithVerifier(bin, name, source, old, requireVacant, func(string, string) (ManagedCLIEntry, error) {
				return ManagedCLIEntry{}, setupfs.ErrWindowsIdentityUnsupported
			})
		}
		on, off := true, false
		res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
		require.NoError(t, err)
		require.Empty(t, res.ApplyError)
		require.Len(t, res.Changes, 2)
		require.Len(t, res.Warnings, 2)
		assert.True(t, res.TerminalConfigured)
		for i, spelling := range cliSpellings {
			dest := filepath.Join(userCommandDir(a), commandFilename(spelling))
			assert.Equal(t, []string{dest}, res.Changes[i].Paths)
			assert.Equal(t, "LeapMux can’t verify ownership on this drive. To remove this command, delete "+dest+" manually.", res.Warnings[i])
		}
		state, err := readAccountState(a)
		require.NoError(t, err)
		assert.Empty(t, state.ManagedCLIPaths)

		res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &off})
		require.NoError(t, err)
		assert.Empty(t, res.ApplyError)
		assert.Empty(t, res.Changes)
		for _, spelling := range cliSpellings {
			raw, err := os.ReadFile(filepath.Join(userCommandDir(a), commandFilename(spelling)))
			require.NoError(t, err)
			assert.Equal(t, "bundled", string(raw))
		}
	})
	for _, tc := range []struct {
		name              string
		verificationError error
		installError      error
		occupied          bool
	}{
		{"occupied slot with verified image", nil, os.ErrExist, true},
		{"occupied slot without verified identity", setupfs.ErrWindowsIdentityUnsupported, os.ErrExist, true},
		{"failed inspection", os.ErrPermission, os.ErrPermission, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, a := newTestHost(t)
			source := filepath.Join(a.Home, "source.exe")
			testutil.WriteExecutable(t, source, "bundled")
			bin := userCommandDir(a)
			dest := filepath.Join(bin, "lmx.exe")
			var tmp string
			written, err := installCLIBinaryWithVerifier(bin, "lmx", source, ManagedCLIEntry{}, true, func(path, digest string) (ManagedCLIEntry, error) {
				tmp = path
				assert.FileExists(t, path)
				if tc.occupied {
					testutil.WriteExecutable(t, dest, "foreign replacement")
				}
				if tc.verificationError != nil {
					return ManagedCLIEntry{}, tc.verificationError
				}
				return verifiedImageWithDigest(path, digest)
			})
			require.ErrorIs(t, err, tc.installError)
			assert.False(t, written.owned)
			assert.Empty(t, written.entry)
			assert.Nil(t, written.retired)
			require.NotEmpty(t, tmp)
			assert.NoFileExists(t, tmp)
			if tc.occupied {
				raw, err := os.ReadFile(dest)
				require.NoError(t, err)
				assert.Equal(t, "foreign replacement", string(raw))
			} else {
				assert.NoFileExists(t, dest)
			}
		})
	}
}

func TestCLIWindowsRetirementCleanupRequiresRecord(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	bin := userCommandDir(a)
	require.NoError(t, os.MkdirAll(bin, 0o700))
	unrecordedPath := filepath.Join(bin, ".leapmux-old-123-0.exe")
	testutil.WriteExecutable(t, unrecordedPath, "unrecorded file")

	require.NoFileExists(t, stateFilePath(a))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.FileExists(t, unrecordedPath)
	assert.NoFileExists(t, stateFilePath(a))

	recordedPath := filepath.Join(bin, ".lmx-old-123-0.exe")
	testutil.WriteExecutable(t, recordedPath, "recorded retirement")
	recorded, err := verifiedImage(recordedPath)
	require.NoError(t, err)
	recorded.Retired = true
	require.NoError(t, saveAccountState(a, AccountState{ManagedCLIPaths: []ManagedCLIEntry{recorded}}))

	require.NoError(t, h.RefreshOnStartup(t.Context()))
	assert.NoFileExists(t, recordedPath)
	contents, err := os.ReadFile(unrecordedPath)
	require.NoError(t, err)
	assert.Equal(t, "unrecorded file", string(contents))
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.ManagedCLIPaths)
}

func TestCLIWindowsRetiredLinkMismatch(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	bin := userCommandDir(a)
	require.NoError(t, os.MkdirAll(bin, 0o700))
	makeRetired := func(stem string) ManagedCLIEntry {
		t.Helper()
		path := filepath.Join(bin, "."+stem+"-old-123.exe")
		testutil.WriteExecutable(t, path, "old")
		entry, err := verifiedImage(path)
		require.NoError(t, err)
		entry.Retired = true
		return entry
	}
	mismatch := makeRetired("lmx")
	unknown := makeRetired("leapmux")
	require.NoError(t, saveAccountState(a, AccountState{ManagedCLIPaths: []ManagedCLIEntry{mismatch, unknown}}))
	other := filepath.Join(a.Home, "extra-link.exe")
	require.NoError(t, os.Link(mismatch.Path, other))

	path, err := windows.UTF16PtrFromString(unknown.Path)
	require.NoError(t, err)
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, windows.CloseHandle(handle)) })

	require.NoError(t, h.RefreshOnStartup(t.Context()))
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, []ManagedCLIEntry{unknown}, state.ManagedCLIPaths)
	assert.FileExists(t, other)
	assert.FileExists(t, mismatch.Path)
	assert.FileExists(t, unknown.Path)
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
				setup, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
				require.NoError(t, err)
				require.Empty(t, setup.ApplyError)
				bin := userCommandDir(a)
				dest := filepath.Join(bin, "leapmux.exe")
				old, err := verifiedImage(dest)
				require.NoError(t, err)
				stop := startLockedWindowsBinary(t, dest)
				lockErr := os.Remove(dest)
				require.True(t, isWindowsLockedError(lockErr), "expected the running image to prevent deletion, got %v", lockErr)
				_, err = replaceWindowsLockedBinary(old, filepath.Join(a.Home, "missing"))
				require.ErrorIs(t, err, os.ErrNotExist)
				owned, err := ownsCommand(old)
				require.NoError(t, err)
				require.True(t, owned)

				earlierPath := filepath.Join(bin, ".lmx-old-123.exe")
				testutil.WriteExecutable(t, earlierPath, "earlier retirement")
				earlier, err := verifiedImage(earlierPath)
				require.NoError(t, err)
				earlier.Retired = true
				before, err := readAccountState(a)
				require.NoError(t, err)
				before.ManagedCLIPaths = append(before.ManagedCLIPaths, earlier)
				require.NoError(t, saveAccountState(a, before))
				if upgrade {
					h.cfg.CommandSource = filepath.Join(a.Home, "new.exe")
					testutil.WriteExecutable(t, h.cfg.CommandSource, "new")
				}
				var aside string
				h.saveState = func(a Account, st AccountState) error {
					for _, entry := range st.ManagedCLIPaths {
						if entry.Retired && entry != earlier {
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
				require.NoError(t, err)
				require.Contains(t, res.ApplyError, "save developer tools settings")
				stored, err := readAccountState(a)
				require.NoError(t, err)
				assert.Equal(t, before.ManagedCLIPaths, stored.ManagedCLIPaths)
				assert.FileExists(t, earlier.Path)
				want := cliCurrent
				if occupied {
					want = cliConflict
					require.Len(t, res.GetRestoreFailures(), 1)
					assert.Equal(t, aside, res.RestoreFailures[0].SourcePath)
					assert.Equal(t, dest, res.RestoreFailures[0].DestinationPath)
					assert.FileExists(t, aside)
					raw, err := os.ReadFile(dest)
					require.NoError(t, err)
					assert.Equal(t, "other", string(raw))
				} else {
					if upgrade {
						want = cliOutdated
					}
					assert.Empty(t, res.RestoreFailures)
					assert.False(t, slices.ContainsFunc(res.Changes, func(change *pb.SetupPlannedChange) bool {
						return slices.Contains(change.Paths, dest)
					}))
					owned, err := ownsCommand(old)
					require.NoError(t, err)
					assert.True(t, owned)
					assert.NoFileExists(t, aside)
				}
				status, err := h.Get(t.Context(), nil)
				require.NoError(t, err)
				assert.Equal(t, a.destinationID(), status.Status.DestinationId)
				assert.Equal(t, res.Status.Terminal, status.Status.Terminal)
				require.Len(t, status.Status.Terminal.CliCommands, 2)
				assert.Equal(t, want, status.Status.Terminal.CliCommands[0].State)
				assert.Equal(t, dest, status.Status.Terminal.CliCommands[0].Path)
			})
		}
	}
}

func TestAgentsWindowsRestoreDanglingDirectoryLink(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	target, leaf := filepath.Join(a.Home, "gone"), filepath.Join(a.Home, "leapmux")
	require.NoError(t, os.Mkdir(target, 0o700))
	if err := os.Symlink(target, leaf); err != nil {
		t.Skipf("symlink privilege unavailable: %v", err)
	}
	require.NoError(t, os.Remove(target))
	info, err := os.Lstat(leaf)
	require.NoError(t, err)
	require.True(t, setupfs.SupportedSymlink(leaf, info))
	backup, err := requiredBackup(a, h.cfg.Now(), leaf)
	require.NoError(t, err)
	require.NoError(t, os.Remove(leaf))
	require.NoError(t, skills.RestoreObstruction(a.Home, "leapmux", backup, info, nil))
	restored, err := os.Lstat(leaf)
	require.NoError(t, err)
	assert.NotZero(t, restored.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY)
	got, err := os.Readlink(leaf)
	require.NoError(t, err)
	assert.Equal(t, target, got)
}

func testRetiredCLIEntry(t *testing.T, path string) ManagedCLIEntry {
	t.Helper()
	image, err := verifiedImage(path)
	require.NoError(t, err)
	image.Retired = true
	return image
}
