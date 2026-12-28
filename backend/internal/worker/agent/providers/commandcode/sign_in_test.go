package commandcode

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
		bin := filepath.Join(t.TempDir(), "command-code")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"authenticated\":true,\"email\":\"ada@example.com\"}'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir()}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, state)
	})

	t.Run("signed out with exit 1", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "command-code")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"authenticated\":false}'\nexit 1\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir()}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, state)
	})

	t.Run("malformed JSON never leaks email", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "command-code")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{bad ada@example.com'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir()}, signInProgramLocator(bin))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
		assert.NotContains(t, err.Error(), "ada@example.com")
	})

	t.Run("missing program returns error and UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "no-such-command-code")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: t.TempDir()}, signInProgramLocator(missing))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("local-only setup returns UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".commandcode"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(home, ".commandcode", "config.json"), []byte(`{"localOnly":true}`), 0o600))
		bin := filepath.Join(t.TempDir(), "command-code")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '{\"authenticated\":false}'\nexit 1\n")

		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh", HomeDir: home}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})
}
