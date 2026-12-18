//go:build unix

package hermes

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// runLauncher runs the launcher in the environment of a Hermes command.
func runLauncher(t *testing.T, program, session string, path ...string) (string, error) {
	t.Helper()
	search := "/usr/bin:/bin"
	for _, dir := range path {
		search = dir + ":" + search
	}
	command := exec.Command(program, "x")
	command.Env = []string{"PATH=" + search}
	if session != "" {
		command.Env = append(command.Env, "HERMES_SESSION_CHAT_ID="+session)
	}
	output, err := command.CombinedOutput()
	return string(output), err
}

func TestTheLauncherFindsTheTabOfTheSession(t *testing.T) {
	t.Parallel()
	dirs := testDirs(t)
	cli := filepath.Join(t.TempDir(), "cli")
	testutil.WriteExecutable(t, cli, "#!/bin/sh\necho \"$TAB\"\n")
	open := func(tab, session string) *controlCLI {
		c, err := newControlCLI(t.Context(), agent.Options{AgentID: tab, AgentDirs: dirs, WorkingDir: t.TempDir(), ExtraEnv: []string{"LEAPMUX_CONTROL_CLI=" + cli, "TAB=" + tab}})
		require.NoError(t, err)
		require.NoError(t, c.bind(session))
		return c
	}
	first, second := open("tab-1", "session-1"), open("tab-2", "session-2")
	defer second.close("tab-2")
	assert.Equal(t, first.binDir(), second.binDir(), "Hermes keeps the PATH of a session, so the path is stable")
	launcher := filepath.Join(first.binDir(), "leapmux")
	output, err := runLauncher(t, launcher, "session-1")
	require.NoError(t, err, output)
	assert.Equal(t, "tab-1\n", output)
	output, _ = runLauncher(t, launcher, "session-2")
	assert.Equal(t, "tab-2\n", output)

	info, err := os.Stat(filepath.Join(first.dir.Path(), controlContextFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the context holds a credential")

	// Two tabs show one session, and one of them closes.
	third := open("tab-3", "session-1")
	defer third.close("tab-3")
	first.close("tab-1")
	assert.NoDirExists(t, first.dir.Path())
	output, err = runLauncher(t, launcher, "session-1")
	require.NoError(t, err, output)
	assert.Equal(t, "tab-3\n", output)
}

func TestTheLauncherWithoutATab(t *testing.T) {
	t.Parallel()
	c, err := newControlCLI(t.Context(), agent.Options{AgentID: "tab-1", AgentDirs: testDirs(t), WorkingDir: t.TempDir(), ExtraEnv: []string{"LEAPMUX_CONTROL_CLI=/bin/echo"}})
	require.NoError(t, err)
	defer c.close("tab-1")
	require.NoError(t, c.bind("session-1"))
	launcher := filepath.Join(c.binDir(), "leapmux")
	for _, session := range []string{"", "another", "../session-1", "session-1*", "*"} {
		output, err := runLauncher(t, launcher, session, c.binDir())
		require.Error(t, err, session)
		assert.Contains(t, output, "leapmux: no LeapMux tab shows this Hermes session", session)
	}
	installed := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(installed, "leapmux"), "#!/bin/sh\necho installed \"$@\"\n")
	output, err := runLauncher(t, launcher, "another", installed, c.binDir())
	require.NoError(t, err, output)
	assert.Equal(t, "installed x\n", output, "the command that the user installed runs")
}

func TestBindRemovesTheLinksOfACrashedWorker(t *testing.T) {
	t.Parallel()
	c, err := newControlCLI(t.Context(), agent.Options{AgentID: "tab-1", AgentDirs: testDirs(t), WorkingDir: t.TempDir(), ExtraEnv: []string{"LEAPMUX_CONTROL_CLI=/bin/echo"}})
	require.NoError(t, err)
	defer c.close("tab-1")
	sessions := filepath.Join(c.shared, controlSessionsDir)
	dead, kept := filepath.Join(sessions, "old.hermes-1-1"), filepath.Join(sessions, "file")
	require.NoError(t, os.Symlink(filepath.Join(sessions, "gone", "context"), dead))
	require.NoError(t, os.WriteFile(kept, nil, 0o600))
	require.NoError(t, c.bind("session-1"))
	_, err = os.Lstat(dead)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.FileExists(t, kept)
	assert.FileExists(t, c.link)

	link := c.link
	require.NoError(t, c.bind("../escape"), "an id that is no file name binds nothing")
	assert.Equal(t, link, c.link)
	entries, err := os.ReadDir(sessions)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
}

func TestAnAgentWithoutRemoteControlHasNoLauncher(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]agent.Options{
		"no context":     {AgentDirs: testDirs(t)},
		"no directories": {ExtraEnv: []string{"LEAPMUX_CONTROL_CLI=/bin/echo"}},
	} {
		c, err := newControlCLI(t.Context(), opts)
		require.NoError(t, err, name)
		assert.Nil(t, c, name)
		assert.Empty(t, c.binDir(), name)
		assert.NoError(t, c.bind("session-1"), name)
		c.close("tab-1")
	}
}

func TestControlContextQuotesEachValue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	script := filepath.Join(dir, "context")
	value := `it's "$HOME" $(id) \ ` + "`x`"
	require.NoError(t, os.WriteFile(script, controlContext(agent.Options{WorkingDir: dir, ExtraEnv: []string{"VALUE=" + value, "EMPTY=", "broken", "=x"}}), 0o600))
	output, err := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s|%s' "$VALUE" "${EMPTY-unset}"`, "sh", script).CombinedOutput()
	require.NoError(t, err, string(output))
	assert.Equal(t, value+"|", string(output))
}
