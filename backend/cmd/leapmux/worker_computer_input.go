package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/permissions"
)

func inputFlags(fs *pflag.FlagSet) {
	fs.Bool("yes", false, "on Linux, skip the optional keyboard access prompt without changing group membership")
}

func allowLocalSetup(inv *cli.Invocation) bool {
	return !inv.Changed("yes") && cli.Interactive(inv) && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_CLIENT") == "" && os.Getenv("SSH_TTY") == ""
}

// A skipped or failed optional step must leave the user's policy in effect.
func guideInput(inv *cli.Invocation, dir string) []string {
	guide, args := permissions.LinuxInput(dir)
	if len(args) == 0 {
		return guide.Steps
	}
	if !allowLocalSetup(inv) {
		return []string{guide.Steps[0], guide.Steps[1] + " Run " + guide.Command + ".", guide.Steps[2]}
	}
	out := inv.Printer.Err
	text := fmt.Sprintf("\nKeyboard access for Computer Use (optional)\n  %s\n\n  1. %s\n     %s\n  2. %s\n\n", guide.Steps[0], guide.Steps[1], guide.Command, guide.Steps[2])
	if writeSetupText(out, text) != nil || !confirmLocalSetup(inv.Context, out, inv.Stdin, "Run this command now?") {
		return nil
	}
	cmd := exec.CommandContext(inv.Context, "sudo", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inv.Stdin, out, out
	if err := cmd.Run(); err != nil {
		return []string{"Could not update keyboard access. Check the account and the input group, then run " + guide.Command + " on the Worker machine."}
	}
	return []string{guide.Steps[2]}
}

func confirmLocalSetup(ctx context.Context, out io.Writer, in io.Reader, question string) bool {
	if writeSetupText(out, question+" [Y/n] ") != nil {
		return false
	}
	line, err := readTrimmedLine(ctx, in)
	return err == nil && ctx.Err() == nil && (line == "" || strings.EqualFold(line, "y") || strings.EqualFold(line, "yes"))
}
