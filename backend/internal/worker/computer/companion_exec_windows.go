//go:build windows

package computer

import (
	"os"
	"strings"
)

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".com") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd")
}

func signalProcessGracefully(_ *os.Process) error {
	// Windows console/GUI companion exits cleanly on Named Pipe EOF; if it
	// fails to exit within the shutdown budget, Stop falls back to Kill().
	return nil
}
