//go:build unix

package agenttest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// CheckDirectoryLaunchArgs verifies that a provider emits the expected repeated
// CLI flag pairs for each session init kind and AdditionalDirs list.
func CheckDirectoryLaunchArgs(t *testing.T, binary, flag string, sessions []agent.SessionInit, start agent.StartFunc) {
	t.Helper()
	extra := filepath.Join(t.TempDir(), "more files")
	require.NoError(t, os.Mkdir(extra, 0o700))
	for _, session := range sessions {
		for _, dirs := range [][]string{nil, {extra, t.TempDir()}} {
			runs := RunLaunch(t, LaunchProbe{Binary: binary, Start: func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				opts.AdditionalDirs, opts.Session = dirs, session
				return start(ctx, opts, sink)
			}})
			require.Len(t, runs, 1)
			var got []string
			for i, arg := range runs[0].Args {
				if arg == flag {
					require.Less(t, i+1, len(runs[0].Args))
					got = append(got, runs[0].Args[i+1])
				}
			}
			require.Equal(t, dirs, got)
		}
	}
}

// CheckPrimaryDirectoryLaunch records the process's directory before the
// executable exits. The concrete adapter still resolves and starts the executable.
func CheckPrimaryDirectoryLaunch(t *testing.T, registration agent.Registration, options agent.Options) {
	t.Helper()
	workingDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	executables := t.TempDir()
	marker := filepath.Join(t.TempDir(), "process-directory")
	binary := filepath.Join(executables, contracts.ProviderExecutables[registration.Provider][0])
	testutil.WriteExecutable(t, binary, "#!/bin/sh\npwd -P > "+shellquote.POSIX.Arg(marker)+"\nexit 3\n")
	t.Setenv("PATH", executables+string(os.PathListSeparator)+os.Getenv("PATH"))

	options.AgentID = "primary-directory"
	options.AgentProvider = registration.Provider
	options.WorkingDir = workingDir
	options.HomeDir = t.TempDir()
	options.Shell = testutil.TestShell()
	options.StartupTimeout = 10 * time.Second
	started, err := registration.Start(testutil.WallClockContext(t), options, agent.NewProviderServices(&Sink{}))
	if started != nil {
		started.Stop()
		_ = started.Wait()
	}
	require.Error(t, err, "the probe exits without completing startup")
	actual, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Equal(t, workingDir, strings.TrimSuffix(string(actual), "\n"))
}
