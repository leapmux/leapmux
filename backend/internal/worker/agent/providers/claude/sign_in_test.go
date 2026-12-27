package claude

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signInProgramLocator(bin string) launch.Locator {
	return launch.Custom(func(context.Context, string, bool) (shellwrap.Spec, launch.Resolution) {
		return shellwrap.Spec{Program: bin}, launch.Found
	})
}

func TestCheckSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}

	t.Run("signed in", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"loggedIn\":true,\"email\":\"ada@example.com\"}'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir(), WorkingDir: t.TempDir()}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, state)
	})

	t.Run("signed out with exit 1", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"loggedIn\":false,\"email\":\"ada@example.com\"}'\nexit 1\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir(), WorkingDir: t.TempDir()}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, state)
	})

	t.Run("malformed JSON never leaks email in error", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho 'not-json email=ada@example.com'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir(), WorkingDir: t.TempDir()}, signInProgramLocator(bin))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
		assert.NotContains(t, err.Error(), "ada@example.com")
	})

	t.Run("missing program returns error and UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "no-such-claude")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir(), WorkingDir: t.TempDir()}, signInProgramLocator(missing))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("third-party setup skips auth status and returns UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_CODE_USE_BEDROCK":"1"}}`), 0o600))
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"loggedIn\":false}'\nexit 1\n")

		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: home, WorkingDir: t.TempDir()}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("login-shell third-party variable skips auth status and returns UNSPECIFIED", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(home, ".profile"), []byte("export CLAUDE_CODE_USE_BEDROCK=1\n"), 0o600))
		t.Setenv("HOME", home)
		t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"loggedIn\":false}'\nexit 1\n")

		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{
			Shell:      "/bin/sh",
			LoginShell: true,
			HomeDir:    home,
			WorkingDir: t.TempDir(),
		}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("empty WorkingDir does not read Worker process CWD settings", func(t *testing.T) {
		cwd := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(cwd, ".claude"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(cwd, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_CODE_USE_VERTEX":"1"}}`), 0o600))
		t.Chdir(cwd)
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
		t.Setenv("CLAUDE_CODE_USE_FOUNDRY", "")
		t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
		bin := filepath.Join(t.TempDir(), "claude")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"loggedIn\":true}'\n")

		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{
			Shell:   "/bin/sh",
			HomeDir: home,
		}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, state)
	})
}
