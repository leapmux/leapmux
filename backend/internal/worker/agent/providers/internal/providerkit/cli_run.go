package providerkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// CLIRun states one short command of a provider's CLI that the worker runs
// through the user's shell and reads the output of: a version probe, or the
// listing of the stored sessions.
//
// The command runs through the same login shell that starts the provider's
// agents, so it finds the same program, the same PATH and the same login.
type CLIRun struct {
	// Locator finds the CLI.
	Locator launch.Locator
	// Label identifies the CLI in an error message, for example "Hermes".
	Label string
	// Shell and LoginShell are the shell the worker launches agents through.
	// An empty Shell selects the platform's default shell.
	Shell      string
	LoginShell bool
	// Args are the CLI's arguments.
	Args []string
	// WorkingDir is the command's directory. A directory that does not exist
	// is left out, and the command runs in the shell's own directory.
	WorkingDir string
	// StripEnvKeys are removed by the shell wrapper after the profile runs.
	StripEnvKeys []string
	// SetEnv are set by the shell wrapper after the profile runs and after
	// StripEnvKeys are removed, just before the program starts. Each entry is
	// `NAME=VALUE`, and shellwrap.WrapSpec.SetEnv states the rules. Put here a
	// value that must reach the program unchanged: a profile export can replace
	// a value that Env sets, because the shell runs the profile after it.
	SetEnv []string
	// Env finishes the environment. It takes the inherited environment, already
	// scrubbed by FinalizeAgentEnv, and returns the one the command runs with.
	// Nil keeps the scrubbed environment.
	Env func(env []string) []string
	// Timeout limits the whole command, the shell's profile included.
	Timeout time.Duration
	// MaxOutput caps the bytes of stdout that the run keeps. Output past it
	// fails the run, because a truncated record cannot be read.
	MaxOutput int
}

// maxCLIStderr caps the bytes of stderr that a run keeps for its error message.
const maxCLIStderr = 64 << 10

// CLIResult holds the native stdout, stderr, and exit code of a CLI run that
// started and ran to completion.
type CLIResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int

	exitErr error
}

// RunCLI runs one command and returns what it printed to stdout after the
// shell wrapper's preamble. A non-zero exit code returns an error.
func RunCLI(ctx context.Context, run CLIRun) ([]byte, error) {
	res, err := RunCLIResult(ctx, run)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		exitErr := res.exitErr
		if exitErr == nil {
			exitErr = fmt.Errorf("exit status %d", res.ExitCode)
		}
		return nil, fmt.Errorf("%w: %s", exitErr, strings.TrimSpace(string(res.Stderr)))
	}
	return res.Stdout, nil
}

// SignInTimeout caps short non-interactive CLI sign-in probes.
const SignInTimeout = 15 * time.Second

// RunSignInCLI runs a short provider sign-in command and returns its CLIResult.
// On transport, startup, or timeout failure it preserves ctx.Err() and
// otherwise returns failMsg without copying stdout or stderr, so PII such as
// email addresses cannot leak into diagnostics.
func RunSignInCLI(
	ctx context.Context,
	locator launch.Locator,
	label string,
	opts agent.Options,
	args []string,
	maxOutput int,
	failMsg string,
) (CLIResult, error) {
	res, err := RunCLIResult(ctx, CLIRun{
		Locator:    locator,
		Label:      label,
		Shell:      opts.Shell,
		LoginShell: opts.LoginShell,
		Args:       args,
		WorkingDir: opts.WorkingDir,
		Timeout:    SignInTimeout,
		MaxOutput:  maxOutput,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return CLIResult{}, ctxErr
		}
		return CLIResult{}, errors.New(failMsg)
	}
	return res, nil
}

// RunCLIResult runs one command and returns its native stdout, stderr, and exit
// code. A non-zero exit code from the started program is returned in CLIResult
// with a nil error; startup, timeout, shell-preamble, and truncation failures
// return an error.
func RunCLIResult(ctx context.Context, run CLIRun) (res CLIResult, resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, run.Timeout)
	defer cancel()

	shell := run.Shell
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	spec, err := run.Locator.Resolve(ctx, shell, run.LoginShell, run.Label)
	if err != nil {
		return CLIResult{}, err
	}
	workingDir := run.WorkingDir
	if info, err := os.Stat(workingDir); err != nil || !info.IsDir() {
		workingDir = ""
	}
	env := FinalizeAgentEnv(append(os.Environ(), spec.Env...), agent.Options{})
	if run.Env != nil {
		env = run.Env(env)
	}
	if env == nil {
		env = []string{}
	}
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{
		Shell:        shell,
		LoginShell:   run.LoginShell,
		Launch:       spec,
		StripEnvKeys: run.StripEnvKeys,
		SetEnv:       run.SetEnv,
		BaseArgs:     run.Args,
		WorkingDir:   workingDir,
		Environment:  env,
	})
	if err != nil {
		return CLIResult{}, err
	}
	cmd, delimiter := prepared.Cmd, prepared.Delimiter
	// A CLI query keeps the command's default null stdin.
	pipes, err := setupProcessPipes(cmd, nil, nil, prepared, false)
	if err != nil {
		return CLIResult{}, err
	}
	defer func() {
		if err := prepared.Close(); err != nil {
			res, resultErr = CLIResult{}, errors.Join(resultErr, err)
		}
	}()
	stdout := shellwrap.LimitedBuffer{Limit: run.MaxOutput}
	stderr := prepared.NewDiagnostics(maxCLIStderr)
	// Observe the native exit without waiting for inherited writers to close.
	// Keep the CLI's output drain limit, even when the command has exited.
	startErr := pipes.startWithDrainLimit(realClock, cmd.WaitDelay, nil)
	runErr := startErr
	if startErr == nil {
		copyErr := pipes.copyOutput(&stdout, stderr)
		runErr = pipes.waitForRecordedExit()
		// The exec context watcher can report cancellation after a successful exit.
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(runErr, ctxErr) && !pipes.owner.CanceledWhileRunning() &&
			pipes.owner.ProcessState().Success() {
			runErr = nil
		}
		if runErr == nil {
			runErr = copyErr
		}
	}
	cleanupErr := pipes.closeProcess()
	stderr.Finish()
	body, ready := AfterPreamble(stdout.Bytes(), delimiter)
	stderrStr := stderr.String()
	runErr = stderr.ExitError(runErr, ready)
	var (
		exitCode int
		resErr   error
	)
	if err := errors.Join(runErr, cleanupErr); err != nil {
		if ctx.Err() != nil && (startErr != nil || pipes.owner.CanceledWhileRunning()) && !errors.Is(runErr, shellwrap.ErrNoCandidate) {
			return CLIResult{}, fmt.Errorf("`%s` did not answer within %s: %w", strings.Join(append([]string{run.Label}, run.Args...), " "), run.Timeout, ctx.Err())
		}
		var exitErr *exec.ExitError
		if !ready || cleanupErr != nil || !errors.As(runErr, &exitErr) || errors.Is(runErr, shellwrap.ErrNoCandidate) {
			return CLIResult{}, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderrStr))
		}
		exitCode = exitErr.ExitCode()
		resErr = runErr
	}
	if exitCode == 0 && stdout.Truncated {
		return CLIResult{}, fmt.Errorf("the output exceeds %d bytes", run.MaxOutput)
	}
	if !ready {
		return CLIResult{}, fmt.Errorf("the shell exited before provider readiness: %s", strings.TrimSpace(stderrStr))
	}
	return CLIResult{
		Stdout:   body,
		Stderr:   []byte(stderrStr),
		ExitCode: exitCode,
		exitErr:  resErr,
	}, nil
}

// AfterPreamble finds a complete delimiter line and returns the native output.
func AfterPreamble(output []byte, delimiter string) ([]byte, bool) {
	if delimiter == "" {
		return output, true
	}
	marker := []byte(delimiter)
	for len(output) != 0 {
		line, rest, complete := bytes.Cut(output, []byte{'\n'})
		if !complete {
			break
		}
		if bytes.Equal(bytes.TrimSuffix(line, []byte{'\r'}), marker) {
			return rest, true
		}
		output = rest
	}
	return nil, false
}
