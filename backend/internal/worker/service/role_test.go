package service

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const codexProgram = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX

// roleFixture is a Worker with Claude Code and Codex, and with the shared memory off.
type roleFixture struct {
	*memoryFixture
	started chan agent.Options
}

func newRoleFixture(t *testing.T, opts ...setupOption) *roleFixture {
	t.Helper()
	regs := providers.Registrations()
	for i := range regs {
		switch regs[i].Provider {
		case claudeCode, codexProgram:
			regs[i].Locator = agenttest.RetryableLocator("program", func(context.Context) bool { return true })
			regs[i].Fork.ActiveSource, regs[i].Fork.StoredSource = true, true
		default:
			regs[i].Locator = agenttest.MissingLocator()
		}
	}
	registry, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	f := &roleFixture{memoryFixture: newMemoryFixture(t, append([]setupOption{withRegistry(registry)}, opts...)...), started: make(chan agent.Options, 1)}
	f.svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		f.started <- opts
		return opts.Options, nil
	}
	t.Cleanup(func() { drainAllInFlight(f.svc) })
	return f
}

func (f *roleFixture) save(id string, role *leapmuxv1.MemoryRole) {
	f.t.Helper()
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, &leapmuxv1.SaveMemoryRoleRequest{RoleId: id, Role: role, ChangeId: f.nextChange()}, &leapmuxv1.SaveMemoryRoleResponse{})
}

// open starts an agent, and returns what the program got.
func (f *roleFixture) open(caller channel.Caller, r *leapmuxv1.OpenAgentRequest) (*leapmuxv1.AgentInfo, agent.Options) {
	f.t.Helper()
	info := decodeOpenAgentResponse(f.t, openAgentAs(f.t, f.d, caller, r)).GetAgent()
	return info, <-f.started
}

// Each choice of a role counts only when the request leaves it open.
func TestRole_TheChoicesOfANewAgent(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("reviewer", &leapmuxv1.MemoryRole{
		Name: "Reviewer", Instructions: "Look for races.",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: codexProgram, Model: "gpt-role", Effort: "high",
			Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetBypass},
		}},
	})
	f.save("strict", &leapmuxv1.MemoryRole{
		Name: "Strict",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: codexProgram, Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: codex.ModeUnlessTrusted},
		}},
	})
	f.save("any", &leapmuxv1.MemoryRole{
		Name:   "Any program",
		Agents: []*leapmuxv1.RoleAgent{{Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetSmart}}},
	})
	bypass := f.svc.Agents.Registry().PermissionPreset(codexProgram, agent.PermissionPresetBypass).GetOptions()
	smart := f.svc.Agents.Registry().PermissionPreset(codexProgram, agent.PermissionPresetSmart).GetOptions()

	for name, tc := range map[string]struct {
		request *leapmuxv1.OpenAgentRequest
		program leapmuxv1.AgentProvider
		options map[string]string
		preset  leapmuxv1.PermissionPresetKind
	}{
		"nothing stated": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer")}}, program: codexProgram,
			options: map[string]string{agent.OptionIDModel: "gpt-role", agent.OptionIDEffort: "high"}, preset: agent.PermissionPresetBypass,
		},
		"the model and the effort stated": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), AgentProvider: codexProgram, Options: map[string]string{agent.OptionIDModel: "mine", agent.OptionIDEffort: "low"}}},
			program: codexProgram, options: map[string]string{agent.OptionIDModel: "mine", agent.OptionIDEffort: "low"}, preset: agent.PermissionPresetBypass,
		},
		"a preset stated": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), PermissionPreset: agent.PermissionPresetSmart}},
			program: codexProgram, options: map[string]string{agent.OptionIDModel: "gpt-role"}, preset: agent.PermissionPresetSmart,
		},
		"a permission mode stated": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), Options: map[string]string{agent.OptionIDPermissionMode: codex.ModeUnlessTrusted}}},
			program: codexProgram, options: map[string]string{agent.OptionIDPermissionMode: codex.ModeUnlessTrusted},
		},
		"one option of the preset stated": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), Options: map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly}}},
			program: codexProgram, options: map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly},
		},
		"another program": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), AgentProvider: claudeCode}},
			program: claudeCode, options: map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto},
		},
		"a permission mode of the role": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("strict")}}, program: codexProgram,
			options: map[string]string{agent.OptionIDPermissionMode: codex.ModeUnlessTrusted},
		},
		"the permission mode belongs to another program": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("strict"), AgentProvider: claudeCode}}, program: claudeCode,
			options: map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto},
		},
		"a role for any program": {
			request: &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("any"), AgentProvider: codexProgram}}, program: codexProgram, preset: agent.PermissionPresetSmart,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.request.Launch.WorkingDir = f.repo
			info, opts := f.open(direct(), tc.request)
			assert.Equal(t, tc.program, info.GetAgentProvider())
			assert.Equal(t, tc.request.GetLaunch().GetRoleId(), info.GetRoleId())
			assert.False(t, info.GetWithoutWorkspaceMemory())
			assert.Subset(t, opts.Options, tc.options)
			assert.Equal(t, tc.preset, opts.RequiredPermissionPreset.GetKind())
			switch {
			case tc.program == codexProgram && tc.preset == agent.PermissionPresetBypass:
				assert.Subset(t, opts.Options, bypass)
			case tc.program == codexProgram && tc.preset == agent.PermissionPresetSmart:
				assert.Subset(t, opts.Options, smart)
			case tc.program == claudeCode:
				assert.NotEqual(t, "gpt-role", opts.Options[agent.OptionIDModel], "a model of another program")
			}
		})
	}
}

func TestRole_WhatThisMachineDoesNotHave(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("grok", &leapmuxv1.MemoryRole{Name: "Explorer", Agents: []*leapmuxv1.RoleAgent{{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD}}})
	f.save("model", &leapmuxv1.MemoryRole{Name: "Tester", Agents: []*leapmuxv1.RoleAgent{{Provider: codexProgram, Model: "gpt-new"}}})
	f.save("gone", &leapmuxv1.MemoryRole{Name: "Gone"})
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "gone", ChangeId: f.nextChange()}, &leapmuxv1.DeleteMemoryRoleResponse{})
	refused := func(r *leapmuxv1.OpenAgentRequest) testError {
		t.Helper()
		r.Launch.WorkingDir = f.repo
		writer := openAgentAs(t, f.d, direct(), r)
		require.Len(t, writer.errors, 1)
		return testError{code: writer.errors[0].code, message: writer.errors[0].message}
	}
	notFound := int32(codes.NotFound)
	assert.Equal(t, testError{code: notFound, message: "This role does not exist."}, refused(&leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("gone")}}))
	assert.Equal(t, testError{code: notFound, message: "This role does not exist."}, refused(&leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("nope")}}))
	assert.Equal(t, testError{code: notFound, message: `The role "Explorer" needs Grok Build, which this machine does not have.`}, refused(&leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("grok")}}))
	f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("grok"), AgentProvider: codexProgram, WorkingDir: f.repo}}) // An explicit choice wins.

	_, opts := f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("model"), WorkingDir: f.repo}})
	assert.Equal(t, "gpt-new", opts.Options[agent.OptionIDModel], "nobody knows the models before the first start")
	recordProviderOptionCatalog(t.Context(), f.svc.Queries, f.svc.Agents.Registry(), codexProgram, []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Label: "Model", Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "gpt-old", Name: "Old"}},
	}})
	assert.Equal(t, testError{code: notFound, message: `The role "Tester" needs the model gpt-new, which Codex does not offer on this machine.`}, refused(&leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("model")}}))
	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("model"), Options: map[string]string{agent.OptionIDModel: "gpt-old"}, WorkingDir: f.repo}})
	assert.Equal(t, "gpt-old", opts.Options[agent.OptionIDModel])

	f.waitForCopy()
	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("model"), Options: map[string]string{agent.OptionIDModel: "gpt-old"}, WorkingDir: f.repo}})
	assert.NotEmpty(t, opts, "an old copy still knows the role")
}

func TestRole_AMachineThatWaitsForItsFirstCopy(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.waitForCopy()
	writer := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("reviewer"), WorkingDir: f.repo}})
	require.Len(t, writer.errors, 1)
	assert.Equal(t, codeFailedPrecondition, writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "waits for its first copy")
}

// An agent that comes from another one keeps the role and the choice for the memory of the workspace, unless
// the request states them. An empty role and a false choice count also. The other choices come from the source.
func TestRole_OfAForkAndOfACopyOfTheSettings(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"fork", "settings"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			f := newRoleFixture(t)
			f.save("reviewer", &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: []*leapmuxv1.RoleAgent{{Provider: codexProgram, Model: "gpt-role"}}})
			f.save("tester", &leapmuxv1.MemoryRole{Name: "Tester", Agents: []*leapmuxv1.RoleAgent{{Provider: codexProgram, Effort: "high"}}})
			f.agent("source", db.CreateAgentParams{
				WorkingDir: f.repo, WorkspaceID: "ws1", RoleID: "reviewer", WithoutWorkspaceMemory: true, Options: marshalOptions(OptionMap{agent.OptionIDModel: "gpt-changed", agent.OptionIDEffort: "low"}),
			})
			require.NoError(t, f.svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "source", AgentSessionID: "session-1"}))
			fork := func(role *string, withoutMemory *bool) *leapmuxv1.OpenAgentRequest {
				return &leapmuxv1.OpenAgentRequest{
					Launch: &leapmuxv1.AgentLaunch{
						RoleId: role, WithoutWorkspaceMemory: withoutMemory, WorkingDir: f.repo, AgentProvider: codexProgram, Options: map[string]string{agent.OptionIDModel: "gpt-changed"},
					},
					SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "source"}},
				}
			}
			// The source gives every setting of a copy, so its request states none.
			same := func() *leapmuxv1.OpenAgentRequest {
				if start == "fork" {
					return fork(nil, nil)
				}
				return &leapmuxv1.OpenAgentRequest{SessionSource: &leapmuxv1.OpenAgentRequest_SettingsSourceAgentId{SettingsSourceAgentId: "source"}}
			}
			info, opts := f.open(direct(), same())
			assert.Equal(t, "reviewer", info.GetRoleId())
			assert.True(t, info.GetWithoutWorkspaceMemory())
			assert.Equal(t, "gpt-changed", opts.Options[agent.OptionIDModel], "the user changed the model of the source")

			if start == "fork" {
				info, opts = f.open(direct(), fork(new("tester"), nil))
				assert.Equal(t, "tester", info.GetRoleId())
				assert.True(t, info.GetWithoutWorkspaceMemory())
				assert.Equal(t, "high", opts.Options[agent.OptionIDEffort], "the request leaves the effort open")

				info, opts = f.open(direct(), fork(new(""), nil))
				assert.Empty(t, info.GetRoleId(), "the user chose no role")
				assert.True(t, info.GetWithoutWorkspaceMemory())
				assert.Equal(t, "gpt-changed", opts.Options[agent.OptionIDModel])
				info, _ = f.open(direct(), fork(nil, new(false)))
				assert.Equal(t, "reviewer", info.GetRoleId())
				assert.False(t, info.GetWithoutWorkspaceMemory(), "the user wants the memory of the workspace again")
			} else {
				withLaunch := same()
				withLaunch.Launch = &leapmuxv1.AgentLaunch{RoleId: new("tester")}
				writer := openAgentAs(t, f.d, direct(), withLaunch)
				require.Len(t, writer.errors, 1)
				assert.Equal(t, codeInvalidArgument, writer.errors[0].code)
			}

			// A role that is gone gives nothing, and it does not stop a copy of its agent.
			f.call(direct(), leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "reviewer", ChangeId: f.nextChange()}, &leapmuxv1.DeleteMemoryRoleResponse{})
			f.open(direct(), same())
		})
	}
}

// The switch turns off the memory and not the roles. So an agent reads each role completely, and it reads
// and changes nothing else.
func TestRole_AnAgentReadsTheRolesWhileTheMemoryIsOff(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("reviewer", &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Look for races.", Agents: []*leapmuxv1.RoleAgent{{Provider: codexProgram, Model: "gpt-role", Effort: "high"}}})
	f.agent("with-role", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", RoleID: "reviewer"})
	f.apply(direct(), addEntry("of-role", onRole("reviewer"), "Races hide in the retry."), addEntry("of-repository", onRepository(testRepositoryKey), "Run the linter."))

	for name, caller := range map[string]channel.Caller{"the user": direct(), "the agent with the role": agentTabCaller("with-role"), "another agent": agentTabCaller("agent-1")} {
		resp := &leapmuxv1.ListMemoryRolesResponse{}
		f.call(caller, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
		require.Len(t, resp.GetRoles(), 1, name)
		assert.Equal(t, "reviewer", resp.GetRoles()[0].GetRoleId(), name)
		assert.Equal(t, "Look for races.", resp.GetRoles()[0].GetRole().GetInstructions(), name)
		assert.Equal(t, "gpt-role", resp.GetRoles()[0].GetRole().GetAgents()[0].GetModel(), name)
		assert.EqualValues(t, 1, resp.GetRoles()[0].GetEntries(), "%s: a number is no entry", name)
	}

	refused := f.reads()
	delete(refused, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure)
	delete(refused, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure)
	delete(refused, leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure)
	delete(refused, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure)
	refused[leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure] = &leapmuxv1.ListMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onRole("reviewer")}}
	refused[leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure] = &leapmuxv1.ExportMemoryRequest{Levels: []*leapmuxv1.MemoryLevel{onRole("reviewer")}}
	refused[leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure] = &leapmuxv1.GetMemoryEntryRequest{EntryId: "of-role"}
	refused[leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure] = &leapmuxv1.ChangeMemoryEntriesRequest{
		ChangeId: f.nextChange(), Changes: []*leapmuxv1.MemoryEntryChange{addEntry("new", onRole("reviewer"), "Text.")},
	}
	for procedure, req := range refused {
		assert.Equal(t, testError{code: codeFailedPrecondition, message: "The shared memory is off. The user can turn it on in Preferences."},
			f.callAs(t, agentTabCaller("with-role"), procedure, req, &emptypb.Empty{}), procedure)
	}
}

// An agent opens another one without its own role, and with a role only when it says so.
func TestRole_AnAgentOpensAnAgent(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("reviewer", &leapmuxv1.MemoryRole{Name: "Reviewer"})
	f.agent("opener", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1", RoleID: "reviewer"})
	info, _ := f.open(agentTabCaller("opener"), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: f.repo, AgentProvider: codexProgram}})
	assert.Empty(t, info.GetRoleId())
	info, _ = f.open(agentTabCaller("opener"), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: f.repo, AgentProvider: codexProgram, RoleId: new("reviewer"), WithoutWorkspaceMemory: new(true)}})
	assert.Equal(t, "reviewer", info.GetRoleId())
	assert.True(t, info.GetWithoutWorkspaceMemory())
}

func TestRole_OfARunningAgent(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.save("reviewer", &leapmuxv1.MemoryRole{Name: "Reviewer", Agents: []*leapmuxv1.RoleAgent{{Provider: codexProgram, Model: "gpt-role"}}})
	const set = leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure
	request := func(agentID, role string, options map[string]string) *leapmuxv1.UpdateAgentSettingsRequest {
		return &leapmuxv1.UpdateAgentSettingsRequest{AgentId: agentID, Settings: &leapmuxv1.AgentSettings{RoleId: &role, Options: options}}
	}
	role := func(agentID string) string {
		row, err := f.svc.Queries.GetAgentByID(t.Context(), agentID)
		require.NoError(t, err)
		return row.RoleID
	}
	rec := startPrivateEventRecorder(t, f.svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	published := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool {
			for _, event := range slices.Backward(rec.snapshot()) {
				if state := event.GetStateUpdate().GetAgentState(); state.GetAgentId() == "agent-1" {
					return state.GetRoleId() == want
				}
			}
			return false
		}, inputQueueWait, time.Millisecond)
	}

	f.call(direct(), set, request("agent-1", "reviewer", nil), &leapmuxv1.UpdateAgentSettingsResponse{})
	assert.Equal(t, "reviewer", role("agent-1"))
	published("reviewer")
	row, err := f.svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.NotContains(t, row.Options, "gpt-role", "the choices count only at the start")

	assert.Equal(t, int32(codes.NotFound), f.callAs(t, direct(), set, request("agent-1", "nope", map[string]string{agent.OptionIDModel: "other"}), &emptypb.Empty{}).code)
	assert.Equal(t, "reviewer", role("agent-1"))
	row, err = f.svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.NotContains(t, row.Options, "other", "a refused role changes nothing else")

	resp := &leapmuxv1.UpdateAgentSettingsResponse{}
	f.call(direct(), set, request("agent-1", "", map[string]string{agent.OptionIDModel: "gpt-mine"}), resp)
	assert.Empty(t, role("agent-1"), "an empty role removes it")
	assert.Contains(t, resp.GetOptionSettlements(), agent.OptionIDModel)
	published("")

	// An agent chooses no role for itself, and none for the agent that opened it.
	opened := tabCaller("agent-2", claudeAgent("agent-2"), codexAgent("agent-1"))
	f.agent("agent-2", db.CreateAgentParams{WorkingDir: f.repo, WorkspaceID: "ws1"})
	for _, target := range []string{"agent-1", "agent-2"} {
		refusal := f.callAs(t, opened, set, request(target, "reviewer", nil), &emptypb.Empty{})
		assert.Equal(t, codePermissionDenied, refusal.code, target)
		assert.Contains(t, refusal.message, "role")
		assert.Empty(t, role(target))
	}
	f.call(agentTabCaller("agent-1"), set, request("agent-2", "reviewer", nil), &leapmuxv1.UpdateAgentSettingsResponse{})
	assert.Equal(t, "reviewer", role("agent-2"))
}

func TestRole_MultiAgentWorkerAndPermissions(t *testing.T) {
	t.Parallel()
	f := newRoleFixture(t)
	f.svc.setDisplayName("mac-mini")
	thisSys := roleSystem(runtime.GOOS)

	// Role with an agent for another machine, one for this Worker+system, and one without limits.
	f.save("multi", &leapmuxv1.MemoryRole{
		Name: "Multi",
		Agents: []*leapmuxv1.RoleAgent{
			{Provider: codexProgram, Model: "gpt-gpu", Workers: []string{"gpu-*"}},
			{Provider: codexProgram, Model: "gpt-here", Effort: "high", Workers: []string{"mac-mini"}, Systems: []string{thisSys}, Options: map[string]string{"service_tier": "fast"}},
			{Provider: claudeCode, Model: "opus"},
		},
	})
	resp := &leapmuxv1.ListMemoryRolesResponse{}
	f.call(direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, &leapmuxv1.ListMemoryRolesRequest{}, resp)
	require.Len(t, resp.GetRoles(), 1)
	assert.Equal(t, []bool{false, true, true}, resp.GetRoles()[0].GetAllowedHere())
	assert.Empty(t, resp.GetRoles()[0].GetOnlyWorker())

	// Start picks the second agent and forwards its extra option.
	info, opts := f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("multi"), WorkingDir: f.repo}})
	assert.Equal(t, codexProgram, info.GetAgentProvider())
	assert.Equal(t, "gpt-here", opts.Options[agent.OptionIDModel])
	assert.Equal(t, "fast", opts.Options["service_tier"])

	// Stated option wins over role agent option.
	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("multi"), WorkingDir: f.repo, Options: map[string]string{"service_tier": "flex"}}})
	assert.Equal(t, "flex", opts.Options["service_tier"])

	// Role agent precedence:
	// - Explicit role_agent wins even after the list changes.
	// - Empty role_agent gives only instructions.
	// - Disallowed role_agent is refused.
	selected := &leapmuxv1.RoleAgent{Provider: claudeCode, Model: "sonnet-selected"}
	info, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("multi"), WorkingDir: f.repo}, RoleAgent: selected})
	assert.Equal(t, claudeCode, info.GetAgentProvider())
	assert.Equal(t, "sonnet-selected", opts.Options[agent.OptionIDModel])

	info, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("multi"), AgentProvider: claudeCode, WorkingDir: f.repo}, RoleAgent: &leapmuxv1.RoleAgent{}})
	assert.Equal(t, claudeCode, info.GetAgentProvider())
	assert.Equal(t, "multi", info.GetRoleId())
	assert.NotEqual(t, "opus", opts.Options[agent.OptionIDModel])

	writer := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
		Launch:    &leapmuxv1.AgentLaunch{RoleId: new("multi"), WorkingDir: f.repo},
		RoleAgent: &leapmuxv1.RoleAgent{Provider: codexProgram, Workers: []string{"gpu-1"}},
	})
	require.Len(t, writer.errors, 1)
	assert.Equal(t, codeFailedPrecondition, writer.errors[0].code)

	// Permission options: BelongsToPermissions rules.
	f.save("codex-perms", &leapmuxv1.MemoryRole{
		Name: "CodexPerms",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProgram,
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: codex.ModeUnlessTrusted},
			Options:     map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly},
		}},
	})
	// Role permissions win over preference (Smart).
	openResp := decodeOpenAgentResponse(t, openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("codex-perms"), WorkingDir: f.repo}}))
	opts = <-f.started
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, openResp.GetPermissionPreset())
	assert.Nil(t, opts.PreferredPermissionPreset)
	assert.Equal(t, codex.ModeUnlessTrusted, opts.Options[agent.OptionIDPermissionMode])
	assert.Equal(t, codex.ProfileReadOnly, opts.Options[contracts.CodexOptionPermissionProfile])

	// Stated preset, stated mode, and default_permissions each leave out mode AND permission_profile of the role.
	openResp = decodeOpenAgentResponse(t, openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("codex-perms"), WorkingDir: f.repo, PermissionPreset: agent.PermissionPresetSmart}}))
	opts = <-f.started
	assert.Equal(t, agent.PermissionPresetSmart, openResp.GetPermissionPreset())
	assert.Equal(t, codex.ProfileWorkspace, opts.Options[contracts.CodexOptionPermissionProfile])

	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("codex-perms"), WorkingDir: f.repo, Options: map[string]string{agent.OptionIDPermissionMode: codex.ModeAskForApproval}}})
	assert.Equal(t, codex.ModeAskForApproval, opts.Options[agent.OptionIDPermissionMode])
	assert.NotEqual(t, codex.ProfileReadOnly, opts.Options[contracts.CodexOptionPermissionProfile])

	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("codex-perms"), WorkingDir: f.repo, DefaultPermissions: true}})
	assert.NotEqual(t, codex.ModeUnlessTrusted, opts.Options[agent.OptionIDPermissionMode])
	assert.NotEqual(t, codex.ProfileReadOnly, opts.Options[contracts.CodexOptionPermissionProfile])

	// Stated permission_profile leaves the mode of the role in place.
	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("codex-perms"), WorkingDir: f.repo, Options: map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace}}})
	assert.Equal(t, codex.ModeUnlessTrusted, opts.Options[agent.OptionIDPermissionMode])
	assert.Equal(t, codex.ProfileWorkspace, opts.Options[contracts.CodexOptionPermissionProfile])

	// Agent with only a permission_profile: preference does not count.
	f.save("profile-only", &leapmuxv1.MemoryRole{
		Name: "ProfileOnly",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider: codexProgram,
			Options:  map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace},
		}},
	})
	_, opts = f.open(direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("profile-only"), WorkingDir: f.repo}})
	assert.Nil(t, opts.PreferredPermissionPreset)
	assert.Nil(t, opts.RequiredPermissionPreset)
	assert.Equal(t, codex.ProfileWorkspace, opts.Options[contracts.CodexOptionPermissionProfile])

	// Agent with Smart and another permission_profile starts with Smart.
	f.save("smart-and-profile", &leapmuxv1.MemoryRole{
		Name: "SmartAndProfile",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProgram,
			Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetSmart},
			Options:     map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly},
		}},
	})
	openResp = decodeOpenAgentResponse(t, openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("smart-and-profile"), WorkingDir: f.repo}}))
	opts = <-f.started
	assert.Equal(t, agent.PermissionPresetSmart, openResp.GetPermissionPreset())
	assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind())
	assert.Equal(t, codex.ProfileWorkspace, opts.Options[contracts.CodexOptionPermissionProfile])

	// Missing model of the first agent fails and does not fall back to the second agent.
	recordProviderOptionCatalog(t.Context(), f.svc.Queries, f.svc.Agents.Registry(), codexProgram, []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Label: "Model", Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "gpt-old", Name: "Old"}},
	}})
	f.save("missing-model", &leapmuxv1.MemoryRole{
		Name: "MissingModel",
		Agents: []*leapmuxv1.RoleAgent{
			{Provider: codexProgram, Model: "gpt-missing"},
			{Provider: claudeCode, Model: "opus"},
		},
	})
	writer = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{RoleId: new("missing-model"), WorkingDir: f.repo}})
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.NotFound), writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "gpt-missing")
}
