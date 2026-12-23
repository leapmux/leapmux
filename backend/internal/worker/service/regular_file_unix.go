//go:build unix

package service

import (
	"os"

	"golang.org/x/sys/unix"
)

// Without O_NONBLOCK, an open of a FIFO waits for a writer, which can be for
// ever. Without O_NOCTTY, an open of a terminal can make it the controlling
// terminal of the Worker.
const regularFileReadFlags = os.O_RDONLY | unix.O_NONBLOCK | unix.O_NOCTTY
