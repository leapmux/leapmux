package service

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func (f *accountStoreFixture) setLaunchDefaults(t *testing.T, caller channel.Caller, req *leapmuxv1.SetLaunchDefaultsRequest) (*leapmuxv1.SetLaunchDefaultsResponse, testError) {
	t.Helper()
	resp := &leapmuxv1.SetLaunchDefaultsResponse{}
	refusal := f.callAs(t, caller, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, req, resp)
	return resp, refusal
}

func TestSetLaunchDefaults_CRUDAndCAS(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)

	// Absent object defaults to Smart permissions with unset provider/model/effort.
	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	assert.Nil(t, view.Level().GetLaunchDefaults())
	assert.Empty(t, view.Level().GetLaunchDefaultsChangeId())

	agentCaller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	agentCaller.Agents = []channel.CallingAgent{{ID: "a-1"}}
	assert.Equal(t, agent.PermissionPresetSmart, defaultPermissionToPreset(f.svc.launchDefault(t.Context(), direct(), launchDefaultNewAgent).GetPermission()))
	assert.Equal(t, agent.PermissionPresetSmart, defaultPermissionToPreset(f.svc.launchDefault(t.Context(), agentCaller, launchDefaultNewAgent).GetPermission()))
	assert.Equal(t, agent.PermissionPresetSmart, defaultPermissionToPreset(f.svc.launchDefault(t.Context(), direct(), launchDefaultNewAutomation).GetPermission()))

	// Update new_tabs and opened_by_agents; new_automations stays Smart.
	resp, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-1",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				Model:      "gpt-5.5",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
			OpenedByAgents: &leapmuxv1.LaunchDefault{
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, "ld-1", resp.GetChangeId())
	got := resp.GetDefaults()
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, got.GetNewTabs().GetProvider())
	assert.Equal(t, "gpt-5.5", got.GetNewTabs().GetModel())
	assert.Equal(t, "high", got.GetNewTabs().GetEffort())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT, got.GetNewTabs().GetPermission())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, got.GetOpenedByAgents().GetPermission())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART, got.GetNewAutomations().GetPermission())

	// AccountStoreLevel exposes both LaunchDefaults and LaunchDefaultsChangeId.
	view, err = f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	require.NotNil(t, view.Level().GetLaunchDefaults())
	assert.Equal(t, "ld-1", view.Level().GetLaunchDefaultsChangeId())
	assert.Equal(t, "gpt-5.5", view.Level().GetLaunchDefaults().GetNewTabs().GetModel())

	// Stale expected_change_id (including non-nil "" after creation) returns Aborted without clobbering sibling fields.
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId:         "ld-stale-empty",
		ExpectedChangeId: new(""),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		},
	})
	assert.Equal(t, int32(codes.Aborted), refusal.code)

	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId:         "ld-stale",
		ExpectedChangeId: new("wrong-id"),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
		},
	})
	assert.Equal(t, int32(codes.Aborted), refusal.code)

	// Matching expected_change_id updates only new_automations, preserving new_tabs and opened_by_agents.
	resp, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId:         "ld-2",
		ExpectedChangeId: new("ld-1"),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				Model:      "sonnet",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, "ld-2", resp.GetChangeId())
	assert.Equal(t, "gpt-5.5", resp.GetDefaults().GetNewTabs().GetModel())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, resp.GetDefaults().GetOpenedByAgents().GetPermission())
	assert.Equal(t, "sonnet", resp.GetDefaults().GetNewAutomations().GetModel())

	// Repeated change_id succeeds idempotently.
	repeated, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId:         "ld-2",
		ExpectedChangeId: new("ld-1"),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				Model:      "sonnet",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, "sonnet", repeated.GetDefaults().GetNewAutomations().GetModel())

	// Clearing provider, model, and effort on new_tabs while preserving its permission updates both response and AccountStoreLevel.
	cleared, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId:         "ld-3",
		ExpectedChangeId: new("ld-2"),
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED,
				Model:      "",
				Effort:     "",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, "ld-3", cleared.GetChangeId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, cleared.GetDefaults().GetNewTabs().GetProvider())
	assert.Empty(t, cleared.GetDefaults().GetNewTabs().GetModel())
	assert.Empty(t, cleared.GetDefaults().GetNewTabs().GetEffort())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT, cleared.GetDefaults().GetNewTabs().GetPermission())
	view, err = f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "ld-3", view.Level().GetLaunchDefaultsChangeId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, view.Level().GetLaunchDefaults().GetNewTabs().GetProvider())
	assert.Empty(t, view.Level().GetLaunchDefaults().GetNewTabs().GetModel())
	assert.Empty(t, view.Level().GetLaunchDefaults().GetNewTabs().GetEffort())

	// All-nil defaults rejected with InvalidArgument.
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-empty",
		Defaults: &leapmuxv1.LaunchDefaults{},
	})
	assert.Equal(t, codeInvalidArgument, refusal.code)

	// Invalid enum value refused.
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-bad",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission(99)},
		},
	})
	assert.Equal(t, codeInvalidArgument, refusal.code)

	// Model without provider refused.
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-no-provider",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Model: "gpt-5.5"},
		},
	})
	assert.Equal(t, codeInvalidArgument, refusal.code)

	// Invalid change_id refused.
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		},
	})
	assert.Equal(t, codeInvalidArgument, refusal.code)
}

func TestSetLaunchDefaults_AgentsApplyImmediatelyWithNotice(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	owner := userid.MustNew("user-1")
	require.NoError(t, f.svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "ag-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkspaceID: "ws-1", Title: "Claude",
	}))

	agentCaller := channel.LocalIPCCaller(owner)
	agentCaller.SourceTabID, agentCaller.SourceTabType = "ag-1", leapmuxv1.TabType_TAB_TYPE_AGENT
	agentCaller.Agents = []channel.CallingAgent{{ID: "ag-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}

	// All-nil defaults refused for agent callers too.
	_, refusal := f.setLaunchDefaults(t, agentCaller, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "agent-empty",
		Defaults: &leapmuxv1.LaunchDefaults{},
	})
	assert.Equal(t, codeInvalidArgument, refusal.code)

	// Agent write applies immediately (even while Shared Memory is Off) and creates a MemoryNotice.
	agentResp, refusal := f.setLaunchDefaults(t, agentCaller, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "agent-apply",
		Defaults: &leapmuxv1.LaunchDefaults{
			OpenedByAgents: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				Model:      "gpt-5.5",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, agentResp.GetDefaults().GetOpenedByAgents().GetPermission())

	listResp := &leapmuxv1.ListMemoryNoticesResponse{}
	require.Zero(t, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, listResp))
	require.Len(t, listResp.GetNotices(), 1)
	assert.Equal(t, "launch-defaults", listResp.GetNotices()[0].GetNoticeId())
	assert.True(t, listResp.GetNotices()[0].GetHasPermissionWarning())

	// Agent cannot dismiss its own memory notice.
	dismissRefusal := f.callAs(t, agentCaller, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
		NoticeId: "launch-defaults",
		Action:   &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &emptypb.Empty{}},
		ChangeId: "agent-dismiss-blocked",
	}, &leapmuxv1.SetMemoryNoticeResponse{})
	assert.Equal(t, int32(codes.PermissionDenied), dismissRefusal.code)

	// A user terminal tab (no calling agents) applies immediately and clears the active notice.
	userTermCaller := channel.LocalIPCCaller(owner)
	userTermCaller.SourceTabID, userTermCaller.SourceTabType = "term-user", leapmuxv1.TabType_TAB_TYPE_TERMINAL
	userResp, refusal := f.setLaunchDefaults(t, userTermCaller, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "user-term-ok",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
		},
	})
	require.Zero(t, refusal)
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, userResp.GetDefaults().GetNewTabs().GetPermission())

	listResp2 := &leapmuxv1.ListMemoryNoticesResponse{}
	require.Zero(t, f.callAs(t, direct(), leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, listResp2))
	assert.Empty(t, listResp2.GetNotices(), "user edit clears active launch defaults notice")
}

func TestSetLaunchDefaults_RefusesOffline(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.offline.Store(true)

	_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "offline-1",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT},
		},
	})
	assert.Equal(t, int32(codes.Unavailable), refusal.code)
}

func newLaunchDefaultsRegistry(t *testing.T, installed ...leapmuxv1.AgentProvider) *agent.Registry {
	t.Helper()
	if len(installed) == 0 {
		installed = []leapmuxv1.AgentProvider{
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
			leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
		}
	}
	allowed := map[leapmuxv1.AgentProvider]bool{}
	for _, p := range installed {
		allowed[p] = true
	}
	regs := providers.Registrations()
	for i := range regs {
		if allowed[regs[i].Provider] {
			regs[i].Locator = agenttest.RetryableLocator("program", func(context.Context) bool { return true })
			regs[i].Fork.ActiveSource, regs[i].Fork.StoredSource = true, true
		} else {
			regs[i].Locator = agenttest.MissingLocator()
		}
	}
	registry, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	return registry
}

func recordLaunchOptions(t *testing.T, svc *Service) (get func() []agent.Options, reset func()) {
	t.Helper()
	var mu sync.Mutex
	var launches []agent.Options
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		mu.Lock()
		launches = append(launches, opts)
		mu.Unlock()
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
			groups := []*leapmuxv1.AvailableOptionGroup{
				{Id: agent.OptionIDPermissionMode, CurrentValue: opts.PermissionMode()},
			}
			if profile := opts.Get(contracts.CodexOptionPermissionProfile); profile != "" {
				groups = append(groups, &leapmuxv1.AvailableOptionGroup{
					Id: contracts.CodexOptionPermissionProfile, CurrentValue: profile,
				})
			}
			return &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), groups: groups}, nil
		})
	}
	return func() []agent.Options {
			mu.Lock()
			defer mu.Unlock()
			out := make([]agent.Options, len(launches))
			copy(out, launches)
			return out
		}, func() {
			mu.Lock()
			launches = nil
			mu.Unlock()
		}
}

func TestOpenAgent_LaunchDefaultsProviderModelEffortAndPrecedence(t *testing.T) {
	t.Parallel()
	const (
		claudeProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		codexProvider  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		piProvider     = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	)

	f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t, claudeProvider, codexProvider, piProvider)))
	defer drainAllInFlight(f.svc)
	getLaunches, resetLaunches := recordLaunchOptions(t, f.svc)
	repo := initRepo(t)

	// Set new_tabs = Claude / opus / high / Bypass, opened_by_agents = Codex / gpt-5.4 / medium / AgentDefault.
	_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-full",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   claudeProvider,
				Model:      "opus",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
			OpenedByAgents: &leapmuxv1.LaunchDefault{
				Provider:   codexProvider,
				Model:      "gpt-5.4",
				Effort:     "medium",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
			},
		},
	})
	require.Zero(t, refusal)

	openWith := func(caller channel.Caller, req *leapmuxv1.OpenAgentRequest) agent.Options {
		t.Helper()
		resetLaunches()
		w := openAgentAs(t, f.d, caller, req)
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		launches := getLaunches()
		require.Len(t, launches, 1)
		return launches[0]
	}

	// 1. User opens fresh tab with no provider/model/effort/permissions -> gets new_tabs defaults.
	callerOpts := map[string]string{}
	req := &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, Options: callerOpts},
	}
	opts := openWith(direct(), req)
	assert.Equal(t, claudeProvider, opts.AgentProvider)
	assert.Equal(t, "opus", opts.Get(agent.OptionIDModel))
	assert.Equal(t, "high", opts.Get(agent.OptionIDEffort))
	assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
	// Caller's input Options map must NEVER be mutated when role == nil.
	assert.Empty(t, callerOpts)

	// 2. Agent caller opens child with no provider/model/effort/permissions -> gets opened_by_agents defaults.
	agentCaller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	agentCaller.Agents = []channel.CallingAgent{{ID: "parent-1", Provider: claudeProvider}}
	opts = openWith(agentCaller, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo},
	})
	assert.Equal(t, codexProvider, opts.AgentProvider)
	assert.Equal(t, "gpt-5.4", opts.Get(agent.OptionIDModel))
	assert.Equal(t, "medium", opts.Get(agent.OptionIDEffort))
	assert.Nil(t, opts.RequiredPermissionPreset)

	// 3. Cross-provider isolation: user explicitly picks Codex while new_tabs is Claude / opus / high / Bypass.
	// Model and effort are skipped; permission Bypass still applies!
	opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
	})
	assert.Equal(t, codexProvider, opts.AgentProvider)
	assert.NotEqual(t, "opus", opts.Get(agent.OptionIDModel))
	assert.Empty(t, opts.Get(agent.OptionIDEffort))
	assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())

	// 4. Role partial override: Role sets Claude / sonnet (no effort, no permissions).
	// Result: Claude / sonnet (Role) / high (LaunchDefault) / Bypass (LaunchDefault).
	f.change(t, "role-claude-sonnet", &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + "role-claude-sonnet",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRole{
			MemoryRole: &leapmuxv1.MemoryRole{
				Name:   "Claude Sonnet",
				Agents: []*leapmuxv1.RoleAgent{{Provider: claudeProvider, Model: "sonnet"}},
			},
		},
	})
	opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, RoleId: new("role-claude-sonnet")},
	})
	assert.Equal(t, claudeProvider, opts.AgentProvider)
	assert.Equal(t, "sonnet", opts.Get(agent.OptionIDModel))
	assert.Equal(t, "high", opts.Get(agent.OptionIDEffort))
	assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())

	// 5. Explicit model beats Role and LaunchDefault.
	opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repo,
			RoleId:     new("role-claude-sonnet"),
			Options:    map[string]string{agent.OptionIDModel: "haiku"},
		},
	})
	assert.Equal(t, "haiku", opts.Get(agent.OptionIDModel))
	// Haiku has no effort axis in Claude's static catalog -> default effort "high" is skipped gracefully!
	assert.Empty(t, opts.Get(agent.OptionIDEffort))

	// 6. Provider-less Role with Smart preset + Codex default provider + contradicting Codex permission_profile:
	// choicesOfRole evaluates PreferredPermissionPreset against Codex (not hardcoded Claude), so Smart yields without InvalidArgument.
	f.change(t, "role-providerless-smart", &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + "role-providerless-smart",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRole{
			MemoryRole: &leapmuxv1.MemoryRole{
				Name:   "Providerless Smart",
				Agents: []*leapmuxv1.RoleAgent{{Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetSmart}}},
			},
		},
	})
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-codex-providerless",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   codexProvider,
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Zero(t, refusal)
	opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repo,
			RoleId:     new("role-providerless-smart"),
			Options:    map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly},
		},
	})
	assert.Equal(t, codexProvider, opts.AgentProvider)
	assert.Nil(t, opts.RequiredPermissionPreset)
	assert.Equal(t, codex.ProfileReadOnly, opts.Get(contracts.CodexOptionPermissionProfile))

	// Provider-less Role with a Pi model + new_tabs.provider = Pi: checkModelOfRole checks Pi's catalog, not Claude's.
	persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, claudeProvider, []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "opus"}},
	}})
	persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, piProvider, []*leapmuxv1.AvailableOptionGroup{{
		Id: agent.OptionIDModel, Mutable: true, Options: []*leapmuxv1.AvailableOption{{Id: "pi-special"}},
	}})
	f.change(t, "role-providerless-pi-model", &leapmuxv1.StoredObject{
		ObjectId:  seal.MemoryObjectPrefix + "role-providerless-pi-model",
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MemoryRole{
			MemoryRole: &leapmuxv1.MemoryRole{
				Name:   "Providerless Pi Model",
				Agents: []*leapmuxv1.RoleAgent{{Model: "pi-special"}},
			},
		},
	})
	_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "ld-pi",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs: &leapmuxv1.LaunchDefault{
				Provider:   piProvider,
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			},
		},
	})
	require.Zero(t, refusal)
	opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, RoleId: new("role-providerless-pi-model")},
	})
	assert.Equal(t, piProvider, opts.AgentProvider)
	assert.Equal(t, "pi-special", opts.Get(agent.OptionIDModel))
}

func TestOpenAgent_LaunchDefaultsGracefulDegradation(t *testing.T) {
	t.Parallel()
	const (
		claudeProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		codexProvider  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		qoderProvider  = leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER
		zcodeProvider  = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
		grokProvider   = leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	)

	t.Run("default provider not installed on worker falls back while keeping permission", func(t *testing.T) {
		t.Parallel()
		// Only Claude is installed; Codex is NOT installed.
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t, claudeProvider)))
		defer drainAllInFlight(f.svc)
		getLaunches, _ := recordLaunchOptions(t, f.svc)
		repo := initRepo(t)

		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-missing-provider",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   codexProvider,
					Model:      "gpt-5.5",
					Effort:     "high",
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
				},
			},
		})
		require.Zero(t, refusal)

		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		launches := getLaunches()
		require.Len(t, launches, 1)
		assert.Equal(t, claudeProvider, launches[0].AgentProvider)
		assert.NotEqual(t, "gpt-5.5", launches[0].Get(agent.OptionIDModel))
		assert.Empty(t, launches[0].Get(agent.OptionIDEffort))
		assert.Equal(t, agent.PermissionPresetBypass, launches[0].RequiredPermissionPreset.GetKind())
	})

	t.Run("cached catalog filtering for model and effort across provider families", func(t *testing.T) {
		t.Parallel()
		const copilotProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t, claudeProvider, codexProvider, qoderProvider, zcodeProvider, grokProvider, copilotProvider)))
		defer drainAllInFlight(f.svc)
		getLaunches, resetLaunches := recordLaunchOptions(t, f.svc)
		repo := initRepo(t)

		// (a) Non-empty cached catalog missing default.model skips default.model cleanly.
		persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, codexProvider, []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "gpt-5.4",
				Options: []*leapmuxv1.AvailableOption{
					{
						Id: "gpt-5.4",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{{
							Id:      agent.OptionIDEffort,
							Mutable: true,
							Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "medium"}, {Id: "high"}},
						}},
					},
				},
			},
		})
		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-missing-model",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   codexProvider,
					Model:      "nonexistent-model-99",
					Effort:     "high",
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
				},
			},
		})
		require.Zero(t, refusal)
		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		launches := getLaunches()
		require.Len(t, launches, 1)
		assert.NotEqual(t, "nonexistent-model-99", launches[0].Get(agent.OptionIDModel))
		assert.Equal(t, "high", launches[0].Get(agent.OptionIDEffort), "effort valid for default model gpt-5.4 still applies")

		// (b) Qoder: non-ManagesEffort provider with cached model list (empty SubGroups) + model-independent top-level effort group.
		persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, qoderProvider, []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "qoder-default",
				Options:      []*leapmuxv1.AvailableOption{{Id: "qoder-default"}},
			},
			{
				Id:      agent.OptionIDEffort,
				Mutable: true,
				Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}},
			},
		})
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-qoder-ok",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: qoderProvider,
					Effort:   "high",
				},
			},
		})
		require.Zero(t, refusal)
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: qoderProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Equal(t, "high", getLaunches()[0].Get(agent.OptionIDEffort))

		// Unsupported Qoder effort is skipped (re-seed catalog since the stub agent above only reports permissionMode).
		persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, qoderProvider, []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "qoder-default",
				Options:      []*leapmuxv1.AvailableOption{{Id: "qoder-default"}},
			},
			{
				Id:      agent.OptionIDEffort,
				Mutable: true,
				Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}},
			},
		})
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-qoder-bad",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: qoderProvider,
					Effort:   "ultra",
				},
			},
		})
		require.Zero(t, refusal)
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: qoderProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Empty(t, getLaunches()[0].Get(agent.OptionIDEffort))

		// (c) ZCode: non-ManagesEffort provider whose cached top-level effort group belongs to model A,
		// while launching model B with NO per-model effort sub-group -> must NOT apply model A's effort!
		persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, zcodeProvider, []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "model-a",
				Options: []*leapmuxv1.AvailableOption{
					{
						Id: "model-a",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{{
							Id:      agent.OptionIDEffort,
							Mutable: true,
							Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}},
						}},
					},
					{
						Id: "model-b",
						// No effort sub-group!
					},
				},
			},
			{
				// Top-level effort group from model-a when cached.
				Id:      agent.OptionIDEffort,
				Mutable: true,
				Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}},
			},
		})
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-zcode",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: zcodeProvider,
					Model:    "model-a",
					Effort:   "high",
				},
			},
		})
		require.Zero(t, refusal)
		// Launching model-b explicitly skips default effort "high" because model-b has no effort sub-group.
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repo,
				AgentProvider: zcodeProvider,
				Options:       map[string]string{agent.OptionIDModel: "model-b"},
			},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Equal(t, "model-b", getLaunches()[0].Get(agent.OptionIDModel))
		assert.Empty(t, getLaunches()[0].Get(agent.OptionIDEffort))

		// Launching default model-a applies "high".
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: zcodeProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Equal(t, "model-a", getLaunches()[0].Get(agent.OptionIDModel))
		assert.Equal(t, "high", getLaunches()[0].Get(agent.OptionIDEffort))

		// (d) Provider without OptionIDEffort (Grok Build) skips default effort.
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-grok",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: grokProvider,
					Effort:   "high",
				},
			},
		})
		require.Zero(t, refusal)
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: grokProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Empty(t, getLaunches()[0].Get(agent.OptionIDEffort))

		// (e) Dynamic ManagesEffort provider with DefaultModels == nil (GitHub Copilot) and def.Model == ""
		// validates default effort against ResolvePreLaunchModel from the cached catalog.
		copilotCatalog := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "copilot-default",
				Options: []*leapmuxv1.AvailableOption{
					{
						Id: "copilot-default",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{{
							Id:      agent.OptionIDEffort,
							Mutable: true,
							Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "medium"}},
						}},
					},
				},
			},
		}
		require.True(t, persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, copilotProvider, copilotCatalog))
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-copilot-bad",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: copilotProvider,
					Model:    "",
					Effort:   "xhigh",
				},
			},
		})
		require.Zero(t, refusal)
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: copilotProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Empty(t, getLaunches()[0].Get(agent.OptionIDEffort))

		require.True(t, persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, copilotProvider, copilotCatalog))
		_, refusal = f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-copilot-ok",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider: copilotProvider,
					Model:    "",
					Effort:   "medium",
				},
			},
		})
		require.Zero(t, refusal)
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: copilotProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Equal(t, "medium", getLaunches()[0].Get(agent.OptionIDEffort))

		// When the cached default model has NO effort sub-group (while another cached model does),
		// PreLaunchOptionGroups omits any top-level effort group; skipping "medium" proves
		// ResolvePreLaunchModel resolved "copilot-no-effort" rather than falling into the uncached else branch.
		copilotNoEffortDefaultCatalog := []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Mutable:      true,
				DefaultValue: "copilot-no-effort",
				Options: []*leapmuxv1.AvailableOption{
					{Id: "copilot-no-effort"},
					{
						Id: "copilot-with-effort",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{{
							Id:      agent.OptionIDEffort,
							Mutable: true,
							Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "medium"}},
						}},
					},
				},
			},
		}
		require.True(t, persistSanitizedProviderOptionCatalog(t.Context(), f.svc.Queries, copilotProvider, copilotNoEffortDefaultCatalog))
		resetLaunches()
		w = openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: copilotProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		assert.Empty(t, getLaunches()[0].Get(agent.OptionIDEffort))
	})

	t.Run("validates additional_dirs synchronously against launch-default resolved provider", func(t *testing.T) {
		t.Parallel()
		const piProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t, claudeProvider, piProvider)))
		defer drainAllInFlight(f.svc)
		repo := initRepo(t)
		extraDir := t.TempDir()

		// Pi does not support AdditionalDirs on fresh launches, while Claude Code does.
		// OpenAgent with UNSPECIFIED provider and new_tabs.provider = Pi must reject AdditionalDirs synchronously.
		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "ld-pi-dirs",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   piProvider,
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
				},
			},
		})
		require.Zero(t, refusal)

		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Creation: &leapmuxv1.TabCreation{TabId: "pi-dirs-rejected"},
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:     repo,
				AdditionalDirs: []string{extraDir},
			},
		})
		require.NotEmpty(t, w.errors, "Pi launch default must reject additional_dirs synchronously")
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		_, err := f.svc.Queries.GetAgentByID(t.Context(), "pi-dirs-rejected")
		assert.ErrorIs(t, err, sql.ErrNoRows, "rejected OpenAgent must not persist an agent row")
	})
}

func TestOpenAgent_LaunchDefaultsPermissionOrder(t *testing.T) {
	t.Parallel()
	const (
		codexProvider  = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		hermesProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
		piProvider     = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	)

	f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t, codexProvider, hermesProvider, piProvider)))
	defer drainAllInFlight(f.svc)
	getLaunches, resetLaunches := recordLaunchOptions(t, f.svc)
	repo := initRepo(t)

	saveRole := func(changeID, roleID string, role *leapmuxv1.MemoryRole) {
		t.Helper()
		f.change(t, changeID, &leapmuxv1.StoredObject{
			ObjectId:  seal.MemoryObjectPrefix + roleID,
			ChangedBy: changedByUser(),
			Body:      &leapmuxv1.StoredObject_MemoryRole{MemoryRole: role},
		})
	}
	saveRole("role-codex-mode", "role-codex-mode", &leapmuxv1.MemoryRole{
		Name: "Codex Mode",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    codexProvider,
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: codex.ModeUnlessTrusted},
		}},
	})
	saveRole("role-hermes-mode", "role-hermes-mode", &leapmuxv1.MemoryRole{
		Name: "Hermes Mode",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    hermesProvider,
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: contracts.HermesPermissionModeAsk},
		}},
	})
	saveRole("role-pi-mode", "role-pi-mode", &leapmuxv1.MemoryRole{
		Name: "Pi Mode",
		Agents: []*leapmuxv1.RoleAgent{{
			Provider:    piProvider,
			Permissions: &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: "custom"},
		}},
	})
	saveRole("role-smart", "role-smart", &leapmuxv1.MemoryRole{
		Name:   "Smart Role",
		Agents: []*leapmuxv1.RoleAgent{{Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetSmart}}},
	})
	saveRole("role-bypass", "role-bypass", &leapmuxv1.MemoryRole{
		Name:   "Bypass Role",
		Agents: []*leapmuxv1.RoleAgent{{Permissions: &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: agent.PermissionPresetBypass}}},
	})
	saveRole("role-plain", "role-plain", &leapmuxv1.MemoryRole{
		Name:         "Plain Role",
		Instructions: "Keep answers short.",
	})

	changeSeq := 0
	setNewTabs := func(t *testing.T, pref leapmuxv1.DefaultPermission) {
		t.Helper()
		changeSeq++
		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: fmt.Sprintf("order-pref-%d", changeSeq),
			Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: pref}},
		})
		require.Zero(t, refusal)
	}

	openLaunch := func(t *testing.T, launch *leapmuxv1.AgentLaunch) agent.Options {
		t.Helper()
		resetLaunches()
		launch.WorkingDir = repo
		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: launch})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		launches := getLaunches()
		require.Len(t, launches, 1)
		return launches[0]
	}

	openRefused := func(t *testing.T, launch *leapmuxv1.AgentLaunch) {
		t.Helper()
		resetLaunches()
		launch.WorkingDir = repo
		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{Launch: launch})
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		assert.Empty(t, getLaunches())
	}

	// 1. Program with both Smart and Bypass presets: Codex.
	t.Run("codex (both presets)", func(t *testing.T) {
		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS)

		opts := openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, PermissionPreset: agent.PermissionPresetSmart})
		assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeApproveForMe, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, Options: map[string]string{agent.OptionIDPermissionMode: codex.ModeUnlessTrusted}})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ModeUnlessTrusted, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, DefaultPermissions: true, RoleId: new("role-bypass")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ModeAskForApproval, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, RoleId: new("role-codex-mode")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ModeUnlessTrusted, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, RoleId: new("role-smart")})
		assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeApproveForMe, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider, RoleId: new("role-plain")})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeNever, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeNever, opts.PermissionMode())

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider})
		assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeApproveForMe, opts.PermissionMode())

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: codexProvider})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ModeAskForApproval, opts.PermissionMode())
	})

	// 2. Program with only Bypass preset: Hermes.
	t.Run("hermes (bypass only)", func(t *testing.T) {
		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT)

		opts := openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, PermissionPreset: agent.PermissionPresetBypass})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, contracts.HermesPermissionModeYolo, opts.PermissionMode())

		openRefused(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, PermissionPreset: agent.PermissionPresetSmart})

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, Options: map[string]string{agent.OptionIDPermissionMode: contracts.HermesPermissionModeAsk}})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, contracts.HermesPermissionModeAsk, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, DefaultPermissions: true, RoleId: new("role-bypass")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, contracts.HermesPermissionModeAsk, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, RoleId: new("role-hermes-mode")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, contracts.HermesPermissionModeAsk, opts.PermissionMode())

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, RoleId: new("role-bypass")})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, contracts.HermesPermissionModeYolo, opts.PermissionMode())
		openRefused(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, RoleId: new("role-smart")})

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider, RoleId: new("role-plain")})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, contracts.HermesPermissionModeYolo, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, contracts.HermesPermissionModeYolo, opts.PermissionMode())

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, contracts.HermesPermissionModeAsk, opts.PermissionMode())

		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT)
		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: hermesProvider})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, contracts.HermesPermissionModeAsk, opts.PermissionMode())
	})

	// 3. Program with no presets: Pi.
	t.Run("pi (no presets)", func(t *testing.T) {
		setNewTabs(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS)

		openRefused(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, PermissionPreset: agent.PermissionPresetSmart})
		openRefused(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, PermissionPreset: agent.PermissionPresetBypass})

		opts := openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, Options: map[string]string{agent.OptionIDPermissionMode: "custom"}})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, "custom", opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, DefaultPermissions: true})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Empty(t, opts.PermissionMode())

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, RoleId: new("role-pi-mode")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, "custom", opts.PermissionMode())

		openRefused(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, RoleId: new("role-bypass")})

		opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider, RoleId: new("role-plain")})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Empty(t, opts.PermissionMode())

		for _, pref := range []leapmuxv1.DefaultPermission{
			leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
		} {
			setNewTabs(t, pref)
			opts = openLaunch(t, &leapmuxv1.AgentLaunch{AgentProvider: piProvider})
			assert.Nil(t, opts.RequiredPermissionPreset, pref.String())
			assert.Empty(t, opts.PermissionMode(), pref.String())
		}
	})
}

func TestOpenAgent_LaunchDefaultsCallersAndBoundaries(t *testing.T) {
	t.Parallel()
	const codexProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	owner := userid.MustNew("user-1")

	t.Run("who starts it, session boundaries, and contradicting option", func(t *testing.T) {
		t.Parallel()
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t)))
		defer drainAllInFlight(f.svc)
		getLaunches, resetLaunches := recordLaunchOptions(t, f.svc)
		repo := initRepo(t)

		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "callers-pref",
			Defaults: &leapmuxv1.LaunchDefaults{
				NewTabs: &leapmuxv1.LaunchDefault{
					Provider:   codexProvider,
					Model:      "gpt-5.4",
					Effort:     "high",
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
				},
				OpenedByAgents: &leapmuxv1.LaunchDefault{
					Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
				},
			},
		})
		require.Zero(t, refusal)

		openWith := func(caller channel.Caller, req *leapmuxv1.OpenAgentRequest) agent.Options {
			t.Helper()
			resetLaunches()
			w := openAgentAs(t, f.d, caller, req)
			require.Empty(t, w.errors)
			f.svc.AgentStartup.WaitForInFlight()
			launches := getLaunches()
			require.Len(t, launches, 1)
			return launches[0]
		}

		// User -> new_tabs (Smart).
		opts := openWith(direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		assert.Equal(t, agent.PermissionPresetSmart, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeApproveForMe, opts.PermissionMode())
		assert.Equal(t, "gpt-5.4", opts.Get(agent.OptionIDModel))
		assert.Equal(t, "high", opts.Get(agent.OptionIDEffort))

		// Agent -> opened_by_agents (Bypass).
		agentCaller := channel.LocalIPCCaller(owner)
		agentCaller.SourceTabID, agentCaller.SourceTabType = "ag-1", leapmuxv1.TabType_TAB_TYPE_AGENT
		agentCaller.Agents = []channel.CallingAgent{{ID: "ag-1", Provider: codexProvider}}
		opts = openWith(agentCaller, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeNever, opts.PermissionMode())

		// Terminal opened by an agent -> opened_by_agents (Bypass).
		agentTermCaller := channel.LocalIPCCaller(owner)
		agentTermCaller.SourceTabID, agentTermCaller.SourceTabType = "term-1", leapmuxv1.TabType_TAB_TYPE_TERMINAL
		agentTermCaller.Agents = []channel.CallingAgent{{ID: "ag-1", Provider: codexProvider}}
		opts = openWith(agentTermCaller, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeNever, opts.PermissionMode())

		// Relayed call of an agent -> opened_by_agents (Bypass).
		relayedAgentCaller := channel.LocalIPCCaller(owner)
		relayedAgentCaller.Origin = channel.CallerOriginRelay
		relayedAgentCaller.RelayWorkerID = "worker-remote"
		relayedAgentCaller.Agents = []channel.CallingAgent{{ID: "ag-remote", Provider: codexProvider}}
		opts = openWith(relayedAgentCaller, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeNever, opts.PermissionMode())

		// Stated option contradicting the preset yields.
		opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repo,
				AgentProvider: codexProvider,
				Options:       map[string]string{contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly},
			},
		})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ProfileReadOnly, opts.Get(contracts.CodexOptionPermissionProfile))
		assert.Equal(t, codex.ModeAskForApproval, opts.PermissionMode())

		// Seed a source agent with ModeUnlessTrusted + session for fork, resume, and copy-of-settings checks.
		require.NoError(t, f.svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID: "source-agent", Title: "Source", AgentProvider: codexProvider, WorkingDir: repo,
		}))
		require.NoError(t, f.svc.Queries.SetAgentOptions(t.Context(), db.SetAgentOptionsParams{
			ID: "source-agent",
			Options: marshalOptions(OptionMap{
				agent.OptionIDPermissionMode:           codex.ModeUnlessTrusted,
				contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly,
			}),
		}))
		require.NoError(t, f.svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{
			ID: "source-agent", AgentSessionID: "sess-source",
		}))

		// Resume does not apply launch defaults.
		opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
			Launch:        &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
			SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "sess-123"},
		})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Empty(t, opts.Get(agent.OptionIDEffort))

		// Fork does not apply launch defaults.
		opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
			Launch:        &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
			SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "source-agent"}},
		})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Empty(t, opts.Get(agent.OptionIDEffort))

		// Copy of settings does not apply launch defaults.
		opts = openWith(direct(), &leapmuxv1.OpenAgentRequest{
			SessionSource: &leapmuxv1.OpenAgentRequest_SettingsSourceAgentId{SettingsSourceAgentId: "source-agent"},
		})
		assert.Nil(t, opts.RequiredPermissionPreset)
		assert.Equal(t, codex.ModeUnlessTrusted, opts.PermissionMode())
		assert.Equal(t, codex.ProfileReadOnly, opts.Get(contracts.CodexOptionPermissionProfile))
		assert.Empty(t, opts.Get(agent.OptionIDEffort))
	})

	t.Run("program refuses smart at startup and falls back to default", func(t *testing.T) {
		t.Parallel()
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t)))
		defer drainAllInFlight(f.svc)
		repo := initRepo(t)

		var mu sync.Mutex
		var attempts []agent.Options
		f.svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
			mu.Lock()
			attempts = append(attempts, opts)
			mu.Unlock()
			if opts.RequiredPermissionPreset.GetKind() == agent.PermissionPresetSmart {
				return nil, fmt.Errorf("%w: smart disabled in account", agent.ErrPermissionPresetUnavailable)
			}
			return f.svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
				return &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), groups: []*leapmuxv1.AvailableOptionGroup{
					{Id: agent.OptionIDPermissionMode, CurrentValue: opts.PermissionMode()},
					{Id: contracts.CodexOptionPermissionProfile, CurrentValue: opts.Get(contracts.CodexOptionPermissionProfile)},
				}}, nil
			})
		}

		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		require.Empty(t, w.errors)
		agentID := decodeOpenAgentResponse(t, w).GetAgent().GetId()
		f.svc.AgentStartup.WaitForInFlight()

		mu.Lock()
		gotAttempts := append([]agent.Options(nil), attempts...)
		mu.Unlock()
		require.Len(t, gotAttempts, 2)
		assert.Equal(t, agent.PermissionPresetSmart, gotAttempts[0].RequiredPermissionPreset.GetKind())
		assert.Nil(t, gotAttempts[1].RequiredPermissionPreset)
		assert.True(t, f.svc.Agents.HasAgent(agentID))
		row := requireAgentRow(t, f.svc, agentID)
		assert.Empty(t, row.StartupError)
	})

	t.Run("worker without first copy defaults to smart", func(t *testing.T) {
		t.Parallel()
		f := setupAccountStoreService(t, withRegistry(newLaunchDefaultsRegistry(t)))
		defer drainAllInFlight(f.svc)
		f.calls.TamperSync = func(resp *leapmuxv1.SyncAccountStoreResponse) {
			resp.Step = &leapmuxv1.SyncAccountStoreResponse_WaitForCopy{WaitForCopy: &emptypb.Empty{}}
		}
		f.svc.AccountStore.Refresh(t.Context())
		view, err := f.svc.AccountStore.View(t.Context())
		require.NoError(t, err)
		require.True(t, view.NeverHadCopy())

		_, refusal := f.setLaunchDefaults(t, direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "wait-copy-refused",
			Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS}},
		})
		assert.Equal(t, codeFailedPrecondition, refusal.code)

		getLaunches, _ := recordLaunchOptions(t, f.svc)
		repo := initRepo(t)
		w := openAgentAs(t, f.d, direct(), &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, AgentProvider: codexProvider},
		})
		require.Empty(t, w.errors)
		f.svc.AgentStartup.WaitForInFlight()
		launches := getLaunches()
		require.Len(t, launches, 1)
		assert.Equal(t, agent.PermissionPresetSmart, launches[0].RequiredPermissionPreset.GetKind())
		assert.Equal(t, codex.ModeApproveForMe, launches[0].PermissionMode())
	})
}

func TestSetLaunchDefaults_ConcurrentUpdates(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wA, wB := newTestWriter(), newTestWriter()
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		f.svc.handleSetLaunchDefaults(t.Context(), direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "concurrent-a",
			Defaults: &leapmuxv1.LaunchDefaults{NewTabs: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS}},
		}, wA)
	}()
	go func() {
		defer wg.Done()
		<-start
		f.svc.handleSetLaunchDefaults(t.Context(), direct(), &leapmuxv1.SetLaunchDefaultsRequest{
			ChangeId: "concurrent-b",
			Defaults: &leapmuxv1.LaunchDefaults{NewAutomations: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT}},
		}, wB)
	}()
	close(start)
	wg.Wait()

	require.Empty(t, wA.errors)
	require.Len(t, wA.responses, 1)
	require.Empty(t, wB.errors)
	require.Len(t, wB.responses, 1)

	view, err := f.svc.AccountStore.View(t.Context())
	require.NoError(t, err)
	got, _ := launchDefaultsIn(view)
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, got.GetNewTabs().GetPermission())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART, got.GetOpenedByAgents().GetPermission())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT, got.GetNewAutomations().GetPermission())
}

func TestAutomation_LaunchDefaultsSaveImmutabilityAndRunStartup(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(), withRegistry(newLaunchDefaultsRegistry(t)))
	f.svc.AccountStore.Refresh(t.Context())

	_, refusal := callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-caller-pref",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs:        &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT},
			OpenedByAgents: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT},
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				Model:      "gpt-5.4",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Nil(t, refusal)

	// 1. An agent saving a new Automation uses "New automations" (Codex / gpt-5.4 / high / Bypass), not "Opened by agents".
	agentCaller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	agentCaller.SourceTabID, agentCaller.SourceTabType = "author-agent", leapmuxv1.TabType_TAB_TYPE_AGENT
	agentCaller.Agents = []channel.CallingAgent{{ID: "author-agent", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}}
	require.NoError(t, f.svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "author-agent", Title: "Author", WorkingDir: f.svc.HomeDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	specByAgent := newSpec(timeEvent("", "daily 09:00"))
	specByAgent.Launch = &leapmuxv1.AgentLaunch{Scratch: true}
	savedByAgent := f.saved(t, agentCaller, "by-agent", 0, specByAgent)
	storedByAgent := f.specOf(t, "by-agent")
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, storedByAgent.GetLaunch().GetAgentProvider())
	assert.Equal(t, "gpt-5.4", storedByAgent.GetLaunch().GetOptions()[agent.OptionIDModel])
	assert.Equal(t, "high", storedByAgent.GetLaunch().GetOptions()[agent.OptionIDEffort])
	assert.Equal(t, bypassPreset, storedByAgent.GetLaunch().GetPermissionPreset())
	assert.False(t, storedByAgent.GetLaunch().GetDefaultPermissions())

	// Idempotent retry (expected == 0, present != nil) returns the created Automation instead of AlreadyExists.
	retried := f.saved(t, agentCaller, "by-agent", 0, specByAgent)
	assert.Equal(t, savedByAgent.GetRevision(), retried.GetRevision())

	// 2. Changing new_automations later changes no existing Automation (neither stored nor after an unrelated edit).
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-smart-later",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				Model:      "opus",
				Effort:     "medium",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
			},
		},
	})
	require.Nil(t, refusal)

	edited := f.specOf(t, "by-agent")
	edited.Name = "Renamed Automation"
	f.saved(t, userCaller(), "by-agent", savedByAgent.GetRevision(), edited)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, f.specOf(t, "by-agent").GetLaunch().GetAgentProvider())
	assert.Equal(t, "gpt-5.4", f.specOf(t, "by-agent").GetLaunch().GetOptions()[agent.OptionIDModel])
	assert.Equal(t, bypassPreset, f.specOf(t, "by-agent").GetLaunch().GetPermissionPreset())

	// 3. A program without the default preset (Hermes when new_automations=SMART) stores default_permissions=true.
	specHermes := newSpec(timeEvent("", "daily 09:00"))
	specHermes.Launch = &leapmuxv1.AgentLaunch{Scratch: true, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES}
	f.saved(t, userCaller(), "hermes-default", 0, specHermes)
	storedHermes := f.specOf(t, "hermes-default")
	assert.Equal(t, noPreset, storedHermes.GetLaunch().GetPermissionPreset())
	assert.True(t, storedHermes.GetLaunch().GetDefaultPermissions())

	// 4. Switch ALL defaults to Claude/opus/high/BYPASS, then start a run of the default_permissions Hermes Automation.
	// Its run MUST ignore account launch defaults completely!
	_, refusal = callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "all-bypass-before-run",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewTabs:        &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, Effort: "high", Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
			OpenedByAgents: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, Effort: "high", Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
			NewAutomations: &leapmuxv1.LaunchDefault{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, Effort: "high", Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS},
		},
	})
	require.Nil(t, refusal)

	var mu sync.Mutex
	var runLaunches []agent.Options
	origStart := f.svc.startAgentFn
	f.svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		mu.Lock()
		runLaunches = append(runLaunches, opts)
		mu.Unlock()
		return origStart(ctx, opts, sink)
	}

	_, err := f.engine().RunNow(t.Context(), userCaller(), "hermes-default", "run-hermes-default", "")
	require.NoError(t, err)
	f.quiet(t)
	f.svc.AgentStartup.WaitForInFlight()

	mu.Lock()
	gotLaunches := append([]agent.Options(nil), runLaunches...)
	mu.Unlock()
	require.Len(t, gotLaunches, 1)
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, gotLaunches[0].AgentProvider)
	assert.Nil(t, gotLaunches[0].RequiredPermissionPreset)
	assert.Nil(t, gotLaunches[0].PreferredPermissionPreset)
	assert.Equal(t, contracts.HermesPermissionModeAsk, gotLaunches[0].PermissionMode())
	assert.Empty(t, gotLaunches[0].Get(agent.OptionIDEffort))
}

func TestAutomationSave_DefaultPermissionsOverrideAndContradiction(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(), withRegistry(newLaunchDefaultsRegistry(t)))
	f.svc.AccountStore.Refresh(t.Context())

	_, refusal := callRPC[leapmuxv1.SetLaunchDefaultsResponse](t, f, userCaller(), leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, &leapmuxv1.SetLaunchDefaultsRequest{
		ChangeId: "auto-bypass",
		Defaults: &leapmuxv1.LaunchDefaults{
			NewAutomations: &leapmuxv1.LaunchDefault{
				Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				Model:      "sonnet",
				Effort:     "high",
				Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
			},
		},
	})
	require.Nil(t, refusal)

	// 1. Explicit DefaultPermissions: true overrides new_automations = BYPASS.
	spec := newSpec(timeEvent("", "daily 09:00"))
	spec.Launch = &leapmuxv1.AgentLaunch{
		Scratch:            true,
		AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		DefaultPermissions: true,
		DefaultOptions:     []string{agent.OptionIDModel, agent.OptionIDEffort},
	}
	prepared, faults, err := f.svc.prepareAutomationSpec(t.Context(), spec, nil, true)
	require.NoError(t, err)
	assert.Empty(t, faults)
	assert.True(t, prepared.GetLaunch().GetDefaultPermissions())
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, prepared.GetLaunch().GetPermissionPreset())
	assert.Empty(t, prepared.GetLaunch().GetOptions()[agent.OptionIDModel], "default_options suppresses launch-default model")
	assert.Empty(t, prepared.GetLaunch().GetOptions()[agent.OptionIDEffort], "default_options suppresses launch-default effort")
	assert.Empty(t, prepared.GetLaunch().GetDefaultOptions(), "default_options is stripped before storing on Automations")

	// 2. Contradicting DefaultPermissions: true + PermissionPreset: SMART returns agent.permissions fault.
	conflict := newSpec(timeEvent("", "daily 09:00"))
	conflict.Launch = &leapmuxv1.AgentLaunch{
		Scratch:            true,
		AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		DefaultPermissions: true,
		PermissionPreset:   agent.PermissionPresetSmart,
	}
	_, faults, err = f.svc.prepareAutomationSpec(t.Context(), conflict, nil, true)
	require.NoError(t, err)
	require.Len(t, faults, 1)
	assert.Equal(t, "agent.permissions", faults[0].Field)
}

func TestResolveLaunchDefaultModelAndEffort_UnknownModelAndReadOnlyStub(t *testing.T) {
	t.Parallel()
	reg := newLaunchDefaultsRegistry(t)
	claude := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE

	// 1. Unlisted new model on a per-model effort provider (Claude) passes default effort through
	// instead of rejecting it against an unrelated fallback model's effort list.
	_, effort := reg.ResolveLaunchDefaultModelAndEffort(
		claude,
		nil,
		map[string]string{agent.OptionIDModel: "claude-future-unlisted"},
		nil,
		nil,
		"opus",
		"max",
	)
	assert.Equal(t, "max", effort)

	// 2. Read-only cached model stub (!Mutable) is discarded so a valid default model still applies.
	stub := []*leapmuxv1.AvailableOptionGroup{{
		Id:      agent.OptionIDModel,
		Mutable: false,
		Options: []*leapmuxv1.AvailableOption{{Id: "locked-stub"}},
	}}
	model, _ := reg.ResolveLaunchDefaultModelAndEffort(claude, stub, nil, nil, nil, "opus", "")
	assert.Equal(t, "opus", model)

	// 3. default_options suppresses both model and effort defaults.
	model, effort = reg.ResolveLaunchDefaultModelAndEffort(
		claude, nil, nil, nil,
		[]string{agent.OptionIDModel, agent.OptionIDEffort},
		"opus", "high",
	)
	assert.Empty(t, model)
	assert.Empty(t, effort)
}
