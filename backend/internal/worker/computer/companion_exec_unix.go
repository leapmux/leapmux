//go:build !windows

package computer

import (
	"os"
	"syscall"
)

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

func signalProcessGracefully(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	return proc.Signal(syscall.SIGTERM)
}
