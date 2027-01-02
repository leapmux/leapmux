package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
)

// One account can have several Workers on one machine, and each keeps its files in
// a directory of its own: `leapmux daemon worker`, `leapmux up` and LeapMux Desktop,
// `leapmux daemon dev`, and each Worker that LeapMux starts over SSH. A Worker can also
// run from a directory that somebody chose, and the record that each Worker writes at its
// start gives this directory. A command that changes what a Worker permits must reach the
// Worker that the person means, so it selects the one that runs and prints its directory.
// It stops when more than one Worker can be meant. Only `disable` means each of them.

// workerDirectory is the data directory that the command line gives.
type workerDirectory struct {
	path string
	// chosen reports that the person selected path with a flag, a variable or a
	// config file. Otherwise it is the default of `leapmux daemon worker`.
	chosen bool
}

func workerDirectoryOf(fs *pflag.FlagSet, cfg *config.Config) workerDirectory {
	path := cfg.DataDir
	if path != "" {
		path = filepath.Clean(path)
	}
	return workerDirectory{
		path: path,
		chosen: fs.Changed("data-dir") || fs.Changed("config") || os.Getenv(config.EnvironmentPrefix+"DATA_DIR") != "" ||
			!samePath(path, internalconfig.ExpandHome(fs.Lookup("data-dir").DefValue)),
	}
}

// localWorker is one Worker of this account on this machine.
type localWorker struct {
	dataDir string
	running bool
	// probeErr is the reason why running is unknown.
	probeErr error
	// used reports that a Worker, or a command for it, created the database.
	used bool
}

func inspectLocalWorker(dataDir string) localWorker {
	worker := localWorker{dataDir: dataDir}
	_, statErr := os.Stat((&config.Config{DataDir: dataDir}).DBPath())
	worker.used = !errors.Is(statErr, os.ErrNotExist)
	paths, err := lifecycle.PathsFor(dataDir)
	if err != nil {
		worker.probeErr = err
		return worker
	}
	if worker.running, err = lifecycle.ProbeLockAt(paths.DataLock); err != nil {
		worker.probeErr = fmt.Errorf("probe the lock %s of the Worker: %w", paths.DataLock, err)
	}
	return worker
}

// selectedWorker is the Worker that a command acts on.
type selectedWorker struct {
	localWorker
	// others lists the directories of the other Workers on this machine. Each keeps
	// its own Computer Use policy.
	others []string
	// othersErr is the reason why a Worker can be missing from others.
	othersErr error
}

// selectLocalWorker returns the Worker that a command acts on:
//
//  1. the one of a chosen directory
//  2. the only one that runs
//  3. the only one that has a database
//  4. the default one of `leapmux daemon worker`, when this machine has no Worker yet
//
// Without a chosen directory, it fails when it cannot tell which Workers run.
func selectLocalWorker(directory workerDirectory) (selectedWorker, error) {
	workers, othersErr := localWorkers(directory.path)
	unknown := othersErr
	var running, used []localWorker
	for _, worker := range workers {
		unknown = cmp.Or(unknown, worker.probeErr)
		if worker.running {
			running = append(running, worker)
		}
		if worker.used {
			used = append(used, worker)
		}
	}
	selected := workers[0]
	if !directory.chosen {
		if unknown != nil {
			return selectedWorker{}, cli.Wrap(cli.CodeUnavailable, unknown, "find the Worker that runs on this machine").
				WithHint("select the Worker with --data-dir")
		}
		candidates, state := running, "run"
		if len(candidates) == 0 {
			candidates, state = used, "have a data directory"
		}
		if len(candidates) > 1 {
			failure := cli.Usagef("%d Workers %s on this machine; select one", len(candidates), state)
			for _, worker := range candidates {
				failure = failure.WithHint("give the data directory to the command: %s", dataDirOption(worker.dataDir))
			}
			return selectedWorker{}, failure
		}
		if len(candidates) == 1 {
			selected = candidates[0]
		}
	}
	result := selectedWorker{localWorker: selected, othersErr: othersErr}
	for _, worker := range workers {
		if worker.dataDir != selected.dataDir && (worker.running || worker.used) {
			result.others = append(result.others, worker.dataDir)
		}
	}
	return result, nil
}

// localWorkers returns the Worker in first, and then the others of this account on this
// machine, also when they do not run. An error states why others can be missing. The
// result always holds the Worker in first.
func localWorkers(first string) ([]localWorker, error) {
	directories, err := localWorkerDirectories(first)
	workers := make([]localWorker, len(directories))
	for i, dataDir := range directories {
		workers[i] = inspectLocalWorker(dataDir)
	}
	return workers, err
}

// dataDirOption returns the option that selects dataDir, quoted for the shell.
func dataDirOption(dataDir string) string {
	return "--data-dir " + shellquote.ForOS(runtime.GOOS).Quote(dataDir)
}

// localWorkerDirectories returns first, and then the data directories of the other
// Workers that this account can have on this machine. An error states why others can be
// missing. The result always holds first.
func localWorkerDirectories(first string) ([]string, error) {
	directories := []string{first}
	add := func(dataDir string) {
		if !slices.ContainsFunc(directories, func(known string) bool { return samePath(known, dataDir) }) {
			directories = append(directories, dataDir)
		}
	}
	var failures []error
	if standalone, err := config.LoadWithOptions(nil, config.LoadOptions{CLIFlags: instanceSelectionFlags}); err != nil {
		failures = append(failures, err)
	} else {
		add(standalone.DataDir)
	}
	for _, role := range []lifecycle.Role{lifecycle.RoleSolo, lifecycle.RoleDev} {
		instance, err := loadDefaultInstance(role)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// The Hub and the Worker of a combined instance have directories side by side.
		add(filepath.Join(filepath.Dir(instance.selected.DataDir), lifecycle.RoleWorker.String()))
	}
	persistent, ephemeral, sshErr := sshworker.WorkerDataDirs(internalconfig.ExpandHome(sshworker.DefaultRemoteDataDir))
	for _, dataDir := range persistent {
		add(dataDir)
	}
	recorded, recordsErr := lifecycle.WorkerDirectories()
	for _, dataDir := range slices.Concat(ephemeral, recorded) {
		// Only a Worker that runs counts here. The directory of a temporary one can outlive
		// it, and no Worker starts from it again. A record can be old also, and a person who
		// means a stopped Worker gives its directory to the command.
		if worker := inspectLocalWorker(dataDir); worker.running || worker.probeErr != nil {
			add(dataDir)
		}
	}
	return directories, errors.Join(append(failures, sshErr, recordsErr)...)
}
