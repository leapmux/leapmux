//go:build windows

package browser

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

// fakeBrowserPipes are a fake browser's CDP pipes: the two inherited handles
// that --remote-debugging-io-pipes=<read>,<write> gives, in decimal.
func fakeBrowserPipes(args []string) (io.Reader, io.Writer, error) {
	for _, arg := range args {
		value, ok := strings.CutPrefix(arg, "--remote-debugging-io-pipes=")
		if !ok {
			continue
		}
		readText, writeText, ok := strings.Cut(value, ",")
		if !ok {
			return nil, nil, errors.New("malformed --remote-debugging-io-pipes")
		}
		read, err := strconv.ParseUint(readText, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		write, err := strconv.ParseUint(writeText, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		return os.NewFile(uintptr(read), "cdp-in"), os.NewFile(uintptr(write), "cdp-out"), nil
	}
	return nil, nil, errors.New("no --remote-debugging-io-pipes")
}
