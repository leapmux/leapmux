package worker

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bootstrap"
	"github.com/leapmux/leapmux/sshworker/sshauth"
)

// RunAgentHelper runs the SSH askpass helper, a native environment probe, or a
// provider helper, and reports whether it did. Every executable that can run the
// worker calls it first in main, before it sets up logging or reads its
// arguments: the helper's stderr reaches the calling CLI as a message, so a log
// line there would reach it too.
//
// An SSH askpass helper starts with contracts.EnvSshAskpassHelper == "1" and
// receives the prompt string in args[0]. A provider helper starts with NO
// argument and contracts.EnvAgentHelper set. The desktop shell removes
// inherited copies of both variables when it spawns the sidecar, so normal runs
// never mistake themselves for a helper.
//
// A helper ends when the process receives an interrupt or a termination
// signal, which is what a CLI sends a helper it no longer waits for.
//
// A run that is not a helper removes the helper variables from its own
// environment so no child process inherits them.
func RunAgentHelper(args []string, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, handled bool) {
	if code, ok := sshauth.RunAskpassHelper(args, stdout, stderr); ok {
		return code, true
	}
	if code, probe := envprobe.Run(args, stdout, stderr); probe {
		return code, true
	}
	exitCode, handled = runAgentHelper(args, os.Getenv, stdin, stdout, stderr, bootstrap.RunAgentHelper)
	if !handled {
		_ = os.Unsetenv(contracts.EnvAgentHelper)
		sshauth.UnsetAskpassHelperEnv()
	}
	return exitCode, handled
}

// runAgentHelper is RunAgentHelper with the environment and the dispatch
// supplied, so a test can drive the decision without the real registry.
func runAgentHelper(
	args []string,
	getenv func(string) string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	run func(ctx context.Context, specPath string, invocation agent.HelperInvocation) int,
) (int, bool) {
	specPath := getenv(contracts.EnvAgentHelper)
	if len(args) != 0 || specPath == "" {
		return 0, false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, specPath, agent.HelperInvocation{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Getenv: getenv,
	}), true
}
