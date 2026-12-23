//go:build unix

package regularfile

import "golang.org/x/sys/unix"

// Without O_NONBLOCK, an open of a FIFO waits for the other end, which can be
// for ever. Without O_NOCTTY, an open of a terminal can make it the controlling
// terminal of the Worker.
const noWait = unix.O_NONBLOCK | unix.O_NOCTTY
