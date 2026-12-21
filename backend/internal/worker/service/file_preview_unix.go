//go:build unix

package service

import (
	"os"

	"golang.org/x/sys/unix"
)

// The path can become a FIFO or a terminal before the descriptor check.
const previewReadFlags = os.O_RDONLY | unix.O_NONBLOCK | unix.O_NOCTTY
