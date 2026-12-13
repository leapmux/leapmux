//go:build unix

package agenttest

import (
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
