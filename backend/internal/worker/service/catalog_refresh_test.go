package service

import (
	"context"
	"errors"
	"sync"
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
	"github.com/leapmux/leapmux/internal/worker/config"
)

func TestRefreshProviderOptionCatalog_ProbesPersistsAndUpdatesListAvailableProviders(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.Locator = agenttest.RetryableLocator("codex", func(context.Context) bool { return true })
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			{
				Id:           agent.OptionIDModel,
				Label:        "Model",
				CurrentValue: "gpt-5.5-pro",
				DefaultValue: "gpt-5.5-pro",
				Mutable:      true,
				Order:        agent.OptionOrderModel,
				Options: []*leapmuxv1.AvailableOption{
					{
						Id:   "gpt-5.5-pro",
						Name: "GPT-5.5 Pro",
						SubGroups: []*leapmuxv1.AvailableOptionGroup{
							{
								Id:            agent.OptionIDEffort,
								Label:         "Effort",
								CurrentValue:  "high",
								ObservedValue: "medium",
								DefaultValue:  "medium",
								Mutable:       true,
								Order:         agent.OptionOrderEffort,
								Options: []*leapmuxv1.AvailableOption{
									{Id: "low", Name: "Low"},
									{Id: "medium", Name: "Medium"},
									{Id: "high", Name: "High"},
									{Id: "xhigh", Name: "Extra High"},
								},
							},
						},
					},
				},
			},
			{
				Id:           "live_mode_axis",
				Label:        "Mode",
				CurrentValue: "session-leftover",
				DefaultValue: "plan",
				Mutable:      true,
				Order:        agent.OptionOrderProviderFirst,
				Options: []*leapmuxv1.AvailableOption{
					{Id: "plan", Name: "Plan"},
					{Id: "code", Name: "Code"},
				},
			},
		}}, nil
	}

	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))

	// Seed an older catalog in SQLite so we verify Refresh overwrites it.
	recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "stale-model",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{{Id: "stale-model", Name: "Stale Model"}},
		},
	})

	payload, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: provider})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payload,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.RefreshProviderOptionCatalogResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	got := resp.GetProvider()
	require.NotNil(t, got)
	assert.Equal(t, provider, got.GetProvider())
	assert.NotEmpty(t, got.GetPermissionPresets())
	assert.Equal(t, reg.Directories.Fresh, got.GetSupportsAdditionalDirs())

	modelGroup := optionids.GroupByID(got.GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	require.Len(t, modelGroup.GetOptions(), 1)
	assert.Equal(t, "gpt-5.5-pro", modelGroup.GetOptions()[0].GetId())

	effortGroup := optionids.GroupByID(got.GetOptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, effortGroup)
	assert.Empty(t, effortGroup.GetCurrentValue(), "unset effort must remain empty pre-launch")
	assert.Empty(t, effortGroup.GetObservedValue(), "observed effort must be cleared pre-launch")
	assert.Len(t, effortGroup.GetOptions(), 4)

	liveMode := optionids.GroupByID(got.GetOptionGroups(), "live_mode_axis")
	require.NotNil(t, liveMode)
	assert.Empty(t, liveMode.GetCurrentValue(), "stale per-session value must be cleared")

	// ListAvailableProviders must now serve the refreshed persisted catalog.
	wList := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure,
	}, wList)
	require.Empty(t, wList.errors)
	require.Len(t, wList.responses, 1)
	var listResp leapmuxv1.ListAvailableProvidersResponse
	require.NoError(t, proto.Unmarshal(wList.responses[0].GetPayload(), &listResp))
	require.Len(t, listResp.GetProviders(), 1)
	listedModel := optionids.GroupByID(listResp.GetProviders()[0].GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, listedModel)
	require.Len(t, listedModel.GetOptions(), 1)
	assert.Equal(t, "gpt-5.5-pro", listedModel.GetOptions()[0].GetId())
}

func TestRefreshProviderOptionCatalog_StubAndErrorPaths(t *testing.T) {
	t.Parallel()

	const stubProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	stubReg, ok := testRegistry.Registration(stubProvider)
	require.True(t, ok)
	stubReg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			{
				Id:             agent.OptionIDModel,
				Label:          "Model",
				CurrentValue:   "stub-only",
				Mutable:        false,
				ReadOnlyReason: "waiting for session",
				Options:        []*leapmuxv1.AvailableOption{{Id: "stub-only", Name: "Stub"}},
			},
		}}, nil
	}

	const failingProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	failingReg, ok := testRegistry.Registration(failingProvider)
	require.True(t, ok)
	var probeErr error
	failingReg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{}, probeErr
	}

	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(stubReg, failingReg)))
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))

	// 1. Unspecified provider returns InvalidArgument.
	wBad := newTestWriter()
	payloadBad, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{})
	require.NoError(t, err)
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payloadBad,
	}, wBad)
	require.Len(t, wBad.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), wBad.errors[0].code)

	// 2. Read-only stub probe preserves existing persisted catalog instead of clobbering it.
	recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), stubProvider, []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "kept-model",
			Mutable:      true,
			Options: []*leapmuxv1.AvailableOption{
				{
					Id:   "kept-model",
					Name: "Kept Model",
					SubGroups: []*leapmuxv1.AvailableOptionGroup{
						{
							Id:      agent.OptionIDEffort,
							Label:   "Effort",
							Mutable: true,
							Options: []*leapmuxv1.AvailableOption{{Id: "high", Name: "High"}},
						},
					},
				},
			},
		},
	})
	payloadStub, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: stubProvider})
	require.NoError(t, err)
	wStub := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payloadStub,
	}, wStub)
	require.Empty(t, wStub.errors)
	require.Len(t, wStub.responses, 1)
	var stubResp leapmuxv1.RefreshProviderOptionCatalogResponse
	require.NoError(t, proto.Unmarshal(wStub.responses[0].GetPayload(), &stubResp))
	keptModel := optionids.GroupByID(stubResp.GetProvider().GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, keptModel)
	require.Len(t, keptModel.GetOptions(), 1)
	assert.Equal(t, "kept-model", keptModel.GetOptions()[0].GetId())

	// 4. ErrStartupCanceled surfaces a clear credential-approval FailedPrecondition error.
	probeErr = agent.ErrStartupCanceled
	payloadFail, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: failingProvider})
	require.NoError(t, err)
	wCanceled := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payloadFail,
	}, wCanceled)
	require.Len(t, wCanceled.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wCanceled.errors[0].code)
	assert.Contains(t, wCanceled.errors[0].message, "interactive credential approval")

	// 5. Generic probe failure returns FailedPrecondition with the underlying error.
	probeErr = errors.New("CLI binary not logged in")
	wErr := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payloadFail,
	}, wErr)
	require.Len(t, wErr.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wErr.errors[0].code)
	assert.Contains(t, wErr.errors[0].message, "CLI binary not logged in")

	// 6. ErrCatalogProbeControlRefused maps to actionable interactive-approval guidance.
	probeErr = agent.ErrCatalogProbeControlRefused
	wControl := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payloadFail,
	}, wControl)
	require.Len(t, wControl.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wControl.errors[0].code)
	assert.Contains(t, wControl.errors[0].message, "start a session to refresh its models")
}

func TestRefreshProviderOptionCatalog_EmptyProbePreservesPersistedCatalogAndNormalizesAliasDefault(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.EnvModelKey = ""
	reg.DefaultModels = []*agent.ModelInfo{{Id: "alias-default", DisplayName: "Alias Default", IsDefault: true}}
	reg.NormalizeModelID = func(id string) string {
		if id == "alias-default" || id == "canonical-model" {
			return "canonical-model"
		}
		return id
	}
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{}, nil
	}

	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))

	recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "other-model",
			Mutable:      true,
			Options: []*leapmuxv1.AvailableOption{
				{Id: "other-model", Name: "Other Model"},
				{Id: "canonical-model", Name: "Canonical Model"},
			},
		},
	})

	payload, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: provider})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payload,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.RefreshProviderOptionCatalogResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	mg := optionids.GroupByID(resp.GetProvider().GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, mg)
	require.Len(t, mg.GetOptions(), 2, "empty probe must preserve persisted catalog in response")
	assert.Equal(t, "canonical-model", mg.GetCurrentValue(), "alias launch default must resolve to canonical model id")
}

func TestRefreshProviderOptionCatalog_StopAllMapsToUnavailable(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	started := make(chan struct{})
	reg.ProbeCatalog = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
		close(started)
		<-ctx.Done()
		return agent.CatalogProbe{}, ctx.Err()
	}

	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))

	payload, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: provider})
	require.NoError(t, err)
	w := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchTestRequest(dispatcher, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
			Payload: payload,
		}, w)
	}()
	<-started
	svc.Agents.StopAll(2 * time.Second)
	<-done

	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Unavailable), w.errors[0].code)
	assert.Contains(t, w.errors[0].message, "shutting down")
}

// refreshCatalog dispatches one refresh and returns what the handler sent.
func refreshCatalog(t *testing.T, ctx context.Context, dispatcher testRPCDispatcher, provider leapmuxv1.AgentProvider) *testResponseWriter {
	t.Helper()
	payload, err := proto.Marshal(&leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: provider})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(dispatcher, ctx, channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure,
		Payload: payload,
	}, w)
	return w
}

func TestRefreshProviderOptionCatalog_MapsTimeoutAndCanceledRequest(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	started := make(chan struct{}, 2)
	reg.ProbeCatalog = func(ctx context.Context, _ agent.Options, _ agent.ProviderServices) (agent.CatalogProbe, error) {
		started <- struct{}{}
		<-ctx.Done()
		// A provider often reports the closed pipe, and not the timeout behind it.
		return agent.CatalogProbe{}, errors.New("the process closed its output")
	}
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

	svc.AgentStartupTimeout = 20 * time.Millisecond
	timedOut := refreshCatalog(t, t.Context(), dispatcher, provider)
	require.Len(t, timedOut.errors, 1)
	assert.Equal(t, int32(codes.DeadlineExceeded), timedOut.errors[0].code)
	assert.Contains(t, timedOut.errors[0].message, "timed out")
	<-started

	svc.AgentStartupTimeout = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()
	canceled := refreshCatalog(t, ctx, dispatcher, provider)
	require.Len(t, canceled.errors, 1)
	assert.Equal(t, int32(codes.Canceled), canceled.errors[0].code)
}

func TestRefreshProviderOptionCatalog_WaitForOtherProbesDoesNotTimeOut(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	others := []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
	}
	limit := config.ResolveStartupConcurrency(0)
	require.GreaterOrEqual(t, len(others), limit, "the other probes must take every permit")

	release := make(chan struct{})
	holding := make(chan struct{}, limit)
	regs := make([]agent.Registration, 0, limit+1)
	for _, other := range others[:limit] {
		reg, ok := testRegistry.Registration(other)
		require.True(t, ok)
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			holding <- struct{}{}
			<-release
			return agent.CatalogProbe{}, nil
		}
		regs = append(regs, reg)
	}
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{}, nil
	}
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(append(regs, reg)...)))

	var wg sync.WaitGroup
	for _, other := range others[:limit] {
		wg.Go(func() {
			_, err := svc.Agents.ProbeProviderOptionCatalog(t.Context(), other, agent.Options{StartupTimeout: time.Hour}, true)
			assert.NoError(t, err)
		})
	}
	for range limit {
		<-holding
	}

	const timeout = 20 * time.Millisecond
	svc.AgentStartupTimeout = timeout
	go func() {
		assert.Eventually(t, func() bool { return svc.Agents.CatalogProbeWaitersForTest(provider) == 1 }, 10*time.Second, time.Millisecond)
		// The request now waits for a permit. Hold it for longer than the timeout.
		time.Sleep(5 * timeout)
		close(release)
	}()
	w := refreshCatalog(t, t.Context(), dispatcher, provider)
	wg.Wait()
	assert.Empty(t, w.errors)
	assert.Len(t, w.responses, 1)
}

func TestRefreshProviderOptionCatalog_RedactsSecretsInFailedProbeError(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{}, errors.New("start failed: Authorization: Bearer sk-secret-token-1234567890")
	}
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	// The redaction starts a real shell to read the secrets, and a loaded runner can start it slowly.
	svc.APITimeout = 30 * time.Second

	w := refreshCatalog(t, t.Context(), dispatcher, provider)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Contains(t, w.errors[0].message, "[redacted]")
	assert.NotContains(t, w.errors[0].message, "sk-secret-token-1234567890")
}

func testModelOptionWithEffort(id, name string) *leapmuxv1.AvailableOption {
	return &leapmuxv1.AvailableOption{
		Id:   id,
		Name: name,
		SubGroups: []*leapmuxv1.AvailableOptionGroup{{
			Id:           agent.OptionIDEffort,
			Label:        "Effort",
			DefaultValue: "medium",
			Mutable:      true,
			Order:        agent.OptionOrderEffort,
			Options:      []*leapmuxv1.AvailableOption{{Id: "medium", Name: "Medium"}},
		}},
	}
}

func TestRefreshProviderOptionCatalog_SignedOutWithoutModelsPreservesStoredModels(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_PI
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{
			SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{
				{
					Id:           agent.OptionIDPermissionMode,
					Label:        "Mode",
					DefaultValue: "default",
					Mutable:      true,
					Options:      []*leapmuxv1.AvailableOption{{Id: "default", Name: "Default"}},
				},
			},
		}, nil
	}
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))

	recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			DefaultValue: "claude-opus-4-6",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("claude-opus-4-6", "Claude Opus 4.6")},
		},
	})
	before := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]
	require.NotEmpty(t, before.groups)

	w := refreshCatalog(t, t.Context(), dispatcher, provider)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.RefreshProviderOptionCatalogResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	mg := optionids.GroupByID(resp.GetProvider().GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, mg)
	require.Len(t, mg.GetOptions(), 1)
	assert.Equal(t, "claude-opus-4-6", mg.GetOptions()[0].GetId())

	after := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]
	assert.Equal(t, before.updatedAt, after.updatedAt, "stored row updated_at must stay unchanged")
	afterMG := optionids.GroupByID(after.groups, agent.OptionIDModel)
	require.NotNil(t, afterMG)
	require.Len(t, afterMG.GetOptions(), 1)
}

func TestListAvailableProvidersAndRefresh_ApplyModelFactsWithoutPersistingThem(t *testing.T) {
	t.Parallel()

	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.Locator = agenttest.RetryableLocator("codex", func(context.Context) bool { return true })
	reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
		return agent.CatalogProbe{
			OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
				Id:           agent.OptionIDModel,
				Label:        "Model",
				DefaultValue: "gpt-5.4",
				Mutable:      true,
				Options:      []*leapmuxv1.AvailableOption{testModelOptionWithEffort("gpt-5.4", "GPT-5.4")},
			}},
		}, nil
	}
	svc, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
	svc.Agents.SetModelFactsLookup(func(_ leapmuxv1.AgentProvider, model string) agent.ModelFacts {
		if model == "gpt-5.4" {
			return agent.ModelFacts{ContextWindow: 400_000, Vendor: "openai"}
		}
		return agent.ModelFacts{}
	})

	// Static catalog before any refresh has empty option_groups_updated_at.
	listStatic := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure,
	}, listStatic)
	require.Empty(t, listStatic.errors)
	var staticResp leapmuxv1.ListAvailableProvidersResponse
	require.NoError(t, proto.Unmarshal(listStatic.responses[0].GetPayload(), &staticResp))
	require.Len(t, staticResp.GetProviders(), 1)
	assert.Empty(t, staticResp.GetProviders()[0].GetOptionGroupsUpdatedAt())

	// Live refresh populates model_vendor, estimated context window, and option_groups_updated_at.
	w := refreshCatalog(t, t.Context(), dispatcher, provider)
	require.Empty(t, w.errors)
	var refreshResp leapmuxv1.RefreshProviderOptionCatalogResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &refreshResp))
	assert.NotEmpty(t, refreshResp.GetProvider().GetOptionGroupsUpdatedAt())
	mg := optionids.GroupByID(refreshResp.GetProvider().GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, mg)
	require.Len(t, mg.GetOptions(), 1)
	assert.Equal(t, "openai", mg.GetOptions()[0].GetModelVendor())
	assert.Equal(t, int64(400_000), mg.GetOptions()[0].GetContextWindow())
	assert.True(t, mg.GetOptions()[0].GetContextWindowEstimated())

	// ListAvailableProviders also returns model_vendor, estimated window, and option_groups_updated_at.
	listStored := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure,
	}, listStored)
	require.Empty(t, listStored.errors)
	var storedResp leapmuxv1.ListAvailableProvidersResponse
	require.NoError(t, proto.Unmarshal(listStored.responses[0].GetPayload(), &storedResp))
	require.Len(t, storedResp.GetProviders(), 1)
	assert.Equal(t, refreshResp.GetProvider().GetOptionGroupsUpdatedAt(), storedResp.GetProviders()[0].GetOptionGroupsUpdatedAt())
	listMG := optionids.GroupByID(storedResp.GetProviders()[0].GetOptionGroups(), agent.OptionIDModel)
	require.NotNil(t, listMG)
	assert.Equal(t, "openai", listMG.GetOptions()[0].GetModelVendor())
	assert.Equal(t, int64(400_000), listMG.GetOptions()[0].GetContextWindow())
	assert.True(t, listMG.GetOptions()[0].GetContextWindowEstimated())

	// Neither model_vendor nor the estimated window is stored in the DB row.
	raw := loadCachedProviderOptionCatalogs(t.Context(), svc.Queries)[provider]
	rawMG := optionids.GroupByID(raw.groups, agent.OptionIDModel)
	require.NotNil(t, rawMG)
	require.Len(t, rawMG.GetOptions(), 1)
	assert.Empty(t, rawMG.GetOptions()[0].GetModelVendor())
	assert.Zero(t, rawMG.GetOptions()[0].GetContextWindow())
	assert.False(t, rawMG.GetOptions()[0].GetContextWindowEstimated())
}

func TestRefreshProviderOptionCatalog_ErrorPrecedenceAndSignedOutMessage(t *testing.T) {
	t.Parallel()

	t.Run("signed-out error reports signed-out message even with timeout", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{SignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT}, errors.Join(errors.New("auth fail"), context.DeadlineExceeded)
		}
		_, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
		w := refreshCatalog(t, t.Context(), dispatcher, provider)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Equal(t, "the agent is not signed in on this Worker", w.errors[0].message)
	})

	t.Run("control refused wins over deadline exceeded", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		reg.ProbeCatalog = func(context.Context, agent.Options, agent.ProviderServices) (agent.CatalogProbe, error) {
			return agent.CatalogProbe{}, errors.Join(agent.ErrCatalogProbeControlRefused, context.DeadlineExceeded)
		}
		_, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(reg)))
		w := refreshCatalog(t, t.Context(), dispatcher, provider)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "interactive approval")
	})

	t.Run("failed environment read during error redaction returns generic message", func(t *testing.T) {
		t.Parallel()
		const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		reg, ok := testRegistry.Registration(provider)
		require.True(t, ok)
		m := agent.NewManager(agenttest.MustNewRegistry(reg), nil)
		msg := m.RedactProbeError(t.Context(), provider, agent.Options{
			Shell:      "/nonexistent-shell-for-redact-test",
			APITimeout: time.Second,
		}, errors.New("boom sk-1234567890abcdef"))
		assert.Equal(t, "the agent did not start", msg)
	})
}
