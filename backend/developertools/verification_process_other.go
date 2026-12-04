//go:build !darwin

package developertools

import (
	"context"
	"os"
	"os/exec"

	pty "github.com/aymanbagabas/go-pty"
	"github.com/leapmux/leapmux/util/procutil"
)

func startTerminalVerification(ctx context.Context, terminal pty.Pty, v shellVerification, account Account, _ verificationProbe, args, env []string) (verificationProcess, *os.File, error) {
	owner, file, err := prepareTerminalVerification(ctx, terminal, v, account, args, env)
	if err != nil {
		return nil, nil, err
	}
	if err := v.recheck(ctx); err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if err := owner.Start(); err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return owner, file, nil
}

func runProgramVerification(ctx context.Context, v shellVerification, account Account, args, env []string) ([]byte, error, error) {
	cmd, file, err := prepareVerificationCommand(ctx, v, account, args, env)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = file.Close() }()
	var stdout scriptOutput
	cmd.Stdout = &stdout
	owner := procutil.PrepareProcess(cmd)
	if err := v.recheck(ctx); err != nil {
		return nil, nil, err
	}
	if err := owner.Start(); err != nil {
		return nil, nil, err
	}
	defer func() { _ = owner.Close() }()
	err = owner.Wait()
	return stdout.buffer.Bytes(), err, nil
}

func prepareVerificationCommand(ctx context.Context, v shellVerification, account Account, args, env []string) (*exec.Cmd, *os.File, error) {
	target, err := verificationExecutableForProbe(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	file, err := openVerificationExecutable(target)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, v.profile.installation.Executable, args...)
	cmd.Dir, cmd.Env = account.Home, env
	bindVerificationExecutable(cmd, file, target.resolved)
	return cmd, file, nil
}

// RunShellVerificationHelper dispatches the private Darwin PTY entry point.
func RunShellVerificationHelper([]string) (int, bool) { return 0, false }
