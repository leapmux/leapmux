package cmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bashSetupFixtureScript = "complete -W 'completion' leapmux lmx\n"

func newBashCompletionSetupFixture(t *testing.T) setupCLIFixture {
	t.Helper()
	fixture := setupFixtureAtHome(t, setupTestDir(t))
	fixture.config.Generator = filepath.Join(fixture.home, "completion-generator")
	testutil.WriteCompletionGenerator(t, fixture.config.Generator, version.Format(), bashSetupFixtureScript)
	fixture.config.Shells = func() shelldiscovery.Inventory {
		return shelldiscovery.Inventory{Paths: []string{"/bin/bash"}, Default: "/bin/bash"}
	}
	return fixture
}

func TestSetupCLIInstallsBashCompletionInAFreshHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX Bash completion paths")
	}
	for _, tc := range []struct {
		name  string
		mixed bool
	}{
		{name: "local"},
		{name: "local and Worker", mixed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := newBashCompletionSetupFixture(t)
			homes := []string{local.home}
			args := []string{"completion", "install", "bash", "--this-computer", "--json"}
			if tc.mixed {
				worker := id.Generate()
				remote := newBashCompletionSetupFixture(t)
				config := remote.config
				config.WorkerID = worker
				config.Account = func(ctx context.Context) (developertools.Account, error) {
					account, err := remote.config.Account(ctx)
					account.InstallationID = worker
					return account, err
				}
				const user, origin = "owner", "https://fixture.example"
				host := developertools.New(config).ForPrincipal(developertools.Principal{
					Kind: "worker", UserID: user, AuthorityID: origin, WorkerID: worker, PolicyOwnerID: user,
				})
				connectSetupWorker(t, host, worker, user, origin)
				homes = append(homes, remote.home)
				args = append(args, "--worker", worker)
			}
			assert.Contains(t, string(local.run(append(slices.Clone(args), "--dry-run")...).ok(t)), "SETUP_ACTION_WRITE_COMPLETION")
			for _, home := range homes {
				require.NoDirExists(t, filepath.Join(home, ".local"))
			}

			local.run(append(args, "--yes")...).ok(t)
			for _, home := range homes {
				for _, name := range []string{"leapmux", "lmx"} {
					installed, err := os.ReadFile(filepath.Join(home, ".local", "share", "bash-completion", "completions", name))
					require.NoError(t, err)
					assert.Equal(t, bashSetupFixtureScript, string(installed), name)
				}
			}
		})
	}
}
