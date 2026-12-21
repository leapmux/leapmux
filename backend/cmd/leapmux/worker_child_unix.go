//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func privilegedWorker() bool { return os.Geteuid() == 0 || os.Getuid() != os.Geteuid() }

func openWorkerChildPipes(read, write uintptr) (*os.File, *os.File, error) {
	if read != 3 || write != 4 {
		return nil, nil, errors.New("invalid Worker pipe descriptors")
	}
	syscall.CloseOnExec(int(read))
	syscall.CloseOnExec(int(write))
	return os.NewFile(read, "worker-input"), os.NewFile(write, "worker-output"), nil
}
