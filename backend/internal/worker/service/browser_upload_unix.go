//go:build unix

package service

import (
	"os"

	"golang.org/x/sys/unix"
)

// A source replaced with a FIFO must fail its descriptor check without
// waiting for a writer.
const agentUploadReadFlags = os.O_RDONLY | unix.O_NONBLOCK
