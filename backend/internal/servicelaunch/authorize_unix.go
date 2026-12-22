//go:build darwin || linux

package servicelaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"golang.org/x/sys/unix"

	"github.com/leapmux/leapmux/lifecycle"
)

type sudoRunner func(context.Context, []string) ([]byte, error)

func runSudo(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/sudo", args...)
	cmd.Stdin = os.Stdin
	if slices.Equal(args, []string{"-v"}) {
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return nil, cmd.Run()
	}
	return cmd.CombinedOutput()
}

type unixStart struct {
	Manager
	launch   LaunchSpec
	commands [][]string
	sudo     sudoRunner
}

func (u *unixStart) Close() error { u.commands = nil; return nil }

func (u *unixStart) Recheck(ctx context.Context) error {
	for _, args := range u.commands {
		if _, err := u.sudo(ctx, append([]string{"-n", "-l", "--"}, args...)); err != nil {
			return fmt.Errorf("sudo could not confirm permission for %s: %w", args[0], err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return checkUnixLaunchPaths(u.launch)
}

func (u *unixStart) execute(ctx context.Context, args []string) ([]byte, error) {
	if len(u.commands) == 0 || !slices.Equal(args, u.commands[0]) {
		return nil, errUnprepared
	}
	u.commands = u.commands[1:]
	return u.sudo(ctx, append([]string{"-n", "--"}, args...))
}

func (u *unixStart) definition(ctx context.Context, args []string) error {
	_, err := u.execute(ctx, args)
	if err != nil {
		return fmt.Errorf("cannot apply the native definition with %s: %w", args[0], err)
	}
	return nil
}

func (u *unixStart) publish(ctx context.Context, spec LaunchSpec, path string, data []byte) error {
	return publishNativeDefinitionWith(ctx, spec, path, data, u.definition)
}

func (u *unixStart) remove(ctx context.Context, spec LaunchSpec, path string) error {
	return removeNativeDefinitionWith(ctx, spec, path, u.definition)
}

func prepareUnixStart(ctx context.Context, p StartPreparation, manager Manager, commands [][]string, sudo sudoRunner) (*unixStart, error) {
	u := &unixStart{Manager: manager, launch: p.Desired, commands: commands, sudo: sudo}
	if err := ValidateLaunchSpec(p.Desired); err != nil {
		return nil, err
	}
	if _, err := p.Desired.LoadEnvironment(); err != nil {
		return nil, err
	}
	if err := checkUnixLaunchPaths(p.Desired); err != nil {
		return nil, err
	}
	if len(commands) > 0 {
		boot := p.Desired
		if boot.Startup != lifecycle.StartupBoot {
			if p.Previous == nil || p.Previous.Startup != lifecycle.StartupBoot {
				return nil, errUnprepared
			}
			boot = *p.Previous
			// Removing the old mechanism does not load its environment file.
			boot.EnvironmentFile = nil
		}
		if err := authorizeNativeStartWith(ctx, boot, func(ctx context.Context) error {
			return authorizeSudo(ctx, p, sudo)
		}); err != nil {
			return nil, err
		}
	}
	if err := u.Recheck(ctx); err != nil {
		return nil, err
	}
	return u, nil
}

// passwordFreeProbe runs a command that does nothing. It succeeds only when
// sudo asks for no password now: a NOPASSWD rule covers the account, or sudo
// still knows the password.
var passwordFreeProbe = []string{"-n", "--", "/usr/bin/true"}

// authorizeSudo asks for the password of the account, when sudo needs one.
//
// `sudo -v` alone is wrong for the first account of many cloud servers. That
// account has a NOPASSWD rule and is also in the group sudo, whose rule needs
// a password. `sudo -v` asks for one as soon as any rule needs one, although
// every command runs without it, and the account often has no password at all.
//
// `sudo -n -l -- <command>` cannot replace the probe: by default, sudo lists
// a command without a password when any rule of the account has NOPASSWD, also
// a command that needs the password to run.
func authorizeSudo(ctx context.Context, p StartPreparation, sudo sudoRunner) error {
	if _, err := sudo(ctx, passwordFreeProbe); err == nil {
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The failure of the probe only says that sudo wants a password, so the
	// person never sees its output.
	_, err := sudo(ctx, []string{"-v"})
	if err == nil || ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	return sudoFailure(p, err)
}

// sudoFailure describes a refusal of `sudo -v`. sudo itself prints only its own
// view, such as "a password is required", and its exit status says nothing
// about boot startup or about the next step.
func sudoFailure(p StartPreparation, cause error) error {
	if errors.Is(cause, os.ErrNotExist) {
		return withHints(fmt.Errorf("boot startup needs sudo, and this computer has none: %w", cause), "install sudo, and give the account the right to use it")
	}
	hints := []string{"run `sudo -v` in a terminal to check the account: it needs the right to use sudo, and the password that sudo asks for"}
	if p.Previous == nil || p.Previous.Startup != lifecycle.StartupBoot {
		hints = append(hints, "on a computer with a desktop, login startup needs no sudo: use --startup=login")
	}
	return withHints(fmt.Errorf("boot startup needs sudo, and sudo did not authorize the account %s: %w", p.Desired.AccountName, cause), hints...)
}

// Check the desired launch only. A stale definition remains inspectable and removable.
func checkUnixLaunchPaths(spec LaunchSpec) error {
	executable, err := os.Stat(spec.Executable)
	if err != nil {
		return fmt.Errorf("check launch executable: %w", err)
	}
	if !executable.Mode().IsRegular() {
		return fmt.Errorf("launch executable %q is not a regular file", spec.Executable)
	}
	if _, err := exec.LookPath(spec.Executable); err != nil {
		return fmt.Errorf("check launch executable: %w", err)
	}
	workDir, err := os.Stat(spec.WorkingDirectory)
	if err != nil {
		return fmt.Errorf("check launch working directory: %w", err)
	}
	if !workDir.IsDir() {
		return fmt.Errorf("launch working directory %q is not a directory", spec.WorkingDirectory)
	}
	if err := unix.Access(spec.WorkingDirectory, unix.X_OK); err != nil {
		return fmt.Errorf("cannot enter launch working directory %q: %w", spec.WorkingDirectory, err)
	}
	return nil
}

// authorizeNativeStartWith validates runtime inputs before requesting credentials.
func authorizeNativeStartWith(ctx context.Context, spec LaunchSpec, authorize func(context.Context) error) error {
	if spec.Startup != lifecycle.StartupBoot {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateLaunchSpec(spec); err != nil {
		return err
	}
	if _, err := spec.LoadEnvironment(); err != nil {
		return err
	}
	return authorize(ctx)
}
