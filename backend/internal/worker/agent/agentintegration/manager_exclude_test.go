package agentintegration_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/util/repopaths"
)

// startExcludeProbe starts an agent in workingDir through a stub whose start
// reads the exclude file at excludePath, and returns what the start read. The
// agent ends when the test ends.
func startExcludeProbe(t *testing.T, m *agent.Manager, id, workingDir, excludePath string) (string, error) {
	t.Helper()
	provider := &blockingStub{waitCh: make(chan struct{})}
	var seen string
	_, err := m.StartAgentWith(context.Background(), agent.Options{AgentID: id, WorkingDir: workingDir}, agenttest.Nop(),
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			if raw, readErr := os.ReadFile(excludePath); readErr == nil {
				seen = string(raw)
			}
			return provider, nil
		})
	t.Cleanup(func() {
		close(provider.waitCh)
		require.Eventually(t, func() bool { return !m.HasAgent(id) }, 30*time.Second, 10*time.Millisecond)
	})
	return seen, err
}

// Every agent start excludes the LeapMux directory of its working directory
// from Git, before the provider starts, so the agent's own first write under
// $LEAPMUX_DIR never shows as untracked work.
func TestStartAgent_ExcludesTheLeapMuxDirectories(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "pkg")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

	seen, err := startExcludeProbe(t, agent.NewManager(testRegistry, nil), "exclude-agent", sub, excludePath)
	require.NoError(t, err)

	assert.Equal(t, ".leapmux/plans/\n.leapmux/ledgers/\n.leapmux/uploads/\n.leapmux/tmp/\n", seen,
		"the exclusion happens before the provider starts")
}

// The exclusion is best effort: when the exclude file cannot be written, Git
// keeps showing the LeapMux directory, and the agent still starts.
func TestStartAgent_StartsWhenTheExcludeFileCannotBeWritten(t *testing.T) {
	t.Parallel()
	repo := testutil.NewGitRepo(t)
	// A regular file where the info directory belongs.
	infoDir := filepath.Join(repo, ".git", "info")
	require.NoError(t, os.RemoveAll(infoDir))
	require.NoError(t, os.WriteFile(infoDir, nil, 0o644))
	require.Error(t, repopaths.EnsureExcluded(repo), "the exclusion must fail in this repository")

	m := agent.NewManager(testRegistry, nil)
	_, err := startExcludeProbe(t, m, "unexcludable-agent", repo, filepath.Join(infoDir, "exclude"))
	require.NoError(t, err)

	assert.True(t, m.HasAgent("unexcludable-agent"))
}

// An agent outside any repository starts normally, and the start creates no
// LeapMux directory.
func TestStartAgent_OutsideARepositoryWritesNothing(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()

	_, err := startExcludeProbe(t, agent.NewManager(testRegistry, nil), "plain-agent", workDir, filepath.Join(workDir, ".git", "info", "exclude"))
	require.NoError(t, err)

	entries, err := os.ReadDir(workDir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
