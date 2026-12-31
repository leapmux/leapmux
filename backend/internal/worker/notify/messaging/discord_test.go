package messaging

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func TestDiscordDeferredReceiptDoesNotSettle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var receipts, notices atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/interactions/click/secret/callback":
			receipts.Add(1)
			var body struct{ Type int }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Type != 6 {
				t.Errorf("expected deferred receipt, got %d (%v)", body.Type, err)
			}
		default:
			notices.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	driver := discordAdapter{http: server.Client(), discordURL: server.URL}
	driver.interaction(ctx, cancel, listener{
		check: func(ctx context.Context) error { return ctx.Err() },
		resolve: func(_ context.Context, c Callback) Disposition {
			require.Equal(t, Callback{Token: "action", UserID: "member", DestinationID: "channel"}, c)
			cancel()
			return Disposition{Final: true, State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, Message: "Done"}
		},
	}, []byte(`{"id":"click","token":"secret","type":3,"channel_id":"channel","application_id":"app","member":{"user":{"id":"member"}},"data":{"custom_id":"action"}}`))
	require.EqualValues(t, 1, receipts.Load())
	require.Zero(t, notices.Load())
}

func TestDiscordFollowUpSentAfterResolveTimeout(t *testing.T) {
	t.Parallel()
	type followUpBody struct {
		Content string `json:"content"`
		Flags   int    `json:"flags"`
	}
	var gotFollowUp followUpBody
	var receipts, notices atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/interactions/click/secret/callback":
			receipts.Add(1)
		case "/webhooks/app/secret":
			notices.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&gotFollowUp); err != nil {
				t.Errorf("decode followup: %v", err)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	driver := discordAdapter{http: server.Client(), discordURL: server.URL}
	require.Equal(t, 5*time.Second, driver.resolveTimeout())
	driver.callbackTimeout = 50 * time.Millisecond
	driver.interaction(t.Context(), func() {}, listener{
		check: func(ctx context.Context) error { return ctx.Err() },
		resolve: func(resolveCtx context.Context, _ Callback) Disposition {
			<-resolveCtx.Done()
			return Disposition{Message: "Waiting for confirmation in LeapMux."}
		},
	}, []byte(`{"id":"click","token":"secret","type":3,"channel_id":"channel","application_id":"app","member":{"user":{"id":"member"}},"data":{"custom_id":"action"}}`))
	require.EqualValues(t, 1, receipts.Load())
	require.EqualValues(t, 1, notices.Load(), "pending-confirmation follow-up must be sent after resolve timeout")
	require.Equal(t, "Waiting for confirmation in LeapMux.", gotFollowUp.Content)
	require.Equal(t, 64, gotFollowUp.Flags)
}

func TestDiscordSettleUpdatesCard(t *testing.T) {
	t.Parallel()
	var gotMethod, gotAuth string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/channels/C01/messages/M99", r.URL.Path)
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	driver := discordAdapter{
		http:       server.Client(),
		discordURL: server.URL,
		config:     &v1.MessagingChannelConfig{BotToken: "discord-bot-tok"},
	}
	err := driver.settle(t.Context(), notify.Card{DestinationID: "C01", MessageID: "M99"}, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED)
	require.NoError(t, err)
	assert.Equal(t, http.MethodPatch, gotMethod)
	assert.Equal(t, "Bot discord-bot-tok", gotAuth)
	assert.Equal(t, "Response completed.", gotBody["content"])
	assert.Empty(t, gotBody["components"])
}

func TestDiscordGatewayHeartbeatIdentifyResumeAndInteraction(t *testing.T) {
	t.Parallel()
	var gatewayBotCalls, identifyCalls, resumeCalls, heartbeatReplies, receiptCalls atomic.Int32
	followUpCh := make(chan map[string]any, 1)
	resumedDone := make(chan struct{}, 1)
	stopServer := make(chan struct{})

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gateway/bot":
			if r.Header.Get("Authorization") != "Bot discord-gw-tok" {
				t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
			}
			gatewayBotCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"url": "wss://gateway.discord.gg/gw"})
		case "/interactions/inter-1/tok-1/callback":
			receiptCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/webhooks/app-1/tok-1":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode webhook: %v", err)
			}
			followUpCh <- body
			w.WriteHeader(http.StatusNoContent)
		case "/gw":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			// 1. Send Op 10 Hello.
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}})) {
				return
			}
			// 2. Expect Op 2 Identify.
			var frame gatewayFrame
			if !assert.NoError(t, wsjson.Read(ctx, conn, &frame)) {
				return
			}
			assert.Equal(t, 2, frame.Op)
			identifyCalls.Add(1)
			// 3. Request immediate heartbeat (Op 1), expect Op 1 reply, send Op 11 ACK.
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 1, "d": nil})) {
				return
			}
			if !assert.NoError(t, wsjson.Read(ctx, conn, &frame)) {
				return
			}
			assert.Equal(t, 1, frame.Op)
			heartbeatReplies.Add(1)
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 11})) {
				return
			}
			// 4. Send Op 0 READY with session_id and resume_gateway_url.
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{
				"op": 0, "s": 1, "t": "READY",
				"d": map[string]any{"session_id": "sess-42", "resume_gateway_url": "wss://resume.discord.gg/resume-gw"},
			})) {
				return
			}
			// 5. Send Op 0 INTERACTION_CREATE (s=2).
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{
				"op": 0, "s": 2, "t": "INTERACTION_CREATE",
				"d": map[string]any{
					"id": "inter-1", "token": "tok-1", "type": 3, "channel_id": "C01", "application_id": "app-1",
					"member": map[string]any{"user": map[string]any{"id": "U42"}},
					"data":   map[string]any{"custom_id": "act_12345678_tok"},
				},
			})) {
				return
			}
			// Wait for the interaction follow-up to arrive before requesting reconnect.
			select {
			case got := <-followUpCh:
				assert.Equal(t, "Response delivered.", got["content"])
				assert.EqualValues(t, 64, got["flags"])
			case <-ctx.Done():
				t.Errorf("Discord interaction follow-up timed out")
				return
			}
			// 6. Send Op 7 Reconnect so adapter preserves resume state.
			assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 7}))
		case "/resume-gw":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}})) {
				return
			}
			var frame gatewayFrame
			if !assert.NoError(t, wsjson.Read(ctx, conn, &frame)) {
				return
			}
			assert.Equal(t, 6, frame.Op, "second session must send Op 6 Resume")
			var resumeData struct {
				Token     string `json:"token"`
				SessionID string `json:"session_id"`
				Seq       int64  `json:"seq"`
			}
			if !assert.NoError(t, json.Unmarshal(frame.Data, &resumeData)) {
				return
			}
			assert.Equal(t, "discord-gw-tok", resumeData.Token)
			assert.Equal(t, "sess-42", resumeData.SessionID)
			assert.EqualValues(t, 2, resumeData.Seq)
			resumeCalls.Add(1)
			if !assert.NoError(t, wsjson.Write(ctx, conn, map[string]any{"op": 0, "s": 3, "t": "RESUMED", "d": map[string]any{}})) {
				return
			}
			resumedDone <- struct{}{}
			<-stopServer
		default:
			t.Errorf("unexpected Discord path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	defer close(stopServer)

	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Host, req.Host = target.Host, target.Host
		return server.Client().Transport.RoundTrip(req)
	})}

	driver := &discordAdapter{
		http:       client,
		discordURL: server.URL,
		config:     &v1.MessagingChannelConfig{BotToken: "discord-gw-tok"},
	}
	var connectedCount atomic.Int32
	handler := listener{
		connected: func() { connectedCount.Add(1) },
		check:     func(ctx context.Context) error { return ctx.Err() },
		resolve: func(_ context.Context, cb Callback) Disposition {
			assert.Equal(t, Callback{Token: "act_12345678_tok", UserID: "U42", DestinationID: "C01"}, cb)
			return Disposition{Final: true, State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, Message: "Response delivered."}
		},
	}

	// Session 1: /gateway/bot -> Hello -> Identify -> Heartbeat -> READY -> INTERACTION_CREATE -> Op 7 Reconnect.
	err = driver.listen(t.Context(), handler)
	require.ErrorContains(t, err, "reconnect")
	assert.EqualValues(t, 1, gatewayBotCalls.Load())
	assert.EqualValues(t, 1, identifyCalls.Load())
	assert.EqualValues(t, 1, heartbeatReplies.Load())
	assert.EqualValues(t, 1, receiptCalls.Load())
	assert.EqualValues(t, 1, connectedCount.Load())
	assert.Equal(t, "sess-42", driver.resume.sessionID)
	assert.EqualValues(t, 2, driver.resume.sequence)

	// Session 2: resumes on resume_gateway_url without calling /gateway/bot again.
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	done2 := make(chan error, 1)
	go func() { done2 <- driver.listen(ctx2, handler) }()
	testutil.Receive(t, resumedDone, "Discord RESUMED event handled")
	testutil.RequireEventually(t, func() bool { return connectedCount.Load() == 2 }, "RESUMED must notify handler.connected")
	cancel2()
	require.Error(t, <-done2)
	assert.EqualValues(t, 1, gatewayBotCalls.Load(), "resume must reuse resume_gateway_url without calling /gateway/bot")
	assert.EqualValues(t, 1, resumeCalls.Load())
}

func TestDiscordInteractionCancelsGatewayOnAuthorityLoss(t *testing.T) {
	t.Parallel()
	var canceled atomic.Bool
	driver := &discordAdapter{discordURL: "http://127.0.0.1:1"}
	driver.interaction(t.Context(), func() { canceled.Store(true) }, listener{
		check: func(context.Context) error { return context.Canceled },
		resolve: func(context.Context, Callback) Disposition {
			t.Error("must not resolve after authority check fails")
			return Disposition{}
		},
	}, []byte(`{"id":"click","token":"secret","type":3,"channel_id":"channel","application_id":"app","member":{"user":{"id":"member"}},"data":{"custom_id":"action"}}`))
	assert.True(t, canceled.Load(), "authority loss during interaction must cancel the Discord Gateway listen context")
}
