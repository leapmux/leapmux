package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/usage"
)

func setupUsageTestService(t *testing.T) (*Service, testRPCDispatcher) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t)
	eng, err := usage.NewEngine(usage.EngineConfig{
		SQLDB:             svc.DB,
		Catalog:           svc.ModelCatalog,
		Registry:          svc.Agents.Registry(),
		Clock:             svc.Clock,
		HomeDir:           t.TempDir(),
		LiveLookup:        svc.LiveQuotaRefresherForProvider,
		WorkspaceHintFunc: svc.UsageWorkspaceHint,
	})
	require.NoError(t, err)
	svc.SetUsageEngine(eng)
	return svc, dispatcher
}

func directOwnerCaller(t *testing.T, scopes string) channel.Caller {
	t.Helper()
	c := channel.NewCaller(userid.MustNew("user-1"), mustScopes(scopes).Close())
	c.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	return c
}

func dispatchWithCaller(
	dispatcher testRPCDispatcher,
	caller channel.Caller,
	procedure string,
	req proto.Message,
	w *testResponseWriter,
) {
	payload, err := proto.Marshal(req)
	if err != nil {
		panic(err)
	}
	dispatchTestRequest(dispatcher, context.Background(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  procedure,
		Payload: payload,
	}, w)
}

func TestUsageRPCs_ValidationAuthAndLifecycle(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupUsageTestService(t)
	ctx := t.Context()

	directReadWrite := directOwnerCaller(t, "agent:read agent:write")
	directReadOnly := directOwnerCaller(t, "agent:read")
	fileReadOnly := directOwnerCaller(t, "file:read")
	fileReadWorkspaceWrite := directOwnerCaller(t, "workspace:write file:read")
	relayedReadWrite := directOwnerCaller(t, "agent:read agent:write")
	relayedReadWrite.RelayWorkerID = "other-worker"
	localIPC := channel.Caller{
		UserID:          userid.MustNew("user-1"),
		Scopes:          mustScopes("agent:read agent:write"),
		SourceTabID:     "agent-1",
		SourceTabType:   leapmuxv1.TabType_TAB_TYPE_AGENT,
		ControlLaunchID: "launch-1",
	}

	// 1. Write RPCs reject local-IPC, read-only, and relayed callers even with agent:write scope.
	for _, tc := range []struct {
		proc string
		req  proto.Message
	}{
		{
			proc: leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure,
			req:  &leapmuxv1.UpdateUsageConfigRequest{},
		},
		{
			proc: leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure,
			req: &leapmuxv1.SetUsagePriceOverrideRequest{
				Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "my-model", InputUsdPerMtokMicros: 1_000_000},
			},
		},
		{
			proc: leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure,
			req:  &leapmuxv1.RefreshUsageQuotasRequest{},
		},
		{
			proc: leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure,
			req:  &leapmuxv1.RefreshModelCatalogRequest{},
		},
	} {
		w := newTestWriter()
		dispatchWithCaller(dispatcher, localIPC, tc.proc, tc.req, w)
		require.NotEmpty(t, w.errors, "%s must reject local-IPC caller", tc.proc)
		assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)

		wRO := newTestWriter()
		dispatchWithCaller(dispatcher, directReadOnly, tc.proc, tc.req, wRO)
		require.NotEmpty(t, wRO.errors, "%s must reject read-only caller", tc.proc)
		assert.Equal(t, int32(codes.PermissionDenied), wRO.errors[0].code)

		wRelayed := newTestWriter()
		dispatchWithCaller(dispatcher, relayedReadWrite, tc.proc, tc.req, wRelayed)
		require.NotEmpty(t, wRelayed.errors, "%s must reject relayed caller", tc.proc)
		assert.Equal(t, int32(codes.PermissionDenied), wRelayed.errors[0].code)
	}

	// 1b. Read RPCs and TAB_TYPE_USAGE registration/close reject file:read-only callers.
	for _, tc := range []struct {
		proc string
		req  proto.Message
	}{
		{leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, &leapmuxv1.QueryUsageOverviewRequest{}},
		{leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, &leapmuxv1.QueryUsageSessionsRequest{}},
		{leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, &leapmuxv1.GetModelCatalogRequest{}},
		{
			leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure,
			&leapmuxv1.QueryUsageSessionTurnsRequest{
				AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				AgentSessionId: "sess-1",
			},
		},
		{leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure, &leapmuxv1.ListUsageQuotasRequest{}},
		{leapmuxv1connect.WorkerPrivateServiceListUsagePriceOverridesProcedure, &leapmuxv1.ListUsagePriceOverridesRequest{}},
		{leapmuxv1connect.WorkerPrivateServiceGetUsageConfigProcedure, &leapmuxv1.GetUsageConfigRequest{}},
	} {
		wFile := newTestWriter()
		dispatchWithCaller(dispatcher, fileReadOnly, tc.proc, tc.req, wFile)
		require.NotEmpty(t, wFile.errors, "%s must reject file:read-only caller", tc.proc)
		assert.Equal(t, int32(codes.PermissionDenied), wFile.errors[0].code)
	}

	wRegDenied := newTestWriter()
	dispatchWithCaller(dispatcher, fileReadWorkspaceWrite, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, &leapmuxv1.RegisterTabPayloadRequest{
		Creation: creationIntent("usage-tab-denied"),
		Payload:  &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Usage{Usage: &leapmuxv1.UsageTabPayload{}}},
	}, wRegDenied)
	require.NotEmpty(t, wRegDenied.errors, "TAB_TYPE_USAGE RegisterTabPayload must require agent:read")
	assert.Equal(t, int32(codes.PermissionDenied), wRegDenied.errors[0].code)

	wCloseDenied := newTestWriter()
	dispatchWithCaller(dispatcher, fileReadOnly, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabId: "usage-tab-denied", TabType: leapmuxv1.TabType_TAB_TYPE_USAGE},
	}, wCloseDenied)
	require.NotEmpty(t, wCloseDenied.errors, "TAB_TYPE_USAGE CloseTab must require agent:read")
	assert.Equal(t, int32(codes.PermissionDenied), wCloseDenied.errors[0].code)

	// 2. Boundary validation rejects malformed inputs with InvalidArgument.
	for _, tc := range []struct {
		name string
		proc string
		req  proto.Message
	}{
		{
			name: "overview inverted range",
			proc: leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure,
			req: &leapmuxv1.QueryUsageOverviewRequest{
				Filter: &leapmuxv1.UsageFilter{StartRfc3339: "2026-12-22T00:00:00Z", EndRfc3339: "2026-12-21T00:00:00Z"},
			},
		},
		{
			name: "overview malformed start rfc3339",
			proc: leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure,
			req: &leapmuxv1.QueryUsageOverviewRequest{
				Filter: &leapmuxv1.UsageFilter{StartRfc3339: "not-a-timestamp"},
			},
		},
		{
			name: "overview malformed end rfc3339",
			proc: leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure,
			req: &leapmuxv1.QueryUsageOverviewRequest{
				Filter: &leapmuxv1.UsageFilter{EndRfc3339: "2026-99-99"},
			},
		},
		{
			name: "sessions negative limit",
			proc: leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure,
			req:  &leapmuxv1.QueryUsageSessionsRequest{Limit: -1},
		},
		{
			name: "session turns missing session id",
			proc: leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure,
			req:  &leapmuxv1.QueryUsageSessionTurnsRequest{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		},
		{
			name: "override blank pattern",
			proc: leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure,
			req:  &leapmuxv1.SetUsagePriceOverrideRequest{Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "   "}},
		},
		{
			name: "override negative price",
			proc: leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure,
			req:  &leapmuxv1.SetUsagePriceOverrideRequest{Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "m", InputUsdPerMtokMicros: -1}},
		},
		{
			name: "override self alias",
			proc: leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure,
			req:  &leapmuxv1.SetUsagePriceOverrideRequest{Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "m", AliasTarget: "m"}},
		},
		{
			name: "config negative retention",
			proc: leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure,
			req: func() proto.Message {
				neg := int32(-5)
				return &leapmuxv1.UpdateUsageConfigRequest{RetentionDays: &neg}
			}(),
		},
		{
			name: "config invalid provider",
			proc: leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure,
			req: &leapmuxv1.UpdateUsageConfigRequest{
				ScanConsents: []*leapmuxv1.UsageProviderScanConsentUpdate{
					{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN},
				},
			},
		},
	} {
		w := newTestWriter()
		dispatchWithCaller(dispatcher, directReadWrite, tc.proc, tc.req, w)
		require.NotEmpty(t, w.errors, "%s should fail validation", tc.name)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code, tc.name)
	}

	// 3. Record live usage, turn state, context usage, quota, and retry queue through OutputHandler + InputQueue.
	const agentID = "usage-agent-1"
	workDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            agentID,
		WorkingDir:    workDir,
		Title:         "Usage Test Tab",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_USAGE)
	before := len(rec.snapshot())

	sink.RecordUsageAccount(agent.UsageAccountInfo{
		IdentityKey:  "claude:acct:work",
		DisplayLabel: "Work Max",
		PlanTier:     "max_5x",
	})
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	sink.BroadcastSessionInfo(map[string]interface{}{
		contracts.SessionInfoKeyContextUsage: map[string]interface{}{
			contracts.ContextUsageFieldUsagePercent: 54.0,
		},
	})
	sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 "msg-1:req-1",
		AgentSessionID:           "sess-live-1",
		AccountIdentityKey:       "claude:acct:work",
		ModelID:                  "claude-opus-4-6",
		OccurredAt:               svc.Clock.Now().UTC(),
		UncachedInputTokens:      10_000,
		CacheReadTokens:          40_000,
		NonReasoningOutputTokens: 2_500,
	})
	u := 0.65
	sink.RecordUsageQuota("claude:acct:work", []agent.UsageQuotaObservation{
		{
			BucketKey:        "five_hour",
			Label:            "5h Window",
			Utilization:      &u,
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
			ObservedAt:       svc.Clock.Now().UTC(),
		},
	})
	require.NoError(t, svc.InputQueue.ScheduleAutoRetry(ctx, agentID, agent.AutoRetrySchedule{
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT,
		ResetAt: svc.Clock.Now().UTC().Add(30 * time.Minute),
	}))

	// Private events stream must deliver UsageQuotaStateLevel and UsageLiveActivityLevel.
	testutil.AssertEventually(t, func() bool {
		var sawQuota, sawLive bool
		for _, evt := range rec.snapshot()[before:] {
			if q := evt.GetStateUpdate().GetUsageQuota(); q != nil && len(q.GetSnapshots()) > 0 {
				sawQuota = true
			}
			if l := evt.GetStateUpdate().GetUsageLiveActivity(); l != nil && len(l.GetBurningTabs()) > 0 && len(l.GetScheduledRetries()) > 0 {
				sawLive = true
			}
		}
		return sawQuota && sawLive
	}, "usage quota and live activity updates must publish over WORKER_STATE_DOMAIN_USAGE")

	// QueryUsageOverview returns our live turn and pricing.
	wOv := newTestWriter()
	dispatchWithCaller(dispatcher, directReadOnly, leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, &leapmuxv1.QueryUsageOverviewRequest{}, wOv)
	require.Empty(t, wOv.errors)
	require.Len(t, wOv.responses, 1)
	var ovResp leapmuxv1.QueryUsageOverviewResponse
	require.NoError(t, proto.Unmarshal(wOv.responses[0].GetPayload(), &ovResp))
	require.Len(t, ovResp.Buckets, 1)
	assert.Equal(t, int64(52_500), ovResp.Buckets[0].TotalTokens)
	assert.Positive(t, ovResp.Buckets[0].CostUsdMicros)

	// QueryUsageSessions & QueryUsageSessionTurns return the session and turn.
	wSess := newTestWriter()
	dispatchWithCaller(dispatcher, directReadOnly, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, &leapmuxv1.QueryUsageSessionsRequest{}, wSess)
	require.Empty(t, wSess.errors)
	require.Len(t, wSess.responses, 1)
	var sessResp leapmuxv1.QueryUsageSessionsResponse
	require.NoError(t, proto.Unmarshal(wSess.responses[0].GetPayload(), &sessResp))
	require.Len(t, sessResp.Sessions, 1)
	assert.Equal(t, "sess-live-1", sessResp.Sessions[0].AgentSessionId)
	assert.Equal(t, "Usage Test Tab", sessResp.Sessions[0].Title)

	wTurns := newTestWriter()
	dispatchWithCaller(dispatcher, directReadOnly, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure, &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		AgentSessionId: "sess-live-1",
	}, wTurns)
	require.Empty(t, wTurns.errors)
	require.Len(t, wTurns.responses, 1)
	var turnsResp leapmuxv1.QueryUsageSessionTurnsResponse
	require.NoError(t, proto.Unmarshal(wTurns.responses[0].GetPayload(), &turnsResp))
	require.Len(t, turnsResp.Turns, 1)

	// SetUsagePriceOverride & ListUsagePriceOverrides work for direct owner with agent:write.
	wSetOv := newTestWriter()
	dispatchWithCaller(dispatcher, directReadWrite, leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{
			ModelPattern:          "custom-model",
			InputUsdPerMtokMicros: 2_000_000,
		},
	}, wSetOv)
	require.Empty(t, wSetOv.errors)

	// Multi-hop cyclic alias (alias-a -> alias-b, then alias-b -> alias-a) fails with InvalidArgument.
	wAliasA := newTestWriter()
	dispatchWithCaller(dispatcher, directReadWrite, leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "alias-a", AliasTarget: "alias-b"},
	}, wAliasA)
	require.Empty(t, wAliasA.errors)

	wAliasCycle := newTestWriter()
	dispatchWithCaller(dispatcher, directReadWrite, leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, &leapmuxv1.SetUsagePriceOverrideRequest{
		Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "alias-b", AliasTarget: "alias-a"},
	}, wAliasCycle)
	require.NotEmpty(t, wAliasCycle.errors, "multi-hop cyclic alias must be rejected")
	assert.Equal(t, int32(codes.InvalidArgument), wAliasCycle.errors[0].code)

	wListOv := newTestWriter()
	dispatchWithCaller(dispatcher, directReadOnly, leapmuxv1connect.WorkerPrivateServiceListUsagePriceOverridesProcedure, &leapmuxv1.ListUsagePriceOverridesRequest{}, wListOv)
	require.Empty(t, wListOv.errors)
	require.Len(t, wListOv.responses, 1)
	var listOvResp leapmuxv1.ListUsagePriceOverridesResponse
	require.NoError(t, proto.Unmarshal(wListOv.responses[0].GetPayload(), &listOvResp))
	require.Len(t, listOvResp.Overrides, 2)

	// GetUsageConfig & UpdateUsageConfig work.
	ret := int32(60)
	wCfg := newTestWriter()
	dispatchWithCaller(dispatcher, directReadWrite, leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure, &leapmuxv1.UpdateUsageConfigRequest{
		RetentionDays: &ret,
		ScanConsents: []*leapmuxv1.UsageProviderScanConsentUpdate{
			{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_DECLINED},
		},
	}, wCfg)
	require.Empty(t, wCfg.errors)
	require.Len(t, wCfg.responses, 1)
	var cfgResp leapmuxv1.UpdateUsageConfigResponse
	require.NoError(t, proto.Unmarshal(wCfg.responses[0].GetPayload(), &cfgResp))
	assert.Equal(t, int32(60), cfgResp.RetentionDays)

	// HandleAgentProcessExit (crash) clears active_turn for the exited agent.
	require.NotEmpty(t, svc.Usage.CurrentLiveActivityLevel().BurningTabs)
	assert.True(t, svc.Usage.CurrentLiveActivityLevel().BurningTabs[0].ActiveTurn)
	svc.HandleAgentProcessExit(agent.ProcessExit{
		AgentID: agentID,
		Err:     assert.AnError,
		Stopped: false,
		Output:  sink,
	})
	for _, bt := range svc.Usage.CurrentLiveActivityLevel().BurningTabs {
		if bt.AgentId == agentID {
			assert.False(t, bt.ActiveTurn, "HandleAgentProcessExit must clear active_turn")
		}
	}

	// ClearAgentRuntimeState removes the agent from burning_tabs immediately.
	svc.Output.ClearAgentRuntimeState(agentID)
	assert.Empty(t, svc.Usage.CurrentLiveActivityLevel().BurningTabs)

	// Shutdown refuses new tracked usage writes with FailedPrecondition.
	svc.Shutdown()
	wShut := newTestWriter()
	dispatchWithCaller(dispatcher, directReadWrite, leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure, &leapmuxv1.RefreshUsageQuotasRequest{}, wShut)
	require.NotEmpty(t, wShut.errors)
	assert.Equal(t, int32(codes.FailedPrecondition), wShut.errors[0].code)
}

func TestBroadcastSessionInfo_ComponentTokenContextUsageUpdatesLiveTracker(t *testing.T) {
	t.Parallel()

	svc, _ := setupUsageTestService(t)
	ctx := t.Context()

	const agentID = "component-ctx-agent"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            agentID,
		WorkingDir:    t.TempDir(),
		Title:         "Claude Context Tab",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)

	// Emit providerkit.ContextUsageMap-style payload (component tokens + context_window,
	// without context_tokens or usage_percent). Total = 50,000 / 200,000 = 25%.
	sink.BroadcastSessionInfo(map[string]interface{}{
		contracts.SessionInfoKeyContextUsage: map[string]interface{}{
			contracts.ContextUsageFieldInputTokens:              10_000,
			contracts.ContextUsageFieldCacheReadInputTokens:     30_000,
			contracts.ContextUsageFieldCacheCreationInputTokens: 5_000,
			contracts.ContextUsageFieldOutputTokens:             5_000,
			contracts.ContextUsageFieldContextWindow:            200_000,
		},
	})

	tabs := svc.Usage.CurrentLiveActivityLevel().GetBurningTabs()
	require.Len(t, tabs, 1)
	assert.Equal(t, agentID, tabs[0].GetAgentId())
	require.NotNil(t, tabs[0].ContextPercent)
	assert.InDelta(t, 25.0, tabs[0].GetContextPercent(), 1e-6)
	assert.Equal(t, int64(50_000), tabs[0].GetContextTokens())
	assert.Equal(t, int64(200_000), tabs[0].GetContextWindow())

	// Zero or missing window preserves raw ContextTokens with ContextPercent == nil (no false 0%).
	reading, ok := readContextUsage(t, nil, map[string]interface{}{
		contracts.ContextUsageFieldInputTokens:   10_000,
		contracts.ContextUsageFieldContextWindow: 0,
	})
	assert.True(t, ok)
	assert.Nil(t, reading.ContextPercent)
	assert.Equal(t, int64(10_000), reading.ContextTokens)
	assert.Zero(t, reading.ContextWindow)

	// Missing component tokens with only context_window leaves ContextPercent nil while preserving ContextWindow.
	reading, ok = readContextUsage(t, nil, map[string]interface{}{
		contracts.ContextUsageFieldContextWindow: 200_000,
	})
	assert.True(t, ok)
	assert.Nil(t, reading.ContextPercent)
	assert.Zero(t, reading.ContextTokens)
	assert.Equal(t, int64(200_000), reading.ContextWindow)

	// Negative component token values clamp to zero while positive fields still sum cleanly.
	reading, ok = readContextUsage(t, nil, map[string]interface{}{
		contracts.ContextUsageFieldInputTokens:   -500,
		contracts.ContextUsageFieldOutputTokens:  20_000,
		contracts.ContextUsageFieldContextWindow: 200_000,
	})
	assert.True(t, ok)
	require.NotNil(t, reading.ContextPercent)
	assert.InDelta(t, 10.0, *reading.ContextPercent, 1e-6)
	assert.Equal(t, int64(20_000), reading.ContextTokens)

	// Authoritative context_tokens takes precedence over component tokens when both are present.
	reading, ok = readContextUsage(t, nil, map[string]interface{}{
		contracts.ContextUsageFieldContextTokens: 80_000,
		contracts.ContextUsageFieldInputTokens:   10_000,
		contracts.ContextUsageFieldContextWindow: 200_000,
	})
	assert.True(t, ok)
	require.NotNil(t, reading.ContextPercent)
	assert.InDelta(t, 40.0, *reading.ContextPercent, 1e-6)
	assert.Equal(t, int64(80_000), reading.ContextTokens)
}

// readContextUsage reads values as the sink caches them: as JSON.
func readContextUsage(t *testing.T, autoCompact, contextUsage map[string]interface{}) (usage.ContextUsageReading, bool) {
	t.Helper()
	encodedUsage, err := json.Marshal(contextUsage)
	require.NoError(t, err)
	if autoCompact == nil {
		return extractContextUsage(encodedUsage, nil)
	}
	encodedCompact, err := json.Marshal(autoCompact)
	require.NoError(t, err)
	return extractContextUsage(encodedUsage, encodedCompact)
}

func TestExtractContextUsage_AutomaticCompaction(t *testing.T) {
	t.Parallel()
	tokens := map[string]interface{}{
		contracts.ContextUsageFieldInputTokens:   183_500,
		contracts.ContextUsageFieldContextWindow: 1_000_000,
	}
	for _, tc := range []struct {
		name         string
		autoCompact  map[string]interface{}
		contextUsage map[string]interface{}
		percent      float64
		window       int64
	}{
		{"measures against the threshold", map[string]interface{}{contracts.AutoCompactFieldWindow: 400_000, contracts.AutoCompactFieldThreshold: 367_000}, tokens, 50, 400_000},
		{"measures against the window when automatic compaction is off", map[string]interface{}{contracts.AutoCompactFieldWindow: 400_000}, tokens, 45.875, 400_000},
		{"falls back to the window of the reading for an unknown state", map[string]interface{}{}, tokens, 18.35, 1_000_000},
		{"ignores values that are not positive", map[string]interface{}{contracts.AutoCompactFieldWindow: 0, contracts.AutoCompactFieldThreshold: -1}, tokens, 18.35, 1_000_000},
		{
			"prefers the threshold to a reported percentage",
			map[string]interface{}{contracts.AutoCompactFieldWindow: 400_000, contracts.AutoCompactFieldThreshold: 367_000},
			map[string]interface{}{contracts.ContextUsageFieldInputTokens: 183_500, contracts.ContextUsageFieldUsagePercent: 12}, 50, 400_000,
		},
		{
			"keeps a reported percentage without a token count",
			map[string]interface{}{contracts.AutoCompactFieldWindow: 400_000, contracts.AutoCompactFieldThreshold: 367_000},
			map[string]interface{}{contracts.ContextUsageFieldUsagePercent: 12}, 12, 400_000,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reading, ok := readContextUsage(t, tc.autoCompact, tc.contextUsage)
			require.True(t, ok)
			require.NotNil(t, reading.ContextPercent)
			assert.InDelta(t, tc.percent, *reading.ContextPercent, 1e-6)
			assert.Equal(t, tc.window, reading.ContextWindow)
		})
	}
	_, ok := extractContextUsage(nil, json.RawMessage(`{"window":400000,"threshold":367000}`))
	assert.False(t, ok, "the limits alone are no reading")
}

// The threshold can arrive after the token count that it applies to.
func TestBroadcastSessionInfo_AutoCompactUpdatesTheLastReading(t *testing.T) {
	t.Parallel()
	svc, _ := setupUsageTestService(t)
	const agentID = "auto-compact-agent"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	percent := func() float64 {
		tabs := svc.Usage.CurrentLiveActivityLevel().GetBurningTabs()
		require.Len(t, tabs, 1)
		return tabs[0].GetContextPercent()
	}
	sink.BroadcastSessionInfo(map[string]interface{}{contracts.SessionInfoKeyContextUsage: map[string]interface{}{
		contracts.ContextUsageFieldInputTokens: 183_500, contracts.ContextUsageFieldContextWindow: 1_000_000,
	}})
	assert.InDelta(t, 18.35, percent(), 1e-6)
	sink.BroadcastSessionInfo(map[string]interface{}{contracts.SessionInfoKeyAutoCompact: map[string]interface{}{
		contracts.AutoCompactFieldWindow: 400_000, contracts.AutoCompactFieldThreshold: 367_000,
	}})
	assert.InDelta(t, 50, percent(), 1e-6)
}
