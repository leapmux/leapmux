package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/lifecycle"
)

// The interactive configuration flow: the startup choice, the preview
// explanation, and the y/N consent. y and yes accept, case
// insensitively; empty input, end of input, and a read error decline.
// A noninteractive command that needs missing information fails with
// the exact options it needs instead.

// writeSetupText requires the complete explanation before setup can proceed.
func writeSetupText(out io.Writer, text string) error {
	written, err := io.WriteString(out, text)
	if err == nil && written < len(text) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("display the startup configuration: %w", err)
	}
	return nil
}

// promptStartupChoice shows the startup choice. Login startup is the
// default for a new configuration. On a machine that cannot start LeapMux at
// login now, such as a server without a desktop, that default would only fail,
// so boot startup is the default there and one line says why.
func promptStartupChoice(ctx context.Context, out io.Writer, in io.Reader, loginAvailable bool) (lifecycle.StartupKind, error) {
	defaultChoice := lifecycle.StartupLogin
	question := "Choose [1]: "
	if !loginAvailable {
		defaultChoice = lifecycle.StartupBoot
		question = "Your account has no active desktop session, so choice 1 does not work here now.\n" +
			"Choose [2]: "
	}
	login := "Runs as your account.\n     Stops after your last applicable login session ends."
	boot := "Runs as your account even while you are logged out."
	if runtime.GOOS == "windows" {
		login = "Runs on your desktop without a password. Stops when you sign out of that session."
		boot = "Requires your Windows password. Runs while you are signed out. Computer Use cannot reach the desktop."
	}
	if err := writeSetupText(out, "\nWhen should LeapMux start automatically?\n\n"+
		"  1. When you log in\n     "+login+"\n\n"+
		"  2. When the computer starts\n     "+boot+"\n\n"+
		question); err != nil {
		return "", err
	}

	line, err := readTrimmedLine(ctx, in)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if err != nil {
		// End of input declines: a noninteractive caller must pass
		// --startup and --yes instead of reading a closed stdin.
		return "", fmt.Errorf("no startup mode chosen; pass --startup=login or --startup=boot with --yes")
	}
	switch line {
	case "":
		return defaultChoice, nil
	case "1":
		return lifecycle.StartupLogin, nil
	case "2":
		return lifecycle.StartupBoot, nil
	default:
		return "", fmt.Errorf("%q is not a startup choice; answer 1 or 2", line)
	}
}

// promptApply asks for the y/N consent after the preview.
func promptApply(ctx context.Context, out io.Writer, in io.Reader) (bool, error) {
	if err := writeSetupText(out, "\nApply this configuration? [y/N]: "); err != nil {
		return false, err
	}
	line, err := readTrimmedLine(ctx, in)
	if ctx.Err() != nil {
		// An interrupt ends the command; it is no answer.
		return false, context.Cause(ctx)
	}
	if err != nil {
		// End of input declines the configuration.
		return false, nil
	}
	switch strings.ToLower(line) {
	case "y", "yes":
		return true, nil
	default:
		// Empty input declines too.
		return false, nil
	}
}

// readTrimmedLine reads one line and trims its spaces. A line that the input
// ends before its line ending is no answer, so it returns only the error.
func readTrimmedLine(ctx context.Context, in io.Reader) (string, error) {
	line, err := cli.ReadLine(ctx, in)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// lifecycleNoPromptEnv disables interactive prompts regardless of terminal
// detection, matching LEAPMUX_CONTROL_NO_PROMPT in internal/cli.
// Presence is the whole test: any non-empty value refuses prompting.
const lifecycleNoPromptEnv = cli.NoPromptEnv

// requireInteractiveInput refuses missing setup options when interactive
// prompting is disabled via environment signals (LEAPMUX_CONTROL_NO_PROMPT, CI,
// or coding-agent markers) or when stdin is not a TTY.
func requireInteractiveInput(isInteractive func() bool, missingOptions ...string) error {
	if reason := cli.NonInteractiveReason(); reason != "" {
		return cli.Usagef("%s; interactive prompts are disabled; pass %s", reason, strings.Join(missingOptions, " and "))
	}
	interactive := isInteractive
	if interactive == nil {
		interactive = func() bool { return cli.IsTerminalFD(os.Stdin.Fd()) }
	}
	if interactive() {
		return nil
	}
	return cli.Usagef("noninteractive setup requires %s", strings.Join(missingOptions, " and "))
}
