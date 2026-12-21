//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func privilegedWorker() bool { return os.Geteuid() == 0 || os.Getuid() != os.Geteuid() }

const (
	workerChildReadFD  = 3
	workerChildWriteFD = 4
)

func openWorkerChildPipes(read, write uintptr) (*os.File, *os.File, error) {
	if read != workerChildReadFD || write != workerChildWriteFD {
		return nil, nil, errors.New("invalid Worker pipe descriptors")
	}
	syscall.CloseOnExec(workerChildReadFD)
	syscall.CloseOnExec(workerChildWriteFD)
	return os.NewFile(workerChildReadFD, "worker-input"), os.NewFile(workerChildWriteFD, "worker-output"), nil
}
