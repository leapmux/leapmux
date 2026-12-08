//go:build windows

package cdp

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
)

// Configure hands the browser its ends as two inherited handles, which
// --remote-debugging-io-pipes=<read>,<write> specifies, and returns the arguments
// that the browser needs. Windows has no descriptors 3 and 4 to inherit.
//
// The handle values must be decimal: Chromium refuses hexadecimal (measured on
// Chrome for Testing 158).
func (p *Pipes) Configure(cmd *exec.Cmd) ([]string, error) {
	read := syscall.Handle(p.childReader.Fd())
	write := syscall.Handle(p.childWriter.Fd())
	for _, handle := range []syscall.Handle{read, write} {
		// AdditionalInheritedHandles requires handles that are already
		// inheritable.
		if err := syscall.SetHandleInformation(handle, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return nil, fmt.Errorf("cdp: make a pipe handle inheritable: %w", err)
		}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, read, write)
	return []string{
		"--remote-debugging-pipe",
		"--remote-debugging-io-pipes=" + strconv.FormatUint(uint64(read), 10) + "," + strconv.FormatUint(uint64(write), 10),
	}, nil
}

// windowsErrorNoData is Windows ERROR_NO_DATA (232), which WriteFile returns
// when the peer closed its end of the pipe.
const windowsErrorNoData = syscall.Errno(232)

func isPeerPipeClosed(err error) bool {
	return errors.Is(err, syscall.ERROR_BROKEN_PIPE) || errors.Is(err, windowsErrorNoData)
}
