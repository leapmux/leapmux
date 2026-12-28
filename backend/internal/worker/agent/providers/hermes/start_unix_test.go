//go:build unix

package hermes

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
)

// installedHermes puts a `hermes` command on the PATH of the login shell. The
// command prints the verdict of gateway, or fails when gateway is nil. It returns
// the directory that holds the environment of each run.
func installedHermes(t *testing.T, gateway *fakeGateway) (opts agent.Options, runs string) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	runs = t.TempDir()
	script := "#!/bin/sh\nenv > " + shellquote.POSIX.Quote(runs) + "/env.$$\necho \"$@\" >> " + shellquote.POSIX.Quote(runs) + "/args\n"
	if gateway == nil {
		script += "echo 'gateway stopped: the port is in use' >&2\nexit 1\n"
	} else {
		verdict := gateway.attachment()
		script += "printf '%s\\n' " + shellquote.POSIX.Quote(string(agenttest.MustJSON(t, verdict))) + "\n"
	}
	testutil.WriteExecutable(t, filepath.Join(bin, "hermes"), script)
	profile := "export PATH=" + shellquote.POSIX.Quote(bin) + ":\"$PATH\"\nexport GOPATH=/from/the/shell\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "of-another-tab")
	return agent.Options{
		AgentID: "agent-1", WorkingDir: t.TempDir(), HomeDir: home, Shell: "/bin/sh", LoginShell: true,
		StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
	}, runs
}

func testDirs(t *testing.T) *agentdir.Dirs {
	t.Helper()
	dirs, err := agentdir.Start(t.Context(), agentdir.Config{Specs: []agentdir.Spec{agentDirSpec()}, Bases: []string{t.TempDir()}})
	require.NoError(t, err)
	return dirs
}

func TestStartAttachesAndGivesTheSessionTheShellEnvironment(t *testing.T) {
	gateway := newFakeGateway(t)
	opts, runs := installedHermes(t, gateway)
	opts.AgentDirs = testDirs(t)
	cli := filepath.Join(t.TempDir(), "leapmux-cli")
	testutil.WriteExecutable(t, cli, "#!/bin/sh\necho \"token=$LEAPMUX_CONTROL_TOKEN args=$*\"\n")
	opts.ExtraEnv = []string{"LEAPMUX_CONTROL_CLI=" + cli, "LEAPMUX_CONTROL_TOKEN=it's a secret"}
	sink := &agenttest.ControlSink{}
	started, err := Start(t.Context(), opts, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(started.Stop)
	assert.Equal(t, testSession, sink.LastSessionID())

	arguments, err := os.ReadFile(filepath.Join(runs, "args"))
	require.NoError(t, err)
	assert.Equal(t, "gateway attach --json --start --timeout 30\n", string(arguments))
	records, err := filepath.Glob(filepath.Join(runs, "env.*"))
	require.NoError(t, err)
	for _, record := range records {
		environment, err := os.ReadFile(record)
		require.NoError(t, err)
		assert.NotContains(t, string(environment), "LEAPMUX_CONTROL_TOKEN", "a gateway that the command starts outlives the tab")
	}

	values := gateway.called(methodSessionCreate)[0]["client_env"].(object)
	assert.Equal(t, "/from/the/shell", values["GOPATH"])
	assert.NotContains(t, values, "LEAPMUX_CONTROL_TOKEN")
	launcherDir, _, _ := strings.Cut(values["PATH"].(string), ":")
	for _, name := range []string{"leapmux", "lmx"} {
		command := exec.Command(filepath.Join(launcherDir, name), "send", "a b")
		command.Env = []string{"PATH=" + values["PATH"].(string), "HERMES_SESSION_CHAT_ID=" + testSession}
		output, err := command.CombinedOutput()
		require.NoError(t, err, string(output))
		assert.Equal(t, "token=it's a secret args=send a b\n", string(output))
	}
	started.Stop()
	command := exec.Command(filepath.Join(launcherDir, "leapmux"), "send")
	command.Env = []string{"PATH=" + launcherDir + ":/usr/bin:/bin", "HERMES_SESSION_CHAT_ID=" + testSession}
	output, err := command.CombinedOutput()
	require.Error(t, err, "the credential ends with the tab")
	assert.Contains(t, string(output), "no LeapMux tab shows this Hermes session")
}

func TestStartReportsWhyTheGatewayDidNotStart(t *testing.T) {
	opts, _ := installedHermes(t, nil)
	_, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.ErrorContains(t, err, "the port is in use")
}

func TestProbeCatalogReadsTheModelsWithoutASession(t *testing.T) {
	gateway := newFakeGateway(t)
	opts, _ := installedHermes(t, gateway)
	probe, err := ProbeCatalog(t.Context(), opts, agent.NewProbeProviderServices())
	require.NoError(t, err)
	models := group(probe.OptionGroups, agent.OptionIDModel)
	assert.Equal(t, []string{"acme/fast-1", "acme/plain-1"}, agenttest.OptionIDs(models.GetOptions()))
	assert.Empty(t, gateway.called(methodSessionCreate))
	assert.NotContains(t, gateway.called(methodModelOptions)[0], "session_id")

	gateway.refuse(methodModelOptions, "busy")
	_, err = ProbeCatalog(t.Context(), opts, agent.NewProbeProviderServices())
	require.ErrorContains(t, err, "busy")
}

func TestProbeCatalogSignIn(t *testing.T) {
	t.Run("signed in when at least one provider is authenticated", func(t *testing.T) {
		gateway := newFakeGateway(t)
		gateway.reply(methodModelOptions, object{
			"provider": "acme",
			"model":    "fast-1",
			"providers": []object{
				{"slug": "other", "name": "Other", "models": []string{"m1"}, "authenticated": false},
				{"slug": "acme", "name": "Acme", "models": []string{"fast-1"}, "authenticated": true},
			},
		})
		opts, _ := installedHermes(t, gateway)
		probe, err := ProbeCatalog(t.Context(), opts, agent.NewProbeProviderServices())
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, probe.SignIn)
		assert.NotEmpty(t, probe.OptionGroups)
	})

	t.Run("signed out when all providers are unauthenticated", func(t *testing.T) {
		gateway := newFakeGateway(t)
		gateway.reply(methodModelOptions, object{
			"providers": []object{
				{"slug": "other", "name": "Other", "models": []string{"m1"}, "authenticated": false},
				{"slug": "acme", "name": "Acme", "models": []string{"fast-1"}, "authenticated": false},
			},
		})
		opts, _ := installedHermes(t, gateway)
		probe, err := ProbeCatalog(t.Context(), opts, agent.NewProbeProviderServices())
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, probe.SignIn)
	})

	t.Run("malformed model options returns error and unspecified sign-in", func(t *testing.T) {
		gateway := newFakeGateway(t)
		gateway.reply(methodModelOptions, "not-an-object")
		opts, _ := installedHermes(t, gateway)
		probe, err := ProbeCatalog(t.Context(), opts, agent.NewProbeProviderServices())
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, probe.SignIn)
	})
}

// Without the answer of the shell the session keeps the environment of the
// gateway.
func TestClientEnvWithoutAUsableShell(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	assert.Nil(t, clientEnv(ctx, agent.Options{Shell: "/nonexistent/sh", WorkingDir: t.TempDir()}, "/launcher"))
	values := clientEnv(ctx, agent.Options{Shell: "/bin/sh", WorkingDir: t.TempDir()}, "")
	assert.NotEmpty(t, values["PATH"])
	assert.NotContains(t, values["PATH"], "/launcher")
	for name, value := range values {
		assert.NotEmpty(t, value, name)
	}
}
