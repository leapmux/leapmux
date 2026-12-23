//go:build unix

package service

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestListAgentLineageSkipsGitStatus(t *testing.T) {
	svc, d, w := setupTestService(t)
	dir := initRepo(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "child", WorkingDir: dir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, OpenedByAgents: channel.CallingAgents{claudeAgent("coordinator")},
	}))
	started, release := installBlockingGit(t)
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
		SpawnedByAgentIds: []string{"coordinator"}, LineageOnly: true,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var response leapmuxv1.ListAgentsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	require.Len(t, response.GetAgents(), 1)
	assert.Equal(t, "child", response.GetAgents()[0].GetId())
	assert.Equal(t, "coordinator", response.GetAgents()[0].GetSpawnedByAgentId())
	_, err := os.Stat(started)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// listAgentsDuringGit runs a ListAgents call for one agent and holds it inside
// its git status. It calls change while git runs, then releases git and returns
// the agent in the reply.
//
// The reply leaves the Worker after git ends. A browser takes the reply as the
// state of the agent, so the status must describe the agent when the reply is
// built. A status that the call read before git is older than every event that
// the Worker broadcast during git, and a browser that applied such an event
// then takes the older reply over it.
func listAgentsDuringGit(t *testing.T, d testRPCDispatcher, agentID string, change func()) *leapmuxv1.AgentInfo {
	t.Helper()
	w := listTabsDuringGit(t, d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: []string{agentID}}, change)
	var resp leapmuxv1.ListAgentsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetAgents(), 1)
	return resp.GetAgents()[0]
}

// beginListingTestStartup registers a startup that the test completes itself.
// Release it on failure so fixture shutdown can finish.
func beginListingTestStartup(t *testing.T, core *startupCore, tabID string) *startupEntry {
	t.Helper()
	handle := core.begin(tabID, func() {})
	require.NotNil(t, handle)
	t.Cleanup(func() {
		select {
		case <-handle.finished:
		default:
			core.abandon(handle)
		}
	})
	return handle
}

// startRunningTestProcess registers a process for agentID in the Manager, as the
// end of a startup does.
func startRunningTestProcess(ctx context.Context, t *testing.T, svc *Service, agentID string, provider leapmuxv1.AgentProvider) {
	t.Helper()
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: agentID, AgentProvider: provider, WorkingDir: t.TempDir()},
		newTestRootOutputSink(t, svc.Output, agentID, provider),
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
			return agenttest.NewRunningAgent(agentID), nil
		})
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
}

// A startup ends in this order: the Manager registers the process, then the
// startup registry drops its entry, then the Worker broadcasts ACTIVE. A startup
// that ends while ListAgents runs git leaves the agent ACTIVE when the reply is
// built.
//
// STARTING was a true answer at the start of the call, and INACTIVE never held.
// The reply must still say ACTIVE. A browser that opened its watch before the
// startup ended applied the ACTIVE broadcast first, and it takes the STARTING
// reply over it. Nothing sends ACTIVE again, so the tab shows "Starting" and
// holds the file tree back for as long as the page lives.
func TestListAgents_ReportsActiveWhenTheStartupEndsWhileGitRuns(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	svc, d, _ := setupTestService(t)
	const id = "agent-ending-startup"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: provider, ID: id, WorkingDir: initRepo(t),
	}))
	handle := beginListingTestStartup(t, &svc.AgentStartup.startupCore, id)

	info := listAgentsDuringGit(t, d, id, func() {
		// The startup ends now, in the order of runAgentStartup.
		startRunningTestProcess(ctx, t, svc, id, provider)
		svc.AgentStartup.succeed(id, handle)
		svc.AgentStartup.finishEntry(handle)
	})

	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, info.GetStatus(),
		"an agent whose startup ended during the call is ACTIVE in the reply")
}

// A startup that is still running when git ends is STARTING in the reply. The
// late status read must not lose the startup that the registry holds.
func TestListAgents_ReportsStartingWhenTheStartupStillRunsAfterGit(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	svc, d, _ := setupTestService(t)
	const id = "agent-running-startup"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, ID: id, WorkingDir: initRepo(t),
	}))
	beginListingTestStartup(t, &svc.AgentStartup.startupCore, id)

	info := listAgentsDuringGit(t, d, id, func() {})

	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_STARTING, info.GetStatus(),
		"an agent whose startup still runs after git is STARTING in the reply")
}

// The mirror of the first case. A process that stops while ListAgents runs git
// leaves the agent INACTIVE when the reply is built. A browser that applied the
// INACTIVE broadcast first takes an ACTIVE reply over it, and it then offers
// input to an agent that has no process.
func TestListAgents_ReportsInactiveWhenTheProcessStopsWhileGitRuns(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	svc, d, _ := setupTestService(t)
	const id = "agent-stopping-process"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: provider, ID: id, WorkingDir: initRepo(t),
	}))
	startRunningTestProcess(ctx, t, svc, id, provider)

	info := listAgentsDuringGit(t, d, id, func() {
		svc.Agents.StopAndWaitAgent(id)
	})

	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE, info.GetStatus(),
		"an agent whose process stopped during the call is INACTIVE in the reply")
}
