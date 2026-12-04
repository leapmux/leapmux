//go:build !unix

package developertools

import (
	"context"
	"os"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/leapmux/leapmux/util/procutil"
)

func prepareTerminalVerification(ctx context.Context, terminal pty.Pty, v shellVerification, a Account, args, env []string) (*procutil.ProcessOwner, *os.File, error) {
	cmd, executable, err := prepareVerificationCommand(ctx, v, a, args, env)
	if err != nil {
		return nil, nil, err
	}
	owner, err := procutil.PreparePTYProcess(ctx, terminal, procutil.PTYLaunch{Program: cmd.Path, Args: args, Env: env, Dir: a.Home})
	if err != nil {
		_ = executable.Close()
		return nil, nil, err
	}
	return owner, executable, nil
}
