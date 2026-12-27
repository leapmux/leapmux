//go:build !windows

package development

import "os/exec"

func applyCmdExeCommandLine(*exec.Cmd, string) {}
