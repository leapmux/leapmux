package control

import (
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/term"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// isInteractive reports whether a person drives this process, by testing
// whether stdin is a terminal.
//
// STDIN is the signal even for a prompt that writes to stderr and reads
// nothing back, such as the browser step-up. It is the stream a person's
// terminal owns whatever the command does with its output, so a redirect of
// stdout alone does not change the answer.
func isInteractive() bool {
	return cli.IsTerminalFile(os.Stdin)
}

// PromptPassword reads a password from in (defaulting to os.Stdin) without
// echoing, writing the prompt and terminal escape to errOut (defaulting to
// os.Stderr). It emits OSC 133;P to signal password input to terminals that
// support it (e.g. Ghostty), enabling credential detection features.
//
// PromptPassword REFUSES a process that may not prompt, rather than reading
// from it: a password piped in is a password in a shell history, a script, or a
// process listing. Both refusals go through PromptsAllowedFor, so one variable
// answers for every prompt this CLI can open -- a caller that states "I am a
// script" must not then be asked to type a secret.
//
// An end of ctx, such as an interrupt, ends the prompt with the cause of ctx.
// The terminal reads with its echo off until the read returns, and the read
// cannot stop, so the prompt turns the echo back on itself first.
func PromptPassword(ctx context.Context, prompt string, in *os.File, errOut io.Writer) (string, error) {
	if in == nil {
		in = os.Stdin
	}
	return promptHidden(ctx, prompt, in, errOut, passwordPromptRefusal, term.ReadPassword)
}

func passwordPromptRefusal() error {
	return cli.Usagef("--password is required (%s)", noPromptReason())
}

// PromptSecret reads a secret that an agent asks the user for, such as a sudo
// password, as PromptPassword reads a password: from the terminal of in, with no
// echo. It refuses an in that is no terminal, and a process that may not prompt,
// for the reason that PromptPassword states. No flag takes the secret instead, so
// the refusal points at the app.
func PromptSecret(ctx context.Context, prompt string, in io.Reader, errOut io.Writer) (string, error) {
	file, ok := in.(*os.File)
	if !ok {
		if ctx.Err() != nil {
			return "", context.Cause(ctx)
		}
		return "", secretPromptRefusal()
	}
	return promptHidden(ctx, termsanitize.SingleLine(prompt), file, errOut, secretPromptRefusal, term.ReadPassword)
}

func secretPromptRefusal() error {
	return cli.Usagef("a secret is typed at the prompt of a terminal (%s)", noPromptReason()).
		WithHint("answer the request in the LeapMux app")
}

// promptHidden reads one line from the terminal of in with no echo. refusal states
// why a process that may not prompt gets no prompt.
func promptHidden(ctx context.Context, prompt string, in *os.File, errOut io.Writer, refusal func() error, readPassword func(int) ([]byte, error)) (string, error) {
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if errOut == nil {
		errOut = os.Stderr
	}
	if !PromptsAllowedFor(in) {
		return "", refusal()
	}
	terminal, err := procutil.DuplicateFile(in)
	if err != nil {
		return "", fmt.Errorf("open the password prompt input: %w", err)
	}
	fd := int(terminal.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		_ = terminal.Close()
		return "", fmt.Errorf("read the terminal state: %w", err)
	}

	_, _ = fmt.Fprint(errOut, "\x1b]133;P\x07")
	_, _ = fmt.Fprint(errOut, prompt)
	type answer struct {
		password []byte
		err      error
	}
	done := make(chan answer, 1)
	promptFinished := make(chan struct{})
	defer close(promptFinished)
	go func() {
		defer func() {
			// The prompt can restore the terminal while the reader finishes.
			<-promptFinished
			_ = terminal.Close()
		}()
		if ctx.Err() != nil {
			return
		}
		pw, err := readPassword(fd)
		if ctx.Err() != nil {
			_ = term.Restore(fd, state)
		}
		done <- answer{pw, err}
	}()
	select {
	case a := <-done:
		_, _ = fmt.Fprintln(errOut) // newline after hidden input
		if a.err != nil {
			return "", fmt.Errorf("read password: %w", a.err)
		}
		return string(a.password), nil
	case <-ctx.Done():
		_ = term.Restore(fd, state)
		_, _ = fmt.Fprintln(errOut)
		return "", context.Cause(ctx)
	}
}

// RequirePassword returns the password from the flag if set, otherwise
// prompts interactively on in (defaulting to os.Stdin) and errOut (defaulting
// to os.Stderr).
//
// Shared by the offline `recover` verbs and the online `admin user
// create`: an RPC surface is no reason to make an operator type a password
// on the command line, where the shell history and the process table both
// record it. The prompt happens locally, before this code builds the request.
func RequirePassword(ctx context.Context, pw, prompt string, in *os.File, errOut io.Writer) (string, error) {
	if pw != "" {
		return pw, nil
	}
	return PromptPassword(ctx, prompt, in, errOut)
}
