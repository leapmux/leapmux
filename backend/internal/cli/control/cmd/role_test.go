package cmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	reviewerRole = "rev1reviewer"
	testerRole   = "tst2tester00"
	codexAgents  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
)

// testRoles are a role with every choice, and one with none.
func testRoles() []*leapmuxv1.MemoryRoleView {
	return []*leapmuxv1.MemoryRoleView{
		{RoleId: reviewerRole, ChangeId: "role-change-1", Entries: 3, RunningAgents: 1, Role: &leapmuxv1.MemoryRole{
			Name: "Code reviewer", Instructions: "Look for races.", Provider: codexAgents, Model: "gpt-5.5", Effort: "high",
			Permissions: &leapmuxv1.MemoryRole_PermissionPreset{PermissionPreset: bypassPreset},
		}},
		{RoleId: testerRole, ChangeId: "role-change-2", Role: &leapmuxv1.MemoryRole{Name: "Tester"}},
	}
}

func savedRoles(f *fakeMemory) []*leapmuxv1.SaveMemoryRoleRequest {
	return called[*leapmuxv1.SaveMemoryRoleRequest](f, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure)
}

func TestRoleListAndGet(t *testing.T) {
	machine, other := newFakeMemory(), newFakeMemory()
	machine.roles, other.roles = testRoles(), testRoles()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": other}, onlineWorkers("worker-A", "worker-B")...)

	rows := rowsOf(t, runControl(t, "role", "list").Data(t), "roles")
	require.Len(t, rows, 2)
	assert.Equal(t, map[string]any{
		"id": reviewerRole, "name": "Code reviewer", "provider": "codex", "model": "gpt-5.5", "effort": "high", "permissions": "bypass",
		"entries": float64(3), "instructions": "Look for races.", "change_id": "role-change-1",
	}, rows[0])
	for _, choice := range []string{"provider", "model", "effort", "permissions", "permission_mode"} {
		assert.NotContains(t, rows[1], choice, "the second role sets no choice")
	}
	text := runControlText(t, "role", "ls").Stdout
	assert.NotContains(t, text, "unspecified")
	assert.Regexp(t, `ID +NAME +PROVIDER +MODEL +EFFORT +PERMISSIONS +ENTRIES`, text)
	assert.NotContains(t, text, "PERMISSION MODE", "no role has one")
	assert.Equal(t, reviewerRole+"\n"+testerRole+"\n", runControlText(t, "role", "list", "-q").Stdout)

	for _, handle := range []string{"Code reviewer", "code REVIEWER", reviewerRole, "rev1", "id:rev1"} {
		data := runControl(t, "role", "get", handle).Data(t)
		assert.Equal(t, reviewerRole, data["id"], handle)
		assert.EqualValues(t, 2, data["running_agents"], "on every online machine")
	}
	assert.Equal(t, "Code reviewer\nid: "+reviewerRole+"\nprovider: codex\nmodel: gpt-5.5\neffort: high\npermissions: bypass\nentries: 3\nrunning agents: 2\n\nLook for races.\n",
		runControlText(t, "role", "get", "rev1").Stdout)
	f := runControl(t, "role", "get", "nope").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Hints[0], "leapmux role list")
}

func TestRoleCreate(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	data := runControl(t, "role", "create", " On call ", "--instructions", "Watch the alarms.", "--provider", "claude", "--model", "opus", "--effort", "high", "--permission-mode", "acceptEdits").Data(t)
	assert.Equal(t, "On call", data["name"])
	assert.Equal(t, "acceptEdits", data["permission_mode"])
	saved := savedRoles(machine)
	require.Len(t, saved, 1)
	assert.Equal(t, data["id"], saved[0].GetRoleId())
	assert.Empty(t, saved[0].GetExpectedChangeId())
	assert.True(t, proto.Equal(&leapmuxv1.MemoryRole{
		Name: "On call", Instructions: "Watch the alarms.", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Model: "opus", Effort: "high",
		Permissions: &leapmuxv1.MemoryRole_PermissionMode{PermissionMode: "acceptEdits"},
	}, saved[0].GetRole()), saved[0])

	file := filepath.Join(t.TempDir(), "role.md")
	require.NoError(t, os.WriteFile(file, []byte("From a file."), 0o600))
	runControl(t, "role", "new", "Tester", "--file", file, "--permissions", "smart").Data(t)
	runControlIn(t, "From stdin.", "role", "create", "Third", "--file", "-", "--json").Data(t)
	saved = savedRoles(machine)
	assert.Equal(t, "From a file.", saved[1].GetRole().GetInstructions())
	assert.Equal(t, smartPreset, saved[1].GetRole().GetPermissionPreset())
	assert.Equal(t, "From stdin.", saved[2].GetRole().GetInstructions())

	count := machine.countCalls()
	for _, args := range [][]string{
		{" "}, {}, {"x", "--model", " "}, {"x", "--instructions", ""}, {"x", "--file", ""}, {"x", "--instructions", "a", "--file", file},
		{"x", "--permissions", "smart", "--permission-mode", "plan"}, {"x", "--permissions", "careful"}, {"x", "--provider", "nothing"},
	} {
		runControl(t, append([]string{"role", "create"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Equal(t, count, machine.countCalls(), "a wrong command line fails before it reaches a machine")
}

func TestRoleEdit(t *testing.T) {
	machine := newFakeMemory()
	machine.roles = testRoles()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	last := func() *leapmuxv1.MemoryRole {
		saved := savedRoles(machine)
		return saved[len(saved)-1].GetRole()
	}
	runControl(t, "role", "edit", "rev1", "--name", "Reviewer", "--effort", "low").Data(t)
	saved := savedRoles(machine)[0]
	assert.Equal(t, reviewerRole, saved.GetRoleId())
	assert.Equal(t, "role-change-1", saved.GetExpectedChangeId())
	want := testRoles()[0].GetRole()
	want.Name, want.Effort = "Reviewer", "low"
	assert.True(t, proto.Equal(want, last()), "everything else stays: %v", last())

	runControl(t, "role", "edit", "rev1", "--unset", "model", "--unset", "permissions", "--unset", "instructions", "--unset", "provider", "--unset", "effort").Data(t)
	assert.True(t, proto.Equal(&leapmuxv1.MemoryRole{Name: "Code reviewer"}, last()), last())
	runControl(t, "role", "edit", "rev1", "--permission-mode", "plan").Data(t)
	assert.Equal(t, "plan", last().GetPermissionMode())
	runControlIn(t, "New text.", "role", "edit", "rev1", "--file", "-", "--json").Data(t)
	assert.Equal(t, "New text.", last().GetInstructions())

	count := machine.countCalls()
	for _, args := range [][]string{
		{}, {"--name", " "}, {"--unset", "name"}, {"--unset", "model", "--model", "x"}, {"--unset", "permissions", "--permission-mode", "plan"}, {"--unset", "instructions", "--file", "-"},
	} {
		runControl(t, append([]string{"role", "edit", "rev1"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Equal(t, count, machine.countCalls())
}

func TestRoleDelete(t *testing.T) {
	machine := newFakeMemory()
	machine.roles, machine.deletedEntries = testRoles(), 3
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	data := runControl(t, "role", "delete", "Code reviewer").Data(t)
	assert.Equal(t, map[string]any{"id": reviewerRole, "name": "Code reviewer", "deleted_entries": float64(3), "running_agents": float64(1)}, data)
	assert.Equal(t, "Deleted the role Code reviewer. LeapMux keeps its 3 entries for 30 days.\n1 running agent has this role, and it loses its memory with its next input.\n",
		runControlText(t, "role", "rm", "rev1").Stdout)
	machine.set(func() { machine.deletedEntries = 0 })
	assert.Equal(t, "Deleted the role Tester.\n", runControlText(t, "role", "rm", "tester").Stdout)
	deletions := called[*leapmuxv1.DeleteMemoryRoleRequest](machine, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure)
	assert.Equal(t, "role-change-2", deletions[2].GetExpectedChangeId())
}

func TestRole_AnAgentReadsButDoesNotChange(t *testing.T) {
	machine := newFakeMemory()
	machine.roles, machine.byAgent = testRoles(), true
	startMemoryTab(t, machine)
	for _, args := range [][]string{{"create", "x"}, {"edit", "rev1", "--name", "x"}, {"delete", "rev1"}} {
		runControl(t, append([]string{"role"}, args...)...).requireFailure(t, cli.CodePermissionDenied)
	}
	runControl(t, "role", "list").Data(t)
	runControl(t, "role", "get", "rev1").Data(t)
	runControl(t, "role", "list", "--hub=https://example.com").requireFailure(t, cli.CodeUsage)
}

// roleAgents is a Worker with agents that have a role.
type roleAgents struct {
	creationPublicationDispatcher
	info     *leapmuxv1.AgentInfo
	settings []*leapmuxv1.AgentSettings
}

func (d *roleAgents) DispatchWith(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch r.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var list leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(r.GetPayload(), &list)
		info := proto.CloneOf(d.info)
		info.Id = list.GetTabIds()[0]
		writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{info}})
	case leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure:
		in := &leapmuxv1.UpdateAgentSettingsRequest{}
		_ = proto.Unmarshal(r.GetPayload(), in)
		d.settings = append(d.settings, in.GetSettings())
		writeProtoResponse(w, &leapmuxv1.UpdateAgentSettingsResponse{})
	default:
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, r, w)
	}
}

func (d *roleAgents) lastOpen(t *testing.T) *leapmuxv1.OpenAgentRequest {
	t.Helper()
	calls := d.recorded()
	require.NotEmpty(t, calls)
	return calls[len(calls)-1].in.(*leapmuxv1.OpenAgentRequest)
}

func newRoleAgents(t *testing.T) (*fakeMemory, *roleAgents) {
	t.Helper()
	machine := newFakeMemory()
	machine.roles = testRoles()
	agents := &roleAgents{info: &leapmuxv1.AgentInfo{
		WorkerId: "worker-A", AgentProvider: codexAgents, WorkingDir: "/src", RoleId: reviewerRole, WithoutWorkspaceMemory: true,
		PermissionPresets: []*leapmuxv1.PermissionPreset{{Kind: smartPreset, Options: map[string]string{"sandbox": "smart"}}, {Kind: bypassPreset, Options: map[string]string{"sandbox": "off"}}},
		OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			{Id: optionids.Model, CurrentValue: "gpt-old"}, {Id: optionids.Effort, CurrentValue: "low"}, {Id: "sandbox", CurrentValue: "read-only"}, {Id: "tier", CurrentValue: "fast"},
		},
	}}
	machine.others = agents
	return machine, agents
}

func TestAgentOpen_WithARole(t *testing.T) {
	machine, agents := newRoleAgents(t)
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	open := func(args ...string) cliOutcome {
		return runControl(t, append([]string{"agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A"}, args...)...)
	}
	open("--role", "code reviewer").Data(t)
	request := agents.lastOpen(t)
	assert.Equal(t, reviewerRole, request.GetRoleId())
	assert.Equal(t, codexAgents, request.GetAgentProvider(), "the provider of the role")
	assert.Empty(t, request.GetOptions(), "the Worker fills the other choices")
	assert.False(t, request.GetWithoutWorkspaceMemory())

	t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "claude")
	open("--role", "rev1").Data(t)
	assert.Equal(t, codexAgents, agents.lastOpen(t).GetAgentProvider(), "the role wins over the provider of the tab")
	open("--role", "tester", "--no-workspace-memory").Data(t)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, agents.lastOpen(t).GetAgentProvider(), "this role has no provider")
	assert.True(t, agents.lastOpen(t).GetWithoutWorkspaceMemory())
	open("--role", "rev1", "--provider", "claude", "--model", "opus").Data(t)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, agents.lastOpen(t).GetAgentProvider(), "a flag wins over the role")
	assert.Equal(t, map[string]string{optionids.Model: "opus"}, agents.lastOpen(t).GetOptions())
	open().Data(t)
	assert.Empty(t, agents.lastOpen(t).GetRoleId())

	count := len(agents.recorded())
	open("--role", "nope").requireFailure(t, cli.CodeNotFound)
	open("--role", " ").requireFailure(t, cli.CodeUsage)
	assert.Len(t, agents.recorded(), count)
}

func TestAgentFork_WithARole(t *testing.T) {
	machine, agents := newRoleAgents(t)
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st
	source := fullTestID("source")
	harness.hub.locateTab = &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabId: source, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	fork := func(args ...string) *leapmuxv1.OpenAgentRequest {
		t.Helper()
		runControl(t, append([]string{"agent", "fork", source}, args...)...).Data(t)
		return agents.lastOpen(t)
	}
	own := map[string]string{optionids.Model: "gpt-old", optionids.Effort: "low", "sandbox": "read-only", "tier": "fast"}

	request := fork()
	assert.Empty(t, request.GetRoleId(), "the Worker gives the role of the source")
	assert.Equal(t, own, request.GetOptions())
	assert.True(t, request.GetWithoutWorkspaceMemory())
	request = fork("--fresh")
	assert.Equal(t, reviewerRole, request.GetRoleId(), "a copy of the settings has no source")
	assert.Equal(t, own, request.GetOptions())

	request = fork("--role", "rev1")
	assert.Equal(t, reviewerRole, request.GetRoleId())
	assert.Equal(t, map[string]string{"tier": "fast"}, request.GetOptions(), "the choices of the role replace the ones of the source")
	assert.Equal(t, map[string]string{"tier": "fast", optionids.Effort: "medium"}, fork("--role", "rev1", "--effort", "medium").GetOptions())
	assert.Equal(t, own, fork("--role", "tester").GetOptions(), "this role chooses nothing")
	agents.info.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	assert.Equal(t, map[string]string{optionids.Model: "gpt-old", optionids.Effort: "low", "tier": "fast"}, fork("--role", "rev1").GetOptions(), "the model of a role belongs to its provider")

	// Without a statement, the Worker takes what the source has. So the empty choice needs a form of its own.
	assert.Nil(t, fork().RoleId)
	for _, args := range [][]string{{"--role", "none"}, {"--role", "none", "--fresh"}} {
		request = fork(args...)
		require.NotNil(t, request.RoleId, "%v", args)
		assert.Empty(t, request.GetRoleId())
	}
	request = fork("--no-workspace-memory=false")
	require.NotNil(t, request.WithoutWorkspaceMemory)
	assert.False(t, request.GetWithoutWorkspaceMemory(), "the flag wins over the source")

	machine.set(func() { machine.roles = machine.roles[1:] })
	assert.Empty(t, fork("--fresh").GetRoleId(), "a role that is gone does not stop the copy")
}

// The switch turns off the memory and not the roles, so an agent can use a role also then.
func TestRole_AnAgentUsesARoleWhileTheMemoryIsOff(t *testing.T) {
	machine, agents := newRoleAgents(t)
	machine.byAgent, machine.state.Enabled = true, false
	agentID := fullTestID("agent")
	startSpawnIPC(t, &recordingHub{
		workers: workerRows("worker-A"),
		layout:  newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab: &leapmuxv1.TabIdent{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
		},
	}, machine)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", agentID)

	f := runControl(t, "memory", "list").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "The shared memory is off", "the entries stay hidden")

	rows := rowsOf(t, runControl(t, "role", "list").Data(t), "roles")
	require.Len(t, rows, 2)
	assert.Equal(t, "Look for races.", rows[0]["instructions"])
	assert.Equal(t, "Look for races.", runControl(t, "role", "get", "Code reviewer").Data(t)["instructions"])
	assert.Equal(t, "Look for races.", runControl(t, "memory", "instructions", "get", "role:rev1").Data(t)["text"])

	runControl(t, "agent", "open", "--dir", "/src", "--role", "tester", "--provider", "codex").Data(t)
	assert.Equal(t, testerRole, agents.lastOpen(t).GetRoleId())
	runControl(t, "agent", "fork", agentID, "--fresh").Data(t)
	assert.Equal(t, reviewerRole, agents.lastOpen(t).GetRoleId())
	assert.Equal(t, "Tester", runControl(t, "agent", "set", agentID, "--role", "tester").Data(t)["role"])
	assert.Equal(t, testerRole, agents.settings[0].GetRoleId())
	assert.Equal(t, "Code reviewer", runControl(t, "agent", "get", agentID).Data(t)["role"])
}

func TestAgentSet_TheRole(t *testing.T) {
	machine, agents := newRoleAgents(t)
	agentID := fullTestID("agent")
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.locateTab = &leapmuxv1.WorkspaceTab{Tab: &leapmuxv1.TabIdent{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: ciWorkspace}

	assert.Equal(t, "Tester", runControl(t, "agent", "set", agentID, "--role", "tester").Data(t)["role"])
	assert.Equal(t, testerRole, agents.settings[0].GetRoleId())
	assert.Equal(t, "none", runControl(t, "agent", "set", agentID, "--role", "none").Data(t)["role"])
	require.NotNil(t, agents.settings[1].RoleId, "an empty role removes it, and an absent one changes nothing")
	assert.Empty(t, agents.settings[1].GetRoleId())
	runControl(t, "agent", "set", agentID, "--effort", "high").Data(t)
	assert.Nil(t, agents.settings[2].RoleId)
	runControl(t, "agent", "set", agentID, "--role", "nope").requireFailure(t, cli.CodeNotFound)
	runControl(t, "agent", "set", agentID, "--role", "").requireFailure(t, cli.CodeUsage)
	runControl(t, "agent", "set", agentID).requireFailure(t, cli.CodeUsage)
	assert.Len(t, agents.settings, 3)
}

func TestAgentGetAndList_ShowTheRole(t *testing.T) {
	machine, agents := newRoleAgents(t)
	agentID := fullTestID("agent")
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").tabOnWorker(agentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
	harness.hub.locateTab = &leapmuxv1.WorkspaceTab{Tab: &leapmuxv1.TabIdent{TabId: agentID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"}

	data := runControl(t, "agent", "get", agentID).Data(t)
	assert.Equal(t, "Code reviewer", data["role"])
	assert.Equal(t, reviewerRole, data["role_id"])
	assert.Equal(t, true, data["without_workspace_memory"])
	rows := rowsOf(t, runControl(t, "agent", "list").Data(t), "agents")
	require.Len(t, rows, 1)
	assert.Equal(t, "Code reviewer", rows[0]["role"])
	assert.Contains(t, runControlText(t, "agent", "list").Stdout, "ROLE")

	machine.set(func() { machine.roles = nil })
	data = runControl(t, "agent", "get", agentID).Data(t)
	assert.Equal(t, reviewerRole, data["role_id"])
	assert.NotContains(t, data, "role", "a deleted role has no name")
	agents.info.RoleId = ""
	assert.NotContains(t, runControlText(t, "agent", "list").Stdout, "ROLE")
}

// "role" alone is the role of the agent in the calling tab.
func TestMemoryLevel_TheRoleOfTheTab(t *testing.T) {
	machine, agents := newRoleAgents(t)
	startMemoryTab(t, machine)
	runControl(t, "memory", "list", "--level", "role").Data(t)
	lists := called[*leapmuxv1.ListMemoryRequest](machine, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure)
	assert.Equal(t, reviewerRole, lists[0].GetLevels()[0].GetRoleId())
	agents.info.RoleId = ""
	f := runControl(t, "memory", "list", "--level", "role").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "the calling tab has no role", f.Message)
}

func TestRoleCompletion(t *testing.T) {
	machine := newFakeMemory()
	machine.roles = testRoles()
	startMemoryTab(t, machine)
	for _, args := range [][]string{{"role", "get", "co"}, {"role", "edit", "Co"}, {"agent", "open", "--role", "c"}, {"agent", "fork", "x", "--role", "C"}, {"agent", "set", "x", "--role", "c"}} {
		out := runTree(t, NewCommand(), "", append([]string{"__complete"}, args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Contains(t, out.Stdout, "Code reviewer\n", "%v", args)
		assert.NotContains(t, out.Stdout, "Tester", "%v", args)
	}
}

// A role can get another name, or a second role can get this one. So the retry states the ID.
func TestAgentOpenRetry_StatesTheIDOfTheRole(t *testing.T) {
	inv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"), "--role", "Reviewer", "--no-workspace-memory")
	retry := formatAgentOpenRetryCmd(inv, "req-1", &launchReplayPlacement{roleID: "role-1", placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1"}})
	assert.Contains(t, retry, " --role id:role-1 ")
	assert.Contains(t, retry, " --no-workspace-memory")
	assert.NotContains(t, formatAgentOpenRetryCmd(captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open")), "req-1", &launchReplayPlacement{}), "--role")

	inv = captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "fork"), "agent-1", "--role", "none", "--no-workspace-memory=false")
	retry = formatAgentForkRetryCmd(inv, "req-1", &launchReplayPlacement{sourceID: "agent-1"})
	assert.Contains(t, retry, " --role none ")
	assert.Contains(t, retry, " --no-workspace-memory=false")
}
