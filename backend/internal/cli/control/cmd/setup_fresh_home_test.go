package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bashSetupFixtureScript = "complete -W 'completion' leapmux lmx\n"

func newBashSetupFixture(t *testing.T) setupCLIFixture {
	t.Helper()
	f := newSetupFixture(t)
	f.config.Generator = filepath.Join(f.home, "completion-generator")
	testutil.WriteCompletionGenerator(t, f.config.Generator, version.Format(), bashSetupFixtureScript)
	f.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	return f
}

func TestSetupCLIInstallsTerminalInAFreshHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX Bash completion paths")
	}

	t.Run("local", func(t *testing.T) {
		local := newBashSetupFixture(t)
		local.run("setup", "terminal", "--dry-run", "--json").ok(t)
		require.NoFileExists(t, filepath.Join(local.home, ".bashrc"))

		local.run("setup", "terminal", "--yes", "--json").ok(t)
		installed, err := os.ReadFile(filepath.Join(local.home, ".local", "share", "leapmux", "shell", "completions", "leapmux.bash"))
		require.NoError(t, err)
		assert.Equal(t, bashSetupFixtureScript, string(installed))
		assert.FileExists(t, filepath.Join(local.home, ".local", "share", "leapmux", "shell", "init.bash"))
		rc, err := os.ReadFile(filepath.Join(local.home, ".bashrc"))
		require.NoError(t, err)
		assert.Contains(t, string(rc), "init.bash")
	})

	t.Run("remote Worker", func(t *testing.T) {
		workerID := "worker-A"
		remote := newBashSetupFixture(t)
		remote.config.WorkerID = workerID
		remoteHost := remote.host()

		hub := &recordingHub{workers: []*pb.Worker{{Id: workerID, Online: true, RegisteredBy: "u-spawn"}}}
		startSpawnIPC(t, hub, &setupWorkerDispatcher{hosts: map[string]*developertools.Host{"default": remoteHost}})

		o := runControl(t, "setup", "terminal", "--worker", workerID, "--dry-run")
		require.Equal(t, cli.ExitOK, o.Code, o.Stdout+o.Stderr)
		require.NoFileExists(t, filepath.Join(remote.home, ".bashrc"))

		o = runControl(t, "setup", "terminal", "--worker", workerID, "--yes")
		require.Equal(t, cli.ExitOK, o.Code, o.Stdout+o.Stderr)
		installed, err := os.ReadFile(filepath.Join(remote.home, ".local", "share", "leapmux", "shell", "completions", "leapmux.bash"))
		require.NoError(t, err)
		assert.Equal(t, bashSetupFixtureScript, string(installed))
		rc, err := os.ReadFile(filepath.Join(remote.home, ".bashrc"))
		require.NoError(t, err)
		assert.Contains(t, string(rc), "init.bash")
	})
}
