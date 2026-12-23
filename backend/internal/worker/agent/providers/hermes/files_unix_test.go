//go:build unix

package hermes

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The gateway states the profile home, so the Worker does not control the path.
func TestNoFileOfHermesHoldsTheWorker(t *testing.T) {
	t.Parallel()
	t.Run("config.yaml", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		var err error
		testutil.RequireNoFIFOWait(t, filepath.Join(home, "config.yaml"), func() { _, err = readProfileConfig(home) })
		require.ErrorContains(t, err, "read the Hermes configuration")
		assert.ErrorContains(t, err, "not a regular file")
	})
	t.Run("active_profile", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		query := agent.StoredSessionQuery{HomeDir: t.TempDir(), Getenv: agenttest.FixtureEnv(map[string]string{"HERMES_HOME": root})}
		var home string
		testutil.RequireNoFIFOWait(t, filepath.Join(root, "active_profile"), func() { home = profileHome(query) })
		assert.Equal(t, root, home, "the default profile")
	})
}
