package zcode

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func zcodeReplaceTestJWT(t *testing.T, store zcodeCredentialStore, credential string) {
	t.Helper()
	replacement := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: credential})
	data, err := os.ReadFile(replacement.path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(store.path, data, 0o600))
}

// Wait for the owner to read the old credentials before replacing the store.
// An earlier write can trigger a refresh before the first poll timer exists.
func zcodeChangeTestJWTAtNextPoll(t *testing.T, h *zcodeRecheckHarness, store zcodeCredentialStore, credential string) {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	zcodeReplaceTestJWT(t, store, credential)
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)
}

func zcodeBalanceForTestModel(model string) string {
	return zcodeBalanceReplyJSON(zcodeActiveStartPlan, `[{"capabilities":["model:`+model+`"]}]`)
}

func zcodeRequireAccountModels(t *testing.T, request zcodeSentRequest, models ...string) {
	t.Helper()
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(request.Params, &payload))
	provider := payload.Providers["account:zai-start-plan"]
	assert.Equal(t, len(models) > 0, provider.Access.Entitled)
	assert.Equal(t, models, provider.BuiltinModelIDs)
}

func zcodeRuntimeAuthReply(t *testing.T, h *zcodeRecheckHarness) (zcodeSentRequest, bool) {
	t.Helper()
	for _, frame := range h.stdin.Requests(t) {
		if string(frame.ID) == "99" && frame.Method == "" {
			return frame, true
		}
	}
	return zcodeSentRequest{}, false
}

func zcodeRequestStartPlanAuth(t *testing.T, h *zcodeRecheckHarness) {
	t.Helper()
	h.a.HandleOutput(zcodeRequestLine(t, 99, MethodRequestProviderRuntimeHeaders, `{"providerId":"account:zai-start-plan","reason":"model-request"}`))
	h.a.Mu.Lock()
	state := h.a.account
	h.a.Mu.Unlock()
	require.Eventually(t, func() bool { return len(state.refresh) == 1 }, 30*time.Second, time.Millisecond)
	_, replied := zcodeRuntimeAuthReply(t, h)
	assert.False(t, replied, "the credential must wait for its accepted entitlement")
}

func zcodeRequireStartPlanCredential(t *testing.T, h *zcodeRecheckHarness, credential string) {
	t.Helper()
	var reply zcodeSentRequest
	require.Eventually(t, func() bool {
		var found bool
		reply, found = zcodeRuntimeAuthReply(t, h)
		return found
	}, 30*time.Second, time.Millisecond)
	var result struct {
		HeadersApplied bool             `json:"headersApplied"`
		RequestAuth    zcodeRequestAuth `json:"requestAuth"`
	}
	require.NoError(t, json.Unmarshal(reply.Result, &result))
	assert.True(t, result.HeadersApplied)
	assert.Equal(t, credential, result.RequestAuth.APIKey)
}

func TestZCodeAccountRefresh_WaitsForRetriedSnapshotBeforeAnsweringRuntimeAuth(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithHandler(t, store, testutil.NewQuartzMock(t), func(w http.ResponseWriter, r *http.Request, _ int) {
		model := "GLM-5.3"
		if r.Header.Get("Authorization") == "Bearer B" {
			model = "GLM-5.3-Flash"
		}
		_, _ = io.WriteString(w, zcodeBalanceForTestModel(model))
	})
	zcodeChangeTestJWTAtNextPoll(t, h, store, "B")
	invalidated := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	zcodeRequireAccountModels(t, invalidated)
	zcodeRequestStartPlanAuth(t, h)
	zcodeAcknowledgeAccountSnapshot(t, h, invalidated, 1)
	available := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 3)
	zcodeRequireAccountModels(t, available, "GLM-5.3-Flash")
	_, replied := zcodeRuntimeAuthReply(t, h)
	assert.False(t, replied)
	h.a.HandleOutput(zcodeErrorReplyLine(t, zcodeSentRequestID(t, available), -32603, "acknowledgement lost"))
	// The waiting runtime request already requested a refresh. Release that
	// notification's timer cancellation, rather than advancing a timing window.
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	h.stopTimer.MustWait(ctx).MustRelease(ctx)
	retry := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 4)
	assert.JSONEq(t, string(available.Params), string(retry.Params), "an unacknowledged generation retries unchanged")
	_, replied = zcodeRuntimeAuthReply(t, h)
	assert.False(t, replied)
	zcodeAcknowledgeAccountSnapshot(t, h, retry, 2)
	zcodeRequireStartPlanCredential(t, h, "B")
	assert.Equal(t, []string{"Bearer A", "Bearer B"}, h.checks())
}

// zcodeHostAccountSource mirrors the app-server's MutableAccountProviderConfigSource:
// it deduplicates updates by payload revision and stores only accepted payloads.
type zcodeHostAccountSource struct {
	stored zcodeAccountProviderPayload
}

func newZCodeHostAccountSource(t *testing.T, h *zcodeRecheckHarness) *zcodeHostAccountSource {
	t.Helper()
	first := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 1)
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(first.Params, &payload))
	return &zcodeHostAccountSource{stored: payload}
}

func (s *zcodeHostAccountSource) store(t *testing.T, h *zcodeRecheckHarness, request zcodeSentRequest) string {
	t.Helper()
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(request.Params, &payload))
	status := "received"
	if payload.Revision == s.stored.Revision {
		status = "unchanged"
	} else {
		s.stored = payload
	}
	reply, err := json.Marshal(map[string]any{
		"receivedRevision": payload.Revision,
		"status":           status,
	})
	require.NoError(t, err)
	h.a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, request), reply))
	return status
}

func (s *zcodeHostAccountSource) answer(t *testing.T, h *zcodeRecheckHarness, request zcodeSentRequest, readNumber int) string {
	t.Helper()
	status := s.store(t, h, request)
	zcodeAcknowledgeModelCatalog(t, h, readNumber)
	read := zcodeNthRequest(t, h.stdin, MethodSessionRead, readNumber)
	h.a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, read), json.RawMessage(`{}`)))
	return status
}

func (s *zcodeHostAccountSource) basedOn() string {
	return s.stored.BasedOnZCodeBuiltinRevision
}

func TestZCodeAccountRefresh_FollowsAReleaseChange(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithReply(t, store, testutil.NewQuartzMock(t), zcodeBalanceTestReply{body: zcodeLiveBalanceReply})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(second.Params, &payload))
	status := host.answer(t, h, second, 1)

	wantBasedOn := "zcode-builtin:31:" + zcodeSHA256Hex(filepath.Clean(h.a.builtinProviderConfigPath))
	assert.Equal(t, "leapmux-test#1", payload.Revision)
	assert.Equal(t, wantBasedOn, payload.BasedOnZCodeBuiltinRevision)
	assert.Equal(t, "received", status)
	assert.Equal(t, wantBasedOn, host.basedOn())
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.checks(), 2)
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 2)
}

func TestZCodeAccountRefresh_RetriesTheCatalogPassAfterAReleaseChange(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithReply(t, store, testutil.NewQuartzMock(t), zcodeBalanceTestReply{body: zcodeLiveBalanceReply})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	assert.Equal(t, "received", host.store(t, h, second))

	failedRegistry := zcodeNthRequest(t, h.stdin, MethodProviderRefreshRegistry, 2)
	h.a.HandleOutput(zcodeErrorReplyLine(t, zcodeSentRequestID(t, failedRegistry), -32603, "registry refresh failed"))

	// Do not advance the clock: the next iteration follows the Start Plan check immediately.
	retriedRegistry := zcodeNthRequest(t, h.stdin, MethodProviderRefreshRegistry, 3)
	h.a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, retriedRegistry), json.RawMessage(`{"refreshed":true}`)))
	resume := zcodeNthRequest(t, h.stdin, MethodSessionResume, 1)
	h.a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, resume), json.RawMessage(`{"session":{"sessionId":"sess-1"},"settings":{"model":{"available":[]}}}`)))
	read := zcodeNthRequest(t, h.stdin, MethodSessionRead, 1)
	h.a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, read), json.RawMessage(`{}`)))

	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 2)
	assert.Len(t, h.checks(), 2)
}

func TestZCodeAccountRefresh_SurvivesAnUnreadableRelease(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithReply(t, store, testutil.NewQuartzMock(t), zcodeBalanceTestReply{body: zcodeLiveBalanceReply})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte("{"), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 1)

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(second.Params, &payload))
	status := host.answer(t, h, second, 1)

	wantBasedOn := "zcode-builtin:31:" + zcodeSHA256Hex(filepath.Clean(h.a.builtinProviderConfigPath))
	assert.Equal(t, "leapmux-test#1", payload.Revision)
	assert.Equal(t, wantBasedOn, payload.BasedOnZCodeBuiltinRevision)
	assert.Equal(t, "received", status)
	assert.Equal(t, wantBasedOn, host.basedOn())
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.checks(), 2)
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 2)
}

func TestZCodeAccountRefresh_RetriesARefusedReleaseSnapshot(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithReply(t, store, testutil.NewQuartzMock(t), zcodeBalanceTestReply{body: zcodeLiveBalanceReply})
	_ = newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	h.a.HandleOutput(zcodeErrorReplyLine(t, zcodeSentRequestID(t, second), -32603, "snapshot refused"))

	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	third := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 3)
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(third.Params, &payload))
	assert.Equal(t, "leapmux-test#1", payload.Revision)
	assert.JSONEq(t, string(second.Params), string(third.Params))
}

func TestZCodeAccountRefresh_LearnsTheModelsOfTheNewRelease(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithHandler(t, store, testutil.NewQuartzMock(t), func(w http.ResponseWriter, _ *http.Request, request int) {
		if request == 1 {
			_, _ = io.WriteString(w, zcodeLiveBalanceReply)
			return
		}
		_, _ = io.WriteString(w, zcodeBalanceForTestModel("glm-5.4"))
	})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	updated = strings.Replace(updated, `"GLM-5-Turbo"]`, `"GLM-5-Turbo","GLM-5.4"]`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	assert.Equal(t, "received", host.answer(t, h, second, 1))

	third := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 3)
	var payload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(third.Params, &payload))
	assert.Equal(t, "leapmux-test#2", payload.Revision)
	zcodeRequireAccountModels(t, third, "GLM-5.4")
	assert.Equal(t, "received", host.answer(t, h, third, 2))
}

func TestZCodeAccountRefresh_BindsThePlansOfTheNewRelease(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithReply(t, store, testutil.NewQuartzMock(t), zcodeBalanceTestReply{body: zcodeLiveBalanceReply})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	first := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 1)
	var firstPayload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(first.Params, &firstPayload))

	const withoutStartPlan = `{
  "revision":31,
  "config":{"providerConfigRules":{"providerRules":[
    {"providerId":"account:zai-individual-coding-plan","config":{"access":{"type":"zhipu-account","accountType":"zai","mode":"individual-coding-plan"},"builtinModelIds":["GLM-5.3","GLM-5.3-Flash"]}},
    {"providerId":"account:zai-team-coding-plan","config":{"access":{"type":"zhipu-account","accountType":"zai","mode":"team-coding-plan"},"builtinModelIds":["GLM-5.3","GLM-5.3-Flash"]}}
  ]}}
}`
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(withoutStartPlan), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	var secondPayload zcodeAccountProviderPayload
	require.NoError(t, json.Unmarshal(second.Params, &secondPayload))
	assert.Equal(t, "received", host.answer(t, h, second, 1))

	assert.NotContains(t, secondPayload.Providers, "account:zai-start-plan")
	assert.NotContains(t, secondPayload.States, "account:zai-start-plan")
	assert.Contains(t, secondPayload.Providers, "account:zai-individual-coding-plan")
	assert.Contains(t, secondPayload.States, "account:zai-individual-coding-plan")
	assert.NotEqual(t, firstPayload.Revision, secondPayload.Revision)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.checks(), 1)
}

func TestZCodeAccountRefresh_KeepsAStartPlanWhenTheRecheckFails(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	h := newZCodeRecheckHarnessWithHandler(t, store, testutil.NewQuartzMock(t), func(w http.ResponseWriter, _ *http.Request, request int) {
		if request == 1 {
			_, _ = io.WriteString(w, zcodeLiveBalanceReply)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	host := newZCodeHostAccountSource(t, h)
	ctx := testutil.DeadlineContext(t)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))

	updated := strings.Replace(zcodeBuiltinZAIAccountConfig, `"revision":30`, `"revision":31`, 1)
	require.NoError(t, os.WriteFile(h.a.builtinProviderConfigPath, []byte(updated), 0o600))
	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)

	second := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	assert.Equal(t, "received", host.answer(t, h, second, 1))

	require.Eventually(t, func() bool { return len(h.checks()) == 2 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 2)

	h.a.HandleOutput(zcodeRequestLine(t, 99, MethodRequestProviderRuntimeHeaders, `{"providerId":"account:zai-start-plan","reason":"model-request"}`))
	zcodeRequireStartPlanCredential(t, h, "A")

	h.clock.Advance(zcodeAccountPollInterval).MustWait(ctx)
	assert.Equal(t, zcodeAccountPollInterval, testutil.WaitForTimer(t, ctx, h.newTimer))
	assert.Len(t, h.checks(), 2)
	assert.Len(t, h.stdin.RequestsFor(MethodUpdateAccountConfig), 2)
}

func TestZCodeAccountRefresh_StartsOwnerWithoutStartPlanRules(t *testing.T) {
	t.Parallel()
	// A catalog with no Start Plan rules must still get a refresh owner.
	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.catalog = zcodeTestCatalog(t, `{
      "provider": {
        "builtin:zai-coding-plan": {"kind": "anthropic", "enabled": true, "options": {"apiKey": "plan-key"}, "models": {"GLM-5.3": {}}}
      }
    }`)
	a.catalog.accountSelection = zcodeAccountSelection{domain: "zai", planKinds: map[string]string{"zai": "individual-coding-plan"}}
	a.credentials = zcodeTestCredentialStore(t, nil)
	seedZCodeAccountStateForTests(t, a)

	// The state must track a coding-plan binding.
	binding, ok := a.account.binding("account:zai-individual-coding-plan")
	require.True(t, ok, "the coding plan must be bound")
	assert.Equal(t, zcodeAvailabilityAvailable, binding.entitlement.Availability, "an absent cache preserves the current behavior")
}

func TestZCodeAccountRefresh_ReloadsCodingPlanEntitlement(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cachePath := filepath.Join(append([]string{home}, zcodeCodingPlanCacheRelPath...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(cachePath), 0o755))
	require.NoError(t, os.WriteFile(cachePath, []byte(`{"entryStatus":{"items":{"builtin:zai-coding-plan":{"status":"available"}}}}`), 0o600))

	entitlements, err := loadZCodeCodingPlanEntitlements(home)
	require.NoError(t, err)
	require.Contains(t, entitlements, "builtin:zai-coding-plan")
	assert.Equal(t, zcodeAvailabilityAvailable, entitlements["builtin:zai-coding-plan"].Availability)

	// Flip to unavailable and reload.
	require.NoError(t, os.WriteFile(cachePath, []byte(`{"entryStatus":{"items":{"builtin:zai-coding-plan":{"status":"unavailable"}}}}`), 0o600))
	entitlements, err = loadZCodeCodingPlanEntitlements(home)
	require.NoError(t, err)
	require.Contains(t, entitlements, "builtin:zai-coding-plan")
	assert.Equal(t, zcodeAvailabilityUnavailable, entitlements["builtin:zai-coding-plan"].Availability)
	assert.Equal(t, zcodeUnavailableNotEntitled, entitlements["builtin:zai-coding-plan"].UnavailableReason)
}

func TestZCodeAccountRefresh_PicksUpConfigKeyRotation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configPath := filepath.Join(append([]string{home}, zcodeConfigRelPath...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0o755))
	writeConfig := func(key string) {
		require.NoError(t, os.WriteFile(configPath, []byte(`{
          "provider": {
            "builtin:zai-coding-plan": {"kind": "anthropic", "enabled": true, "options": {"apiKey": "`+key+`"}, "models": {"GLM-5.3": {}}}
          }
        }`), 0o600))
	}
	writeConfig("old-key")

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.homeDir = home
	a.catalog.accountSelection = zcodeAccountSelection{domain: "zai", planKinds: map[string]string{"zai": "individual-coding-plan"}}
	a.credentials = zcodeTestCredentialStore(t, nil)

	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-individual-coding-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = "individual-coding-plan"

	bindings := a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1)
	assert.Equal(t, "old-key", bindings[0].configKey())

	// Rotate the key in config.json and reload.
	writeConfig("new-key")
	bindings = a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1)
	assert.Equal(t, "new-key", bindings[0].configKey(), "a config key rotation must be picked up on reload")
}

// The reload replaces the provider list alone. The live catalog owns Models and
// refs, so a config.json re-read must leave them untouched.
func TestZCodeAccountRefresh_ReloadReplacesOnlyTheProviderList(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configPath := filepath.Join(append([]string{home}, zcodeConfigRelPath...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0o755))
	require.NoError(t, os.WriteFile(configPath, []byte(`{
      "provider": {
        "builtin:zai-coding-plan": {"kind": "anthropic", "enabled": true, "options": {"apiKey": "rotated-key"}, "models": {"GLM-5.3": {}}}
      }
    }`), 0o600))

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.homeDir = home
	a.catalog.accountSelection = zcodeAccountSelection{domain: "zai", planKinds: map[string]string{"zai": "individual-coding-plan"}}
	a.credentials = zcodeTestCredentialStore(t, nil)
	liveModels := []*agent.ModelInfo{{Id: "account:p/live"}}
	a.catalog.Models = liveModels
	a.catalog.refs = map[string]zcodeModelRef{"account:p/live": {ProviderID: "account:p", ModelID: "live"}}

	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-individual-coding-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = "individual-coding-plan"

	bindings := a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1)
	assert.Equal(t, "rotated-key", bindings[0].configKey())
	assert.Equal(t, liveModels, a.catalog.Models, "the reload must not replace the live model list")
	assert.Equal(t, zcodeModelRef{ProviderID: "account:p", ModelID: "live"}, a.catalog.refs["account:p/live"],
		"the reload must not replace the live model refs")
}

// A malformed config.json rewrite keeps the last usable configuration: the
// reload refuses the parse and leaves the previous provider list serving.
func TestZCodeAccountRefresh_MalformedConfigKeepsTheLastUsableProviders(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configPath := filepath.Join(append([]string{home}, zcodeConfigRelPath...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0o755))
	require.NoError(t, os.WriteFile(configPath, []byte(`{
      "provider": {
        "builtin:zai-coding-plan": {"kind": "anthropic", "enabled": true, "options": {"apiKey": "old-key"}, "models": {"GLM-5.3": {}}}
      }
    }`), 0o600))

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.homeDir = home
	a.catalog.accountSelection = zcodeAccountSelection{domain: "zai", planKinds: map[string]string{"zai": "individual-coding-plan"}}
	a.credentials = zcodeTestCredentialStore(t, nil)

	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-individual-coding-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = "individual-coding-plan"

	bindings := a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1)
	require.Equal(t, "old-key", bindings[0].configKey())

	// A torn rewrite leaves a file no parser accepts.
	require.NoError(t, os.WriteFile(configPath, []byte(`{"provider": {`), 0o600))
	bindings = a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1, "the last usable configuration keeps serving")
	assert.Equal(t, "old-key", bindings[0].configKey())
}

// The tolerated startup states assign their own verdict on reload, exactly as
// Start adopts them: a missing config.json holds no provider, so the reloaded
// list is empty and no inline key serves any more.
func TestZCodeAccountRefresh_AMissingConfigClearsTheProviderList(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configPath := filepath.Join(append([]string{home}, zcodeConfigRelPath...)...)
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0o755))
	require.NoError(t, os.WriteFile(configPath, []byte(`{
      "provider": {
        "builtin:zai-coding-plan": {"kind": "anthropic", "enabled": true, "options": {"apiKey": "old-key"}, "models": {"GLM-5.3": {}}}
      }
    }`), 0o600))

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	a.homeDir = home
	a.catalog.accountSelection = zcodeAccountSelection{domain: "zai", planKinds: map[string]string{"zai": "individual-coding-plan"}}
	a.credentials = zcodeTestCredentialStore(t, nil)

	var rule zcodeBuiltinProviderRule
	rule.ProviderID = "account:zai-individual-coding-plan"
	rule.Config.Access.Type = zcodeAccountAccessType
	rule.Config.Access.AccountType = zcodeFamilyZAI
	rule.Config.Access.Mode = "individual-coding-plan"

	bindings := a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	require.Len(t, bindings, 1)
	require.Equal(t, "old-key", bindings[0].configKey())

	require.NoError(t, os.Remove(configPath))
	bindings = a.readAccountBindings([]zcodeBuiltinProviderRule{rule})
	assert.Empty(t, bindings, "a missing config.json serves no inline credential")
}

func TestZCodeAccountRefresh_DiscardsAResultWhenSignInChangesDuringHTTP(t *testing.T) {
	t.Parallel()
	store := zcodeTestCredentialStore(t, map[string]string{zcodeCredentialZCodeJWT: "A"})
	blocked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	h := newZCodeRecheckHarnessWithHandler(t, store, testutil.NewQuartzMock(t), func(w http.ResponseWriter, r *http.Request, _ int) {
		model := "GLM-5.3"
		switch r.Header.Get("Authorization") {
		case "Bearer B":
			close(blocked)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			model = "GLM-5.3-Flash"
		case "Bearer C":
			model = "GLM-5.2"
		}
		_, _ = io.WriteString(w, zcodeBalanceForTestModel(model))
	})
	zcodeChangeTestJWTAtNextPoll(t, h, store, "B")
	invalidatedB := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 2)
	zcodeAcknowledgeAccountSnapshot(t, h, invalidatedB, 1)
	select {
	case <-blocked:
	case <-time.After(30 * time.Second):
		t.Fatal("the replacement credential was not checked")
	}
	zcodeReplaceTestJWT(t, store, "C")
	zcodeRequestStartPlanAuth(t, h)
	unblock()
	invalidatedC := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 3)
	zcodeRequireAccountModels(t, invalidatedC)
	zcodeAcknowledgeAccountSnapshot(t, h, invalidatedC, 2)
	availableC := zcodeNthRequest(t, h.stdin, MethodUpdateAccountConfig, 4)
	zcodeRequireAccountModels(t, availableC, "GLM-5.2")
	_, replied := zcodeRuntimeAuthReply(t, h)
	assert.False(t, replied)
	zcodeAcknowledgeAccountSnapshot(t, h, availableC, 3)
	zcodeRequireStartPlanCredential(t, h, "C")
	for _, request := range h.stdin.Requests(t) {
		if request.Method == MethodUpdateAccountConfig {
			var payload zcodeAccountProviderPayload
			require.NoError(t, json.Unmarshal(request.Params, &payload))
			assert.False(t, slices.Contains(payload.Providers["account:zai-start-plan"].BuiltinModelIDs, "GLM-5.3-Flash"), "the obsolete credential's models must never reach the app-server")
		}
	}
	assert.Equal(t, []string{"Bearer A", "Bearer B", "Bearer C"}, h.checks())
}

func TestZCodeAccountRefresh_InvalidEntitlementsRetainTheLastValidDenial(t *testing.T) {
	t.Parallel()
	for _, invalid := range []string{"{", "null", `{"entryStatus":null}`, `{"entryStatus":{"items":null}}`, "missing", "directory"} {
		t.Run(invalid, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(append([]string{home}, zcodeCodingPlanCacheRelPath...)...)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(`{"entryStatus":{"items":{"builtin:zai-coding-plan":{"status":"unavailable"}}}}`), 0o600))
			a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
			a.homeDir = home
			a.credentials = zcodeTestCredentialStore(t, nil)
			initial := zcodeStateTestCodingPlanBinding("")
			a.catalog.Providers = []zcodeRegistryProvider{{ProviderID: initial.legacyID, APIKey: &zcodeRegistryAPIKey{Source: zcodeAPIKeySourceInline, Value: "key"}}}
			require.NoError(t, os.WriteFile(zcodeConfigPath(home), []byte(`{"provider":{"builtin:zai-coding-plan":{"kind":"anthropic","options":{"apiKey":"key"},"models":{"GLM-5.3":{}}}}}`), 0o600))
			first := a.readAccountBindings([]zcodeBuiltinProviderRule{initial.rule})
			require.Len(t, first, 1)
			assert.Equal(t, zcodeAvailabilityUnavailable, first[0].entitlement.Availability)
			require.NoError(t, os.Remove(path))
			if invalid == "directory" {
				require.NoError(t, os.Mkdir(path, 0o755))
			} else if invalid != "missing" {
				require.NoError(t, os.WriteFile(path, []byte(invalid), 0o600))
			}
			next := a.readAccountBindings([]zcodeBuiltinProviderRule{initial.rule})
			require.Len(t, next, 1)
			assert.Equal(t, zcodeAvailabilityUnavailable, next[0].entitlement.Availability)
			a.account = newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: next}, nil, a.Clock().Now())
			_, generation := a.account.payload("r")
			a.account.accepted(generation, next)
			_, err := a.accountRequestAuth(t.Context(), zcodeRuntimeHeadersRequest{ProviderID: initial.accountID})
			assert.ErrorContains(t, err, "not available")
		})
	}
}

func TestZCodeAccountRefresh_InvalidSelectionKeepsTheAcceptedTeam(t *testing.T) {
	t.Parallel()
	for _, invalid := range []string{"{", "null", "missing", "directory"} {
		t.Run(invalid, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(append([]string{home}, zcodeDesktopSettingsRelPath...)...)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(`{"providerFamilyDomain":"zai","providerFamilyConnectionSelections":{"zai":{"kind":"team-coding-plan","organizationId":"org","projectId":"project"}}}`), 0o600))
			a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
			a.homeDir = home
			a.credentials = zcodeTestSignedInStore(t, "login")
			var rules []zcodeBuiltinProviderRule
			for _, mode := range []string{"individual-coding-plan", "team-coding-plan"} {
				var rule zcodeBuiltinProviderRule
				rule.ProviderID = "account:zai-" + mode
				rule.Config.Access.Type, rule.Config.Access.AccountType, rule.Config.Access.Mode = zcodeAccountAccessType, zcodeFamilyZAI, mode
				rules = append(rules, rule)
			}
			first := a.readAccountBindings(rules)
			require.Len(t, first, 1)
			require.Equal(t, "account:zai-team-coding-plan", first[0].accountID)
			require.NotNil(t, first[0].team)
			state := newZCodeAccountState(zcodeAccountSnapshotInputs{bindings: first}, nil, a.Clock().Now())
			_, generation := state.payload("r")
			state.accepted(generation, first)
			require.NoError(t, os.Remove(path))
			if invalid == "directory" {
				require.NoError(t, os.Mkdir(path, 0o755))
			} else if invalid != "missing" {
				require.NoError(t, os.WriteFile(path, []byte(invalid), 0o600))
			}
			next := a.readAccountBindings(rules)
			require.Len(t, next, 1)
			assert.Equal(t, first[0].accountID, next[0].accountID)
			assert.Equal(t, first[0].team, next[0].team)
			assert.Equal(t, first[0].current, next[0].current)
			state.reconcileBindings(next, a.Clock().Now())
			_, unchanged := state.payload("r")
			assert.Equal(t, generation, unchanged)
			if invalid == "directory" {
				require.NoError(t, os.Remove(path))
			}
			require.NoError(t, os.WriteFile(path, []byte(`{"providerFamilyDomain":"zai","providerFamilyConnectionSelections":{"zai":{"kind":"individual-coding-plan"}}}`), 0o600))
			changed := a.readAccountBindings(rules)
			require.Len(t, changed, 1)
			assert.Equal(t, "account:zai-individual-coding-plan", changed[0].accountID)
			assert.Nil(t, changed[0].team)
			state.reconcileBindings(changed, a.Clock().Now())
			_, changedGeneration := state.payload("r")
			assert.Greater(t, changedGeneration, generation)
		})
	}
}
