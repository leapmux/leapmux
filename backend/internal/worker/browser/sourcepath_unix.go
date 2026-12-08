//go:build unix

package browser

import (
	"os"

	"golang.org/x/sys/unix"
)

// A file replaced before the open must fail the descriptor check without
// waiting for a FIFO writer.
const sourceReadFlags = os.O_RDONLY | unix.O_NONBLOCK
