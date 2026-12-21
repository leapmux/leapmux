//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func privilegedWorker() bool { return windows.GetCurrentProcessToken().IsElevated() }

func openWorkerChildPipes(read, write uintptr) (*os.File, *os.File, error) {
	for _, fd := range []uintptr{read, write} {
		if err := windows.SetHandleInformation(windows.Handle(fd), windows.HANDLE_FLAG_INHERIT, 0); err != nil {
			return nil, nil, err
		}
	}
	return os.NewFile(read, "worker-input"), os.NewFile(write, "worker-output"), nil
}
