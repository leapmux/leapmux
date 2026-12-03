//go:build windows

package shellenv

import (
	"context"
	"os/exec"
	"syscall"
)

func prepareCmdExeCommand(
	ctx context.Context,
	program string,
	loginShell bool,
	executable string,
	probeArgs []string,
) (*exec.Cmd, bool) {
	cmdLine, ok := buildCmdExeCommandLine(program, loginShell, executable, probeArgs)
	if !ok {
		return nil, false
	}
	cmd := exec.CommandContext(ctx, program)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine}
	return cmd, true
}
