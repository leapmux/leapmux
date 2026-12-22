package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/require"
)

func createPlanSessionTestAgent(t *testing.T, svc *Service, provider leapmuxv1.AgentProvider, tool string) db.Agent {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
		Options: marshalOptions(map[string]string{
			agent.OptionIDPermissionMode: codex.ModeAskForApproval, contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly,
			contracts.CodexOptionCollaborationMode: codex.CollaborationPlan,
		}),
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "original"}))
	path := filepath.Join(t.TempDir(), "plan.md")
	writeTestPlanFile(t, path, "# Plan\n\nKeep this plan in its original session.\n")
	require.NoError(t, svc.Queries.UpdateAgentPlan(t.Context(), db.UpdateAgentPlanParams{ID: "agent-1", PlanFilePath: path}))
	_, err := svc.InputQueue.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "original", RequestID: "plan", ClaimToken: "claim", Plan: "# Plan\n\nKeep this plan in its original session.\n",
		Payload: []byte(`{"type":"control_request","request_id":"plan","request":{"tool_name":"` + tool + `"}}`),
	})
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	return row
}

func TestPlanApprovalRefusesAReplacedSessionBeforeEffects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider leapmuxv1.AgentProvider
		tool     string
		clear    bool
	}{
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt", false},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "ExitPlanMode", true},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			old := createPlanSessionTestAgent(t, svc, tc.provider, tc.tool)
			require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "replacement"}))
			err := svc.processControlAnswer(old, workerAnswer{
				claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
				planApproval: &leapmuxv1.PlanApprovalSettings{ClearContext: tc.clear},
			})
			require.ErrorContains(t, err, "session")
			current, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Equal(t, old.Options, current.Options)
			snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Empty(t, snapshot.Items)
		})
	}
}

func TestRestrictivePlanModeDoesNotEnableBypassOptions(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt")
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
		planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: codex.ModeAskForApproval},
	}))
	current, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(current.Options)
	require.Equal(t, codex.ModeAskForApproval, options[agent.OptionIDPermissionMode])
	require.Equal(t, codex.ProfileReadOnly, options[contracts.CodexOptionPermissionProfile],
		"a mode that no preset owns keeps the permission profile")
}

// TestSmartPlanApprovalSelectsTheSmartPreset covers the plan approval that opens on
// Smart: it carries only the permission mode, and the worker expands that mode into
// the complete preset, so the profile moves to the workspace with it.
func TestSmartPlanApprovalSelectsTheSmartPreset(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt")
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
		planApproval: &leapmuxv1.PlanApprovalSettings{PermissionMode: codex.ModeApproveForMe},
	}))
	current, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	options := parseOptions(current.Options)
	require.Equal(t, codex.ModeApproveForMe, options[agent.OptionIDPermissionMode])
	require.Equal(t, codex.ProfileWorkspace, options[contracts.CodexOptionPermissionProfile])
	require.Equal(t, codex.CollaborationDefault, options[contracts.CodexOptionCollaborationMode])
}

func TestPlanApprovalRequiresConfirmedLiveSettings(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt")
	// This process accepts input but cannot confirm Codex settings.
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{
		AgentID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		WorkingDir: row.WorkingDir, APITimeout: 10 * time.Millisecond,
	}, newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAgent("agent-1") })
	err = svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
	})
	require.ErrorContains(t, err, "confirm")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Empty(t, snapshot.Items, "execution cannot start with unconfirmed plan settings")
}

func TestPlanApprovalReportsSettingsPersistenceFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt")
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_plan_settings BEFORE UPDATE OF options ON agents
WHEN NEW.id='agent-1' BEGIN SELECT RAISE(ABORT, 'plan settings storage failed'); END`)
	require.NoError(t, err)
	err = svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
	})
	require.ErrorContains(t, err, "plan settings storage failed")
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Empty(t, snapshot.Items)
}

func TestNativePlanRecordingDoesNotChangeAReplacementSession(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	old := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "ExitPlanMode")
	pending := requireLookupControlRequest(t, t.Context(), svc.Output, old.ID, "plan")
	response := []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`)
	deliveryID, err := svc.Output.claimControlResponseAnswer(db.StoreControlResponseAnswerParams{
		AgentID: old.ID, RequestID: pending.RequestID, ClaimToken: pending.ClaimToken, AgentSessionID: pending.AgentSessionID,
		RequestPayload:  pending.Payload,
		ResponseContent: response, ResolvedContent: response,
		PlanApprovalSettings: []byte(`{"permissionMode":"bypassPermissions","clearContext":false}`),
	}, false, "")
	require.NoError(t, err)
	require.NotEmpty(t, deliveryID)
	recorded, lookupErr := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim"})
	require.NoError(t, lookupErr)
	_, err = svc.Queries.SetControlDeliveryState(t.Context(), db.SetControlDeliveryStateParams{
		ID: recorded.DeliveryID, State: storedStateDelivered, RequiredState: storedStatePending,
	})
	require.NoError(t, err)
	answer, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "plan", ClaimToken: "claim"})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "replacement"}))
	require.NoError(t, svc.finalizeControlResponse(t.Context(), answer))
	current, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Equal(t, old.Options, current.Options, "recording an old answer cannot change the replacement's permission mode")
}

func TestPlanContextClearPreservesAnUnchangedPermissionChoice(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	row := createPlanSessionTestAgent(t, svc, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "CodexPlanModePrompt")
	values := parseOptions(row.Options)
	values[agent.OptionIDPermissionMode] = "never"
	row.Options = marshalOptions(values)
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET options=? WHERE id=?`, row.Options, row.ID)
	require.NoError(t, err)
	require.NoError(t, svc.processControlAnswer(row, workerAnswer{
		claimToken: "claim", content: []byte(`{"response":{"request_id":"plan","response":{"behavior":"allow"}}}`),
		planApproval: &leapmuxv1.PlanApprovalSettings{ClearContext: true},
	}))
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	require.Equal(t, "never", snapshot.Items[0].TargetMode)
}
