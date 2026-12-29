package cmd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// agentTabs opens agents, and it has the folder and the queue of one that runs.
type agentTabs struct {
	creationPublicationDispatcher
	inputs []*leapmuxv1.EnqueueAgentInputRequest
}

func (d *agentTabs) DispatchWith(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch r.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var list leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(r.GetPayload(), &list)
		writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{{Id: list.GetTabIds()[0], WorkingDir: "/work/app"}}})
	case leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure:
		in := &leapmuxv1.EnqueueAgentInputRequest{}
		_ = proto.Unmarshal(r.GetPayload(), in)
		d.mu.Lock()
		d.inputs = append(d.inputs, in)
		d.mu.Unlock()
		writeProtoResponse(w, &leapmuxv1.EnqueueAgentInputResponse{AcceptedSeq: 7})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, r, w)
	}
}

func incorporations(f *fakeMemory) []*leapmuxv1.GetMemoryIncorporationPromptRequest {
	return called[*leapmuxv1.GetMemoryIncorporationPromptRequest](f, leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure)
}

// The agent reports to its own machine, and only that machine knows the task.
func TestMemoryIncorporate_AsksTheMachineOfTheAgent(t *testing.T) {
	agentID := fullTestID("agent")
	first, own, tabs := newFakeMemory(portEntry()), newFakeMemory(portEntry(), clockEntry()), &agentTabs{}
	own.others = tabs
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": first, "worker-B": own}, onlineWorkers("worker-A", "worker-B")...)
	harness.hub.locateTab = &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-B", WorkspaceId: ciWorkspace,
	}

	data := runControl(t, "memory", "incorporate", "q7r2", "8f2k", "--agent", agentID).Data(t)
	assert.Equal(t, agentID, data["id"])
	assert.Equal(t, "task-1", data["task_id"])
	assert.Equal(t, "delivered", data["delivery"])
	assert.NotContains(t, data, "branch")
	assert.Zero(t, first.countCalls())
	require.Len(t, incorporations(own), 1)
	assert.Equal(t, "/work/app", incorporations(own)[0].GetWorkingDir(), "the folder of the agent")
	assert.Equal(t, []string{entryClock, entryPort}, incorporations(own)[0].GetEntryIds())
	require.Len(t, tabs.inputs, 1)
	assert.Equal(t, agentID, tabs.inputs[0].GetAgentId())
	assert.Equal(t, "The task --task task-1.", tabs.inputs[0].GetText())

	assert.Equal(t, "Sent the task to agent "+cli.ShortID(agentID)+".\n", runControlText(t, "memory", "incorporate", "--agent", agentID).Stdout)
	assert.Empty(t, incorporations(own)[1].GetEntryIds(), "every entry of the repository")
	assert.Equal(t, agentID+"\n", runControlText(t, "memory", "incorporate", "--agent", agentID, "-q").Stdout)

	runControl(t, "memory", "incorporate", "nope", "--agent", agentID).requireFailure(t, cli.CodeNotFound)
	assert.Len(t, tabs.inputs, 3, "an unknown entry starts nothing")
}

func TestMemoryIncorporate_OpensAnAgentInANewWorktree(t *testing.T) {
	machine, tabs := newFakeMemory(portEntry()), &agentTabs{}
	machine.others = tabs
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	incorporate := func(args ...string) cliOutcome {
		t.Helper()
		return runControl(t, append([]string{"memory", "incorporate", "--dir", "/src/app", "--workspace", ciWorkspace, "--worker", "worker-A"}, args...)...)
	}
	data := incorporate("--provider", "codex").Data(t)
	assert.Equal(t, "task-1", data["task_id"])
	assert.Regexp(t, `^agents-md-[a-z0-9_-]{6}$`, data["branch"])
	calls := tabs.recorded()
	require.Len(t, calls, 1)
	opened := calls[0].in.(*leapmuxv1.OpenAgentRequest)
	assert.Equal(t, data["id"], opened.GetCreation().GetTabId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, opened.GetLaunch().GetAgentProvider())
	assert.Equal(t, "/src/app", opened.GetLaunch().GetWorkingDir())
	assert.Equal(t, data["branch"], opened.GetLaunch().GetGitSetup().GetCreateWorktree().GetBranch())
	assert.Equal(t, "The task --task task-1.", opened.GetInitialMessage())
	assert.Equal(t, "/src/app", incorporations(machine)[0].GetWorkingDir())

	assert.NotEqual(t, data["branch"], incorporate().Data(t)["branch"], "two tasks have two branches")
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, tabs.recorded()[1].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider(), "the sole one of the Worker")

	count := machine.countCalls()
	for _, args := range [][]string{
		{"--agent", "x", "--dir", "/src/app"}, {"--agent", "x", "--provider", "codex"}, {"--agent", " "}, {"--dir", " "}, {"8f2k@3"}, {"--focus", "--no-focus"},
	} {
		runControl(t, append([]string{"memory", "incorporate"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Equal(t, count, machine.countCalls())
	assert.Len(t, tabs.recorded(), 2)
}

func TestMemoryIncorporate_ByAnAgent(t *testing.T) {
	machine, tabs := newFakeMemory(portEntry()), &agentTabs{}
	machine.others, machine.byAgent = tabs, true
	startMemoryTab(t, machine)
	data := runControl(t, "memory", "incorporate", "--agent", "agent-1").Data(t)
	assert.NotContains(t, data, "task_id", "the task of an agent lets no confirmed entry go without a question")
	assert.Equal(t, "The task.", tabs.inputs[0].GetText())
}

func TestMemoryIncorporate_AgentTabUsesOpenedByAgentsDefaultProvider(t *testing.T) {
	machine := newFakeMemory(portEntry())
	machine.launchDefaults = &leapmuxv1.LaunchDefaults{
		NewTabs:        &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		OpenedByAgents: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
	}
	tabs := &agentTabs{}
	machine.others = funcDispatcher(func(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		if r.GetMethod() == leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure {
			writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, SupportsAdditionalDirs: true},
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, SupportsAdditionalDirs: true},
			}})
			return
		}
		tabs.DispatchWith(ctx, caller, r, w)
	})
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
	t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "claude-code")

	runControl(t, "memory", "incorporate", "--dir", "/src/app", "--workspace", ciWorkspace, "--worker", "worker-A").Data(t)
	require.Len(t, tabs.recorded(), 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, tabs.recorded()[0].in.(*leapmuxv1.OpenAgentRequest).GetLaunch().GetAgentProvider())
}
