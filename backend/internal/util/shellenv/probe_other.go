//go:build !windows

package shellenv

import (
	"context"
	"os/exec"

	"github.com/leapmux/leapmux/internal/worker/terminal"
)

func prepareCmdExeCommand(
	ctx context.Context,
	shellPath string,
	loginShell bool,
	executable string,
	probeArgs []string,
) (*exec.Cmd, bool) {
	if _, ok := buildCmdExeCommandLine(shellPath, loginShell, executable, probeArgs); !ok {
		return nil, false
	}
	args := make([]string, 0, len(probeArgs)+3)
	if loginShell {
		args = append(args, terminal.LoginShellArgs(shellPath)...)
	}
	args = append(args, "/C", executable)
	args = append(args, probeArgs...)
	return exec.CommandContext(ctx, shellPath, args...), true
}
