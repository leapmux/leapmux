//go:build unix && !darwin

package developertools

import (
	"context"
	"errors"
	"os"
	"syscall"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/leapmux/leapmux/util/procutil"
)

func prepareTerminalVerification(ctx context.Context, terminal pty.Pty, v shellVerification, a Account, args, env []string) (*procutil.ProcessOwner, *os.File, error) {
	unixTerminal, ok := terminal.(pty.UnixPty)
	if !ok {
		return nil, nil, errors.New("shell verification requires a Unix terminal")
	}
	cmd, executable, err := prepareVerificationCommand(ctx, v, a, args, env)
	if err != nil {
		return nil, nil, err
	}
	slave := unixTerminal.Slave()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	return procutil.PrepareProcess(cmd), executable, nil
}
