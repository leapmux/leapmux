//go:build unix

package sessionstore

import (
	"os"

	"golang.org/x/sys/unix"
)

func openJSONLHead(path string) (*os.File, error) {
	// A FIFO can replace the path before open. Open must return without a writer
	// so JSONLHead can inspect the descriptor before it reads.
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
}
