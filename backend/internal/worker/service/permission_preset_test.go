package service

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// onlyAgentOptions returns the stored options of the one agent row.
func onlyAgentOptions(t *testing.T, svc *Service) map[string]string {
	t.Helper()
	ids, err := svc.Queries.ListAllAgentIDs(context.Background())
	require.NoError(t, err)
	require.Len(t, ids, 1, "the spawn must create exactly one agent row")
	row, err := svc.Queries.GetAgentByID(context.Background(), ids[0])
	require.NoError(t, err)
	return parseOptions(row.Options)
}

// ---------- OpenAgent ----------

func TestOpenAgent_PermissionPresetSetsItsOptions(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:       repoDir,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:          map[string]string{agent.OptionIDModel: "opus"},
			PermissionPreset: agent.PermissionPresetBypass,
		},
	}, w)

	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	options := onlyAgentOptions(t, svc)
	assert.Equal(t, contracts.ClaudeModeBypassPermissions, options[agent.OptionIDPermissionMode],
		"the preset replaces the safe mode that a new Claude session asks for")
	assert.Equal(t, "opus", options[agent.OptionIDModel], "the other requested options stay")
}

// Codex's preset sets two axes, and both reach the stored options.
func TestOpenAgent_PermissionPresetSetsEveryAxisOfThePreset(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:       repoDir,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			PermissionPreset: agent.PermissionPresetSmart,
		},
	}, w)

	require.Empty(t, w.errors)
	options := onlyAgentOptions(t, svc)
	smart := map[string]string{agent.OptionIDPermissionMode: codex.ModeApproveForMe, contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace}
	for id, value := range smart {
		assert.Equalf(t, value, options[id], "option %q", id)
	}
}

func TestOpenAgent_RefusesAPermissionPresetThatTheProviderDoesNotOffer(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:       repoDir,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
			PermissionPreset: agent.PermissionPresetSmart,
		},
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, "OpenCode offers no smart permission preset")
	assert.Zero(t, countAgentRows(t, svc), "no DB row on validation failure")
}

func TestOpenAgent_RefusesAPermissionPresetThatConflictsWithAnOption(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:       repoDir,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:          map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan},
			PermissionPreset: agent.PermissionPresetBypass,
		},
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, `the bypass permission preset sets "permissionMode" to "bypassPermissions", and the request sets it to "plan"`)
	assert.Zero(t, countAgentRows(t, svc), "no DB row on validation failure")
}

func TestOpenAgent_RefusesAnExplicitEmptyPermissionPresetOption(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:       repoDir,
			AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:          map[string]string{agent.OptionIDPermissionMode: ""},
			PermissionPreset: agent.PermissionPresetBypass,
		},
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, `the bypass permission preset sets "permissionMode" to "bypassPermissions", and the request sets it to ""`)
	assert.Zero(t, countAgentRows(t, svc))
}

func TestOpenAgent_PrefersTheWholePermissionPreset(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	const profileID = contracts.CodexOptionPermissionProfile
	for _, tc := range []struct {
		name             string
		options          map[string]string
		reportedMode     string
		firstError       error
		wantAttempts     []leapmuxv1.PermissionPresetKind
		wantMode         string
		wantProfile      string
		wantFailure      string
		wantResumeHandle string
	}{
		{
			name: "each Smart option is confirmed", reportedMode: codex.ModeApproveForMe,
			wantAttempts: []leapmuxv1.PermissionPresetKind{agent.PermissionPresetSmart},
			wantMode:     codex.ModeApproveForMe, wantProfile: codex.ProfileWorkspace,
		},
		{
			name: "a partial confirmation restores ordinary options", reportedMode: codex.ModeAskForApproval,
			wantAttempts: []leapmuxv1.PermissionPresetKind{agent.PermissionPresetSmart, 0},
			wantMode:     codex.ModeAskForApproval, wantProfile: codex.ProfileReadOnly,
		},
		{
			name:         "retry resumes the native session that refused Smart",
			firstError:   &agent.PermissionPresetSessionError{ResumeHandle: "existing-thread", Err: agent.ErrPermissionPresetUnavailable},
			wantAttempts: []leapmuxv1.PermissionPresetKind{agent.PermissionPresetSmart, 0},
			wantMode:     codex.ModeAskForApproval, wantProfile: codex.ProfileReadOnly, wantResumeHandle: "existing-thread",
		},
		{
			name: "a conflicting explicit option takes precedence", options: map[string]string{agent.OptionIDPermissionMode: codex.ModeUnlessTrusted},
			wantAttempts: []leapmuxv1.PermissionPresetKind{0},
			wantMode:     codex.ModeUnlessTrusted, wantProfile: codex.ProfileReadOnly,
		},
		{
			name: "an unrelated startup failure is returned", firstError: errors.New("native transport failed"),
			wantAttempts: []leapmuxv1.PermissionPresetKind{agent.PermissionPresetSmart},
			wantMode:     codex.ModeAskForApproval, wantProfile: codex.ProfileReadOnly, wantFailure: "native transport failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registration, ok := testRegistry.Registration(provider)
			require.True(t, ok)
			registration.ProviderOptionDefaults = maps.Clone(registration.ProviderOptionDefaults)
			registration.ProviderOptionDefaults[profileID] = codex.ProfileReadOnly
			svc, d, w := setupTestService(t, withRegistry(agenttest.MustNewRegistry(registration)))
			defer drainAllInFlight(svc)
			var launches []agent.Options
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				launches = append(launches, opts)
				return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
					if len(launches) == 1 && tc.firstError != nil {
						return nil, tc.firstError
					}
					mode := opts.PermissionMode()
					if len(launches) == 1 && tc.reportedMode != "" {
						mode = tc.reportedMode
					}
					return &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), groups: []*leapmuxv1.AvailableOptionGroup{
						{Id: agent.OptionIDPermissionMode, CurrentValue: mode},
						{Id: profileID, CurrentValue: opts.Get(profileID)},
						{Id: contracts.CodexOptionCollaborationMode, CurrentValue: opts.Get(contracts.CodexOptionCollaborationMode)},
					}}, nil
				})
			}
			options := map[string]string{contracts.CodexOptionCollaborationMode: codex.CollaborationPlan}
			maps.Copy(options, tc.options)
			dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir: initRepo(t), AgentProvider: provider, Options: options,
				},
			}, w)
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)
			svc.AgentStartup.WaitForInFlight()
			require.Len(t, launches, len(tc.wantAttempts))
			for i, kind := range tc.wantAttempts {
				assert.Equal(t, kind, launches[i].RequiredPermissionPreset.GetKind())
				assert.Equal(t, codex.CollaborationPlan, launches[i].Get(contracts.CodexOptionCollaborationMode))
				if kind == agent.PermissionPresetSmart {
					assert.Equal(t, codex.ModeApproveForMe, launches[i].PermissionMode())
					assert.Equal(t, codex.ProfileWorkspace, launches[i].Get(profileID))
				}
			}
			last := launches[len(launches)-1]
			assert.Equal(t, tc.wantResumeHandle, last.Session.ResumeID())
			if last.RequiredPermissionPreset == nil {
				assert.Equal(t, tc.wantMode, last.PermissionMode())
				assert.Equal(t, tc.wantProfile, last.Get(profileID))
			}
			row, err := svc.Queries.GetAgentByID(t.Context(), last.AgentID)
			require.NoError(t, err)
			if tc.wantFailure == "" {
				assert.Empty(t, row.StartupError)
			} else {
				assert.Contains(t, row.StartupError, tc.wantFailure)
			}
			assert.Equal(t, tc.wantFailure == "", svc.Agents.HasAgent(last.AgentID))
			stored := parseOptions(row.Options)
			assert.Equal(t, tc.wantMode, stored[agent.OptionIDPermissionMode])
			assert.Equal(t, tc.wantProfile, stored[profileID])
			assert.Equal(t, codex.CollaborationPlan, stored[contracts.CodexOptionCollaborationMode])
		})
	}
}

func TestOpenAgent_UsesOrdinarySettingsWhenSmartIsUnregistered(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	var launches []agent.Options
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		launches = append(launches, opts)
		return nil, nil
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: initRepo(t), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		},
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	svc.AgentStartup.WaitForInFlight()
	require.Len(t, launches, 1)
	assert.Nil(t, launches[0].RequiredPermissionPreset)
}

func TestPreferredFallbackRelaunchRetainsTheNativeSession(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	const thread = "existing-thread"
	var launches []agent.SessionInit
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		launches = append(launches, opts.Session)
		switch len(launches) {
		case 1:
			return nil, &agent.PermissionPresetSessionError{ResumeHandle: thread, Err: agent.ErrPermissionPresetUnavailable}
		case 2:
			row, err := svc.Queries.GetAgentByID(ctx, opts.AgentID)
			if err != nil {
				return nil, err
			}
			assert.Equal(t, thread, storedResumeHandle(row), "fallback identity is durable before launching the replacement")
			_, err = casPersistAgentOptions(ctx, svc.Queries, opts.AgentID, row.Options, OptionMap{agent.OptionIDModel: "changed-model"})
			return nil, err
		default:
			return nil, nil
		}
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: initRepo(t), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	}, w)
	require.Empty(t, w.errors)
	svc.AgentStartup.WaitForInFlight()
	require.Len(t, launches, 3)
	assert.Equal(t, thread, launches[1].ResumeID(), "ordinary fallback resumes the rejected attempt's thread")
	assert.Equal(t, thread, launches[2].ResumeID(), "the settings relaunch continues the fallback thread")
}

func TestPreferredSettingsHandoffOwnsEditsDuringStartup(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	svc, d, open := setupTestService(t)
	defer drainAllInFlight(svc)
	registered := make(chan string, 1)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	const profile = contracts.CodexOptionPermissionProfile
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		settings, err := svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
			return &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), groups: []*leapmuxv1.AvailableOptionGroup{
				{Id: agent.OptionIDPermissionMode, CurrentValue: opts.PermissionMode()},
				{Id: profile, CurrentValue: opts.Get(profile)},
			}}, nil
		})
		if err != nil {
			return nil, err
		}
		registered <- opts.AgentID
		select {
		case <-gate:
			return settings, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var liveEdits []OptionMap
	svc.updateAgentSettingsFn = func(_ string, options OptionMap) agent.SettingsApplyResult {
		liveEdits = append(liveEdits, options.Clone())
		return agent.ConfirmedSettings(options)
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: initRepo(t), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	}, open)
	require.Empty(t, open.errors)
	var agentID string
	select {
	case agentID = <-registered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	updateModel := func(model string) {
		reply := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId: agentID, Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDModel: model}},
		}, reply)
		require.Empty(t, reply.errors)
	}
	updateModel("startup-model")
	assert.Empty(t, liveEdits, "startup-time edits must not apply an ordinary snapshot to the preferred process")
	release()
	svc.AgentStartup.WaitForInFlight()
	stored := onlyAgentOptions(t, svc)
	assert.Equal(t, "startup-model", stored[agent.OptionIDModel])
	assert.Equal(t, codex.ModeApproveForMe, stored[agent.OptionIDPermissionMode])
	assert.Equal(t, codex.ProfileWorkspace, stored[profile])
	liveEdits = nil
	updateModel("live-model")
	require.Len(t, liveEdits, 1)
	assert.Equal(t, "live-model", liveEdits[0].Get(agent.OptionIDModel))
	assert.Equal(t, codex.ModeApproveForMe, liveEdits[0].Get(agent.OptionIDPermissionMode))
	assert.Equal(t, codex.ProfileWorkspace, liveEdits[0].Get(profile))
}

func TestCanceledPreferredFallbackCheckpointsTheRejectedSession(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	const thread = "rejected-native-thread"
	var launches []string
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		launches = append(launches, opts.AgentID)
		svc.AgentStartup.cancelForShutdown()
		return nil, &agent.PermissionPresetSessionError{ResumeHandle: thread, Err: agent.ErrPermissionPresetUnavailable}
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: initRepo(t), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		},
	}, w)
	require.Empty(t, w.errors)
	svc.AgentStartup.WaitForInFlight()
	require.Len(t, launches, 1, "shutdown must not start the replacement")
	row, err := svc.Queries.GetAgentByID(t.Context(), launches[0])
	require.NoError(t, err)
	assert.Empty(t, row.StartupError)
	assert.Equal(t, thread, storedResumeHandle(row))
}

func TestOpenAgent_UsesOrdinaryStartupWhenDefaultsAlreadySelectSmart(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	var launches []agent.Options
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		launches = append(launches, opts)
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (agent.Agent, error) {
			// Claude can fall back to Default when its Auto mode is unavailable.
			return &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), groups: []*leapmuxv1.AvailableOptionGroup{
				{Id: agent.OptionIDPermissionMode, CurrentValue: contracts.ClaudeModeDefault},
			}}, nil
		})
	}
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: initRepo(t), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		},
	}, w)
	require.Empty(t, w.errors)
	svc.AgentStartup.WaitForInFlight()
	require.Len(t, launches, 1, "the normal provider fallback needs one process")
	assert.Equal(t, contracts.ClaudeModeAuto, launches[0].PermissionMode())
	assert.Nil(t, launches[0].RequiredPermissionPreset)
	assert.True(t, svc.Agents.HasAgent(launches[0].AgentID))
	assert.Equal(t, contracts.ClaudeModeDefault, onlyAgentOptions(t, svc)[agent.OptionIDPermissionMode])
}

func TestOpenAgent_RejectsDefaultPermissionsWithExplicitPermissions(t *testing.T) {
	t.Parallel()
	for name, launch := range map[string]*leapmuxv1.AgentLaunch{
		"preset": {
			AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			DefaultPermissions: true,
			PermissionPreset:   agent.PermissionPresetBypass,
		},
		"permission mode": {
			AgentProvider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			DefaultPermissions: true,
			Options:            map[string]string{agent.OptionIDPermissionMode: "plan"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			defer drainAllInFlight(svc)
			reqLaunch := proto.CloneOf(launch)
			reqLaunch.WorkingDir = initRepo(t)
			dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
				Launch: reqLaunch,
			}, w)
			assert.Contains(t, requireInvalidArgument(t, w), "choose either default permissions or an explicit permission setting")
			assert.Zero(t, countAgentRows(t, svc))
		})
	}
}

// ---------- UpdateAgentSettings ----------

func createOfflineAgent(t *testing.T, svc *Service, provider leapmuxv1.AgentProvider, options map[string]string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: provider,
		Options:       marshalOptions(options),
	}))
}

func TestUpdateAgentSettings_OfflinePermissionPresetRemainsPending(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, map[string]string{agent.OptionIDModel: "gpt-5.5"})

	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId:  "agent-1",
		Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetBypass},
	}, w)

	require.Empty(t, w.errors)
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	stored := parseOptions(row.Options)
	assert.Equal(t, sql.NullInt64{Int64: int64(agent.PermissionPresetBypass), Valid: true}, row.PendingPermissionPreset)
	assert.NotContains(t, stored, agent.OptionIDPermissionMode)
	assert.NotContains(t, stored, contracts.CodexOptionPermissionProfile)
	assert.Equal(t, "gpt-5.5", stored[agent.OptionIDModel], "an axis that the preset does not set stays")

	require.Len(t, w.responses, 1)
	var resp leapmuxv1.UpdateAgentSettingsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Equal(t, leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_UNRESOLVED, resp.GetPermissionPresetSettlement())
	for _, id := range []string{agent.OptionIDPermissionMode, contracts.CodexOptionPermissionProfile} {
		assert.Containsf(t, resp.GetOptionSettlements(), id, "the response settles each axis that the preset sets, %q included", id)
	}
}

func TestUpdateAgentSettings_RefusesAPermissionPresetThatTheProviderDoesNotOffer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	before := map[string]string{contracts.OpenCodeNativeOptionPermissions: contracts.OpenCodeNativePermissionModeRules}
	createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, before)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId:  "agent-1",
		Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetSmart},
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, "OpenCode offers no smart permission preset")
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, map[string]string(parseOptions(row.Options)), "a refused preset changes nothing")
}

func TestUpdateAgentSettings_RefusesAPermissionPresetThatConflictsWithAnOption(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	before := map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeDefault}
	createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, before)

	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId: "agent-1",
		Settings: &leapmuxv1.AgentSettings{
			Options:          map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan},
			PermissionPreset: agent.PermissionPresetSmart,
		},
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, `the smart permission preset sets "permissionMode" to "auto", and the request sets it to "plan"`)
	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, map[string]string(parseOptions(row.Options)), "a refused preset changes nothing")
}

type presetCatalogAgent struct {
	*agenttest.RunningAgent
	groups []*leapmuxv1.AvailableOptionGroup
}

func (a *presetCatalogAgent) OptionGroups() []*leapmuxv1.AvailableOptionGroup { return a.groups }

func (a *presetCatalogAgent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.groups))
}

func TestPendingPermissionPresetCommitsOnlyWhenStartupConfirmsIt(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	before := OptionMap{agent.OptionIDPermissionMode: codex.ModeAskForApproval, contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace}
	createOfflineAgent(t, svc, provider, before)
	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId: "agent-1", Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetBypass},
	}, w)
	require.Empty(t, w.errors)
	assert.Equal(t, agent.PermissionPresetBypass, listAgentInfo(t, d, "agent-1").GetPendingPermissionPreset())
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	startWithPermissionMode := func(mode string) error {
		t.Helper()
		sink := newTestRootOutputSink(t, svc.Output, row.ID, provider)
		opts := applyDBSettingsToAgentOptions(svc.Agents.Registry(), svc.baseAgentOptions(row.ID, row.WorkingDir, provider), &row)
		_, err := svc.startAgentWithTurnReset(t.Context(), opts, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
			return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
				assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
				assert.Equal(t, codex.ModeNever, opts.PermissionMode())
				assert.Equal(t, codex.ProfileDangerFullAccess, opts.Get(contracts.CodexOptionPermissionProfile))
				live := &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent(row.ID), groups: []*leapmuxv1.AvailableOptionGroup{
					{Id: agent.OptionIDPermissionMode, CurrentValue: mode},
					{Id: contracts.CodexOptionPermissionProfile, CurrentValue: codex.ProfileDangerFullAccess},
				}}
				sink.PersistSettingsRefresh(live.SettingsSnapshot().ConfirmedOptions())
				return live, nil
			})
		})
		return err
	}
	require.ErrorIs(t, startWithPermissionMode(codex.ModeAskForApproval), agent.ErrPermissionPresetUnavailable)
	assert.False(t, svc.Agents.HasAgent(row.ID), "the queue cannot send input through a failed startup")
	assert.Equal(t, agent.PermissionPresetBypass, listAgentInfo(t, d, row.ID).GetPendingPermissionPreset())
	stored := onlyAgentOptions(t, svc)
	for id, value := range before {
		assert.Equal(t, value, stored[id])
	}

	require.NoError(t, startWithPermissionMode(codex.ModeNever))
	assert.True(t, svc.Agents.HasAgent(row.ID))
	assert.Zero(t, listAgentInfo(t, d, row.ID).GetPendingPermissionPreset())
	stored = onlyAgentOptions(t, svc)
	assert.Equal(t, codex.ModeNever, stored[agent.OptionIDPermissionMode])
	assert.Equal(t, codex.ProfileDangerFullAccess, stored[contracts.CodexOptionPermissionProfile])
}

func TestPendingPermissionPresetRefusesStaleProviderRefreshes(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	for _, test := range []struct {
		name    string
		retired bool
		pending bool
	}{
		{name: "retired publisher", retired: true},
		{name: "pending selection after preparation", pending: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			before := OptionMap{agent.OptionIDPermissionMode: codex.ModeAskForApproval}
			createOfflineAgent(t, svc, provider, before)
			newTestRootOutputSink(t, svc.Output, "agent-1", provider)
			registeredSink, registered := svc.Output.rootSinks.Load("agent-1")
			require.True(t, registered)
			writer, ok := registeredSink.(*agentOutputSink)
			require.True(t, ok)
			operation := writer.beginCatalogOperation()
			require.NotNil(t, operation)
			row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			if test.retired {
				operation.source.publisher.processOutputRetired.Store(true)
			}
			if test.pending {
				_, err := writeAgentOptionsAndPendingPreset(t.Context(), svc.Queries, row,
					sql.NullInt64{Int64: int64(agent.PermissionPresetBypass), Valid: true}, nil)
				require.NoError(t, err)
			}
			result, settlement, failure, _ := writer.admitSettingsRefresh(operation, settingsRefreshPreparation{
				row: row, refresh: OptionMap{agent.OptionIDPermissionMode: codex.ModeNever},
			})
			assert.False(t, result.wrote)
			assert.Nil(t, settlement.operation)
			require.NoError(t, failure.err)
			assert.Equal(t, map[string]string(before), onlyAgentOptions(t, svc))
		})
	}
}

func TestUpdateAgentSettings_ChecksEveryPermissionPresetSelectionBeforeApplying(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	for _, test := range []struct {
		name    string
		modes   []*leapmuxv1.AvailableOption
		current string
		mutable bool
		allowed bool
	}{
		{
			name: "the catalog omits the requested mode", current: codex.ModeAskForApproval, mutable: true,
			modes: []*leapmuxv1.AvailableOption{{Id: codex.ModeAskForApproval}},
		},
		{
			name: "the requested mode is read-only", current: codex.ModeAskForApproval,
			modes: []*leapmuxv1.AvailableOption{{Id: codex.ModeAskForApproval}, {Id: codex.ModeNever}},
		},
		{
			name: "the read-only mode already matches", current: codex.ModeNever, allowed: true,
			modes: []*leapmuxv1.AvailableOption{{Id: codex.ModeNever}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			defer drainAllInFlight(svc)
			before := OptionMap{
				agent.OptionIDPermissionMode: test.current, contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace,
			}
			createOfflineAgent(t, svc, provider, before)
			live := &presetCatalogAgent{RunningAgent: agenttest.NewRunningAgent("agent-1"), groups: []*leapmuxv1.AvailableOptionGroup{
				{Id: agent.OptionIDPermissionMode, CurrentValue: test.current, Mutable: test.mutable, Options: test.modes},
				{Id: contracts.CodexOptionPermissionProfile, CurrentValue: codex.ProfileWorkspace, Mutable: true,
					Options: []*leapmuxv1.AvailableOption{{Id: codex.ProfileWorkspace}, {Id: codex.ProfileDangerFullAccess}}},
			}}
			_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: "agent-1", AgentProvider: provider},
				newTestRootOutputSink(t, svc.Output, "agent-1", provider),
				func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return live, nil })
			require.NoError(t, err)

			dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
				AgentId:  "agent-1",
				Settings: &leapmuxv1.AgentSettings{PermissionPreset: agent.PermissionPresetBypass},
			}, w)

			if test.allowed {
				require.Empty(t, w.errors)
				response := decodeQueueResponse(t, w, &leapmuxv1.UpdateAgentSettingsResponse{})
				assert.Equal(t, leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_APPLIED, response.GetPermissionPresetSettlement())
				assert.Equal(t, codex.ProfileDangerFullAccess, onlyAgentOptions(t, svc)[contracts.CodexOptionPermissionProfile])
				return
			}
			assert.Contains(t, requireInvalidArgument(t, w), agent.OptionIDPermissionMode)
			assert.Equal(t, map[string]string(before), onlyAgentOptions(t, svc))
		})
	}
}

// ---------- AgentInfo ----------

func TestListAgents_PublishesThePermissionPresetsOfTheProvider(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, nil)

	presets := listAgentInfo(t, d, "agent-1").GetPermissionPresets()
	require.Len(t, presets, 2)
	assert.Equal(t, agent.PermissionPresetSmart, presets[0].GetKind())
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto}, presets[0].GetOptions())
	assert.Equal(t, agent.PermissionPresetBypass, presets[1].GetKind())
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeBypassPermissions}, presets[1].GetOptions())
}

func TestListAgents_PublishesNoPermissionPresetForAProviderThatOffersNone(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	createOfflineAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, nil)

	assert.Empty(t, listAgentInfo(t, d, "agent-1").GetPermissionPresets())
}
