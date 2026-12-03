package shellwrap

import (
	"context"
	"errors"
	"os/exec"
	"slices"

	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

// NewShellCommand prepares the same shell environment for discovery, probing,
// and launch.
func NewShellCommand(ctx context.Context, shell string, loginShell bool, script, dir string, environment []string) (*exec.Cmd, error) {
	prepared := &exec.Cmd{Dir: dir, Env: slices.Clone(environment)}
	pathErr := RefreshCommandPath(prepared)
	program, lookupErr := ResolvePreparedShell(prepared, shell)
	cmd := exec.CommandContext(ctx, program, terminal.CommandArgs(shell, loginShell, script)...)
	cmd.Dir = dir
	cmd.Env = prepared.Env
	if lookupErr != nil {
		cmd.Err = lookupErr
	}
	procutil.HideConsoleWindow(cmd)
	procutil.DetachFromTerminal(cmd)
	return cmd, errors.Join(pathErr, lookupErr)
}
