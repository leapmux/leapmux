package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/spf13/cobra"
)

func newWorkerComputerDisableCommand() *cobra.Command {
	return newWorkerComputerLeaf(cli.Leaf{
		Use:   "disable",
		Short: "Turn Computer Use off in each Worker on this machine, and end its sessions",
		Long: `Turn Computer Use off in each Worker on this machine, and end its sessions.

With --data-dir, the command changes only that Worker.

The command exits with 1 when a Worker does not take the change, or when it
cannot find out whether another Worker runs. Computer Use can then still be on.
The command changes the other Workers also in this case, and it shows what
failed and what to do.`,
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux daemon worker computer disable"},
		},
	}, nil, func(inv *cli.Invocation, directory workerDirectory) (any, error) {
		result, err := disableComputer(inv.Context, directory)
		if err != nil || result.Off {
			return result, err
		}
		if err := inv.Printer.Result(result); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	})
}

// workerComputerDisableResult tells what `disable` did in each Worker.
type workerComputerDisableResult struct {
	// Off is true only when Computer Use is off in each Worker that the command had to
	// change: the selected one, or each one on this machine.
	Off     bool                     `json:"off"`
	Workers []workerComputerDisabled `json:"workers"`
	// Unknown holds each reason why a Worker can be missing from Workers, with a path.
	Unknown []string `json:"unknown,omitempty"`
	// OtherDataDirs lists the other Workers on this machine, when the person selected one.
	OtherDataDirs []string `json:"other_data_dirs,omitempty"`
	Diagnostics   []string `json:"diagnostics,omitempty"`
}

// workerComputerDisabled is the result for one Worker.
type workerComputerDisabled struct {
	DataDir string `json:"data_dir"`
	// Off is false when Computer Use can still be on. Error and Hint then say why, and what
	// the person can do.
	Off              bool   `json:"off"`
	WorkerRunning    bool   `json:"worker_running"`
	TornDownSessions uint32 `json:"torn_down_sessions,omitempty"`
	Error            string `json:"error,omitempty"`
	Hint             string `json:"hint,omitempty"`
}

func (r workerComputerDisableResult) RenderText(w io.Writer) error {
	var lines []string
	for _, worker := range r.Workers {
		switch {
		case !worker.Off:
			lines = append(lines, fmt.Sprintf("FAILED: Computer Use can still be on in the Worker in %s: %s", worker.DataDir, worker.Error), "  Next step: "+worker.Hint)
		case worker.WorkerRunning:
			lines = append(lines, fmt.Sprintf("Computer Use is off in the running Worker in %s. Ended sessions: %d", worker.DataDir, worker.TornDownSessions))
		default:
			lines = append(lines, fmt.Sprintf("Computer Use is off in the stopped Worker in %s", worker.DataDir))
		}
	}
	for _, reason := range r.Unknown {
		lines = append(lines, "UNKNOWN: "+reason)
	}
	if !r.Off {
		lines = append(lines, "This machine can still permit Computer Use.")
	}
	for _, dataDir := range r.OtherDataDirs {
		lines = append(lines, "note: another Worker on this machine keeps its own policy; change it with "+dataDirOption(dataDir))
	}
	for _, d := range r.Diagnostics {
		lines = append(lines, "note: "+d)
	}
	return writeSafeLines(w, lines...)
}

// disableComputer turns Computer Use off in the selected Worker, or in each one on this
// machine. A person wants to stop an agent now, so a failure stops no other change.
func disableComputer(ctx context.Context, directory workerDirectory) (workerComputerDisableResult, error) {
	targets, result, err := workersToDisable(directory)
	if err != nil {
		return workerComputerDisableResult{}, err
	}
	result.Workers = make([]workerComputerDisabled, len(targets))
	var changes sync.WaitGroup // A Worker that does not answer must not delay the others.
	for i, worker := range targets {
		changes.Go(func() { result.Workers[i] = disableComputerOf(ctx, worker) })
	}
	changes.Wait()
	result.Off = len(result.Unknown) == 0 && !slices.ContainsFunc(result.Workers, func(worker workerComputerDisabled) bool { return !worker.Off })
	return result, nil
}

// workersToDisable returns the selected Worker, or each one that runs or has a database, and
// each one for which the command cannot tell whether it runs. The result holds what the
// command cannot know. It fails when no Worker exists.
func workersToDisable(directory workerDirectory) ([]localWorker, workerComputerDisableResult, error) {
	var result workerComputerDisableResult
	workers, unknown := localWorkers(directory.path)
	if directory.chosen {
		for _, worker := range workers[1:] {
			if worker.running || worker.used {
				result.OtherDataDirs = append(result.OtherDataDirs, worker.dataDir)
			}
		}
		if unknown != nil {
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("cannot find each other Worker on this machine: %v", unknown))
		}
		workers = workers[:1]
	} else {
		if result.Unknown = joinedMessages(unknown); len(result.Unknown) > 0 {
			result.Diagnostics = append(result.Diagnostics, "if a Worker runs that is not in this list, run the command again with its data directory in --data-dir")
		}
		if recordsDir, err := lifecycle.WorkerRecordsDir(); err == nil {
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("this command looked in the usual directories, and for running Workers in the records in %s; it does not find a stopped Worker with a data directory of its own, or a Worker with another XDG_STATE_HOME, so select such a Worker with --data-dir", recordsDir))
		}
	}
	workers = slices.DeleteFunc(workers, func(worker localWorker) bool {
		return !worker.running && !worker.used && worker.probeErr == nil
	})
	if len(workers) == 0 && len(result.Unknown) == 0 {
		// A success here would hide a Worker that runs from another directory.
		failure := cli.Newf(cli.CodeNotFound, "found no Worker in %s, so no policy changed", directory.path)
		if directory.chosen {
			return nil, result, failure.WithHint("select the Worker with --data-dir")
		}
		for _, note := range result.Diagnostics {
			failure = failure.WithHint("%s", note)
		}
		return nil, result, failure
	}
	return workers, result, nil
}

func disableComputerOf(ctx context.Context, worker localWorker) workerComputerDisabled {
	changed, err := applyLocalComputerPolicy(ctx, &config.Config{DataDir: worker.dataDir}, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, nil)
	if err != nil {
		failure := cli.FromError(err)
		hint := "stop this Worker if it runs, and run the command again with " + dataDirOption(worker.dataDir)
		if len(failure.Hints) > 0 {
			hint = failure.Hints[0]
		}
		return workerComputerDisabled{DataDir: worker.dataDir, WorkerRunning: worker.running, Error: failure.Message, Hint: hint}
	}
	return workerComputerDisabled{DataDir: worker.dataDir, Off: true, WorkerRunning: changed.WorkerRunning, TornDownSessions: changed.TornDownSessions}
}

// joinedMessages returns the message of each error that errors.Join put together.
func joinedMessages(err error) []string {
	if err == nil {
		return nil
	}
	joined, ok := err.(interface{ Unwrap() []error }) // errors.As would skip the messages between.
	if !ok {
		return []string{err.Error()}
	}
	var messages []string
	for _, each := range joined.Unwrap() {
		messages = append(messages, joinedMessages(each)...)
	}
	return messages
}
