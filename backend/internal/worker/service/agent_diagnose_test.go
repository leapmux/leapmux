package service

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func diagnoseProviderRPC(
	t *testing.T,
	ctx context.Context,
	dispatcher testRPCDispatcher,
	caller channel.Caller,
	provider leapmuxv1.AgentProvider,
	refresh bool,
) *testResponseWriter {
	t.Helper()
	payload, err := proto.Marshal(&leapmuxv1.DiagnoseAgentProviderRequest{
		Provider: provider,
		Refresh:  refresh,
	})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(dispatcher, ctx, caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure,
		Payload: payload,
	}, w)
	return w
}

func TestDiagnoseAgentProvider_ValidationAndAccessControl(t *testing.T) {
	t.Parallel()

	reg, ok := testRegistry.Registration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.True(t, ok)
	_, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	owner := channel.LocalAgentCaller(userid.MustNew("user-1"))
	other := channel.LocalAgentCaller(userid.MustNew("user-other"))

	// No provider -> InvalidArgument.
	wEmpty := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED, false)
	require.Len(t, wEmpty.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), wEmpty.errors[0].code)

	// Unknown provider -> InvalidArgument.
	wUnknown := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, false)
	require.Len(t, wUnknown.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), wUnknown.errors[0].code)

	// Non-owner caller -> refused.
	wOther := diagnoseProviderRPC(t, t.Context(), dispatcher, other, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
	require.Len(t, wOther.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), wOther.errors[0].code)
}

func TestDiagnoseAgentProvider_CanceledContextAndClosedManager(t *testing.T) {
	t.Parallel()

	reg, ok := testRegistry.Registration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.True(t, ok)
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	owner := channel.LocalAgentCaller(userid.MustNew("user-1"))

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	wCanceled := diagnoseProviderRPC(t, canceledCtx, dispatcher, owner, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
	require.Len(t, wCanceled.errors, 1)
	assert.Equal(t, int32(codes.Canceled), wCanceled.errors[0].code)

	expiredCtx, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	wDeadline := diagnoseProviderRPC(t, expiredCtx, dispatcher, owner, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
	require.Len(t, wDeadline.errors, 1)
	assert.Equal(t, int32(codes.DeadlineExceeded), wDeadline.errors[0].code)

	assert.Empty(t, svc.Agents.StopAll(time.Second))
	wClosed := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
	require.Len(t, wClosed.errors, 1)
	assert.Equal(t, int32(codes.Unavailable), wClosed.errors[0].code)
}

func TestDiagnoseAgentProvider_ReadyFailedCachedAndSignedOutCatalogPersistence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh locator")
	}
	t.Parallel()
	owner := channel.LocalAgentCaller(userid.MustNew("user-1"))

	t.Run("ready provider stores catalog and returns AvailableAgentProvider", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.Locator = agenttest.RetryableLocator("sh", func(context.Context) bool { return true })
		reg.InspectInstallation = func(context.Context, agent.Options, agent.Lookup) agent.Installation {
			return agent.Installation{Version: "0.180.0"}
		}
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{
				SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
					Id:           agent.OptionIDModel,
					Label:        "Model",
					DefaultValue: "gpt-6.2-sol",
					Mutable:      true,
					Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("gpt-6.2-sol", "GPT-6.2 Sol")},
				}},
			}, nil
		}
		svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

		w := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, provider, false)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)

		var resp leapmuxv1.DiagnoseAgentProviderResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY, resp.GetDiagnostic().GetReadiness())
		assert.Equal(t, "0.180.0", resp.GetDiagnostic().GetVersion())
		require.NotNil(t, resp.GetDiagnostic().GetAvailable())
		assert.NotEmpty(t, resp.GetDiagnostic().GetAvailable().GetOptionGroupsUpdatedAt())
		mg := optionids.GroupByID(resp.GetDiagnostic().GetAvailable().GetOptionGroups(), agent.OptionIDModel)
		require.NotNil(t, mg)
		assert.Equal(t, "gpt-6.2-sol", mg.GetDefaultValue())
		assert.NotEmpty(t, resp.GetEnvironment().GetShell())

		stored := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]
		require.NotEmpty(t, stored.groups)
	})

	t.Run("failed provider returns diagnostic with START_FAILED and no RPC error", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.Locator = agenttest.RetryableLocator("sh", func(context.Context) bool { return true })
		reg.InspectInstallation = func(context.Context, agent.Options, agent.Lookup) agent.Installation { return agent.Installation{} }
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{}, errors.New("boom sk-secret-1234567890")
		}
		_, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

		w := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, provider, false)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)

		var resp leapmuxv1.DiagnoseAgentProviderResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_START_FAILED, resp.GetDiagnostic().GetReadiness())
		assert.Nil(t, resp.GetDiagnostic().GetAvailable())
		assert.Contains(t, resp.GetDiagnostic().GetError(), "[redacted]")
		assert.NotContains(t, resp.GetDiagnostic().GetError(), "sk-secret-1234567890")
	})

	t.Run("cached probe does not overwrite a newer stored catalog", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		var probes atomic.Int32
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.Locator = agenttest.RetryableLocator("sh", func(context.Context) bool { return true })
		reg.InspectInstallation = func(context.Context, agent.Options, agent.Lookup) agent.Installation { return agent.Installation{} }
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			probes.Add(1)
			return agent.CatalogProbe{
				SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
				OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
					Id:           agent.OptionIDModel,
					Label:        "Model",
					DefaultValue: "old-model",
					Mutable:      true,
					Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("old-model", "Old Model")},
				}},
			}, nil
		}
		svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

		// First call populates the in-memory 60 s probe cache and DB row.
		w1 := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, provider, false)
		require.Empty(t, w1.errors)
		assert.Equal(t, int32(1), probes.Load())

		// Simulate a running agent storing a newer catalog later.
		time.Sleep(5 * time.Millisecond)
		recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "newer-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("newer-model", "Newer Model")},
		}})
		newerRow := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]

		// Second diagnostic call hits the cached probe; DB row stays unchanged and response has the newer catalog and time.
		w2 := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, provider, false)
		require.Empty(t, w2.errors)
		assert.Equal(t, int32(1), probes.Load(), "second call within 60 s must reuse cached probe")
		var resp2 leapmuxv1.DiagnoseAgentProviderResponse
		require.NoError(t, proto.Unmarshal(w2.responses[0].GetPayload(), &resp2))
		mg := optionids.GroupByID(resp2.GetDiagnostic().GetAvailable().GetOptionGroups(), agent.OptionIDModel)
		require.NotNil(t, mg)
		assert.Equal(t, "newer-model", mg.GetDefaultValue())
		assert.Equal(t, newerRow.updatedAt.UTC().Format(time.RFC3339), resp2.GetDiagnostic().GetAvailable().GetOptionGroupsUpdatedAt())

		afterRow := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]
		assert.Equal(t, newerRow.updatedAt, afterRow.updatedAt)
	})

	t.Run("signed-out diagnostic without models preserves stored models, and with models stores them", func(t *testing.T) {
		t.Parallel()
		const piProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
		piReg, ok := testRegistry.Registration(piProvider)
		require.True(t, ok)
		piReg.Locator = agenttest.RetryableLocator("sh", func(context.Context) bool { return true })
		piReg.InspectInstallation = func(context.Context, agent.Options, agent.Lookup) agent.Installation { return agent.Installation{} }
		piReg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{
				SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
				OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
					Id:           agent.OptionIDPermissionMode,
					Label:        "Mode",
					DefaultValue: "default",
					Mutable:      true,
					Options:      []*leapmuxv1.AvailableOption{{Id: "default", Name: "Default"}},
				}},
			}, nil
		}

		const codexProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		codexReg, ok := testRegistry.Registration(codexProvider)
		require.True(t, ok)
		codexReg.Locator = agenttest.RetryableLocator("sh", func(context.Context) bool { return true })
		codexReg.InspectInstallation = func(context.Context, agent.Options, agent.Lookup) agent.Installation { return agent.Installation{} }
		codexReg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{
				SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
				OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
					Id:           agent.OptionIDModel,
					Label:        "Model",
					DefaultValue: "gpt-6.2-sol",
					Mutable:      true,
					Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("gpt-6.2-sol", "GPT-6.2 Sol")},
				}},
			}, nil
		}

		svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(piReg, codexReg)))

		recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), piProvider, []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "saved-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("saved-model", "Saved Model")},
		}})
		piBefore := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[piProvider]

		wPi := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, piProvider, false)
		require.Empty(t, wPi.errors)
		var respPi leapmuxv1.DiagnoseAgentProviderResponse
		require.NoError(t, proto.Unmarshal(wPi.responses[0].GetPayload(), &respPi))
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT, respPi.GetDiagnostic().GetReadiness())
		piMG := optionids.GroupByID(respPi.GetDiagnostic().GetAvailable().GetOptionGroups(), agent.OptionIDModel)
		require.NotNil(t, piMG)
		assert.Equal(t, "saved-model", piMG.GetOptions()[0].GetId())
		piAfter := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[piProvider]
		assert.Equal(t, piBefore.updatedAt, piAfter.updatedAt)

		// Codex reports models even while signed out: store and return them.
		wCodex := diagnoseProviderRPC(t, t.Context(), dispatcher, owner, codexProvider, false)
		require.Empty(t, wCodex.errors)
		var respCodex leapmuxv1.DiagnoseAgentProviderResponse
		require.NoError(t, proto.Unmarshal(wCodex.responses[0].GetPayload(), &respCodex))
		assert.Equal(t, leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT, respCodex.GetDiagnostic().GetReadiness())
		codexMG := optionids.GroupByID(respCodex.GetDiagnostic().GetAvailable().GetOptionGroups(), agent.OptionIDModel)
		require.NotNil(t, codexMG)
		assert.Equal(t, "gpt-6.2-sol", codexMG.GetDefaultValue())
		codexStored := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[codexProvider]
		require.NotEmpty(t, codexStored.groups)
	})
}

func TestPersistProbedCatalog_FallbacksWhenCachedOrUpsertFails(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)

	t.Run("cached probe with nil Queries returns sanitized live groups", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
		svc.Queries = nil

		liveGroups := []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "cached-live-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("cached-live-model", "Cached Live")},
		}}
		got := svc.persistProbedCatalog(provider, liveGroups, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, true)
		mg := optionids.GroupByID(got.groups, agent.OptionIDModel)
		require.NotNil(t, mg, "cached probe must return sanitized live groups even when no DB row exists")
		assert.Equal(t, "cached-live-model", mg.GetDefaultValue())
	})

	t.Run("failed upsert returns freshly probed groups instead of stale DB row", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

		recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "stale-db-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("stale-db-model", "Stale DB")},
		}})

		// Make SQLite read-only so Upsert fails while SELECT still returns the stale row.
		_, err := svc.DB.ExecContext(t.Context(), "PRAGMA query_only = ON")
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = svc.DB.ExecContext(context.Background(), "PRAGMA query_only = OFF") })

		freshGroups := []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "fresh-live-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("fresh-live-model", "Fresh Live")},
		}}
		got := svc.persistProbedCatalog(provider, freshGroups, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN, false)
		mg := optionids.GroupByID(got.groups, agent.OptionIDModel)
		require.NotNil(t, mg)
		assert.Equal(t, "fresh-live-model", mg.GetDefaultValue())
	})
}
