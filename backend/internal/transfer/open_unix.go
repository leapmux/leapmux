//go:build !windows

package transfer

import "golang.org/x/sys/unix"

// A FIFO can replace the file between Lstat and Open. Check the opened
// file's identity before a read can block waiting for a writer.
const captureFlags = unix.O_NONBLOCK | unix.O_NOFOLLOW
