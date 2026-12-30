package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

const (
	reviewerRole = "rev1reviewer"
	testerRole   = "tst2tester00"
	codexAgents  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	claudeAgents = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
)

// testRoles are a role with every choice, and one with none.
func testRoles() []*leapmuxv1.MemoryRoleView {
	return []*leapmuxv1.MemoryRoleView{
		{
			RoleId: reviewerRole, ChangeId: "role-change-1", Entries: 3, RunningAgents: 1,
			AllowedHere: []bool{true},
			Role: &leapmuxv1.MemoryRole{
				Name: "Code reviewer", WhenToUse: "Second opinion on a diff.", Instructions: "Look for races.",
				Agents: []*leapmuxv1.RoleAgent{{
					Provider: codexAgents, Model: "gpt-5.5", Effort: "high",
					Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: bypassPreset},
				}},
			},
		},
		{RoleId: testerRole, ChangeId: "role-change-2", Role: &leapmuxv1.MemoryRole{Name: "Tester"}},
	}
}

func savedRoles(f *fakeMemory) []*leapmuxv1.SaveMemoryRoleRequest {
	return called[*leapmuxv1.SaveMemoryRoleRequest](f, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure)
}

func TestRoleListAndGet(t *testing.T) {
	machine, other := newFakeMemory(), newFakeMemory()
	roles := testRoles()
	roles[0].Role.Agents = append(roles[0].Role.Agents,
		&leapmuxv1.RoleAgent{Provider: claudeAgents, Model: "opus", Workers: []string{"gpu-*"}},
		&leapmuxv1.RoleAgent{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, Model: "2.5-pro"},
	)
	roles[0].AllowedHere = []bool{true, false, true}
	machine.roles, other.roles = roles, roles
	machine.others = &roleAgents{
		providers: []*leapmuxv1.AvailableAgentProvider{
			{Provider: codexAgents, SupportsAdditionalDirs: true},
		},
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine, "worker-B": other}, onlineWorkers("worker-A", "worker-B")...)

	rows := rowsOf(t, runControl(t, "role", "list").Data(t), "roles")
	require.Len(t, rows, 2)
	assert.Equal(t, reviewerRole, rows[0]["id"])
	assert.Equal(t, "Code reviewer", rows[0]["name"])
	assert.Equal(t, "user", rows[0]["origin"])
	assert.Equal(t, "Second opinion on a diff.", rows[0]["when"])
	assert.Equal(t, "Look for races.", rows[0]["instructions"])
	assert.EqualValues(t, 3, rows[0]["entries"])
	assert.Equal(t, "role-change-1", rows[0]["change_id"])
	agents := rowsOf(t, rows[0], "agents")
	require.Len(t, agents, 3)
	assert.Equal(t, map[string]any{
		"number": float64(1), "provider": "codex", "model": "gpt-5.5", "effort": "high", "permissions": "bypass", "can_start": true,
	}, agents[0])
	assert.Equal(t, false, agents[1]["can_start"])
	assert.EqualValues(t, 2, agents[1]["number"])
	assert.Contains(t, agents[1]["reason"], "not allowed on mac-mini")
	assert.Equal(t, false, agents[2]["can_start"])
	assert.EqualValues(t, 3, agents[2]["number"])
	assert.Contains(t, agents[2]["reason"], "not installed on mac-mini")
	assert.Empty(t, rows[1]["agents"], "the second role has no agents")

	text := runControlText(t, "role", "ls").Stdout
	assert.NotContains(t, text, "unspecified")
	assert.Regexp(t, `ID +NAME +AGENTS +WHEN TO USE +ENTRIES +ORIGIN`, text)
	assert.Contains(t, text, "codex, claude-code, antigravity-cli")
	assert.Contains(t, text, "Second opinion on a diff.")
	assert.Equal(t, reviewerRole+"\n"+testerRole+"\n", runControlText(t, "role", "list", "-q").Stdout)

	for _, handle := range []string{"Code reviewer", "code REVIEWER", reviewerRole, "rev1", "id:rev1"} {
		data := runControl(t, "role", "get", handle).Data(t)
		assert.Equal(t, reviewerRole, data["id"], handle)
		assert.EqualValues(t, 2, data["running_agents"], "on every online machine")
	}
	gotText := runControlText(t, "role", "get", "rev1").Stdout
	assert.Contains(t, gotText, "Code reviewer\nid: "+reviewerRole+"\norigin: user\nwhen: Second opinion on a diff.\nentries: 3\nrunning agents: 2\nagents:\n")
	assert.Contains(t, gotText, "1. codex (gpt-5.5, effort high, permissions bypass)")
	assert.Contains(t, gotText, "2. claude-code (opus, workers gpu-*) — cannot start: not allowed on mac-mini")
	assert.Contains(t, gotText, "3. antigravity-cli (2.5-pro) — cannot start:")
	assert.Contains(t, gotText, "\n\nLook for races.\n")

	// `role get --agents` prints the YAML agent list that `role create --agents -` reads back identically.
	yamlOut := runControlText(t, "role", "get", "rev1", "--agents")
	require.Equal(t, cli.ExitOK, yamlOut.Code, yamlOut.Stderr)
	runControlIn(t, yamlOut.Stdout, "role", "create", "Cloned", "--agents", "-", "--json").Data(t)
	cloned := savedRoles(machine)[0].GetRole()
	require.Len(t, cloned.GetAgents(), 3)
	for i := range cloned.GetAgents() {
		assert.True(t, proto.Equal(roles[0].GetRole().GetAgents()[i], cloned.GetAgents()[i]))
	}

	f := runControl(t, "role", "get", "nope").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Hints[0], "leapmux role list")
}

func TestRoleCreate(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	data := runControl(t, "role", "create", " On call ", "--when", "Production alerts.", "--instructions", "Watch the alarms.", "--provider", "claude", "--model", "opus", "--effort", "high", "--permission-mode", "acceptEdits").Data(t)
	assert.Equal(t, "On call", data["name"])
	assert.Equal(t, "Production alerts.", data["when"])
	agents := rowsOf(t, data, "agents")
	require.Len(t, agents, 1)
	assert.Equal(t, "acceptEdits", agents[0]["permission_mode"])
	saved := savedRoles(machine)
	require.Len(t, saved, 1)
	assert.Equal(t, data["id"], saved[0].GetRoleId())
	assert.Empty(t, saved[0].GetExpectedChangeId())
	assert.True(t, proto.Equal(&leapmuxv1.MemoryRole{
		Name: "On call", WhenToUse: "Production alerts.", Instructions: "Watch the alarms.",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: claudeAgents, Model: "opus", Effort: "high",
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "acceptEdits"},
		}},
	}, saved[0].GetRole()), saved[0])

	file := filepath.Join(t.TempDir(), "role.md")
	require.NoError(t, os.WriteFile(file, []byte("From a file."), 0o600))
	agentsFile := filepath.Join(t.TempDir(), "agents.yaml")
	require.NoError(t, os.WriteFile(agentsFile, []byte("- provider: codex\n  model: gpt-6\n  options:\n    service_tier: fast\n- provider: claude\n  permissions: smart\n"), 0o600))

	runControl(t, "role", "new", "Tester", "--file", file, "--permissions", "smart").Data(t)
	runControlIn(t, "From stdin.", "role", "create", "Third", "--file", "-", "--json").Data(t)
	runControl(t, "role", "create", "Multi", "--agents", agentsFile).Data(t)
	runControlIn(t, "- provider: antigravity\n  systems: [linux]\n", "role", "create", "FromStdinAgents", "--agents", "-", "--json").Data(t)

	saved = savedRoles(machine)
	assert.Equal(t, "From a file.", saved[1].GetRole().GetInstructions())
	assert.Equal(t, smartPreset, saved[1].GetRole().GetAgents()[0].GetPermissionPreset())
	assert.Equal(t, "From stdin.", saved[2].GetRole().GetInstructions())
	require.Len(t, saved[3].GetRole().GetAgents(), 2)
	assert.Equal(t, map[string]string{"service_tier": "fast"}, saved[3].GetRole().GetAgents()[0].GetOptions())
	assert.Equal(t, smartPreset, saved[3].GetRole().GetAgents()[1].GetPermissionPreset())
	require.Len(t, saved[4].GetRole().GetAgents(), 1)
	assert.Equal(t, []string{"linux"}, saved[4].GetRole().GetAgents()[0].GetSystems())

	count := machine.countCalls()
	for _, args := range [][]string{
		{" "}, {}, {"x", "--when", " "}, {"x", "--model", " "}, {"x", "--instructions", ""}, {"x", "--file", ""},
		{"x", "--agents", ""}, {"x", "--instructions", "a", "--file", file},
		{"x", "--permissions", "smart", "--permission-mode", "plan"}, {"x", "--permissions", "careful"}, {"x", "--provider", "nothing"},
		{"x", "--agents", agentsFile, "--provider", "codex"}, {"x", "--agents", agentsFile, "--model", "gpt-6"},
		{"x", "--file", "-", "--agents", "-"},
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
	runControl(t, "role", "edit", "rev1", "--name", "Reviewer", "--when", "Any plan review.", "--effort", "low").Data(t)
	saved := savedRoles(machine)[0]
	assert.Equal(t, reviewerRole, saved.GetRoleId())
	assert.Equal(t, "role-change-1", saved.GetExpectedChangeId())
	want := testRoles()[0].GetRole()
	want.Name, want.WhenToUse, want.Agents[0].Effort = "Reviewer", "Any plan review.", "low"
	assert.True(t, proto.Equal(want, last()), "everything else stays: %v", last())

	runControl(t, "role", "edit", "rev1", "--unset", "when", "--unset", "model", "--unset", "permissions", "--unset", "instructions", "--unset", "provider", "--unset", "effort").Data(t)
	assert.True(t, proto.Equal(&leapmuxv1.MemoryRole{Name: "Code reviewer"}, last()), "empty agent is dropped: %v", last())
	runControl(t, "role", "edit", "rev1", "--permission-mode", "plan").Data(t)
	assert.Equal(t, "plan", last().GetAgents()[0].GetPermissionMode())
	runControlIn(t, "New text.", "role", "edit", "rev1", "--file", "-", "--json").Data(t)
	assert.Equal(t, "New text.", last().GetInstructions())
	runControl(t, "role", "edit", "rev1", "--unset", "agents").Data(t)
	assert.Empty(t, last().GetAgents())

	// On a multi-agent role, single-agent flags and single-agent --unset are refused with a hint at --agents.
	machine.set(func() {
		machine.roles[0].Role.Agents = []*leapmuxv1.RoleAgent{
			{Provider: codexAgents, Model: "gpt-6"},
			{Provider: claudeAgents, Model: "opus"},
		}
	})
	for _, args := range [][]string{{"--model", "gpt-7"}, {"--provider", "codex"}, {"--unset", "model"}, {"--unset", "permissions"}} {
		f := runControl(t, append([]string{"role", "edit", "rev1"}, args...)...).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, strings.Join(f.Hints, " "), "--agents")
	}
	// Replacing or clearing the whole list works on a multi-agent role.
	runControlIn(t, "- provider: claude\n  model: sonnet\n", "role", "edit", "rev1", "--agents", "-", "--json").Data(t)
	require.Len(t, last().GetAgents(), 1)
	assert.Equal(t, "sonnet", last().GetAgents()[0].GetModel())
	runControl(t, "role", "edit", "rev1", "--unset", "agents").Data(t)
	assert.Empty(t, last().GetAgents())

	count := machine.countCalls()
	for _, args := range [][]string{
		{}, {"--name", " "}, {"--when", " "}, {"--unset", "name"},
		{"--unset", "when", "--when", "x"}, {"--unset", "agents", "--agents", "-"}, {"--unset", "agents", "--model", "x"},
		{"--unset", "model", "--model", "x"}, {"--unset", "permissions", "--permission-mode", "plan"}, {"--unset", "instructions", "--file", "-"},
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

func TestRole_AgentChangesApplyImmediately(t *testing.T) {
	machine := newFakeMemory()
	machine.roles, machine.byAgent = testRoles(), true
	hub := &recordingHub{
		workers: workerRows("worker-A", "worker-B"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:      &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"},
			TileId:   "root-1",
			WorkerId: "worker-A", WorkspaceId: "ws-1",
		},
	}
	startSpawnIPC(t, hub, machine)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	t.Setenv("LEAPMUX_CONTROL_TAB_TYPE", "agent")
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")

	// Agents can read roles and create, edit, and delete roles immediately.
	runControl(t, "role", "list").Data(t)
	runControl(t, "role", "get", "rev1").Data(t)
	runControl(t, "role", "list", "--hub=https://example.com").requireFailure(t, cli.CodeUsage)

	created := runControl(t, "role", "create", "Release helper", "--when", "Release prep").Data(t)
	assert.Equal(t, "Release helper", created["name"])
	saved := savedRoles(machine)
	require.Len(t, saved, 1)
	assert.Equal(t, "Release prep", saved[0].GetRole().GetWhenToUse())

	edited := runControl(t, "role", "edit", "rev1", "--when", "Updated when").Data(t)
	assert.Equal(t, "Updated when", edited["when"])

	deleted := runControl(t, "role", "delete", "rev1").Data(t)
	assert.Equal(t, reviewerRole, deleted["id"])
	dels := called[*leapmuxv1.DeleteMemoryRoleRequest](machine, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure)
	require.Len(t, dels, 1)

	// Works even when Shared Memory is off.
	machine.set(func() { machine.state.Enabled = false })
	offRes := runControl(t, "role", "create", "Offline helper").Data(t)
	assert.Equal(t, "Offline helper", offRes["name"])
}

func TestRole_ListDeletedAndRestore(t *testing.T) {
	machine := newFakeMemory()
	machine.roles = testRoles()
	machine.deletedRoles = []*leapmuxv1.MemoryRoleView{{
		RoleId:   "del1oncall00",
		Revision: 3,
		ChangeId: "del-chg-3",
		Deleted:  true,
		Entries:  4,
		Role:     &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Watch alerts."},
	}}
	machine.restoreRoleResp = &leapmuxv1.RestoreMemoryRoleResponse{
		Role:            &leapmuxv1.MemoryRoleView{RoleId: "del1oncall00", ChangeId: "res-chg-4", Role: &leapmuxv1.MemoryRole{Name: "On call"}},
		RestoredEntries: 3,
		SkippedEntries:  1,
	}
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// Default role list hides STATE column and excludes deleted roles.
	plainTable := runControlText(t, "role", "list").Stdout
	assert.NotContains(t, plainTable, "STATE")
	assert.NotContains(t, plainTable, "On call")

	// --deleted includes deleted roles and shows STATE column.
	delList := rowsOf(t, runControl(t, "role", "list", "--deleted").Data(t), "roles")
	require.Len(t, delList, 3)
	assert.Equal(t, true, delList[2]["deleted"])
	assert.Equal(t, "deleted", delList[2]["state"])
	assert.Contains(t, runControlText(t, "role", "list", "--deleted").Stdout, "STATE")

	// role restore restores deleted role and reports restored + skipped entry counts.
	text := runControlText(t, "role", "restore", "On call").Stdout
	assert.Equal(t, "Restored role “On call” and 3 entries. 1 entry already restored or moved elsewhere was left untouched.\n", text)
	data := runControl(t, "role", "restore", "del1", "--version", "2").Data(t)
	assert.Equal(t, "del1oncall00", data["id"])
	assert.EqualValues(t, 3, data["restored_entries"])
	assert.EqualValues(t, 1, data["skipped_entries"])

	restores := called[*leapmuxv1.RestoreMemoryRoleRequest](machine, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure)
	require.Len(t, restores, 2)
	assert.Equal(t, "del1oncall00", restores[0].GetRoleId())
	assert.Equal(t, uint32(0), restores[0].GetVersion())
	assert.Equal(t, uint32(2), restores[1].GetVersion())

	// Unknown role and --version 0 errors.
	runControl(t, "role", "restore", "nobody").requireFailure(t, cli.CodeNotFound)
	runControl(t, "role", "restore", "On call", "--version", "0").requireFailure(t, cli.CodeUsage)
}

// roleAgents is a Worker with agents that have a role.
type roleAgents struct {
	creationPublicationDispatcher
	workerID   string
	info       *leapmuxv1.AgentInfo
	providers  []*leapmuxv1.AvailableAgentProvider
	openAgent  *leapmuxv1.AgentInfo
	openPreset leapmuxv1.PermissionPresetKind
	settings   []*leapmuxv1.AgentSettings
}

func (d *roleAgents) DispatchWith(ctx context.Context, caller channel.Caller, r *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	switch r.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
		if d.providers != nil {
			writeProtoResponse(w, &leapmuxv1.ListAvailableProvidersResponse{Providers: d.providers})
			return
		}
		d.creationPublicationDispatcher.DispatchWith(ctx, caller, r, w)
	case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
		if d.openAgent == nil && d.workerID == "" {
			d.creationPublicationDispatcher.DispatchWith(ctx, caller, r, w)
			return
		}
		req := &leapmuxv1.OpenAgentRequest{}
		if err := proto.Unmarshal(r.GetPayload(), req); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.calls = append(d.calls, recordedWorkerCall{method: r.GetMethod(), in: req})
		d.mu.Unlock()
		if d.failOpen {
			_ = w.SendError(int32(codes.Unavailable), "publication outcome remains unknown")
			return
		}
		creation := req.GetCreation()
		wid := d.workerID
		if wid == "" {
			wid = "worker-A"
		}
		agent := &leapmuxv1.AgentInfo{Id: creation.GetTabId(), WorkerId: wid}
		if d.openAgent != nil {
			agent = proto.CloneOf(d.openAgent)
			agent.Id = creation.GetTabId()
			agent.WorkerId = wid
		}
		attentionMode := creation.GetAttentionMode()
		if attentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
			attentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
		}
		pub := &leapmuxv1.PublishedTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: creation.GetTabId()},
			WorkspaceId: creation.GetPlacement().GetWorkspaceId(), TileId: "root-1", Position: "hub-rank",
			ParentTabId: creation.GetPlacement().GetParentTabId(), AttentionMode: attentionMode,
		}
		payload, _ := proto.Marshal(&leapmuxv1.OpenAgentResponse{Agent: agent, Publication: pub, PermissionPreset: d.openPreset})
		_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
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
	machine.roles = append(machine.roles, &leapmuxv1.MemoryRoleView{
		RoleId: "perm3only000", ChangeId: "role-change-3",
		Role: &leapmuxv1.MemoryRole{
			Name: "Smart only",
			Agents: []*leapmuxv1.RoleAgent{{
				Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: smartPreset},
			}},
		},
	})
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	open := func(args ...string) cliOutcome {
		return runControl(t, append([]string{"agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A"}, args...)...)
	}
	open("--role", "code reviewer").Data(t)
	request := agents.lastOpen(t)
	assert.Equal(t, reviewerRole, request.GetLaunch().GetRoleId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, request.GetLaunch().GetAgentProvider(), "the role has a provider, so the CLI leaves it open for the Worker")
	assert.Empty(t, request.GetLaunch().GetOptions(), "the Worker fills the other choices")
	assert.False(t, request.GetLaunch().GetWithoutWorkspaceMemory())

	t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "codex")
	open("--role", "rev1").Data(t)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, agents.lastOpen(t).GetLaunch().GetAgentProvider(), "the role wins over the provider of the tab")
	open("--role", "tester", "--no-workspace-memory").Data(t)
	assert.Equal(t, codexAgents, agents.lastOpen(t).GetLaunch().GetAgentProvider(), "a role with no agent uses the tab provider")
	assert.True(t, agents.lastOpen(t).GetLaunch().GetWithoutWorkspaceMemory())
	open("--role", "Smart only").Data(t)
	assert.Equal(t, codexAgents, agents.lastOpen(t).GetLaunch().GetAgentProvider(), "a role with only permissions uses the tab provider")
	open("--role", "rev1", "--provider", "claude", "--model", "opus").Data(t)
	assert.Equal(t, claudeAgents, agents.lastOpen(t).GetLaunch().GetAgentProvider(), "a flag wins over the role")
	assert.Equal(t, map[string]string{optionids.Model: "opus"}, agents.lastOpen(t).GetLaunch().GetOptions())
	open().Data(t)
	assert.Empty(t, agents.lastOpen(t).GetLaunch().GetRoleId())

	count := len(agents.recorded())
	open("--role", "nope").requireFailure(t, cli.CodeNotFound)
	open("--role", " ").requireFailure(t, cli.CodeUsage)
	assert.Len(t, agents.recorded(), count)
}

func TestAgentOpen_RoleAgentFlag(t *testing.T) {
	machine, agents := newRoleAgents(t)
	second := &leapmuxv1.RoleAgent{Provider: claudeAgents, Model: "opus", Effort: "medium"}
	third := &leapmuxv1.RoleAgent{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, Model: "2.5-pro"}
	machine.roles[0].Role.Agents = append(machine.roles[0].Role.Agents, second, third)
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st
	open := func(args ...string) cliOutcome {
		return runControl(t, append([]string{"agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A"}, args...)...)
	}

	open("--role", "rev1", "--role-agent", "2").Data(t)
	req := agents.lastOpen(t)
	assert.Equal(t, reviewerRole, req.GetLaunch().GetRoleId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, req.GetLaunch().GetAgentProvider())
	assert.True(t, proto.Equal(second, req.GetRoleAgent()), "sends the second agent: %v", req.GetRoleAgent())

	count := len(agents.recorded())
	open("--role", "rev1", "--role-agent", "0").requireFailure(t, cli.CodeUsage)
	open("--role", "rev1", "--role-agent", "4").requireFailure(t, cli.CodeUsage)
	open("--role-agent", "1").requireFailure(t, cli.CodeUsage)
	open("--role", "none", "--role-agent", "1").requireFailure(t, cli.CodeUsage)
	open("--role", "rev1", "--role-agent", "2", "--provider", "claude").requireFailure(t, cli.CodeUsage)
	assert.Len(t, agents.recorded(), count)
}

func TestAgentOpen_OnlyWorkerSelectsMachine(t *testing.T) {
	macMem, macAgents := newRoleAgents(t)
	gpuMem, gpuAgents := newRoleAgents(t)
	macMem.name, gpuMem.name = "mac-mini", "gpu-box"
	macAgents.workerID, gpuAgents.workerID = "worker-A", "worker-B"
	macMem.sshHosts = []*leapmuxv1.SshHost{{
		Id:       "ssh-mac",
		WorkerId: "worker-A",
		Config:   &leapmuxv1.SshHostConfig{Target: "mac-ssh"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}}

	gpuRole := &leapmuxv1.MemoryRoleView{
		RoleId: "gpu0role0000", ChangeId: "c-gpu", OnlyWorker: "gpu-box",
		Role: &leapmuxv1.MemoryRole{Name: "GPU runner", Agents: []*leapmuxv1.RoleAgent{{Provider: codexAgents, Workers: []string{"gpu-box"}}}},
	}
	missingRole := &leapmuxv1.MemoryRoleView{
		RoleId: "missrole0000", ChangeId: "c-miss", OnlyWorker: "nowhere-box",
		Role: &leapmuxv1.MemoryRole{Name: "Lost runner", Agents: []*leapmuxv1.RoleAgent{{Provider: codexAgents, Workers: []string{"nowhere-box"}}}},
	}
	macMem.roles = append(macMem.roles, gpuRole, missingRole)
	gpuMem.roles = append(gpuMem.roles, gpuRole, missingRole)

	harness := startLocalMemory(t, map[string]*fakeMemory{"worker-A": macMem, "worker-B": gpuMem}, onlineWorkers("worker-A", "worker-B")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st

	// Without --worker, only_worker sends the launch to gpu-box (worker-B).
	res := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--role", "GPU runner").Data(t)
	assert.Equal(t, "worker-B", res["worker_id"])
	assert.Len(t, gpuAgents.recorded(), 1)
	assert.Empty(t, macAgents.recorded())

	// Without --dir outside a tab, only_worker applies explicit-worker folder rules and leaves working_dir empty.
	res = runControl(t, "agent", "open", "--workspace", ciWorkspace, "--role", "GPU runner").Data(t)
	assert.Equal(t, "worker-B", res["worker_id"])
	assert.Empty(t, gpuAgents.lastOpen(t).GetLaunch().GetWorkingDir(), "only_worker must not leak local cwd to the target Worker")
	assert.Len(t, gpuAgents.recorded(), 2)
	assert.Empty(t, macAgents.recorded())

	// Also from a tab on worker-A: only_worker still directs the call to worker-B.
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", "worker-A")
	res = runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--role", "GPU runner").Data(t)
	assert.Equal(t, "worker-B", res["worker_id"])
	assert.Len(t, gpuAgents.recorded(), 3)
	assert.Empty(t, macAgents.recorded())

	// Explicit --worker wins over only_worker.
	res = runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "GPU runner").Data(t)
	assert.Equal(t, "worker-A", res["worker_id"])
	assert.Len(t, macAgents.recorded(), 1)

	// Explicit --ssh wins over only_worker.
	res = runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--ssh", "mac-ssh", "--role", "GPU runner").Data(t)
	assert.Equal(t, "worker-A", res["worker_id"])
	assert.Len(t, macAgents.recorded(), 2)
	assert.Len(t, gpuAgents.recorded(), 3)

	// When no Worker matches only_worker, the error says that the role allows only this one.
	f := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--role", "Lost runner").requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, f.Message, `role "Lost runner" allows only Worker "nowhere-box"`)
}

func TestAgentOpen_RoleStartNoteAndJSON(t *testing.T) {
	machine, agents := newRoleAgents(t)
	machine.name = "mac-mini"
	agents.workerID = "worker-A"
	agents.openPreset = smartPreset
	agents.openAgent = &leapmuxv1.AgentInfo{
		AgentProvider: codexAgents,
		PermissionPresets: []*leapmuxv1.PermissionPreset{
			{Kind: smartPreset, Options: map[string]string{"sandbox": "smart"}},
			{Kind: bypassPreset, Options: map[string]string{"sandbox": "off", "permission_profile": "full-access"}},
		},
		OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			{Id: optionids.Model, CurrentValue: "gpt-6.2"},
			{Id: optionids.Effort, CurrentValue: "xhigh"},
			{Id: "sandbox", CurrentValue: "smart", DefaultValue: "read-only"},
			{Id: "service_tier", CurrentValue: "fast", DefaultValue: "standard"},
			{Id: "unchanged_opt", CurrentValue: "auto", DefaultValue: "auto"},
			{Id: "unreported_opt", CurrentValue: ""},
		},
	}
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st

	wantNote := `Started "Code reviewer" as Codex on mac-mini: gpt-6.2, effort xhigh, permissions smart, options service_tier`

	// Text format: note on stderr.
	textOut := runControlText(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "rev1")
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Equal(t, wantNote+"\n", textOut.Stderr)

	// JSON format: note on stderr, role object in JSON.
	jsonOut := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "rev1")
	assert.Equal(t, wantNote+"\n", jsonOut.Stderr)
	data := jsonOut.Data(t)
	assert.Equal(t, map[string]any{
		"name":        "Code reviewer",
		"origin":      "user",
		"provider":    "codex",
		"model":       "gpt-6.2",
		"effort":      "xhigh",
		"permissions": "smart",
		"options":     []any{"service_tier"},
		"worker":      "mac-mini",
	}, data["role"])

	// Quiet format (-q): note still on stderr.
	quietOut := runControlText(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "rev1", "-q")
	require.Equal(t, cli.ExitOK, quietOut.Code, quietOut.Stderr)
	assert.Equal(t, wantNote+"\n", quietOut.Stderr)

	// Without a preset: permission_mode shows as permissions, and permission_profile shows with its value.
	agents.openPreset = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	agents.openAgent.OptionGroups = []*leapmuxv1.AvailableOptionGroup{
		{Id: optionids.Model, CurrentValue: "gpt-6.2"},
		{Id: optionids.PermissionMode, CurrentValue: "plan"},
		{Id: "permission_profile", CurrentValue: "full-access", DefaultValue: "default"},
		{Id: "service_tier", CurrentValue: "fast", DefaultValue: "standard"},
	}
	noPresetOut := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "rev1")
	assert.Equal(t, `Started "Code reviewer" as Codex on mac-mini: gpt-6.2, permissions plan, options permission_profile=full-access, service_tier`+"\n", noPresetOut.Stderr)
	assert.Equal(t, map[string]any{
		"name":        "Code reviewer",
		"origin":      "user",
		"provider":    "codex",
		"model":       "gpt-6.2",
		"permissions": "plan",
		"options":     []any{"permission_profile=full-access", "service_tier"},
		"worker":      "mac-mini",
	}, noPresetOut.Data(t)["role"])

	// A start that fails prints no note.
	agents.failOpen = true
	failOut := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "rev1")
	failOut.requireFailure(t, cli.CodeUnavailable)
	assert.NotContains(t, failOut.Stderr, "Started ")
}

func TestAgentFork_WithARole(t *testing.T) {
	machine, agents := newRoleAgents(t)
	agents.info.PermissionPresets = []*leapmuxv1.PermissionPreset{
		{Kind: smartPreset, Options: map[string]string{"sandbox": "smart", "permission_profile": "smart"}},
		{Kind: bypassPreset, Options: map[string]string{"sandbox": "off", "permission_profile": "full-access"}},
	}
	agents.info.OptionGroups = append(agents.info.OptionGroups,
		&leapmuxv1.AvailableOptionGroup{Id: optionids.PermissionMode, CurrentValue: "acceptEdits"},
		&leapmuxv1.AvailableOptionGroup{Id: "permission_profile", CurrentValue: "workspace-write"},
	)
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
	own := map[string]string{
		optionids.Model: "gpt-old", optionids.Effort: "low", optionids.PermissionMode: "acceptEdits",
		"sandbox": "read-only", "permission_profile": "workspace-write", "tier": "fast",
	}

	request := fork()
	assert.Empty(t, request.GetLaunch().GetRoleId(), "the Worker gives the role of the source")
	assert.Nil(t, request.GetRoleAgent())
	assert.Equal(t, own, request.GetLaunch().GetOptions())
	assert.True(t, request.GetLaunch().GetWithoutWorkspaceMemory())

	// --fresh without --role sends an empty role_agent alongside the source's role.
	request = fork("--fresh")
	assert.Equal(t, reviewerRole, request.GetLaunch().GetRoleId(), "a copy of the settings has no source")
	require.NotNil(t, request.RoleAgent, "--fresh without --role sends an empty role_agent")
	assert.True(t, proto.Equal(&leapmuxv1.RoleAgent{}, request.GetRoleAgent()))
	assert.Equal(t, own, request.GetLaunch().GetOptions())

	// Multi-agent role: Claude first, Codex second (with options.tier); Codex agent strips its options and all permission options.
	machine.set(func() {
		machine.roles = append(machine.roles,
			&leapmuxv1.MemoryRoleView{
				RoleId: "multi1000000", ChangeId: "c-multi", AllowedHere: []bool{true, true},
				Role: &leapmuxv1.MemoryRole{
					Name: "Multi",
					Agents: []*leapmuxv1.RoleAgent{
						{Provider: claudeAgents, Model: "opus"},
						{Provider: codexAgents, Model: "gpt-6", Options: map[string]string{"tier": "priority"}, Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "plan"}},
					},
				},
			},
			&leapmuxv1.MemoryRoleView{
				RoleId: "prof10000000", ChangeId: "c-prof", AllowedHere: []bool{true},
				Role: &leapmuxv1.MemoryRole{
					Name:   "ProfileOnly",
					Agents: []*leapmuxv1.RoleAgent{{Provider: codexAgents, Options: map[string]string{"permission_profile": "full-access"}}},
				},
			},
			&leapmuxv1.MemoryRoleView{
				RoleId: "any100000000", ChangeId: "c-any", AllowedHere: []bool{true},
				Role: &leapmuxv1.MemoryRole{
					Name:   "AnyProvider",
					Agents: []*leapmuxv1.RoleAgent{{Model: "any-model"}},
				},
			},
			&leapmuxv1.MemoryRoleView{
				RoleId: "skip10000000", ChangeId: "c-skip", AllowedHere: []bool{false, true},
				Role: &leapmuxv1.MemoryRole{
					Name: "SkipFirst",
					Agents: []*leapmuxv1.RoleAgent{
						{Provider: codexAgents, Model: "gpu-only-model"},
						{Provider: codexAgents, Effort: "xhigh"},
					},
				},
			},
		)
	})
	assert.Equal(t, map[string]string{optionids.Effort: "low"}, fork("--role", "Multi").GetLaunch().GetOptions(), "strips Codex model, tier, and every permission option")
	assert.Equal(t, map[string]string{optionids.Model: "gpt-old", optionids.Effort: "low", "tier": "fast"}, fork("--role", "ProfileOnly").GetLaunch().GetOptions(), "permission_profile alone strips all permission options")
	assert.Equal(t, map[string]string{optionids.Effort: "low", optionids.PermissionMode: "acceptEdits", "sandbox": "read-only", "permission_profile": "workspace-write", "tier": "fast"}, fork("--role", "AnyProvider").GetLaunch().GetOptions(), "agent without provider counts")
	assert.Equal(t, map[string]string{optionids.Model: "gpt-old", optionids.PermissionMode: "acceptEdits", "sandbox": "read-only", "permission_profile": "workspace-write", "tier": "fast"}, fork("--role", "SkipFirst").GetLaunch().GetOptions(), "first disallowed agent is skipped, second counts")

	request = fork("--role", "rev1")
	assert.Equal(t, reviewerRole, request.GetLaunch().GetRoleId())
	assert.Equal(t, map[string]string{"tier": "fast"}, request.GetLaunch().GetOptions(), "the choices of the role replace the ones of the source")
	assert.Equal(t, map[string]string{"tier": "fast", optionids.Effort: "medium"}, fork("--role", "rev1", "--effort", "medium").GetLaunch().GetOptions())
	assert.Equal(t, own, fork("--role", "tester").GetLaunch().GetOptions(), "this role chooses nothing")

	agents.info.AgentProvider = claudeAgents
	assert.Equal(t, own, fork("--role", "rev1").GetLaunch().GetOptions(), "a role without an agent of this provider keeps every option of the source")

	// Without a statement, the Worker takes what the source has. So the empty choice needs a form of its own.
	assert.Nil(t, fork().Launch.RoleId)
	for _, args := range [][]string{{"--role", "none"}, {"--role", "none", "--fresh"}} {
		request = fork(args...)
		require.NotNil(t, request.Launch.RoleId, "%v", args)
		assert.Empty(t, request.GetLaunch().GetRoleId())
	}
	request = fork("--no-workspace-memory=false")
	require.NotNil(t, request.Launch.WithoutWorkspaceMemory)
	assert.False(t, request.GetLaunch().GetWithoutWorkspaceMemory(), "the flag wins over the source")

	machine.set(func() { machine.roles = machine.roles[1:] })
	assert.Empty(t, fork("--fresh").GetLaunch().GetRoleId(), "a role that is gone does not stop the copy")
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
	assert.Equal(t, testerRole, agents.lastOpen(t).GetLaunch().GetRoleId())
	runControl(t, "agent", "fork", agentID, "--fresh").Data(t)
	assert.Equal(t, reviewerRole, agents.lastOpen(t).GetLaunch().GetRoleId())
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
	out := runTree(t, NewCommand(), "", "__complete", "agent", "open", "--role", "Code reviewer", "--role-agent", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "1\tcodex (gpt-5.5)\n")
}

func TestRoleCompletion_RemoteDirNotLeaked(t *testing.T) {
	// Opening two post-quantum channels on a loaded runner can exceed the interactive 750ms shell completion budget.
	previous := completionTimeoutContext
	completionTimeoutContext = func(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithTimeout(parent, time.Minute)
	}
	defer func() { completionTimeoutContext = previous }()

	macMem := newFakeMemory()
	gpuMem := newFakeMemory()
	macMem.name, gpuMem.name = "mac-mini", "gpu-box"
	macMem.roles, gpuMem.roles = testRoles(), testRoles()
	macMem.sshHosts = []*leapmuxv1.SshHost{{
		Id:       "ssh-gpu",
		WorkerId: "worker-B",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-ssh"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}}
	startLocalMemory(t, map[string]*fakeMemory{"worker-A": macMem, "worker-B": gpuMem}, onlineWorkers("worker-A", "worker-B")...)

	// Inside a tab on worker-A, completing with --ssh targets worker-B and must send an empty directory.
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/local/repo")

	out := runTree(t, NewCommand(), "", "__complete", "agent", "open", "--ssh", "gpu-ssh", "--role", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "Code reviewer\n")
	reqs := called[*leapmuxv1.ListMemoryRolesRequest](gpuMem, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
	require.Len(t, reqs, 1)
	assert.Empty(t, reqs[0].GetDirectory(), "--ssh must not leak local tab directory or cwd")

	out = runTree(t, NewCommand(), "", "__complete", "agent", "open", "--ssh", "gpu-ssh", "--role", "Code reviewer", "--role-agent", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "1\tcodex (gpt-5.5)\n")
	reqs = called[*leapmuxv1.ListMemoryRolesRequest](gpuMem, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
	require.Len(t, reqs, 2)
	assert.Empty(t, reqs[1].GetDirectory(), "--role-agent completion with --ssh must not leak local directory")

	// Explicit --dir still passes through when targeting an SSH host.
	out = runTree(t, NewCommand(), "", "__complete", "agent", "open", "--ssh", "gpu-ssh", "--dir", "/remote/repo", "--role", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	reqs = called[*leapmuxv1.ListMemoryRolesRequest](gpuMem, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
	require.Len(t, reqs, 3)
	assert.Equal(t, "/remote/repo", reqs[2].GetDirectory())

	// Saved context worker outside a tab must not leak local os.Getwd().
	t.Setenv(controlenv.WorkerIDVariable, "")
	t.Setenv(controlenv.WorkingDirVariable, "")
	require.NoError(t, control.SaveContext(control.ContextConfig{Worker: "worker-B"}))
	t.Cleanup(func() { _ = control.ClearContext() })

	out = runTree(t, NewCommand(), "", "__complete", "agent", "open", "--role", "")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	reqs = called[*leapmuxv1.ListMemoryRolesRequest](gpuMem, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
	require.Len(t, reqs, 4)
	assert.Empty(t, reqs[3].GetDirectory(), "saved context Worker must not leak local cwd")

	// Remote HTTP Hub outside a tab must not leak local os.Getwd().
	t.Run("remote hub", func(t *testing.T) {
		remoteMem := newFakeMemory()
		remoteMem.roles = testRoles()
		startMemory(t, map[string]*fakeMemory{"worker-R": remoteMem}, onlineWorkers("worker-R")...)

		out := runTree(t, NewCommand(), "", "__complete", "agent", "open", "--role", "")
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Contains(t, out.Stdout, "Code reviewer\n")
		remoteReqs := called[*leapmuxv1.ListMemoryRolesRequest](remoteMem, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
		require.Len(t, remoteReqs, 1)
		assert.Empty(t, remoteReqs[0].GetDirectory(), "remote Hub must not leak local cwd")
	})
}

// A role can get another name, or a second role can get this one. So the retry states the ID,
// and --role-agent without provider or list values; a changed list fails the replay hash check.
func TestAgentOpenRetry_StatesTheIDOfTheRole(t *testing.T) {
	inv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"), "--role", "Reviewer", "--role-agent", "2", "--no-workspace-memory")
	retry := formatAgentOpenRetryCmd(inv, "req-1", &launchReplayPlacement{roleID: "role-1", placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1"}})
	assert.Contains(t, retry, " --role id:role-1 ")
	assert.Contains(t, retry, " --role-agent 2 ")
	assert.Contains(t, retry, " --no-workspace-memory")
	assert.NotContains(t, retry, "--provider")
	assert.NotContains(t, retry, "--model")
	assert.NotContains(t, formatAgentOpenRetryCmd(captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open")), "req-1", &launchReplayPlacement{}), "--role")

	inv = captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "fork"), "agent-1", "--role", "none", "--no-workspace-memory=false")
	retry = formatAgentForkRetryCmd(inv, "req-1", &launchReplayPlacement{sourceID: "agent-1"})
	assert.Contains(t, retry, " --role none ")
	assert.Contains(t, retry, " --no-workspace-memory=false")

	// End-to-end replay check: lost answer produces retry command with --role id:... and --role-agent 2,
	// no --provider and no list values; changing the list causes replay to fail with conflict.
	machine, agents := newRoleAgents(t)
	machine.roles[0].Role.Agents = append(machine.roles[0].Role.Agents, &leapmuxv1.RoleAgent{Provider: claudeAgents, Model: "opus"})
	agents.failOpen = true
	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").st

	failed := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Code reviewer", "--role-agent", "2", "--request-id", "retry-role-1").
		requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failed.Receipt)
	retryCmd := failed.Receipt.RetryCommand
	assert.Contains(t, retryCmd, "--role id:"+reviewerRole)
	assert.Contains(t, retryCmd, "--role-agent 2")
	assert.NotContains(t, retryCmd, "--provider")
	assert.NotContains(t, retryCmd, "opus")

	// Extract the replay hash from retryCmd and replay after modifying the role's second agent.
	parts := strings.Fields(retryCmd)
	var hash string
	for i := range parts {
		if parts[i] == "--"+launchReplayHashFlag && i+1 < len(parts) {
			hash = parts[i+1]
			break
		}
	}
	require.NotEmpty(t, hash)
	machine.set(func() {
		machine.roles[0].Role.Agents[1].Model = "sonnet"
	})
	agents.failOpen = false
	conflict := runControl(t, "agent", "open", "--dir", "/src", "--workspace", "id:"+ciWorkspace, "--worker", "id:worker-A", "--top-level", "--attention", "normal",
		"--role", "id:"+reviewerRole, "--role-agent", "2", "--request-id", "retry-role-1", "--"+launchReplayHashFlag, hash).
		requireFailure(t, cli.CodeConflict)
	assert.Contains(t, conflict.Message, "the launch inputs differ from the original attempt")

	// Single-agent role whose sole agent has no provider: retry with --role-agent 1 must omit --provider
	// so replaying the retry command is not rejected as conflicting with --role-agent.
	invNoProv := captureInvocationFromRealLeaf(t, findSubcommand(t, newAgentCommand(), "open"), "--role", "Smart only", "--role-agent", "1")
	retryNoProv := formatAgentOpenRetryCmd(invNoProv, "req-2", &launchReplayPlacement{
		roleID:    "perm3only000",
		provider:  "codex",
		placement: placement{WorkspaceID: "ws-1", WorkerID: "worker-1"},
	})
	assert.Contains(t, retryNoProv, " --role id:perm3only000 ")
	assert.Contains(t, retryNoProv, " --role-agent 1 ")
	assert.NotContains(t, retryNoProv, "--provider")

	machine.set(func() {
		machine.roles = append(machine.roles, &leapmuxv1.MemoryRoleView{
			RoleId: "perm3only000", ChangeId: "role-change-3",
			Role: &leapmuxv1.MemoryRole{
				Name: "Smart only",
				Agents: []*leapmuxv1.RoleAgent{{
					Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: smartPreset},
				}},
			},
		})
	})
	t.Setenv("LEAPMUX_CONTROL_AGENT_PROVIDER", "codex")
	agents.failOpen = true
	failedNoProv := runControl(t, "agent", "open", "--dir", "/src", "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Smart only", "--role-agent", "1", "--request-id", "retry-role-noprov").
		requireFailure(t, cli.CodeUnavailable)
	require.NotNil(t, failedNoProv.Receipt)
	retryNoProvCmd := failedNoProv.Receipt.RetryCommand
	assert.Contains(t, retryNoProvCmd, "--role id:perm3only000")
	assert.Contains(t, retryNoProvCmd, "--role-agent 1")
	assert.NotContains(t, retryNoProvCmd, "--provider")

	var noProvHash string
	noProvParts := strings.Fields(retryNoProvCmd)
	for i := range noProvParts {
		if noProvParts[i] == "--"+launchReplayHashFlag && i+1 < len(noProvParts) {
			noProvHash = noProvParts[i+1]
			break
		}
	}
	require.NotEmpty(t, noProvHash)
	agents.failOpen = false
	runControl(t, "agent", "open", "--dir", "/src", "--workspace", "id:"+ciWorkspace, "--worker", "id:worker-A", "--top-level", "--attention", "normal",
		"--role", "id:perm3only000", "--role-agent", "1", "--request-id", "retry-role-noprov", "--"+launchReplayHashFlag, noProvHash).Data(t)
}

func TestRepositoryRole_CLI(t *testing.T) {
	machine, agents := newRoleAgents(t)
	repoDir := "/repo/payments"
	wtDir := "/repo/payments-wt"
	faultDir := "/repo/broken"
	goneDir := "/repo/gone"

	repoRoleSameName := &leapmuxv1.MemoryRoleView{
		RoleId: "repository:Code reviewer",
		Role: &leapmuxv1.MemoryRole{
			Name:         "Code reviewer",
			WhenToUse:    "Repo review rules.",
			Instructions: "Repo reviewer instructions.",
			Agents:       []*leapmuxv1.RoleAgent{{Provider: claudeAgents, Model: "opus"}},
		},
		AllowedHere: []bool{true},
	}
	repoRoleRelease := &leapmuxv1.MemoryRoleView{
		RoleId: "repository:Release notes",
		Role: &leapmuxv1.MemoryRole{
			Name:         "Release notes",
			WhenToUse:    "Draft release notes.",
			Instructions: "List user-visible changes.",
			Agents:       []*leapmuxv1.RoleAgent{{Provider: codexAgents, Model: "gpt-6.2"}},
		},
		AllowedHere: []bool{true},
	}

	machine.rolesByDir = func(dir string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile) {
		switch dir {
		case repoDir, wtDir:
			return []*leapmuxv1.MemoryRoleView{repoRoleSameName, repoRoleRelease}, &leapmuxv1.RoleFile{
				Path:       dir + "/.leapmux/conf/roles.yaml",
				Repository: "github.com/acme/payments",
			}
		case faultDir:
			return nil, &leapmuxv1.RoleFile{
				Path:       faultDir + "/.leapmux/conf/roles.yaml",
				Repository: "github.com/acme/broken",
				Fault:      `line 7: an agent has no key "modle"`,
			}
		default:
			return nil, nil
		}
	}

	harness := startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)
	harness.hub.layout = newStateBuilder().workspace(ciWorkspace, "root-1").leafNode("root-1", "", "m").
		tabOnWorker(fullTestID("repo-agent"), "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st

	// role list --dir shows origin, complete repository role ID in table, and JSON fields.
	listData := runControl(t, "role", "list", "--dir", repoDir).Data(t)
	rows := rowsOf(t, listData, "roles")
	require.Len(t, rows, 4)
	assert.Equal(t, "user", rows[0]["origin"])
	assert.Equal(t, "repository:Code reviewer", rows[2]["id"])
	assert.Equal(t, "repository", rows[2]["origin"])
	assert.Equal(t, "repository:Release notes", rows[3]["id"])
	assert.Equal(t, "repository", rows[3]["origin"])

	listText := runControlText(t, "role", "list", "--dir", repoDir).Stdout
	assert.Contains(t, listText, "repository:Release notes", "repository role ID is not truncated in table")
	assert.Contains(t, listText, "repository")

	// Fault shows as notice on stderr and file_fault in JSON; user roles remain listed.
	faultRes := runControl(t, "role", "list", "--dir", faultDir)
	assert.Contains(t, faultRes.Stderr, `line 7: an agent has no key "modle"`)
	faultData := faultRes.Data(t)
	assert.Equal(t, `line 7: an agent has no key "modle"`, faultData["file_fault"])
	assert.Len(t, rowsOf(t, faultData, "roles"), 2)

	// Prefix "repo" selects nothing; only full ID selects a repository role.
	runControl(t, "role", "get", "--dir", repoDir, "repo").requireFailure(t, cli.CodeNotFound)

	// Two roles with one name: name selects user role, id:repository:... selects repository role.
	userSel := runControl(t, "role", "get", "--dir", repoDir, "Code reviewer").Data(t)
	assert.Equal(t, reviewerRole, userSel["id"])
	assert.Equal(t, "user", userSel["origin"])
	repoSel := runControl(t, "role", "get", "--dir", repoDir, "id:repository:Code reviewer").Data(t)
	assert.Equal(t, "repository:Code reviewer", repoSel["id"])
	assert.Equal(t, "repository", repoSel["origin"])

	// agent open --role "Release notes" with --dir and with --use-worktree <path>.
	openRes := runControl(t, "agent", "open", "--dir", repoDir, "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Release notes")
	openData := openRes.Data(t)
	assert.Equal(t, "repository:Release notes", agents.lastOpen(t).GetLaunch().GetRoleId())
	assert.Equal(t, "repository", openData["role"].(map[string]any)["origin"])

	runControl(t, "agent", "open", "--use-worktree", wtDir, "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Release notes").Data(t)
	assert.Equal(t, "repository:Release notes", agents.lastOpen(t).GetLaunch().GetRoleId())

	// agent open with same-name role: bare name selects user role; id:repository:... selects repository role.
	runControl(t, "agent", "open", "--dir", repoDir, "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Code reviewer").Data(t)
	assert.Equal(t, reviewerRole, agents.lastOpen(t).GetLaunch().GetRoleId())
	runControl(t, "agent", "open", "--dir", repoDir, "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "id:repository:Code reviewer").Data(t)
	assert.Equal(t, "repository:Code reviewer", agents.lastOpen(t).GetLaunch().GetRoleId())

	// agent open with a fault in the file reports the fault text.
	openFault := runControl(t, "agent", "open", "--dir", faultDir, "--workspace", ciWorkspace, "--worker", "worker-A", "--role", "Release notes").
		requireFailure(t, cli.CodeInvalidArgument)
	assert.Contains(t, openFault.Message, `line 7: an agent has no key "modle"`)

	// agent get, agent list, and agent fork --fresh when the file is gone.
	agents.info.Id = fullTestID("repo-agent")
	agents.info.RoleId = "repository:Release notes"
	agents.info.WorkingDir = goneDir
	gotAgent := runControl(t, "agent", "get", "id:"+agents.info.Id).Data(t)
	assert.Equal(t, "Release notes", gotAgent["role"])
	listedAgents := rowsOf(t, runControl(t, "agent", "list").Data(t), "agents")
	require.Len(t, listedAgents, 1)
	assert.Equal(t, "Release notes", listedAgents[0]["role"])

	runControl(t, "agent", "fork", "id:"+agents.info.Id, "--fresh").Data(t)
	assert.Nil(t, agents.lastOpen(t).GetLaunch().RoleId, "fork --fresh drops a repository role that is gone from the file")

	// When the file still has the role, fork --fresh keeps it with an empty role_agent.
	agents.info.WorkingDir = repoDir
	runControl(t, "agent", "fork", "id:"+agents.info.Id, "--fresh").Data(t)
	assert.Equal(t, "repository:Release notes", agents.lastOpen(t).GetLaunch().GetRoleId())
	require.NotNil(t, agents.lastOpen(t).GetRoleAgent())

	// Inside a tab on worker-A: role list without --dir uses the folder of the tab,
	// and role edit/delete refuse repository roles both by ID and by bare name.
	t.Run("tab folder and read-only mutations", func(t *testing.T) {
		startMemoryTab(t, machine)
		t.Setenv(controlenv.WorkingDirVariable, repoDir)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		tabListRows := rowsOf(t, runControl(t, "role", "list").Data(t), "roles")
		require.Len(t, tabListRows, 4)
		assert.Equal(t, "repository:Code reviewer", tabListRows[2]["id"])
		assert.Equal(t, "repository:Release notes", tabListRows[3]["id"])

		for _, handle := range []string{"id:repository:Release notes", "Release notes"} {
			editErr := runControl(t, "role", "edit", handle, "--when", "New").requireFailure(t, cli.CodeInvalidArgument)
			assert.Equal(t, "This role comes from .leapmux/conf/roles.yaml. Edit the file.", editErr.Message, handle)
			delErr := runControl(t, "role", "delete", handle).requireFailure(t, cli.CodeInvalidArgument)
			assert.Equal(t, "This role comes from .leapmux/conf/roles.yaml. Edit the file.", delErr.Message, handle)
		}
	})
}

func TestRole_RestoreRegressions(t *testing.T) {
	t.Run("ambiguous live and deleted roles sharing a name fail on restore and completion includes deleted only on restore", func(t *testing.T) {
		// Opening post-quantum channels on a loaded runner can exceed the interactive 750ms shell completion budget.
		previous := completionTimeoutContext
		completionTimeoutContext = func(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
			return context.WithTimeout(parent, time.Minute)
		}
		defer func() { completionTimeoutContext = previous }()

		machine := newFakeMemory()
		machine.roles = testRoles()
		machine.deletedRoles = []*leapmuxv1.MemoryRoleView{
			{
				RoleId:   "del1rev00000",
				Revision: 2,
				ChangeId: "del-chg-2",
				Deleted:  true,
				Role:     &leapmuxv1.MemoryRole{Name: "Code reviewer", Instructions: "Old reviewer."},
			},
			{
				RoleId:   "del2oncall00",
				Revision: 3,
				ChangeId: "del-chg-3",
				Deleted:  true,
				Role:     &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Watch alerts."},
			},
		}
		startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

		// Restoring by bare name when both live and deleted share "Code reviewer" must refuse as ambiguous.
		ambig := runControl(t, "role", "restore", "Code reviewer").requireFailure(t, cli.CodeAmbiguousTarget)
		assert.Contains(t, ambig.Message, `"Code reviewer" matches 2 roles`)

		// Completion includes deleted role for `role restore`, excludes it for `role get`.
		restoreComp := runTree(t, NewCommand(), "", "__complete", "role", "restore", "")
		require.Equal(t, cli.ExitOK, restoreComp.Code, restoreComp.Stderr)
		assert.Contains(t, restoreComp.Stdout, "On call")

		getComp := runTree(t, NewCommand(), "", "__complete", "role", "get", "")
		require.Equal(t, cli.ExitOK, getComp.Code, getComp.Stderr)
		assert.NotContains(t, getComp.Stdout, "On call")
	})

	t.Run("role restore targeting a deleted state renders deleted message cleanly", func(t *testing.T) {
		machine := newFakeMemory()
		machine.roles = testRoles()
		machine.restoreRoleResp = &leapmuxv1.RestoreMemoryRoleResponse{
			Role: &leapmuxv1.MemoryRoleView{
				RoleId:   reviewerRole,
				ChangeId: "del-back-1",
				Deleted:  true,
				Role:     &leapmuxv1.MemoryRole{Name: "Code reviewer"},
			},
		}
		startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

		text := runControlText(t, "role", "restore", "rev1", "--version", "1").Stdout
		assert.Contains(t, text, "Restored role “Code reviewer” to deleted.")
	})
}
