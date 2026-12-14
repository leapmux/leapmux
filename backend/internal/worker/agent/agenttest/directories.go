package agenttest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/require"
)

// CheckDirectories verifies whether the manager admits each directory grant
// and passes the original roots to the provider's Start function.
func CheckDirectories(t *testing.T, reg agent.Registration, want agent.DirectorySupport) {
	t.Helper()
	require.Equal(t, want, reg.Directories)
	cwd, other := t.TempDir(), t.TempDir()
	dispatched := errors.New("start received the expected directories")
	var starts int
	var wantExtras []string
	reg.Start = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
		starts++
		require.Equal(t, cwd, opts.WorkingDir)
		require.True(t, slices.Equal(wantExtras, opts.AdditionalDirs))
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
			wantExtras = dirs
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
