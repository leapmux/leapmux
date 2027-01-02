package main

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/leapmux/leapmux/worker"
)

// cliRunners holds what the root command reaches outside the process, so a
// test can replace the native service manager, the foreground run, the
// Worker's registration files and the version.
type cliRunners struct {
	modes         modeDependencies
	version       func() string
	buildIdentity func() version.Identity
}

// defaultCLIRunners returns the runners of the shipped binary. A test starts
// from it and replaces one field, so no field it leaves alone is nil.
func defaultCLIRunners() cliRunners {
	return cliRunners{
		modes:         defaultModeDependencies(),
		version:       version.Format,
		buildIdentity: version.CurrentIdentity,
	}
}

func main() {
	if runFileAccessProbe() {
		return
	}
	launch := takeWorkerLaunch()
	if len(os.Args) > 1 && os.Args[1] == "--worker-preflight" {
		if err := runWorkerPreflight(os.Args[2:], os.Stdout); err != nil {
			os.Exit(reportEntryFailure(os.Stderr, err))
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == workerChildFlag {
		if err := runWorkerChildEntry(os.Args[1:]); err != nil {
			os.Exit(reportEntryFailure(os.Stderr, err))
		}
		os.Exit(0)
	}
	if code, handled := runConsoleHelper(os.Args[1:], os.Stdin, [2]io.Writer{os.Stdout, os.Stderr}); handled {
		os.Exit(code)
	}
	// Dispatch askpass and environment probes before logging starts.
	if code, handled := worker.RunAgentHelper(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	if handled, err := servicelaunch.RunNativeHelper(os.Args[1:]); handled {
		if err != nil {
			os.Exit(reportEntryFailure(os.Stderr, err))
		}
		os.Exit(0)
	}
	if handled, err := runNativeServiceEntry(os.Args[1:]); handled {
		if err != nil {
			os.Exit(reportEntryFailure(os.Stderr, err))
		}
		os.Exit(0)
	}
	// Inside a LeapMux tab, the CLI of the tab's Worker runs control commands
	// (see controlHandoff). The hand-off comes before the command tree parses
	// the arguments: a command for another version can hold a name or a flag
	// that this version refuses. Reuse the command tree if the hand-off builds
	// it and decides not to exec.
	var cachedRoot *cobra.Command
	getRoot := func() *cobra.Command {
		if cachedRoot == nil {
			runners := defaultCLIRunners()
			runners.modes.foreground.WorkerLaunch = launch
			runners.modes.foreground.WorkerArgs = os.Args[1:]
			cachedRoot = newRootCommand(runners)
		}
		return cachedRoot
	}
	if code, handled := handOffControlCommand(os.Args[1:], getRoot); handled {
		os.Exit(code)
	}
	logging.Setup()
	ctx := context.Background()
	code := cli.Execute(ctx, getRoot(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	// A command can return while one of its goroutines still rotates the
	// CLI's token, as a tunnel command's refresh loop does. Wait for it, so
	// the exit does not cut the rotation off before it saved the credential.
	procutil.SealExit()
	os.Exit(code)
}

// reportEntryFailure prints the failure of an entry point that runs before
// the command tree, in the form that the root prints every failure, and
// returns its exit status.
func reportEntryFailure(stderr io.Writer, err error) int {
	failure := cli.FromError(err)
	(&cli.Printer{Out: io.Discard, Err: stderr}).Failure(failure)
	return failure.ExitCode()
}

func runWorkerPreflight(args []string, w io.Writer) error {
	if len(args) > 0 {
		if len(args) < 3 || args[0] != "daemon" || args[1] != "worker" || args[2] != "run" {
			return errors.New("expected a Worker run command")
		}
		cfg, _, err := loadLifecycleCommand("worker", "run", args[3:])
		if err != nil {
			return err
		}
		if err := cfg.preflightWorker(); err != nil {
			return err
		}
	}
	return sshworker.WriteWorkerPreflight(w)
}
