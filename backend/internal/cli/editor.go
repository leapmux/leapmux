package cli

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// EditText opens the editor of the user with a text, and returns the text that the user saved. The
// file has the name fileName, so that the editor knows its form. Call it only when Interactive allows
// it. The editor is $VISUAL, then $EDITOR.
func EditText(inv *Invocation, fileName, text string) (string, error) {
	editor := strings.TrimSpace(cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR")))
	if editor == "" {
		return "", Usagef("no editor is set").WithHint("set $VISUAL or $EDITOR, or give the text with --file <path>")
	}
	dir, err := os.MkdirTemp("", "leapmux-edit-")
	if err != nil {
		return "", Wrap(CodeInternal, err, "create a folder for the editor")
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, fileName)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return "", Wrap(CodeInternal, err, "write the text for the editor")
	}
	command := editorCommand(inv.Context, editor, file)
	command.Stdin, command.Stdout, command.Stderr = inv.Stdin, inv.Printer.Out, inv.Printer.Err
	if err := command.Run(); err != nil {
		if inv.Context.Err() != nil {
			return "", inv.Context.Err()
		}
		if _, ended := errors.AsType[*exec.ExitError](err); ended {
			return "", Newf(CodeInternal, "the editor %q failed, so nothing changed: %v", editor, err)
		}
		return "", Wrap(CodeUsage, err, "start the editor "+editor)
	}
	edited, err := os.ReadFile(file)
	if err != nil {
		return "", Wrap(CodeInternal, err, "read the text from the editor")
	}
	return string(edited), nil
}

// editorCommand runs the editor as Git does: the value can have arguments, such as "code --wait". So
// the shell splits it, except on Windows, where a path often has spaces and no quoting.
func editorCommand(ctx context.Context, editor, file string) *exec.Cmd {
	if runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, "sh", "-c", editor+` "$1"`, "sh", file)
	}
	if _, err := exec.LookPath(editor); err == nil {
		return exec.CommandContext(ctx, editor, file)
	}
	fields := strings.Fields(editor)
	return exec.CommandContext(ctx, fields[0], append(fields[1:], file)...)
}
