//go:build !windows

package main

import (
	"os"
	"os/exec"
)

// configurePipes hands the browser its CDP pipes as file descriptors 3 (the
// browser reads) and 4 (the browser writes).
func configurePipes(cmd *exec.Cmd, browserReads, browserWrites *os.File) []string {
	cmd.ExtraFiles = []*os.File{browserReads, browserWrites}
	return []string{"--remote-debugging-pipe"}
}
