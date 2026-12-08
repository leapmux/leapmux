package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func nativeDeveloperToolsState(t *testing.T, _ string) string {
	t.Helper()
	base, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DONT_VERIFY)
	require.NoError(t, err)
	base, err = filepath.EvalSymlinks(base)
	require.NoError(t, err)
	return filepath.Join(base, "LeapMux", "developer-tools")
}

// removeNativeStage removes the extracted MSI. Windows signals the end of a
// process before it releases the executable of that process, and a scanner
// can open a new executable for a short time. A remove right after a sidecar
// exits can then fail with a sharing violation or a denied access. The testing
// package retries the removal of t.TempDir for the same reason
// (https://go.dev/issue/50051).
func removeNativeStage(stage string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := os.RemoveAll(stage)
		if err == nil || !transientWindowsFileLock(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func transientWindowsFileLock(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func TestRemoveNativeStageRemovesAFileThatAnotherHandleHeld(t *testing.T) {
	stage := filepath.Join(t.TempDir(), "native MSI")
	require.NoError(t, os.Mkdir(stage, 0o700))
	held := filepath.Join(stage, "held.bin")
	require.NoError(t, os.WriteFile(held, []byte("sidecar"), 0o600))
	name, err := windows.UTF16PtrFromString(held)
	require.NoError(t, err)
	// A handle without FILE_SHARE_DELETE holds the file, as a scanner does.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	removeErr := os.RemoveAll(stage)
	require.NoError(t, windows.CloseHandle(handle))
	require.Error(t, removeErr)
	assert.True(t, transientWindowsFileLock(removeErr), "%v", removeErr)

	require.NoError(t, removeNativeStage(stage))
	assert.NoDirExists(t, stage)
}

func TestTransientWindowsFileLockRejectsOtherErrors(t *testing.T) {
	assert.False(t, transientWindowsFileLock(nil))
	assert.False(t, transientWindowsFileLock(&fs.PathError{Op: "unlinkat", Path: "stage", Err: windows.ERROR_DIR_NOT_EMPTY}))
	assert.True(t, transientWindowsFileLock(&fs.PathError{Op: "unlinkat", Path: "stage", Err: windows.ERROR_ACCESS_DENIED}))
}
