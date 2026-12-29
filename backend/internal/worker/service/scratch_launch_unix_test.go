//go:build unix

package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/stretchr/testify/require"
)

func TestScratchLaunchExportsAllocatedDirectory(t *testing.T) {
	probe := agenttest.NewEnvProbe(t, "claude", nil)
	t.Setenv("PATH", filepath.Dir(probe.Program)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(repopaths.DirVariable, "/parent/.leapmux")
	svc, dispatcher, writer := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		// An interactive user profile can change PATH. This probe owns PATH.
		opts.Shell = "/bin/sh"
		opts.LoginShell = false
		return svc.Agents.StartAgent(ctx, opts, sink)
	}
	const tabID = "scratch-launch-environment"
	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
		Creation: creationIntent(tabID),
		Launch:   &pb.AgentLaunch{Scratch: true, AgentProvider: pb.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
	}, writer)
	requireNoRejection(t, writer)
	svc.AgentStartup.WaitForInFlight()
	row, err := svc.Queries.GetAgentByID(t.Context(), tabID)
	require.NoError(t, err)
	require.NotEmpty(t, row.ScratchID)
	require.DirExists(t, row.WorkingDir)
	runs := probe.Runs(t, 1)
	require.Len(t, runs, 1)
	require.Equal(t, []string{filepath.Join(row.WorkingDir, ".leapmux")}, runs[0].Values(repopaths.DirVariable))
	require.Equal(t, row.ScratchID, filepath.Base(row.WorkingDir))
	data, err := os.ReadFile(filepath.Join(runs[0].Values(repopaths.DirVariable)[0], "scratch-token"))
	require.NoError(t, err)
	var raw string
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT identity_json FROM scratch_folders WHERE scratch_id=?", row.ScratchID).Scan(&raw))
	var saved scratchIdentity
	require.NoError(t, json.Unmarshal([]byte(raw), &saved))
	require.Equal(t, saved.DirectoryToken, string(data))
}
