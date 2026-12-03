//go:build windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// configurePipes hands the browser its CDP pipes as two inherited handles,
// named by --remote-debugging-io-pipes=<read>,<write>. Go's os/exec has no
// ExtraFiles on Windows. PIPE_MODE selects the value format: "handle" (the
// default) passes the handle values in decimal; "hex" passes them in hexadecimal.
func configurePipes(cmd *exec.Cmd, browserReads, browserWrites *os.File) []string {
	r := syscall.Handle(browserReads.Fd())
	w := syscall.Handle(browserWrites.Fd())
	syscall.SetHandleInformation(r, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT)
	syscall.SetHandleInformation(w, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT)
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{r, w}}
	base := 10
	if os.Getenv("PIPE_MODE") == "hex" {
		base = 16
	}
	return []string{
		"--remote-debugging-pipe",
		"--remote-debugging-io-pipes=" + strconv.FormatUint(uint64(r), base) + "," + strconv.FormatUint(uint64(w), base),
	}
}
