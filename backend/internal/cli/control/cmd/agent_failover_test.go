package cmd

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

func TestAgentFailover_RequiresAProvider(t *testing.T) {
	t.Parallel()
	cmd := newAgentFailoverCommand()
	_, err := runAgentFailover(&cli.Invocation{Command: cmd, Args: []string{"agent"}})
	require.ErrorContains(t, err, "--provider is required")
}

func TestAgentFailover_LocatesOnlyAReplacementOnTheSameWorker(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct{ tabID, workerID, want string }{
		{"old", "worker", ""},
		{"next", "worker", "next"},
		{"next", "different-worker", ""},
		{"", "", ""},
	} {
		got, err := locatedReplacement(t.Context(), func(_ context.Context, kind v1.TabType, id string) (*v1.WorkspaceTab, error) {
			require.Equal(t, v1.TabType_TAB_TYPE_AGENT, kind)
			require.Equal(t, "old", id)
			if fixture.tabID == "" {
				return nil, connect.NewError(connect.CodeNotFound, "missing")
			}
			return &v1.WorkspaceTab{Tab: &v1.TabIdent{TabType: kind, TabId: fixture.tabID}, WorkerId: fixture.workerID}, nil
		}, "worker", "old")
		require.NoError(t, err)
		require.Equal(t, fixture.want, got)
	}
}
