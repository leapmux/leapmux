package opencode

import (
	"context"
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

	t.Run("non-empty auth list reports SIGNED_IN", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "opencode")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '[{\"provider\":\"anthropic\"}]'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, state)
	})

	t.Run("empty auth list reports UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "opencode")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho '[]'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, signInProgramLocator(bin))
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("malformed JSON returns error and UNSPECIFIED without leaking email", func(t *testing.T) {
		t.Parallel()
		bin := filepath.Join(t.TempDir(), "opencode")
		testutil.WriteExecutable(t, bin, "#!/bin/sh\necho 'bad ada@example.com'\n")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, signInProgramLocator(bin))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
		assert.NotContains(t, err.Error(), "ada@example.com")
	})

	t.Run("missing program returns error and UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "no-such-opencode")
		state, err := checkSignInWith(testutil.WallClockContext(t), agent.Options{Shell: "/bin/sh"}, signInProgramLocator(missing))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})
}
