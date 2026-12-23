//go:build unix

package testutil

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// RequireNoFIFOWait creates a FIFO at path and runs call, which opens that path. No
// process holds the other end of the FIFO, so a plain open of it never returns, and the
// test then fails. call runs in a goroutine of its own, so it must not call FailNow, also
// not through require. The caller checks what call stored after this function returns.
func RequireNoFIFOWait(t *testing.T, path string, call func()) {
	t.Helper()
	require.NoError(t, unix.Mkfifo(path, 0o600))
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-DeadlineContext(t).Done():
		// This descriptor holds both ends, so the open that waits returns.
		if fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0); err == nil {
			_ = unix.Close(fd)
		}
		t.Fatalf("an open waited for the other end of the FIFO %s", path)
	}
}
