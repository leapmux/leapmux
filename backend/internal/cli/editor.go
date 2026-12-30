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

// Editor is the editor of the user: $VISUAL, or else $EDITOR.
type Editor struct {
	command string
}

// FindEditor returns the editor of the user. Call it only when Interactive allows it, and before the
// command connects: without an editor, the command fails, and no machine needs to run for that.
func FindEditor() (*Editor, error) {
	command := cmp.Or(strings.TrimSpace(os.Getenv("VISUAL")), strings.TrimSpace(os.Getenv("EDITOR")))
	if command == "" {
		return nil, Usagef("no editor is set").WithHint("set $VISUAL or $EDITOR, or give the text with --file <path>")
	}
	return &Editor{command: command}, nil
}

// EditText opens the editor with a text, and returns the text that the user saved. The file has the
// name fileName, so that the editor knows its form.
func (e *Editor) EditText(inv *Invocation, fileName, text string) (string, error) {
	dir, err := os.MkdirTemp("", "leapmux-edit-")
	if err != nil {
		return "", Wrap(CodeInternal, err, "create a folder for the editor")
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, fileName)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return "", Wrap(CodeInternal, err, "write the text for the editor")
	}
	command := editorCommand(inv.Context, e.command, file)
	command.Stdin, command.Stdout, command.Stderr = inv.Stdin, inv.Printer.Out, inv.Printer.Err
	if err := command.Run(); err != nil {
		if inv.Context.Err() != nil {
			return "", inv.Context.Err()
		}
		if _, ended := errors.AsType[*exec.ExitError](err); ended {
			return "", Newf(CodeInternal, "the editor %q failed, so nothing changed: %v", e.command, err)
		}
		return "", Wrap(CodeUsage, err, "start the editor "+e.command)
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
