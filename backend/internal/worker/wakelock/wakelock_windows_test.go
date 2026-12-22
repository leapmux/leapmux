//go:build windows

package wakelock

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// mainThread is the first OS thread of the process. The runtime initializes the
// packages on it.
var mainThread = windows.GetCurrentThreadId()

// onEndedThread runs f on an OS thread of its own, and returns when that thread
// ended.
func onEndedThread(t *testing.T, f func()) {
	t.Helper()
	threads := make(chan windows.Handle, 1)
	go runOnEndingThread(f, threads)
	thread := <-threads
	require.NotZero(t, thread, "open the thread of the call")
	defer func() { assert.NoError(t, windows.CloseHandle(thread)) }()
	event, err := windows.WaitForSingleObject(thread, 30_000)
	require.NoError(t, err)
	require.Equal(t, uint32(windows.WAIT_OBJECT_0), event, "the thread of the call ended")
}

// runOnEndingThread runs f and sends a handle of the thread that ran it, or 0.
// The runtime ends a thread when the goroutine that locked it returns. The main
// thread is the exception, so this goroutine occupies it while another one runs f.
func runOnEndingThread(f func(), threads chan<- windows.Handle) {
	runtime.LockOSThread()
	if windows.GetCurrentThreadId() == mainThread {
		done := make(chan struct{})
		go func() {
			defer close(done)
			runOnEndingThread(f, threads)
		}()
		<-done
		runtime.UnlockOSThread()
		return
	}
	thread, err := windows.OpenThread(windows.SYNCHRONIZE, false, windows.GetCurrentThreadId())
	if err != nil {
		thread = 0
	}
	f()
	threads <- thread
}

// systemRequests returns the power requests of all processes, with the reason of
// each one. Windows shows them only to an administrator, which the runner of the
// CI is.
func systemRequests(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("powercfg", "/requests").CombinedOutput()
	if err != nil {
		if windows.GetCurrentProcessToken().IsElevated() {
			t.Fatalf("powercfg /requests: %v\n%s", err, output)
		}
		t.Skipf("powercfg /requests needs an administrator: %s", strings.TrimSpace(string(output)))
	}
	return string(output)
}

func TestWindowsWakeLock_AnyThreadCanReleaseIt(t *testing.T) {
	t.Parallel()
	lock := newPlatformWakeLock("LeapMux thread test").(*windowsWakeLock)
	require.NoError(t, lock.Release(), "a release without a lock does nothing")

	var acquireErr error
	onEndedThread(t, func() { acquireErr = lock.Acquire() })
	require.NoError(t, acquireErr)
	request := lock.request
	require.NotZero(t, request)

	onEndedThread(t, func() { acquireErr = lock.Acquire() })
	require.NoError(t, acquireErr)
	require.Equal(t, request, lock.request, "a renewal keeps the request")

	var releaseErr error
	onEndedThread(t, func() { releaseErr = lock.Release() })
	require.NoError(t, releaseErr)
	assert.Zero(t, lock.request)

	require.NoError(t, lock.Acquire(), "the lock can be taken again")
	require.NoError(t, lock.Release())
}

func TestWindowsWakeLock_IsVisibleToWindowsUntilTheRelease(t *testing.T) {
	t.Parallel()
	// The reason identifies the request of this test among the requests of the
	// computer, and proves that Windows reads reasonContext correctly.
	const reason = "LeapMux visibility test"
	require.NotContains(t, systemRequests(t), reason)
	lock := newPlatformWakeLock(reason)
	t.Cleanup(func() { assert.NoError(t, lock.Release()) })

	var acquireErr error
	onEndedThread(t, func() { acquireErr = lock.Acquire() })
	require.NoError(t, acquireErr)
	require.NoError(t, lock.Acquire(), "a renewal adds no second request")
	assert.Contains(t, systemRequests(t), reason, "the lock outlives the thread that took it")

	require.NoError(t, lock.Release())
	assert.NotContains(t, systemRequests(t), reason, "one release ends the request")
}
