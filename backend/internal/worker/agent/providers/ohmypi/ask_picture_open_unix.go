//go:build unix

package ohmypi

import (
	"os"

	"golang.org/x/sys/unix"
)

// A pipe must not wait for a writer before the regular-file check.
const askPictureReadFlags = os.O_RDONLY | unix.O_NONBLOCK | unix.O_NOCTTY
