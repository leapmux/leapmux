package service

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"
)

type fakeMessagingHub struct {
	mu       sync.Mutex
	lease    *leapmuxv1.GetMessagingListenerResponse
	err      error
	getCalls atomic.Int32
}

func (f *fakeMessagingHub) RenewMessagingListener(context.Context, *leapmuxv1.RenewMessagingListenerRequest) (*leapmuxv1.RenewMessagingListenerResponse, error) {
	return &leapmuxv1.RenewMessagingListenerResponse{LeaseId: "lease-1", LeaseMilliseconds: 20000}, nil
}

func (f *fakeMessagingHub) ReleaseMessagingListener(context.Context, *leapmuxv1.ReleaseMessagingListenerRequest) error {
	return nil
}

func (f *fakeMessagingHub) GetMessagingListener(context.Context, string) (*leapmuxv1.GetMessagingListenerResponse, error) {
	f.getCalls.Add(1)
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

func (f *fakeMessagingHub) clearLease() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lease = nil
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

	// 5. Zero caller ID -> denied (both against owned service and zero-owner service).
	zeroDirect := liveDirectAdminCaller(t, userid.UserID{}, authscope.UnscopedGrant())
	assert.False(t, f.svc.isNotificationAdmin(zeroDirect))
	unowned := setupAccountStoreService(t)
	unowned.svc.owner.Store(nil)
	require.True(t, unowned.svc.RegisteredBy().IsZero())
	assert.False(t, unowned.svc.isNotificationAdmin(zeroDirect), "zero caller must not match zero RegisteredBy")
	assert.False(t, unowned.svc.isNotificationAdmin(directAdmin), "owned caller must not match zero RegisteredBy")

	for _, tc := range procedures {
		for name, caller := range map[string]channel.Caller{
			"without worker:admin": noAdmin,
			"agent local IPC":      agentCaller,
			"relayed no-lineage":   relayedNoLineage,
			"ended direct channel": endedDirect,
			"zero caller":          zeroDirect,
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

	// Zero-ID denial: requireAuthenticatedListenerOrigin rejects zero caller and zero RegisteredBy (even when both are zero).
	zeroRelayed := channel.Caller{
		UserID:          userid.UserID{},
		Scopes:          authscope.UnscopedGrant(),
		Origin:          channel.CallerOriginRelay,
		RelayWorkerID:   "listener-worker",
		ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
	wZero := newTestWriter()
	dispatchTestRequest(f.d, t.Context(), zeroRelayed, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
		Payload: []byte("not-even-valid-proto"),
	}, wZero)
	require.Len(t, wZero.rejections(), 1, "zero relayed caller")
	assert.Equal(t, int32(codes.PermissionDenied), wZero.rejections()[0].code)

	unownedSvc := setupAccountStoreService(t)
	unownedSvc.svc.owner.Store(nil)
	require.True(t, unownedSvc.svc.RegisteredBy().IsZero())
	for name, candidate := range map[string]channel.Caller{
		"zero caller on zero RegisteredBy": zeroRelayed,
		"owned caller on zero RegisteredBy": {
			UserID:          owner,
			Scopes:          authscope.UnscopedGrant(),
			Origin:          channel.CallerOriginRelay,
			RelayWorkerID:   "listener-worker",
			ChannelLifetime: channel.NewChannelLifetime(t.Context()),
		},
	} {
		wUnowned := newTestWriter()
		dispatchTestRequest(unownedSvc.d, t.Context(), candidate, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
			Payload: []byte("not-even-valid-proto"),
		}, wUnowned)
		require.Len(t, wUnowned.rejections(), 1, name)
		assert.Equal(t, int32(codes.PermissionDenied), wUnowned.rejections()[0].code, name)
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

	// Hold lockControlMutation while callback waits; rotate or expire lease before releasing ->
	// must execute 2 Hub lookups (pre-lock + inside lockControlMutation) and make ZERO DB writes.
	for _, tc := range []struct {
		name   string
		mutate func()
	}{
		{name: "rotated lease", mutate: func() { hub.setLease("listener-worker", "lease-2", 1) }},
		{name: "expired lease", mutate: func() { hub.clearLease() }},
	} {
		hub.setLease("listener-worker", "lease-1", 1)
		hub.getCalls.Store(0)
		lostPayload, err := proto.Marshal(&leapmuxv1.ResolveMessagingActionRequest{
			Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
			ConfigRevision: 1, LeaseId: "lease-1",
		})
		require.NoError(t, err, tc.name)
		st, _, unlock := f.svc.Output.lockControlMutationRetainingEntry(agentID, "")
		waitDone := make(chan *testResponseWriter, 1)
		go func() {
			w := newTestWriter()
			dispatchTestRequest(f.d, t.Context(), relayCaller, &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
				Payload: lostPayload,
			}, w)
			waitDone <- w
		}()
		// Synchronize until the pre-lock Hub lookup succeeded AND the callback entered lockControlMutation.
		require.Eventually(t, func() bool {
			if hub.getCalls.Load() != 1 {
				return false
			}
			st.mu.Lock()
			waiters := st.controlMutations
			st.mu.Unlock()
			return waiters == 2
		}, 5*time.Second, 2*time.Millisecond, "%s: callback must pass pre-lock lookup and block on lockControlMutation", tc.name)
		tc.mutate()
		unlock()
		lostW := <-waitDone
		require.Len(t, lostW.rejections(), 1, tc.name)
		assert.Equal(t, int32(codes.PermissionDenied), lostW.rejections()[0].code, tc.name)
		assert.EqualValues(t, 2, hub.getCalls.Load(), "%s: expected pre-lock and in-lock Hub lease checks", tc.name)
		assert.Equal(t, 0, delivered, tc.name)
		_, dbErr := f.svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
			AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
		})
		assert.ErrorIs(t, dbErr, sql.ErrNoRows, "%s: refused callback must write zero answer rows", tc.name)
	}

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

func TestNotificationChannel_ResolveMessagingActionPreAdmissionRefusal(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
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

	// Seed a pending control request whose stored payload disagrees with its key ("req-other" != "req-1").
	// controlRequestPrompt still parses a valid permission prompt, so answerControlWithAdmission runs
	// storedControlRequestRefusal and returns err == nil with State: READY and a non-empty Error.
	const agentID = "agent-refusal-1"
	const requestID = "req-1"
	const claimToken = "claim-1"
	seedAgent(t, f.svc, agentID)
	mismatchedPayload := `{"type":"control_request","request_id":"req-other","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(mismatchedPayload),
	})
	const actionToken = "act_01234567_refusaltoken0123456789"
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: actionToken, ChannelID: channelID, AgentID: agentID, RequestID: requestID,
		ClaimToken: claimToken, Action: "approve", OptionValue: "", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
	}))

	hub.setLease("listener-worker", "lease-1", 1)
	relayCaller := channel.Caller{
		UserID:        owner,
		Scopes:        authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin:        channel.CallerOriginRelay,
		RelayWorkerID: "listener-worker",
	}
	req := &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	}
	resW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, req)
	require.Len(t, resW.rejections(), 1, "in-band READY refusal must be returned as a pre-admission error, not codes.OK")
	assert.Equal(t, int32(codes.FailedPrecondition), resW.rejections()[0].code)
	assert.NotEmpty(t, resW.rejections()[0].message)

	// Local resolution must also surface messaging.Refusal so adapters treat it as Final: true.
	hub.setLease(f.svc.WorkerID, "lease-local", 1)
	localReq := proto.CloneOf(req)
	localReq.LeaseId = "lease-local"
	_, err := f.svc.ResolveLocalMessagingAction(t.Context(), localReq)
	require.Error(t, err)
	assert.True(t, messaging.IsRefusal(err), "expected messaging.Refusal, got %v", err)
}

func TestNotificationChannel_ResolveMessagingActionRefusesArchivedWorkspace(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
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

	const agentID = "agent-archived-msg-1"
	const requestID = "req-1"
	const claimToken = "claim-1"
	seedAgent(t, f.svc, agentID)
	payload := `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	const actionToken = "act_01234567_archivedtoken012345678"
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: actionToken, ChannelID: channelID, AgentID: agentID, RequestID: requestID,
		ClaimToken: claimToken, Action: "approve", OptionValue: "", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
	}))
	_, err := f.svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, owner, []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID},
	})
	require.NoError(t, err)

	hub.setLease("listener-worker", "lease-1", 1)
	relayCaller := channel.Caller{
		UserID:        owner,
		Scopes:        authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin:        channel.CallerOriginRelay,
		RelayWorkerID: "listener-worker",
	}
	req := &leapmuxv1.ResolveMessagingActionRequest{
		Token: actionToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	}
	resW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, req)
	require.Len(t, resW.rejections(), 1, "archived workspace must refuse messaging actions")
	assert.Equal(t, int32(codes.FailedPrecondition), resW.rejections()[0].code)
	assert.Contains(t, resW.rejections()[0].message, "archived workspace")

	hub.setLease(f.svc.WorkerID, "lease-local", 1)
	localReq := proto.CloneOf(req)
	localReq.LeaseId = "lease-local"
	_, err = f.svc.ResolveLocalMessagingAction(t.Context(), localReq)
	require.Error(t, err)
	assert.True(t, messaging.IsRefusal(err), "expected messaging.Refusal, got %v", err)

	_, answerErr := f.svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken,
	})
	assert.ErrorIs(t, answerErr, sql.ErrNoRows)
}

func TestNotificationChannel_ResolveMessagingActionConflictingSecondClickSetsAnsweredBefore(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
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

	const agentID = "agent-conflict-1"
	const requestID = "req-conflict-1"
	const claimToken = "claim-conflict-1"
	seedAgent(t, f.svc, agentID)
	payload := `{"type":"control_request","request_id":"req-conflict-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: requestID, ClaimToken: claimToken, Payload: []byte(payload),
	})
	const approveToken = "act_01234567_approvetoken0123456789"
	const denyToken = "act_01234567_denytoken0123456789012"
	for _, tok := range []struct{ token, action string }{
		{approveToken, "approve"},
		{denyToken, "deny"},
	} {
		require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
			Token: tok.token, ChannelID: channelID, AgentID: agentID, RequestID: requestID,
			ClaimToken: claimToken, Action: tok.action, OptionValue: "", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
		}))
	}

	var delivered int
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
		delivered++
		return nil
	}

	hub.setLease("listener-worker", "lease-1", 1)
	relayCaller := channel.Caller{
		UserID:        owner,
		Scopes:        authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin:        channel.CallerOriginRelay,
		RelayWorkerID: "listener-worker",
	}

	// 1. First click (Approve) delivers and sets AnsweredBefore == false.
	approveW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: approveToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.Empty(t, approveW.rejections())
	var approveResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(approveW.responses[0].GetPayload(), &approveResp))
	assert.False(t, approveResp.GetAnsweredBefore())
	assert.Equal(t, 1, delivered)

	// 2. Duplicate same-action retry (Approve again) still reports AnsweredBefore == false.
	retryW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: approveToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.Empty(t, retryW.rejections())
	var retryResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(retryW.responses[0].GetPayload(), &retryResp))
	assert.False(t, retryResp.GetAnsweredBefore())
	assert.Equal(t, 1, delivered)

	// 3. Conflicting second click (Decline after Approve) MUST report AnsweredBefore == true and not re-deliver.
	denyW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: denyToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.Empty(t, denyW.rejections())
	var denyResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(denyW.responses[0].GetPayload(), &denyResp))
	assert.True(t, denyResp.GetAnsweredBefore(), "conflicting Decline after Approve must report AnsweredBefore == true")
	assert.Equal(t, 1, delivered)
}

func TestNotificationChannel_SecondWorkerCommittedEditAndDeletion(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
	createW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "Ops Original",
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
	objectID := seal.MessagingChannelObjectPrefix + channelID

	// Bring a second Worker online and copy the AccountStore state from Worker 1.
	worker2 := f.otherMachine(t, "worker-2")
	f.svc.AccountStore.Trigger()
	testutil.RequireEventually(t, func() bool { return len(f.hub.Copies()) == 1 }, "worker-1 must send AccountStore copy")
	worker2.Refresh(t.Context())
	worker2.Refresh(t.Context())

	// Worker 2 commits an edit to the messaging channel.
	writeObjects(t, worker2, "w2-edit", &leapmuxv1.StoredObject{
		ObjectId:  objectID,
		ChangedBy: changedByUser(),
		Body: &leapmuxv1.StoredObject_MessagingChannel{
			MessagingChannel: &leapmuxv1.MessagingChannelConfig{
				Id:              channelID,
				Kind:            leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
				DisplayName:     "Ops Edited On W2",
				Enabled:         true,
				TargetChannelId: "84729103",
				AllowedUserIds:  []string{"42", "99"},
				BotToken:        "12345:telegram-bot-secret",
			},
		},
	})
	f.svc.AccountStore.Refresh(t.Context())

	listW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &leapmuxv1.ListMessagingChannelsRequest{})
	require.Empty(t, listW.rejections())
	var listed leapmuxv1.ListMessagingChannelsResponse
	require.NoError(t, proto.Unmarshal(listW.responses[0].GetPayload(), &listed))
	require.Len(t, listed.GetChannels(), 1)
	assert.Equal(t, "Ops Edited On W2", listed.GetChannels()[0].GetDisplayName())
	assert.Equal(t, []string{"42", "99"}, listed.GetChannels()[0].GetAllowedUserIds())
	assert.Equal(t, "w2-edit", listed.GetChannels()[0].GetConfigChangeId())

	// Worker 2 commits a deletion of the messaging channel.
	writeObjects(t, worker2, "w2-delete", &leapmuxv1.StoredObject{
		ObjectId:  objectID,
		Deleted:   true,
		ChangedBy: changedByUser(),
	})
	f.svc.AccountStore.Refresh(t.Context())

	listAfterDelW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &leapmuxv1.ListMessagingChannelsRequest{})
	require.Empty(t, listAfterDelW.rejections())
	var listedAfterDel leapmuxv1.ListMessagingChannelsResponse
	require.NoError(t, proto.Unmarshal(listAfterDelW.responses[0].GetPayload(), &listedAfterDel))
	assert.Empty(t, listedAfterDel.GetChannels())

	// Action resolution against the deleted channel is refused with FailedPrecondition.
	hub.setLease("listener-worker", "lease-del", 3)
	relayCaller := channel.Caller{
		UserID: owner, Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin: channel.CallerOriginRelay, RelayWorkerID: "listener-worker",
	}
	resW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: "act_01234567_deletedtoken012345678", ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 3, LeaseId: "lease-del",
	})
	require.Len(t, resW.rejections(), 1)
	assert.Equal(t, int32(codes.FailedPrecondition), resW.rejections()[0].code)
}

type recordingNotifyChannel struct {
	id            string
	allowsActions bool
	sent          chan struct {
		event   notify.Event
		buttons []notify.ActionButton
	}
	settled chan struct {
		card  notify.Card
		state leapmuxv1.ControlResponseState
	}
}

func (c *recordingNotifyChannel) ID() string                { return c.id }
func (c *recordingNotifyChannel) AllowsActions() bool       { return c.allowsActions }
func (c *recordingNotifyChannel) Accepts(notify.Event) bool { return true }
func (c *recordingNotifyChannel) Send(_ context.Context, event notify.Event, buttons []notify.ActionButton) (notify.Card, error) {
	c.sent <- struct {
		event   notify.Event
		buttons []notify.ActionButton
	}{event: event, buttons: buttons}
	return notify.Card{DestinationID: "dest-" + c.id, MessageID: "msg-" + event.Claim.RequestID + "-" + event.Claim.Token}, nil
}
func (c *recordingNotifyChannel) Settle(_ context.Context, card notify.Card, state leapmuxv1.ControlResponseState) error {
	c.settled <- struct {
		card  notify.Card
		state leapmuxv1.ControlResponseState
	}{card: card, state: state}
	return nil
}

func TestNotificationChannel_ResolveMessagingActionBoundaries(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
	createChan := func(name, target string, allowed []string) *leapmuxv1.MessagingChannel {
		t.Helper()
		w := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
			Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
			Settings: &leapmuxv1.MessagingChannelSettings{
				DisplayName:     name,
				Enabled:         true,
				TargetChannelId: target,
				AllowedUserIds:  allowed,
				BotToken:        "12345:" + name,
			},
		})
		require.Empty(t, w.rejections())
		var resp leapmuxv1.CreateMessagingChannelResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		return resp.GetChannel()
	}

	chA := createChan("ChannelA", "100", []string{"42"})
	chB := createChan("ChannelB", "200", []string{"42"})

	const agentID = "agent-bounds-1"
	seedAgent(t, f.svc, agentID)
	permPayload := `{"type":"control_request","request_id":"req-b1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-b1", ClaimToken: "claim-live", Payload: []byte(permPayload),
	})

	var delivered int
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
		delivered++
		return nil
	}

	const (
		validToken    = "act_01234567_validtoken01234567890"
		expiredToken  = "act_01234567_expiredtoken123456789"
		mismatchToken = "act_01234567_mismatchtok0123456789"
	)
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: validToken, ChannelID: chA.GetId(), AgentID: agentID, RequestID: "req-b1",
		ClaimToken: "claim-live", Action: "approve", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
	}))
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: expiredToken, ChannelID: chA.GetId(), AgentID: agentID, RequestID: "req-b1",
		ClaimToken: "claim-live", Action: "approve", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(-time.Minute)),
	}))
	require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: mismatchToken, ChannelID: chA.GetId(), AgentID: agentID, RequestID: "req-b1",
		ClaimToken: "claim-stale", Action: "approve", ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
	}))

	relayCaller := channel.Caller{
		UserID: owner, Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin: channel.CallerOriginRelay, RelayWorkerID: "listener-worker",
	}

	// 1. Another owner is refused before decoding.
	otherOwnerCaller := relayCaller
	otherOwnerCaller.UserID = userid.MustNew("user-2")
	otherOwnerW := newTestWriter()
	dispatchTestRequest(f.d, t.Context(), otherOwnerCaller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
		Payload: []byte("corrupt-proto"),
	}, otherOwnerW)
	require.Len(t, otherOwnerW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), otherOwnerW.rejections()[0].code)

	// 2. Wrong channel ID: token belongs to chA, request specifies chB -> NotFound.
	hub.setLease("listener-worker", "lease-b", 1)
	wrongChanW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: validToken, ChannelId: chB.GetId(), ExternalUserId: "42", ExternalDestinationId: "200",
		ConfigRevision: 1, LeaseId: "lease-b",
	})
	require.Len(t, wrongChanW.rejections(), 1)
	assert.Equal(t, int32(codes.NotFound), wrongChanW.rejections()[0].code)

	// 3. Wrong external destination ID -> PermissionDenied.
	hub.setLease("listener-worker", "lease-a", 1)
	wrongDestW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: validToken, ChannelId: chA.GetId(), ExternalUserId: "42", ExternalDestinationId: "wrong-dest",
		ConfigRevision: 1, LeaseId: "lease-a",
	})
	require.Len(t, wrongDestW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), wrongDestW.rejections()[0].code)

	// 4. Expired action token -> NotFound.
	expW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: expiredToken, ChannelId: chA.GetId(), ExternalUserId: "42", ExternalDestinationId: "100",
		ConfigRevision: 1, LeaseId: "lease-a",
	})
	require.Len(t, expW.rejections(), 1)
	assert.Equal(t, int32(codes.NotFound), expW.rejections()[0].code)

	// 5. Mismatched claim token -> CANCELED + AnsweredBefore == true, leaving live claim untouched.
	mismatchW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: mismatchToken, ChannelId: chA.GetId(), ExternalUserId: "42", ExternalDestinationId: "100",
		ConfigRevision: 1, LeaseId: "lease-a",
	})
	require.Empty(t, mismatchW.rejections())
	var mismatchResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(mismatchW.responses[0].GetPayload(), &mismatchResp))
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, mismatchResp.GetState())
	assert.True(t, mismatchResp.GetAnsweredBefore())
	assert.Zero(t, delivered)

	// 6. Changed allowlist: remove user "42" on chA (advances config revision) -> refused on both old and new revisions.
	updW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, &leapmuxv1.UpdateMessagingChannelRequest{
		ChannelId:        chA.GetId(),
		ExpectedChangeId: chA.GetConfigChangeId(),
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "ChannelA",
			Enabled:         true,
			TargetChannelId: "100",
			AllowedUserIds:  []string{"99"},
		},
	})
	require.Empty(t, updW.rejections())
	// Old revision lease -> FailedPrecondition (config changed).
	staleRevW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: validToken, ChannelId: chA.GetId(), ExternalUserId: "42", ExternalDestinationId: "100",
		ConfigRevision: 1, LeaseId: "lease-a",
	})
	require.Len(t, staleRevW.rejections(), 1)
	assert.Equal(t, int32(codes.FailedPrecondition), staleRevW.rejections()[0].code)
	// Updated revision lease -> PermissionDenied (user "42" no longer allowed).
	hub.setLease("listener-worker", "lease-a2", 2)
	removedUserW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: validToken, ChannelId: chA.GetId(), ExternalUserId: "42", ExternalDestinationId: "100",
		ConfigRevision: 2, LeaseId: "lease-a2",
	})
	require.Len(t, removedUserW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), removedUserW.rejections()[0].code)
	assert.Zero(t, delivered)

	// 7. Empty allowlist (AllowsActions == false) and secret prompt create ZERO action tokens and ZERO buttons.
	readOnlyCh := &recordingNotifyChannel{
		id:            "ch-empty-allowlist",
		allowsActions: false,
		sent: make(chan struct {
			event   notify.Event
			buttons []notify.ActionButton
		}, 4),
		settled: make(chan struct {
			card  notify.Card
			state leapmuxv1.ControlResponseState
		}, 4),
	}
	t.Cleanup(f.svc.Notifications.Register(readOnlyCh))
	secretAwareCh := &recordingNotifyChannel{
		id:            "ch-actions-enabled",
		allowsActions: true,
		sent: make(chan struct {
			event   notify.Event
			buttons []notify.ActionButton
		}, 4),
		settled: make(chan struct {
			card  notify.Card
			state leapmuxv1.ControlResponseState
		}, 4),
	}
	t.Cleanup(f.svc.Notifications.Register(secretAwareCh))

	f.svc.Notifications.ObservePrompts(owner, agentID, "Secret & Normal", "/?tab="+agentID, []*leapmuxv1.AgentControlRequest{
		{
			RequestId: "req-normal", ClaimToken: "claim-normal",
			ResponseState: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
			Prompt:        &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}},
		},
		{
			RequestId: "req-secret", ClaimToken: "claim-secret",
			ResponseState: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
			Prompt:        &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET}}},
		},
	})
	ro1 := testutil.Receive(t, readOnlyCh.sent, "read-only channel first alert")
	ro2 := testutil.Receive(t, readOnlyCh.sent, "read-only channel second alert")
	assert.Empty(t, ro1.buttons, "empty allowlist must render zero buttons")
	assert.Empty(t, ro2.buttons, "empty allowlist must render zero buttons")
	sa1 := testutil.Receive(t, secretAwareCh.sent, "actions-enabled channel first alert")
	sa2 := testutil.Receive(t, secretAwareCh.sent, "actions-enabled channel second alert")
	byReq := map[string][]notify.ActionButton{sa1.event.Claim.RequestID: sa1.buttons, sa2.event.Claim.RequestID: sa2.buttons}
	assert.NotEmpty(t, byReq["req-normal"])
	assert.Empty(t, byReq["req-secret"], "secret prompt must render zero buttons even with allowlist")
	var readOnlyTokens, secretTokens int
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messaging_action_tokens WHERE channel_id = ?`, readOnlyCh.id).Scan(&readOnlyTokens))
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messaging_action_tokens WHERE request_id = ?`, "req-secret").Scan(&secretTokens))
	assert.Zero(t, readOnlyTokens, "empty allowlist must create zero action tokens")
	assert.Zero(t, secretTokens, "secret prompt must create zero action tokens")
}

func TestNotificationChannel_ResolveMessagingActionCompanions(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	hub := &fakeMessagingHub{}
	f.svc.ConfigureNotifications(t.Context(), hub, nil)
	t.Cleanup(func() { f.svc.Notifications.Close() })

	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
	createW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, &leapmuxv1.CreateMessagingChannelRequest{
		Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		Settings: &leapmuxv1.MessagingChannelSettings{
			DisplayName:     "Ops Companions",
			Enabled:         true,
			TargetChannelId: "84729103",
			AllowedUserIds:  []string{"42"},
			BotToken:        "12345:companions-bot",
		},
	})
	require.Empty(t, createW.rejections())
	var created leapmuxv1.CreateMessagingChannelResponse
	require.NoError(t, proto.Unmarshal(createW.responses[0].GetPayload(), &created))
	channelID := created.GetChannel().GetId()

	relayCaller := channel.Caller{
		UserID: owner, Scopes: authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE),
		Origin: channel.CallerOriginRelay, RelayWorkerID: "listener-worker",
	}
	const agentID = "agent-comp-1"
	seedAgent(t, f.svc, agentID)
	permReq := func(reqID string) []byte {
		return []byte(`{"type":"control_request","request_id":"` + reqID + `","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`)
	}
	insertToken := func(token, reqID, claim, action string) {
		t.Helper()
		require.NoError(t, f.svc.Queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
			Token: token, ChannelID: channelID, AgentID: agentID, RequestID: reqID,
			ClaimToken: claim, Action: action, ExpiresAt: sqltime.NewSQLiteTime(f.svc.Clock.Now().Add(time.Hour)),
		}))
	}

	// Companion 1: Decision admitted BEFORE lease turnover still completes delivery,
	// and lost reply retry after commit returns durable state with AnsweredBefore == false.
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-admit", ClaimToken: "claim-admit", Payload: permReq("req-admit"),
	})
	const admitToken = "act_01234567_admitbeforeturnover12"
	insertToken(admitToken, "req-admit", "claim-admit", "approve")
	enteredSend := make(chan struct{}, 1)
	releaseSend := make(chan struct{})
	var admitDeliveries atomic.Int32
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
		admitDeliveries.Add(1)
		enteredSend <- struct{}{}
		<-releaseSend
		return nil
	}
	hub.setLease("listener-worker", "lease-1", 1)
	admitPayload, err := proto.Marshal(&leapmuxv1.ResolveMessagingActionRequest{
		Token: admitToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-1",
	})
	require.NoError(t, err)
	admitDone := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		dispatchTestRequest(f.d, t.Context(), relayCaller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
			Payload: admitPayload,
		}, w)
		admitDone <- w
	}()
	testutil.Receive(t, enteredSend, "provider delivery started after admission")
	// Lease turns over AFTER admission succeeded.
	hub.setLease("other-worker", "lease-other", 1)
	close(releaseSend)
	admitW := <-admitDone
	require.Empty(t, admitW.rejections(), "already-admitted decision must settle even after lease turnover")
	var admitResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(admitW.responses[0].GetPayload(), &admitResp))
	assert.False(t, admitResp.GetAnsweredBefore())
	assert.GreaterOrEqual(t, admitResp.GetState(), leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED)
	assert.EqualValues(t, 1, admitDeliveries.Load())

	// Lost reply after commit: retry with a new active lease returns committed state without re-delivering.
	hub.setLease("listener-worker", "lease-recovered", 1)
	retryW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: admitToken, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Empty(t, retryW.rejections())
	var retryResp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(retryW.responses[0].GetPayload(), &retryResp))
	assert.Equal(t, admitResp.GetState(), retryResp.GetState())
	assert.False(t, retryResp.GetAnsweredBefore())
	assert.EqualValues(t, 1, admitDeliveries.Load())

	// Companion 2: Uncertain provider outcome cannot be reapplied on repeated or conflicting clicks.
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-uncertain", ClaimToken: "claim-uncertain", Payload: permReq("req-uncertain"),
	})
	const uncApprove = "act_01234567_uncertainapprove01234"
	const uncDeny = "act_01234567_uncertaindeny01234567"
	insertToken(uncApprove, "req-uncertain", "claim-uncertain", "approve")
	insertToken(uncDeny, "req-uncertain", "claim-uncertain", "deny")
	var uncertainCalls atomic.Int32
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
		uncertainCalls.Add(1)
		return errors.Join(errors.New("pipe write timed out after partial write"), agent.ErrDeliveryUncertain)
	}
	unc1W := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: uncApprove, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Empty(t, unc1W.rejections())
	var unc1Resp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(unc1W.responses[0].GetPayload(), &unc1Resp))
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, unc1Resp.GetState())
	assert.Contains(t, unc1Resp.GetResolvedSummary(), "LeapMux")
	assert.EqualValues(t, 1, uncertainCalls.Load())

	// Re-clicking same action or conflicting action returns UNCERTAIN without reapplying to provider.
	unc2W := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: uncApprove, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Empty(t, unc2W.rejections())
	var unc2Resp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(unc2W.responses[0].GetPayload(), &unc2Resp))
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, unc2Resp.GetState())
	assert.False(t, unc2Resp.GetAnsweredBefore())

	unc3W := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: uncDeny, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Empty(t, unc3W.rejections())
	var unc3Resp leapmuxv1.ResolveMessagingActionResponse
	require.NoError(t, proto.Unmarshal(unc3W.responses[0].GetPayload(), &unc3Resp))
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, unc3Resp.GetState())
	assert.True(t, unc3Resp.GetAnsweredBefore())
	assert.EqualValues(t, 1, uncertainCalls.Load(), "uncertain outcome must never reapply decision to provider")

	// Companion 3: Concurrent click race (Approve vs Decline) delivers once; exactly one gets AnsweredBefore == true.
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-race", ClaimToken: "claim-race", Payload: permReq("req-race"),
	})
	const raceApprove = "act_01234567_raceapprove0123456789"
	const raceDeny = "act_01234567_racedeny0123456789012"
	insertToken(raceApprove, "req-race", "claim-race", "approve")
	insertToken(raceDeny, "req-race", "claim-race", "deny")
	var raceDeliveries atomic.Int32
	f.svc.sendControlResponseFn = func(string, agent.RawInput) error {
		raceDeliveries.Add(1)
		return nil
	}
	startGate := make(chan struct{})
	type raceResult struct {
		resp     *leapmuxv1.ResolveMessagingActionResponse
		rejCount int
	}
	results := make(chan raceResult, 2)
	racePayloads := make([][]byte, 0, 2)
	for _, tok := range []string{raceApprove, raceDeny} {
		payload, err := proto.Marshal(&leapmuxv1.ResolveMessagingActionRequest{
			Token: tok, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
			ConfigRevision: 1, LeaseId: "lease-recovered",
		})
		require.NoError(t, err)
		racePayloads = append(racePayloads, payload)
	}
	for _, payload := range racePayloads {
		go func(raw []byte) {
			<-startGate
			w := newTestWriter()
			dispatchTestRequest(f.d, t.Context(), relayCaller, &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure,
				Payload: raw,
			}, w)
			var r raceResult
			r.rejCount = len(w.rejections())
			if len(w.responses) > 0 {
				r.resp = &leapmuxv1.ResolveMessagingActionResponse{}
				_ = proto.Unmarshal(w.responses[0].GetPayload(), r.resp)
			}
			results <- r
		}(payload)
	}
	close(startGate)
	r1 := <-results
	r2 := <-results
	require.Zero(t, r1.rejCount)
	require.Zero(t, r2.rejCount)
	assert.EqualValues(t, 1, raceDeliveries.Load())
	assert.NotEqual(t, r1.resp.GetAnsweredBefore(), r2.resp.GetAnsweredBefore(), "concurrent conflicting race must report AnsweredBefore == false for winner and true for loser")

	// Companion 4: Only the authorized claim answers or edits its exact card.
	cardCh := &recordingNotifyChannel{
		id:            channelID,
		allowsActions: true,
		sent: make(chan struct {
			event   notify.Event
			buttons []notify.ActionButton
		}, 4),
		settled: make(chan struct {
			card  notify.Card
			state leapmuxv1.ControlResponseState
		}, 4),
	}
	t.Cleanup(f.svc.Notifications.Register(cardCh))
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-card-1", ClaimToken: "claim-card-1", Payload: permReq("req-card-1"),
	})
	createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "req-card-2", ClaimToken: "claim-card-2", Payload: permReq("req-card-2"),
	})
	f.svc.publishAgentControls(t.Context(), agentID)
	sentA := testutil.Receive(t, cardCh.sent, "card 1 sent")
	sentB := testutil.Receive(t, cardCh.sent, "card 2 sent")
	buttonsByReq := map[string][]notify.ActionButton{
		sentA.event.Claim.RequestID: sentA.buttons,
		sentB.event.Claim.RequestID: sentB.buttons,
	}
	require.NotEmpty(t, buttonsByReq["req-card-1"])
	require.NotEmpty(t, buttonsByReq["req-card-2"])

	// Unauthorized click on card 2 neither answers nor settles card 2.
	unauthW := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: buttonsByReq["req-card-2"][0].Token, ChannelId: channelID, ExternalUserId: "999", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Len(t, unauthW.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), unauthW.rejections()[0].code)

	// Authorized click on card 1 settles ONLY card 1; card 2 remains pending and unedited.
	card1W := dispatchNotificationRPC(t, f.d, relayCaller, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, &leapmuxv1.ResolveMessagingActionRequest{
		Token: buttonsByReq["req-card-1"][0].Token, ChannelId: channelID, ExternalUserId: "42", ExternalDestinationId: "84729103",
		ConfigRevision: 1, LeaseId: "lease-recovered",
	})
	require.Empty(t, card1W.rejections())
	settled := testutil.Receive(t, cardCh.settled, "card 1 settled")
	assert.Equal(t, "msg-req-card-1-claim-card-1", settled.card.MessageID)
	assert.GreaterOrEqual(t, settled.state, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED)
	select {
	case unexpected := <-cardCh.settled:
		t.Fatalf("unexpected settlement for another card: %+v", unexpected)
	default:
	}
	row2, found2, err := f.svc.Output.LookupControlRequest(t.Context(), agentID, "req-card-2")
	require.NoError(t, err)
	require.True(t, found2)
	assert.Equal(t, "claim-card-2", row2.ClaimToken)
}

func TestNotificationChannel_PrivateEventsSnapshotSubscribeReplayAndScope(t *testing.T) {
	t.Parallel()
	f := setupAccountStoreService(t)
	owner := userid.MustNew("user-1")
	admin := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_WORKER_ADMIN))
	reader := liveDirectAdminCaller(t, owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ))
	relayed := channel.Caller{
		UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginRelay,
		RelayWorkerID: "peer-worker", ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
	endedCtx, cancelEnded := context.WithCancel(t.Context())
	cancelEnded()
	endedDirect := channel.Caller{
		UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(endedCtx),
	}

	// 1. buildPrivateEventsSnapshot: emits NotificationChannelsChanged only for live direct admin requesting the domain.
	notifDomains := map[leapmuxv1.WorkerStateDomain]bool{notificationChannelsDomain: true}
	snapAdmin, err := f.svc.buildPrivateEventsSnapshot(t.Context(), admin, PrivateSubscribeOptions{Domains: notifDomains})
	require.NoError(t, err)
	require.Len(t, snapAdmin.Updates, 1)
	assert.NotNil(t, snapAdmin.Updates[0].GetNotificationChannelsChanged())

	snapOtherDomain, err := f.svc.buildPrivateEventsSnapshot(t.Context(), admin, PrivateSubscribeOptions{
		Domains: map[leapmuxv1.WorkerStateDomain]bool{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_WORKER_INFO: true},
	})
	require.NoError(t, err)
	for _, u := range snapOtherDomain.Updates {
		assert.Nil(t, u.GetNotificationChannelsChanged(), "other-domain snapshot must not include notification channels")
	}

	for name, disallowed := range map[string]channel.Caller{
		"reader without worker:admin": reader,
		"relayed caller":              relayed,
		"local IPC":                   channel.LocalIPCCaller(owner),
		"ended direct caller":         endedDirect,
	} {
		snap, snapErr := f.svc.buildPrivateEventsSnapshot(t.Context(), disallowed, PrivateSubscribeOptions{Domains: notifDomains})
		require.NoError(t, snapErr, name)
		assert.Empty(t, snap.Updates, "%s must receive zero notification channel snapshot updates", name)
	}

	// 2. SnapshotAndSubscribe + checkpoint resume replay for WORKER_STATE_DOMAIN_NOTIFICATION_CHANNELS.
	// Checkpoints require full-stream subscriptions (len(Domains) == 0); NotificationChannelsChanged
	// is a non-retained invalidation level so reconnect replays it with BaseCheckpointId set.
	countNotifUpdates := func(updates []*leapmuxv1.WorkerStateUpdate) int {
		n := 0
		for _, u := range updates {
			if u.GetNotificationChannelsChanged() != nil {
				n++
			}
		}
		return n
	}
	runSubscribe := func(caller channel.Caller, checkpointID string) ([]*leapmuxv1.WorkerStateUpdate, string, string) {
		t.Helper()
		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		opts := PrivateSubscribeOptions{
			caller:        caller,
			BatchSnapshot: true,
			ClientID:      "notif-ui",
			CheckpointID:  checkpointID,
			WorkerBootID:  f.svc.PrivateEvents.BootID(),
			Visible:       func(evt *leapmuxv1.WorkerPrivateEvent) bool { return privateEventVisible(caller, evt) },
		}
		var updates []*leapmuxv1.WorkerStateUpdate
		var baseCheckpoint, nextCheckpoint string
		err := f.svc.PrivateEvents.SnapshotAndSubscribe(ctx, owner, opts,
			func(sctx context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				return f.svc.buildPrivateEventsSnapshot(sctx, caller, opts)
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if batch := evt.GetStateBatch(); batch != nil {
					baseCheckpoint = batch.GetBaseCheckpointId()
					updates = append(updates, batch.GetUpdates()...)
				}
				if end := evt.GetStateUpdate().GetBootstrapComplete(); end != nil {
					nextCheckpoint = end.GetCheckpointId()
					cancel()
				}
				return nil
			},
		)
		require.NoError(t, err)
		return updates, baseCheckpoint, nextCheckpoint
	}

	initialUpdates, initialBase, cp1 := runSubscribe(admin, "")
	assert.Empty(t, initialBase)
	require.NotEmpty(t, cp1)
	assert.Equal(t, 1, countNotifUpdates(initialUpdates))

	// Publish a notification-channel change while disconnected; checkpoint resume must replay it.
	f.svc.publishNotificationChannelsChanged(owner)
	resumedUpdates, resumedBase, cp2 := runSubscribe(admin, cp1)
	assert.Equal(t, cp1, resumedBase, "resumed stream must attach to prior checkpoint")
	require.NotEmpty(t, cp2)
	assert.Equal(t, 1, countNotifUpdates(resumedUpdates))

	// A reader without worker:admin gets a valid checkpoint resume but ZERO NotificationChannelsChanged updates.
	readerInit, _, readerCP := runSubscribe(reader, "")
	assert.Zero(t, countNotifUpdates(readerInit))
	require.NotEmpty(t, readerCP)
	f.svc.publishNotificationChannelsChanged(owner)
	readerResumed, readerBase, _ := runSubscribe(reader, readerCP)
	assert.Equal(t, readerCP, readerBase)
	assert.Zero(t, countNotifUpdates(readerResumed))

	// 3. WatchWorkerPrivateEvents RPC stream-level scope & live-direct-admin filtering.
	countNotifEvents := func(events []*leapmuxv1.WorkerPrivateEvent) int {
		n := 0
		for _, evt := range events {
			if evt.GetStateUpdate().GetNotificationChannelsChanged() != nil {
				n++
			}
			for _, u := range evt.GetStateBatch().GetUpdates() {
				if u.GetNotificationChannelsChanged() != nil {
					n++
				}
			}
		}
		return n
	}

	// 3a. Explicitly requesting WORKER_STATE_DOMAIN_NOTIFICATION_CHANNELS succeeds for live direct admin
	// and rejects callers without worker:admin, relayed callers, and ended direct channels with PermissionDenied.
	explicitReq := &leapmuxv1.WatchWorkerPrivateEventsRequest{
		BatchSnapshot: true,
		ClientId:      "stream-explicit",
		Domains:       []leapmuxv1.WorkerStateDomain{notificationChannelsDomain},
	}
	adminExplicitFrames := privateBootstrapFrames(t, f.d, admin, explicitReq)
	assert.Equal(t, 1, countNotifEvents(adminExplicitFrames))
	for name, disallowed := range map[string]channel.Caller{
		"reader without worker:admin": reader,
		"relayed caller":              relayed,
		"ended direct caller":         endedDirect,
	} {
		rejW := dispatchNotificationRPC(t, f.d, disallowed, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, explicitReq)
		require.Len(t, rejW.rejections(), 1, "%s must be denied explicit notification-channels domain", name)
		assert.Equal(t, int32(codes.PermissionDenied), rejW.rejections()[0].code, name)
	}

	// 3b. Unfiltered stream bootstrap: admin sees NotificationChannelsChanged; reader & relayed do not.
	unfilteredReq := &leapmuxv1.WatchWorkerPrivateEventsRequest{
		BatchSnapshot: true,
		ClientId:      "stream-unfiltered",
	}
	adminFrames := privateBootstrapFrames(t, f.d, admin, unfilteredReq)
	assert.Equal(t, 1, countNotifEvents(adminFrames))
	readerFrames := privateBootstrapFrames(t, f.d, reader, unfilteredReq)
	assert.Zero(t, countNotifEvents(readerFrames))
	relayedFrames := privateBootstrapFrames(t, f.d, relayed, unfilteredReq)
	assert.Zero(t, countNotifEvents(relayedFrames))

	// 3c. Live stream delivery: admin receives live NotificationChannelsChanged after SubscribeWebPush;
	// reader and relayed callers on unfiltered streams receive zero notification channel events.
	livePayload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		ClientId: "live-stream",
	})
	require.NoError(t, err)

	watchLive := func(caller channel.Caller) (chan *leapmuxv1.WorkerPrivateEvent, context.CancelFunc, chan struct{}) {
		streamCtx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		booted := make(chan struct{})
		notifCh := make(chan *leapmuxv1.WorkerPrivateEvent, 8)
		done := make(chan struct{})
		var bootOnce sync.Once
		w := &livePrivateEventWriter{
			testResponseWriter: newTestWriter(),
			onEvent: func(evt *leapmuxv1.WorkerPrivateEvent) {
				if evt.GetStateUpdate().GetBootstrapComplete() != nil {
					bootOnce.Do(func() { close(booted) })
					return
				}
				if evt.GetStateUpdate().GetNotificationChannelsChanged() != nil {
					notifCh <- evt
				}
			},
		}
		go func() {
			defer close(done)
			dispatchTestRequest(f.d, streamCtx, caller, &leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
				Payload: livePayload,
			}, w)
		}()
		testutil.Receive(t, booted, "WatchWorkerPrivateEvents bootstrap")
		return notifCh, cancel, done
	}

	adminLive, cancelAdmin, adminDone := watchLive(admin)
	defer func() { cancelAdmin(); <-adminDone }()
	readerLive, cancelReader, readerDone := watchLive(reader)
	defer func() { cancelReader(); <-readerDone }()
	relayedLive, cancelRelayed, relayedDone := watchLive(relayed)
	defer func() { cancelRelayed(); <-relayedDone }()

	// Drain initial snapshot event delivered to admin before bootstrap_complete.
	initEvt := testutil.Receive(t, adminLive, "admin initial notification channel snapshot")
	assert.NotNil(t, initEvt.GetStateUpdate().GetNotificationChannelsChanged())

	// Trigger a live mutation (SubscribeWebPush).
	subW := dispatchNotificationRPC(t, f.d, admin, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, &leapmuxv1.SubscribeWebPushRequest{
		Endpoint: "https://push.example.test/live-stream-check",
		P256Dh:   randomP256PublicKey(t),
		Auth:     []byte("0123456789abcdef"),
		Label:    "Live Stream Check",
	})
	require.Empty(t, subW.rejections())

	liveEvt := testutil.Receive(t, adminLive, "admin live NotificationChannelsChanged")
	assert.NotNil(t, liveEvt.GetStateUpdate().GetNotificationChannelsChanged())
	assert.Empty(t, readerLive, "reader without worker:admin must receive zero notification channel events")
	assert.Empty(t, relayedLive, "relayed caller must receive zero notification channel events")
}

type livePrivateEventWriter struct {
	*testResponseWriter
	onEvent func(*leapmuxv1.WorkerPrivateEvent)
}

func (w *livePrivateEventWriter) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if msg.GetError() != nil {
		return w.testResponseWriter.SendStream(ctx, msg)
	}
	var evt leapmuxv1.WorkerPrivateEvent
	if err := proto.Unmarshal(msg.GetPayload(), &evt); err != nil {
		return err
	}
	w.onEvent(&evt)
	return nil
}
