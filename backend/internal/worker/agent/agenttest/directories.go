package agenttest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/require"
)

// CheckDirectories observes whether the manager dispatches the complete grant
// to this registration, including after a restart with a saved session.
func CheckDirectories(t *testing.T, reg agent.Registration, want agent.DirectorySupport) {
	t.Helper()
	require.Equal(t, want, reg.Directories)
	cwd, other := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(other, "marker"), []byte("outside"), 0600))
	dispatched := errors.New("start received the expected directories")
	var starts int
	reg.Start = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		starts++
		for _, dir := range opts.AdditionalDirs {
			b, err := os.ReadFile(filepath.Join(dir, "marker"))
			require.NoError(t, err)
			require.Equal(t, "outside", string(b))
		}
		return nil, dispatched
	}
	registry, err := agent.NewRegistry(reg)
	require.NoError(t, err)
	m := agent.NewManager(registry, nil)
	for _, tc := range []struct {
		session agent.SessionInit
		allowed bool
	}{
		{agent.FreshSession(), want.Fresh}, {agent.ResumeSession("saved"), want.Resume}, {agent.ForkSession("source", cwd), want.Fork},
	} {
		for _, dirs := range [][]string{nil, {other}} {
			before := starts
			_, err := m.StartAgent(t.Context(), agent.Options{AgentID: "probe", AgentProvider: reg.Provider, Session: tc.session, WorkingDir: cwd, AdditionalDirs: dirs}, agent.NewProviderServices(&Sink{}))
			if len(dirs) > 0 && !tc.allowed {
				require.ErrorContains(t, err, "does not support additional directories")
				require.Equal(t, before, starts)
			} else {
				require.ErrorIs(t, err, dispatched)
				require.Equal(t, before+1, starts)
			}
		}
	}
}
