package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

type testTransport func(*http.Request) (*http.Response, error)

func (r testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestSlackDoesNotAckAfterLeaseLoss(t *testing.T) {
	t.Parallel()
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "before forwarding", true: "after commit"}[committed], func(t *testing.T) {
			t.Parallel()
			var checks, forwards atomic.Int32
			acknowledged := make(chan bool, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/socket" {
					if r.Header.Get("Authorization") != "Bearer socket-token" {
						t.Error("Slack Socket Mode did not use the app token")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				err = wsjson.Write(ctx, conn, json.RawMessage(`{"type":"interactive","envelope_id":"card","payload":{"user":{"id":"user"},"channel":{"id":"dest"},"actions":[{"value":"act_12345678_abcdefgh"}]}}`))
				if err != nil {
					t.Errorf("send envelope: %v", err)
				}
				var ack map[string]string
				acknowledged <- wsjson.Read(ctx, conn, &ack) == nil
			}))
			defer server.Close()
			target, err := url.Parse(server.URL)
			require.NoError(t, err)
			client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				req = req.Clone(req.Context())
				req.URL.Host, req.Host = target.Host, target.Host
				return server.Client().Transport.RoundTrip(req)
			})}
			driver := slackAdapter{http: client, slackURL: server.URL, config: &v1.MessagingChannelConfig{AppToken: "socket-token"}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err = driver.listen(ctx, listener{
				connected: func() {},
				check: func(context.Context) error {
					if committed && checks.Add(1) == 1 {
						return nil
					}
					cancel()
					return errors.New("stale lease")
				},
				resolve: func(_ context.Context, c Callback) Disposition {
					forwards.Add(1)
					if c.UserID != "user" || c.DestinationID != "dest" {
						t.Errorf("incorrect callback: %+v", c)
					}
					return Disposition{Final: true}
				},
			})
			require.Error(t, err)
			require.False(t, <-acknowledged)
			if committed {
				require.EqualValues(t, 1, forwards.Load())
			} else {
				require.Zero(t, forwards.Load())
			}
		})
	}
}

func TestSlackExitsImmediatelyOnPostResolveLeaseLoss(t *testing.T) {
	t.Parallel()
	var checks, ephemerals atomic.Int32
	acknowledged := make(chan bool, 1)
	closeSocket := make(chan struct{})
	defer close(closeSocket)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
		case "/chat.postEphemeral":
			ephemerals.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/socket":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !assert.NoError(t, wsjson.Write(ctx, conn, json.RawMessage(`{"type":"interactive","envelope_id":"env-1","payload":{"user":{"id":"U1"},"channel":{"id":"C1"},"actions":[{"value":"act_12345678_abcdefgh"}]}}`))) {
				return
			}
			var ack map[string]string
			acknowledged <- wsjson.Read(ctx, conn, &ack) == nil
			<-closeSocket
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Host, req.Host = target.Host, target.Host
		return server.Client().Transport.RoundTrip(req)
	})}
	driver := slackAdapter{
		http:     client,
		slackURL: server.URL,
		config:   &v1.MessagingChannelConfig{AppToken: "xapp-test", BotToken: "xoxb-test"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- driver.listen(ctx, listener{
			connected: func() {},
			check: func(context.Context) error {
				if checks.Add(1) == 1 {
					return nil
				}
				// Lease lost WITHOUT cancelling ctx: listen must still return promptly.
				return errors.New("stale lease")
			},
			resolve: func(context.Context, Callback) Disposition {
				return Disposition{Final: true, Message: "Response delivered."}
			},
		})
	}()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "stale lease")
	case <-time.After(1 * time.Second):
		cancel()
		t.Fatal("slackAdapter.listen did not exit promptly after post-resolve lease loss")
	}
	require.False(t, <-acknowledged)
	require.Zero(t, ephemerals.Load())
}

func TestSlackSendsEphemeralReply(t *testing.T) {
	t.Parallel()
	type ephemeralReq struct {
		Channel string `json:"channel"`
		User    string `json:"user"`
		Text    string `json:"text"`
	}
	ephemeralCh := make(chan ephemeralReq, 1)
	ackCh := make(chan string, 1)
	stopServer := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
		case "/chat.postEphemeral":
			if r.Header.Get("Authorization") != "Bearer xoxb-test" {
				t.Errorf("chat.postEphemeral expected bot token, got %q", r.Header.Get("Authorization"))
			}
			var body ephemeralReq
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode ephemeral: %v", err)
			}
			ephemeralCh <- body
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/socket":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !assert.NoError(t, wsjson.Write(ctx, conn, json.RawMessage(`{"type":"interactive","envelope_id":"env-ok","payload":{"user":{"id":"U42"},"channel":{"id":"C99"},"actions":[{"value":"act_12345678_abcdefgh"}]}}`))) {
				return
			}
			var ack map[string]string
			if err := wsjson.Read(ctx, conn, &ack); err == nil {
				ackCh <- ack["envelope_id"]
			}
			<-stopServer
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
	driver := slackAdapter{
		http:     client,
		slackURL: server.URL,
		config:   &v1.MessagingChannelConfig{AppToken: "xapp-test", BotToken: "xoxb-test"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- driver.listen(ctx, listener{
			connected: func() {},
			check:     func(context.Context) error { return nil },
			resolve: func(context.Context, Callback) Disposition {
				return Disposition{Final: true, Message: "Response delivered."}
			},
		})
	}()
	select {
	case id := <-ackCh:
		require.Equal(t, "env-ok", id)
	case <-time.After(2 * time.Second):
		t.Fatal("expected Slack envelope acknowledgement")
	}
	select {
	case got := <-ephemeralCh:
		require.Equal(t, ephemeralReq{Channel: "C99", User: "U42", Text: "Response delivered."}, got)
	case <-time.After(2 * time.Second):
		t.Fatal("expected chat.postEphemeral delivery for result.Message")
	}
	cancel()
	require.Error(t, <-done)
}

func TestSlackSendsPendingEphemeralOnTimeoutWithoutAck(t *testing.T) {
	t.Parallel()
	type ephemeralReq struct {
		Channel string `json:"channel"`
		User    string `json:"user"`
		Text    string `json:"text"`
	}
	ephemeralCh := make(chan ephemeralReq, 1)
	acknowledged := make(chan bool, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
		case "/chat.postEphemeral":
			var body ephemeralReq
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode ephemeral: %v", err)
			}
			ephemeralCh <- body
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/socket":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !assert.NoError(t, wsjson.Write(ctx, conn, json.RawMessage(`{"type":"interactive","envelope_id":"env-timeout","payload":{"user":{"id":"U77"},"channel":{"id":"C77"},"actions":[{"value":"act_12345678_abcdefgh"}]}}`))) {
				return
			}
			var ack map[string]string
			acknowledged <- wsjson.Read(ctx, conn, &ack) == nil
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Host, req.Host = target.Host, target.Host
		return server.Client().Transport.RoundTrip(req)
	})}
	driver := slackAdapter{
		http:            client,
		slackURL:        server.URL,
		config:          &v1.MessagingChannelConfig{AppToken: "xapp-test", BotToken: "xoxb-test"},
		callbackTimeout: 50 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- driver.listen(ctx, listener{
			connected: func() {},
			check:     func(checkCtx context.Context) error { return checkCtx.Err() },
			resolve: func(resolveCtx context.Context, _ Callback) Disposition {
				<-resolveCtx.Done()
				return Disposition{Message: "Waiting for confirmation in LeapMux."}
			},
		})
	}()
	select {
	case got := <-ephemeralCh:
		require.Equal(t, ephemeralReq{Channel: "C77", User: "U77", Text: "Waiting for confirmation in LeapMux."}, got)
	case <-time.After(2 * time.Second):
		t.Fatal("expected pending-confirmation chat.postEphemeral after callback timeout")
	}
	cancel()
	require.Error(t, <-done)
	require.False(t, <-acknowledged, "unsettled timed-out envelope must remain unacknowledged")
}

func TestSlackSettleUpdatesCard(t *testing.T) {
	t.Parallel()
	var gotAuth string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/chat.update", r.URL.Path)
		gotAuth = r.Header.Get("Authorization")
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer server.Close()
	driver := slackAdapter{
		http:     server.Client(),
		slackURL: server.URL,
		config:   &v1.MessagingChannelConfig{BotToken: "xoxb-settle"},
	}
	err := driver.settle(t.Context(), notify.Card{DestinationID: "C01", MessageID: "1700000.001"}, v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED)
	require.NoError(t, err)
	assert.Equal(t, "Bearer xoxb-settle", gotAuth)
	assert.Equal(t, "C01", gotBody["channel"])
	assert.Equal(t, "1700000.001", gotBody["ts"])
	assert.Equal(t, "Response delivered.", gotBody["text"])
	assert.Equal(t, false, gotBody["mrkdwn"])
	assert.Empty(t, gotBody["blocks"])
}

func TestSlackDisconnectTriggersReconnect(t *testing.T) {
	t.Parallel()
	database, queries := openTestWorkerDB(t)
	clock := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	var socketConns atomic.Int32
	reconnected := make(chan struct{}, 1)
	stopServer := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "team_id": "T1", "bot_id": "B1"})
		case "/apps.connections.open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "wss://wss.slack.com/socket"})
		case "/socket":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.CloseNow() }()
			n := socketConns.Add(1)
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if !assert.NoError(t, wsjson.Write(ctx, conn, json.RawMessage(`{"type":"hello"}`))) {
				return
			}
			if n == 1 {
				assert.NoError(t, wsjson.Write(ctx, conn, json.RawMessage(`{"type":"disconnect","reason":"refresh_requested"}`)))
				return
			}
			reconnected <- struct{}{}
			<-stopServer
		default:
			t.Errorf("unexpected Slack path %s", r.URL.Path)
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

	hub := newFakeMessagingHub()
	cfg := &v1.MessagingChannelConfig{
		Id: "chan-slack", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK,
		DisplayName: "#alerts", Enabled: true, TargetChannelId: "C01",
		AllowedUserIds: []string{"U1"}, BotToken: "xoxb-tok", AppToken: "xapp-tok",
	}
	manager := New(Options{
		Hub: hub.forWorker("worker-1"), Clock: clock, Queries: queries, Dispatcher: dispatcher,
		WorkerID: "worker-1", Owner: func() userid.UserID { return owner },
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			return owner, []ChannelVersion{{Config: cfg, Revision: 1, ChangeID: "chg-1"}}, nil
		},
	})
	manager.transport = transport{http: client, slackURL: server.URL}
	manager.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-1", Generation: 1, ActiveWorkerId: "worker-1", OnlineWorkerIds: []string{"worker-1"},
	})

	retryTrap := clock.Trap().NewTimer("messaging", "retry")
	defer retryTrap.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go manager.Run(ctx)

	// Wait for the first Socket Mode connection to receive disconnect and schedule retry.
	timer := retryTrap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, renewEvery, timer.Duration)
	timer.MustRelease(testutil.DeadlineContext(t))
	retryTrap.Close()
	assert.Contains(t, manager.Status("chan-slack").Error, "reconnect")

	// Advance mock clock to trigger reconnect and confirm second Socket Mode session connects.
	clock.Advance(renewEvery).MustWait(testutil.DeadlineContext(t))
	testutil.Receive(t, reconnected, "second Slack Socket Mode connection after disconnect")
	testutil.RequireEventually(t, func() bool {
		return manager.Status("chan-slack").State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
	}, "Slack listener must return to CONNECTED after reconnect")
	assert.EqualValues(t, 2, socketConns.Load())

	cancel()
	testutil.Receive(t, manager.Done(), "manager stopped")
}
