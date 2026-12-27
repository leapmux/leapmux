package zcode

import (
	"os"
	"path/filepath"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckSignIn(t *testing.T) {
	t.Parallel()

	t.Run("existing credentials file reports SIGNED_IN without opening it", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		credPath := filepath.Join(append([]string{home}, zcodeCredentialsRelPath...)...)
		require.NoError(t, os.MkdirAll(filepath.Dir(credPath), 0o755))
		// Write invalid JSON and non-readable permissions would still stat; keeping invalid JSON proves we do not parse it.
		require.NoError(t, os.WriteFile(credPath, []byte("not-json ada@example.com"), 0o600))

		state, err := CheckSignIn(t.Context(), agent.Options{HomeDir: home})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, state)
	})

	t.Run("missing credentials file reports UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		state, err := CheckSignIn(t.Context(), agent.Options{HomeDir: t.TempDir()})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})

	t.Run("directory at credentials path reports UNSPECIFIED", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		credPath := filepath.Join(append([]string{home}, zcodeCredentialsRelPath...)...)
		require.NoError(t, os.MkdirAll(credPath, 0o755))

		state, err := CheckSignIn(t.Context(), agent.Options{HomeDir: home})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED, state)
	})
}
