package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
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
		WorkingDir:       repoDir,
		AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options:          map[string]string{agent.OptionIDModel: "opus"},
		PermissionPreset: agent.PermissionPresetBypass,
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
		WorkingDir:       repoDir,
		AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		PermissionPreset: agent.PermissionPresetSmart,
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
		WorkingDir:       repoDir,
		AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		PermissionPreset: agent.PermissionPresetSmart,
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
		WorkingDir:       repoDir,
		AgentProvider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options:          map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan},
		PermissionPreset: agent.PermissionPresetBypass,
	}, w)

	msg := requireInvalidArgument(t, w)
	assert.Contains(t, msg, `the bypass permission preset sets "permissionMode" to "bypassPermissions", and the request sets it to "plan"`)
	assert.Zero(t, countAgentRows(t, svc), "no DB row on validation failure")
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

func TestUpdateAgentSettings_PermissionPresetSetsEveryAxisOfThePreset(t *testing.T) {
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
	bypass := map[string]string{agent.OptionIDPermissionMode: codex.ModeNever, contracts.CodexOptionPermissionProfile: codex.ProfileDangerFullAccess}
	for id, value := range bypass {
		assert.Equalf(t, value, stored[id], "option %q", id)
	}
	assert.Equal(t, "gpt-5.5", stored[agent.OptionIDModel], "an axis that the preset does not set stays")

	require.Len(t, w.responses, 1)
	var resp leapmuxv1.UpdateAgentSettingsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	for id := range bypass {
		assert.Containsf(t, resp.GetOptionSettlements(), id, "the response settles each axis that the preset sets, %q included", id)
	}
}

func TestUpdateAgentSettings_RefusesAPermissionPresetThatTheProviderDoesNotOffer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	before := map[string]string{contracts.OpenCodeOptionAutoApprove: "false"}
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
