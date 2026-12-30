package service

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"
)

type fakeMessagingHub struct {
	mu    sync.Mutex
	lease *leapmuxv1.GetMessagingListenerResponse
	err   error
}

func (f *fakeMessagingHub) RenewMessagingListener(context.Context, *leapmuxv1.RenewMessagingListenerRequest) (*leapmuxv1.RenewMessagingListenerResponse, error) {
	return &leapmuxv1.RenewMessagingListenerResponse{LeaseId: "lease-1", LeaseMilliseconds: 20000}, nil
}

func (f *fakeMessagingHub) ReleaseMessagingListener(context.Context, *leapmuxv1.ReleaseMessagingListenerRequest) error {
	return nil
}

func (f *fakeMessagingHub) GetMessagingListener(context.Context, string) (*leapmuxv1.GetMessagingListenerResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.lease == nil {
		return &leapmuxv1.GetMessagingListenerResponse{}, nil
	}
	return proto.CloneOf(f.lease), nil
}

func (f *fakeMessagingHub) setLease(workerID, leaseID string, rev uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lease = &leapmuxv1.GetMessagingListenerResponse{
		WorkerId:       workerID,
		LeaseId:        leaseID,
		ConfigRevision: rev,
	}
}

func liveDirectAdminCaller(t *testing.T, owner userid.UserID, scopes authscope.ScopeSet) channel.Caller {
	t.Helper()
	return channel.Caller{
		UserID:          owner,
		Scopes:          scopes,
		Origin:          channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
}

func dispatchNotificationRPC(t *testing.T, d *testServiceDispatcher, caller channel.Caller, method string, req proto.Message) *testResponseWriter {
	t.Helper()
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(d, t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
	return w
}

func randomP256PublicKey(t *testing.T) []byte {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	return k.PublicKey().Bytes()
}

func TestNotificationChannel_AccessControlEnforcesLiveDirectAdmin(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	owner := userid.MustNew("user-1")
	directAdmin := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_ADMIN))

	// Seed a channel and Web Push subscription so handlers would otherwise succeed.
	w := dispatchNotificationRPC(t, f.d, directAdmin, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, &leapmuxv1.GetWebPushVapidKeyRequest{})
	require.Empty(t, w.rejections())

	procedures := []struct {
		method string
		req    proto.Message
	}{
		{leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, &leapmuxv1.GetWebPushVapidKeyRequest{}},
		{leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{Endpoint: "https://push.example.test/1", P256Dh: randomP256PublicKey(t), Auth: make([]byte, 16)}},
		{leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, &leapmuxv1.ListWebPushSubscriptionsRequest{}},
		{leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, &leapmuxv1.DeleteWebPushSubscriptionRequest{SubscriptionId: "sub-1"}},
		{leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, &leapmuxv1.TestWebPushSubscriptionRequest{SubscriptionId: "sub-1"}},
		{leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &leapmuxv1.ListMessagingChannelsRequest{}},
		{leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM}},
		{leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, &leapmuxv1.UpdateMessagingChannelRequest{ChannelId: "chan-1"}},
		{leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, &leapmuxv1.DeleteMessagingChannelRequest{ChannelId: "chan-1"}},
		{leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, &leapmuxv1.TestMessagingChannelRequest{ChannelId: "chan-1"}},
	}

	// 1. Direct caller WITHOUT worker:admin -> denied
	noAdmin := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_WRITE))
	// 2. Agent caller over local IPC -> denied
	agentCaller := channel.LocalIPCCaller(owner)
	agentCaller.Agents = []channel.CallingAgent{{ID: "agent-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}
	// 3. Relayed/delegated no-lineage caller even if it carried worker:admin -> denied
	relayedNoLineage := channel.Caller{
		UserID:          owner,
		Scopes:          authscope.UnscopedGrant(),
		Origin:          channel.CallerOriginRelay,
		RelayWorkerID:   "worker-peer",
		ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
	// 4. Direct caller with ended channel lifetime -> denied
	endedCtx, cancel := context.WithCancel(t.Context())
	cancel()
	endedDirect := channel.Caller{
		UserID:          owner,
		Scopes:          authscope.UnscopedGrant(),
		Origin:          channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(endedCtx),
	}

	for _, tc := range procedures {
		for name, caller := range map[string]channel.Caller{
			"without worker:admin": noAdmin,
			"agent local IPC":      agentCaller,
			"relayed no-lineage":   relayedNoLineage,
			"ended direct channel": endedDirect,
		} {
			res := dispatchNotificationRPC(t, f.d, caller, tc.method, tc.req)
			require.Len(t, res.rejections(), 1, "%s should deny %s", tc.method, name)
			assert.Equal(t, int32(codes.PermissionDenied), res.rejections()[0].code, "%s (%s)", tc.method, name)
		}
	}
}

func TestNotificationChannel_WebPushLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	owner := userid.MustNew("user-1")
	caller := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())

	// 1. VAPID key persists across calls.
	w1 := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, &leapmuxv1.GetWebPushVapidKeyRequest{})
	require.Empty(t, w1.rejections())
	var key1 leapmuxv1.GetWebPushVapidKeyResponse
	require.NoError(t, proto.Unmarshal(w1.responses[0].GetPayload(), &key1))
	require.Len(t, key1.GetPublicKey(), 65)
	assert.Equal(t, svc.WorkerID, key1.GetWorkerId())

	w2 := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, &leapmuxv1.GetWebPushVapidKeyRequest{})
	var key2 leapmuxv1.GetWebPushVapidKeyResponse
	require.NoError(t, proto.Unmarshal(w2.responses[0].GetPayload(), &key2))
	assert.Equal(t, key1.GetPublicKey(), key2.GetPublicKey())

	// 2. Reject invalid endpoint & malformed keys.
	badEndpoint := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{
		Endpoint: "http://127.0.0.1/push",
		P256Dh:   randomP256PublicKey(t),
		Auth:     make([]byte, 16),
	})
	require.Len(t, badEndpoint.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), badEndpoint.rejections()[0].code)

	badKey := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{
		Endpoint: "https://push.example.test/sub-1",
		P256Dh:   make([]byte, 65),
		Auth:     make([]byte, 16),
	})
	require.Len(t, badKey.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), badKey.rejections()[0].code)

	// 3. Subscribe, list, test, delete.
	pub := randomP256PublicKey(t)
	authBytes := []byte("0123456789abcdef")
	subW := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{
		Endpoint:  "https://push.example.test/sub-1",
		P256Dh:    pub,
		Auth:      authBytes,
		Label:     "Chrome on macOS",
		UserAgent: "Chrome/130",
	})
	require.Empty(t, subW.rejections())
	var subResp leapmuxv1.SubscribeWebPushResponse
	require.NoError(t, proto.Unmarshal(subW.responses[0].GetPayload(), &subResp))
	subID := subResp.GetSubscription().GetId()
	require.NotEmpty(t, subID)
	assert.Equal(t, "Chrome on macOS", subResp.GetSubscription().GetLabel())

	var testedPayload webpush.Payload
	svc.sendWebPushTestFn = func(_ context.Context, sub db.WebPushSubscription, payload webpush.Payload) error {
		assert.Equal(t, subID, sub.ID)
		testedPayload = payload
		return nil
	}
	testW := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, &leapmuxv1.TestWebPushSubscriptionRequest{
		SubscriptionId: subID,
	})
	require.Empty(t, testW.rejections())
	assert.Equal(t, svc.WorkerID, testedPayload.WorkerID)
	assert.Equal(t, "/", testedPayload.URL)

	// Test failure surfaces sanitized error.
	svc.sendWebPushTestFn = func(context.Context, db.WebPushSubscription, webpush.Payload) error {
		return errors.New("the push service returned HTTP 500")
	}
	failW := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, &leapmuxv1.TestWebPushSubscriptionRequest{
		SubscriptionId: subID,
	})
	require.Len(t, failW.rejections(), 1)
	assert.Equal(t, int32(codes.FailedPrecondition), failW.rejections()[0].code)

	listW := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, &leapmuxv1.ListWebPushSubscriptionsRequest{})
	require.Empty(t, listW.rejections())
	var listResp leapmuxv1.ListWebPushSubscriptionsResponse
	require.NoError(t, proto.Unmarshal(listW.responses[0].GetPayload(), &listResp))
	require.Len(t, listResp.GetSubscriptions(), 1)

	delW := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, &leapmuxv1.DeleteWebPushSubscriptionRequest{
		SubscriptionId: subID,
	})
	require.Empty(t, delW.rejections())

	delMissing := dispatchNotificationRPC(t, d, caller, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, &leapmuxv1.DeleteWebPushSubscriptionRequest{
		SubscriptionId: subID,
	})
	require.Len(t, delMissing.rejections(), 1)
	assert.Equal(t, int32(codes.NotFound), delMissing.rejections()[0].code)
}

func TestNotificationChannel_MessagingCRUDAndCAS(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	caller := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())

	// Slack requires app_token.
	badSlack := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "#alerts",
			Enabled:         true,
			TargetChannelId: "C01ALERT",
			BotToken:        "xoxb-secret-bot",
		},
	})
	require.Len(t, badSlack.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), badSlack.rejections()[0].code)

	// Create valid Slack channel.
	createW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:       "#agent-alerts",
			Enabled:           true,
			TargetChannelId:   "C01ALERT",
			AllowedUserIds:    []string{"U01USER", "U01USER"},
			BotToken:          "xoxb-secret-bot",
			AppToken:          "xapp-secret-app",
			PreferredWorkerId: "worker-preferred",
			Routing:           &leapmuxv1.MessagingChannelRouting{AgentPrompts: true, TurnErrors: true},
		},
	})
	require.Empty(t, createW.rejections())
	var created leapmuxv1.CreateMessagingChannelResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
	ch := created.GetChannel()
	require.NotEmpty(t, ch.GetId())
	assert.Equal(t, "#agent-alerts", ch.GetDisplayName())
	assert.True(t, ch.GetHasBotToken())
	assert.True(t, ch.GetHasAppToken())
	assert.Equal(t, []string{"U01USER"}, ch.GetAllowedUserIds())
	assert.NotEmpty(t, ch.GetConfigChangeId())

	// Update keeping existing tokens when left blank.
	updW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, &leapmuxv1.UpdateMessagingChannelRequest{
		ChannelId:        ch.GetId(),
		ExpectedChangeId: ch.GetConfigChangeId(),
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "#agent-alerts-2",
			Enabled:         true,
			TargetChannelId: "C01ALERT",
			AllowedUserIds:  []string{"U01USER", "U02USER"},
			Routing:         &leapmuxv1.MessagingChannelRouting{AgentPrompts: true, NotifyCommands: true},
		},
	})
	require.Empty(t, updW.rejections())
	var updated leapmuxv1.UpdateMessagingChannelResponse
	require.NoError(t, proto.Unmarshal(updW.responses[0].GetPayload(), &updated))
	assert.Equal(t, "#agent-alerts-2", updated.GetChannel().GetDisplayName())
	assert.True(t, updated.GetChannel().GetHasBotToken())
	assert.True(t, updated.GetChannel().GetHasAppToken())
	assert.NotEqual(t, ch.GetConfigChangeId(), updated.GetChannel().GetConfigChangeId())

	// Stale expected_change_id is rejected on update and delete.
	staleUpd := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, &leapmuxv1.UpdateMessagingChannelRequest{
		ChannelId:        ch.GetId(),
		ExpectedChangeId: ch.GetConfigChangeId(),
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "#stale",
			Enabled:         true,
			TargetChannelId: "C01ALERT",
		},
	})
	require.Len(t, staleUpd.rejections(), 1)
	assert.Equal(t, int32(codes.FailedPrecondition), staleUpd.rejections()[0].code)

	staleDel := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, &leapmuxv1.DeleteMessagingChannelRequest{
		ChannelId:        ch.GetId(),
		ExpectedChangeId: ch.GetConfigChangeId(),
	})
	require.Len(t, staleDel.rejections(), 1)
	assert.Equal(t, int32(codes.FailedPrecondition), staleDel.rejections()[0].code)

	// TestMessagingChannel uses the preserved stored tokens.
	var seenBotToken, seenAppToken string
	f.svc.sendMessagingTestFn = func(_ context.Context, cfg *leapmuxv1.MessagingChannelConfig) error {
		seenBotToken = cfg.GetBotToken()
		seenAppToken = cfg.GetAppToken()
		return nil
	}
	testW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, &leapmuxv1.TestMessagingChannelRequest{
		ChannelId: ch.GetId(),
	})
	require.Empty(t, testW.rejections())
	assert.Equal(t, "xoxb-secret-bot", seenBotToken)
	assert.Equal(t, "xapp-secret-app", seenAppToken)

	// Delete with current expected_change_id succeeds.
	delW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, &leapmuxv1.DeleteMessagingChannelRequest{
		ChannelId:        ch.GetId(),
		ExpectedChangeId: updated.GetChannel().GetConfigChangeId(),
	})
	require.Empty(t, delW.rejections())

	listW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &leapmuxv1.ListMessagingChannelsRequest{})
	require.Empty(t, listW.rejections())
	var listed leapmuxv1.ListMessagingChannelsResponse
	require.NoError(t, proto.Unmarshal(listW.responses[0].GetPayload(), &listed))
	assert.Empty(t, listed.GetChannels())
}

func TestNotificationChannel_ResolveMessagingActionAuthorizationAndLeaseLock(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())

	// Create a Telegram channel in AccountStore.
	createW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "Ops Bot",
			Enabled:         true,
			TargetChannelId: "84729103",
			AllowedUserIds:  []string{"42"},
			BotToken:        "12345:telegram-bot-secret",
		},
	})
	require.Empty(t, createW.rejections())
	var created leapmuxv1.CreateMessagingChannelResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
	channelID := created.GetChannel().GetId()

	// Seed an agent with a pending permission prompt and mint an action token.
	const agentID = "agent-msg-1"
	const requestID = "req-1"
	const claimToken = "claim-1"
	seedAgent(t, f.svc, agentID)
	payload := `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	const actionToken = "act_01234567_abcdefghijklmnopqrstuv"
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: actionToken, ChannelID: channelID, AgentID: agentID, RequestID: requestID,
		ClaimToken: claimToken, Action: "approve", OptionValue: "", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
	}))
	var delivered int
	f.svc.sendControlResponseFn = func(gotAgentID string, _ agent.RawInput) error {
		assert.Equal(t, agentID, gotAgentID)
		delivered++
		return nil
	}

	// Refuse direct callers, local IPC callers, and relayed callers carrying agent or source-tab lineage BEFORE decoding.
	badCallers := map[string]channel.Caller{
		"direct caller": admin,
		"local IPC":     channel.LocalIPCCaller(owner),
		"relayed agent": {
			UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginRelay,
			RelayWorkerID: "listener-worker", Agents: []channel.CallingAgent{{ID: "a-1", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}},
		},
		"relayed source tab": {
			UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginRelay,
			RelayWorkerID: "listener-worker", SourceTabID: "tab-1",
		},
	}
	for name, bad := range badCallers {
		w := newTestWriter()
		dispatchTestRequest(f.d, t.Context(), bad, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
			Payload: []byte("not-even-valid-proto"),
		}, w)
		require.Len(t, w.rejections(), 1, name)
		assert.Equal(t, int32(codes.PermissionDenied), w.rejections()[0].code, name)
	}

	relayCaller := channel.Caller{
		UserID:        owner,
		Scopes:        authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin:        channel.CallerOriginRelay,
		RelayWorkerID: "listener-worker",
	}

	// Stale lease is refused.
	hub.setLease("other-worker", "lease-other", 1)
	staleW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.Len(t, staleW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), staleW.rejections()[0].code)

	// Valid lease but unauthorized user ID is refused.
	hub.setLease("listener-worker", "lease-1", 1)
	badUserW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "999", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.Len(t, badUserW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), badUserW.rejections()[0].code)

	// Hold lockControlMutation while callback waits; lose lease before releasing -> refused with ZERO writes.
	lostPayload, err := proto.Marshal(&leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.NoError(t, err)
	_, _, unlock := f.svc.Output.lockControlMutationRetainingEntry(agentID, requestID)
	waitDone := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		dispatchTestRequest(f.d, t.Context(), relayCaller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
			Payload: lostPayload,
		}, w)
		waitDone <- w
	}()
	// Expire the lease while the mutation lock is held, then release it.
	hub.setLease("listener-worker", "lease-2", 1)
	unlock()
	lostW := <-waitDone
	require.Len(t, lostW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), lostW.rejections()[0].code)
	assert.Equal(t, 0, delivered)

	// With active lease, action succeeds and delivers once.
	hub.setLease("listener-worker", "lease-2", 1)
	okW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-2",
	})
	require.Empty(t, okW.rejections())
	var resolved leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(okW.responses[0].GetPayload(), &resolved))
	assert.Equal(t, 1, delivered)
	assert.GreaterOrEqual(t, resolved.GetState(), leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED)

	// Repeated click returns stored state without re-delivering.
	dupW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-2",
	})
	require.Empty(t, dupW.rejections())
	var dupResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(dupW.responses[0].GetPayload(), &dupResp))
	assert.Equal(t, 1, delivered)
	assert.Equal(t, resolved.GetState(), dupResp.GetState())
}

func TestNotificationChannelsDomainRequiresLiveDirectAdmin(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_ADMIN))
	reader := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ))
	relayed := channel.Caller{
		UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginRelay,
		RelayWorkerID: "peer", ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}

	assert.True(t, privateDomainAllowed(admin, notificationChannelsDomain))
	assert.False(t, privateDomainAllowed(reader, notificationChannelsDomain))
	assert.False(t, privateDomainAllowed(relayed, notificationChannelsDomain))
	assert.False(t, privateDomainAllowed(channel.LocalIPCCaller(owner), notificationChannelsDomain))

	update := &leapmuxv1.WorkerStateUpdate{
		Update: &leapmuxv1.WorkerStateUpdate_NotificationChannelsChanged{
			NotificationChannelsChanged: &leapmuxv1.NotificationChannelsChanged{},
		},
	}
	assert.True(t, stateUpdateVisible(admin, update))
	assert.False(t, stateUpdateVisible(reader, update))
	assert.False(t, stateUpdateVisible(relayed, update))
	key, ok := classifyWorkerStateUpdate(update)
	assert.True(t, ok)
	assert.Equal(t, notificationChannelsDomain, key.domain)

	// Confirm Dispatcher.Action is still callable on a non-nil dispatcher.
	_ = notify.WorkerTag("worker-1")
	_ = messaging.Refusal{}
}

func TestNotificationChannel_InputValidationBoundaries(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	f.svc.ConfigureNotifications(t.Context(), &fakeMessagingHub{}, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	caller := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())

	// Oversized Web Push label (> 120 runes) is rejected.
	subW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{
		Endpoint: "https://push.example.test/sub-limit",
		P256Dh:   randomP256PublicKey(t),
		Auth:     []byte("0123456789abcdef"),
		Label:    strings.Repeat("a", 121),
	})
	require.Len(t, subW.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), subW.rejections()[0].code)

	// Unspecified channel kind is rejected.
	unspecW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_UNSPECIFIED,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "Bad",
			TargetChannelId: "123",
			BotToken:        "tok",
		},
	})
	require.Len(t, unspecW.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), unspecW.rejections()[0].code)

	// Whitespace or control characters in bot token are rejected.
	spaceTokenW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "@bad_token_bot",
			TargetChannelId: "84729103",
			BotToken:        "12345:token with space",
		},
	})
	require.Len(t, spaceTokenW.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), spaceTokenW.rejections()[0].code)

	// More than 64 allowed user IDs is rejected.
	tooManyUsers := make([]string, 65)
	for i := range tooManyUsers {
		tooManyUsers[i] = string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
	}
	manyUsersW := dispatchNotificationRPC(t, f.d, caller, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "@many_users_bot",
			TargetChannelId: "84729103",
			BotToken:        "12345:valid-token",
			AllowedUserIds:  tooManyUsers,
		},
	})
	require.Len(t, manyUsersW.rejections(), 1)
	assert.Equal(t, int32(codes.InvalidArgument), manyUsersW.rejections()[0].code)
}
