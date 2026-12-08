//go:build !windows

package browser

import (
	"io"
	"os"
)

// fakeBrowserPipes are a fake browser's CDP pipes: descriptors 3 (it reads)
// and 4 (it writes), as --remote-debugging-pipe gives them.
func fakeBrowserPipes([]string) (io.Reader, io.Writer, error) {
	return os.NewFile(3, "cdp-in"), os.NewFile(4, "cdp-out"), nil
}
