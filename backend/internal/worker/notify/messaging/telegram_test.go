package messaging

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func TestTelegramConfirmsOnlySettledPrefix(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	type getUpdates struct {
		Offset int64 `json:"offset"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot/getUpdates":
			var data getUpdates
			if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch calls.Add(1) {
			case 1, 2:
				if data.Offset != 0 {
					t.Errorf("first poll in a lease confirms offset %d", data.Offset)
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":17,"callback_query":{"id":"17","data":"pending","from":{"id":51},"message":{"chat":{"id":42}}}},{"update_id":19,"callback_query":{"id":"19","data":"next","from":{"id":51},"message":{"chat":{"id":42}}}}]}`))
			case 3:
				if data.Offset != 20 {
					t.Errorf("settled prefix confirmation offset = %d", data.Offset)
				}
				w.WriteHeader(http.StatusConflict)
			default:
				t.Errorf("unexpected poll")
			}
		case "/botbot/answerCallbackQuery":
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := telegramAdapter{http: server.Client(), telegramURL: server.URL, config: &v1.MessagingChannelConfig{BotToken: "bot"}}
	var seen []string
	settled := false
	handler := listener{
		connected: func() {},
		check:     func(context.Context) error { return nil },
		resolve: func(_ context.Context, callback Callback) Disposition {
			seen = append(seen, callback.Token)
			return Disposition{Final: settled}
		},
	}
	require.ErrorContains(t, client.listen(t.Context(), handler), "waiting for a durable callback result")
	require.Equal(t, []string{"pending"}, seen)
	settled = true
	require.ErrorContains(t, client.listen(t.Context(), handler), "HTTP 409")
	require.Equal(t, []string{"pending", "pending", "next"}, seen)
}

func TestTelegramCallbackHasDeadlineAndSendsPendingReplyOnTimeout(t *testing.T) {
	t.Parallel()
	type answerBody struct {
		CallbackQueryID string `json:"callback_query_id"`
		Text            string `json:"text"`
	}
	var gotAnswer answerBody
	var answers atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot/getUpdates":
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":30,"callback_query":{"id":"cb-30","data":"act_12345678_tok","from":{"id":51},"message":{"chat":{"id":42}}}}]}`))
		case "/botbot/answerCallbackQuery":
			answers.Add(1)
			if err := json.NewDecoder(req.Body).Decode(&gotAnswer); err != nil {
				t.Errorf("decode answer: %v", err)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := telegramAdapter{
		http:        server.Client(),
		telegramURL: server.URL,
		config:      &v1.MessagingChannelConfig{BotToken: "bot"},
	}
	require.Equal(t, 5*time.Second, client.resolveTimeout())
	client.callbackTimeout = 50 * time.Millisecond
	// Pass an outer context without a deadline so only telegramAdapter can supply the callback deadline.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var hadDeadline bool
	handler := listener{
		connected: func() {},
		check:     func(checkCtx context.Context) error { return checkCtx.Err() },
		resolve: func(resolveCtx context.Context, _ Callback) Disposition {
			_, hadDeadline = resolveCtx.Deadline()
			if hadDeadline {
				<-resolveCtx.Done()
			}
			return Disposition{Message: "Waiting for confirmation in LeapMux."}
		},
	}
	err := client.listen(ctx, handler)
	require.ErrorContains(t, err, "waiting for a durable callback result")
	require.True(t, hadDeadline, "handler.resolve must receive a context with a per-callback deadline")
	require.EqualValues(t, 1, answers.Load())
	require.Equal(t, answerBody{CallbackQueryID: "cb-30", Text: "Waiting for confirmation in LeapMux."}, gotAnswer)
}

func TestTelegramSettleUpdatesCard(t *testing.T) {
	t.Parallel()
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/botbot-settle/editMessageText", r.URL.Path)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	driver := telegramAdapter{
		http:        server.Client(),
		telegramURL: server.URL,
		config:      &v1.MessagingChannelConfig{BotToken: "bot-settle"},
	}
	err := driver.settle(t.Context(), notify.Card{DestinationID: "42", MessageID: "99"}, v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN)
	require.NoError(t, err)
	assert.Equal(t, "42", gotBody["chat_id"])
	assert.EqualValues(t, 99, gotBody["message_id"])
	assert.Equal(t, "Check LeapMux to see whether the response arrived.", gotBody["text"])
	markup, ok := gotBody["reply_markup"].(map[string]any)
	require.True(t, ok)
	assert.Empty(t, markup["inline_keyboard"])
}

func TestTelegramTransient409ConflictRetryBackoffRecovery(t *testing.T) {
	t.Parallel()
	database, queries := openTestWorkerDB(t)
	clock := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	var polls atomic.Int32
	confirmedCh := make(chan int64, 1)
	stopServer := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot-409/getMe":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":333}}`))
		case "/botbot-409/getUpdates":
			var body struct {
				Offset int64 `json:"offset"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			switch polls.Add(1) {
			case 1:
				w.WriteHeader(http.StatusConflict)
			case 2:
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":55,"callback_query":{"id":"cb-55","data":"act_` + notify.WorkerTag("worker-1") + `_0123456789abcdefghijkl","from":{"id":42},"message":{"chat":{"id":99}}}}]}`))
			case 3:
				confirmedCh <- body.Offset
				_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
			default:
				select {
				case <-req.Context().Done():
				case <-stopServer:
				}
			}
		case "/botbot-409/answerCallbackQuery":
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			t.Errorf("unexpected Telegram path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	defer close(stopServer)

	hub := newFakeMessagingHub()
	cfg := &v1.MessagingChannelConfig{
		Id: "chan-409", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName: "Ops 409", Enabled: true, TargetChannelId: "99",
		AllowedUserIds: []string{"42"}, BotToken: "bot-409",
	}
	manager := New(Options{
		Hub: hub.forWorker("worker-1"), Clock: clock, Queries: queries, Dispatcher: dispatcher,
		WorkerID: "worker-1", Owner: func() userid.UserID { return owner },
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			return owner, []ChannelVersion{{Config: cfg, Revision: 1, ChangeID: "chg-1"}}, nil
		},
		Resolve: func(context.Context, string, *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error) {
			return &v1.ResolveMessagingActionResponse{State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED}, nil
		},
	})
	manager.transport = transport{http: server.Client(), telegramURL: server.URL}
	manager.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-1", Generation: 1, ActiveWorkerId: "worker-1", OnlineWorkerIds: []string{"worker-1"},
	})

	retryTrap := clock.Trap().NewTimer("messaging", "retry")
	defer retryTrap.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go manager.Run(ctx)

	// 1. First poll hits transient 409 Conflict -> status ERROR and retry backoff timer armed.
	timer := retryTrap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, renewEvery, timer.Duration)
	timer.MustRelease(testutil.DeadlineContext(t))
	retryTrap.Close()
	st := manager.Status("chan-409")
	assert.Equal(t, v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR, st.State)
	assert.Contains(t, st.Error, "HTTP 409")

	// 2. Advance clock past backoff -> retries, connects, resolves update 55, and confirms offset 56.
	clock.Advance(renewEvery).MustWait(testutil.DeadlineContext(t))
	assert.EqualValues(t, 56, testutil.Receive(t, confirmedCh, "Telegram confirmed offset after 409 recovery"))
	testutil.RequireEventually(t, func() bool {
		return manager.Status("chan-409").State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
	}, "Telegram channel must report CONNECTED after recovery")

	cancel()
	testutil.Receive(t, manager.Done(), "manager stopped")
}

func TestTelegramInitialPollUsesZeroTimeoutToReportConnectedImmediately(t *testing.T) {
	t.Parallel()
	var timeouts []int
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Timeout int `json:"timeout"`
		}
		if !assert.NoError(t, json.NewDecoder(req.Body).Decode(&body)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		timeouts = append(timeouts, body.Timeout)
		if len(timeouts) == 2 {
			cancel()
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
	}))
	defer server.Close()

	var connected atomic.Int32
	driver := telegramAdapter{
		http:        server.Client(),
		telegramURL: server.URL,
		config:      &v1.MessagingChannelConfig{BotToken: "bot-quick"},
	}
	_ = driver.listen(ctx, listener{
		connected: func() { connected.Add(1) },
		check:     func(c context.Context) error { return c.Err() },
		resolve:   func(context.Context, Callback) Disposition { return Disposition{} },
	})
	require.GreaterOrEqual(t, len(timeouts), 2)
	assert.Equal(t, 0, timeouts[0], "initial poll must use timeout=0 so quiet bots report Connected immediately")
	assert.Equal(t, 25, timeouts[1], "subsequent polls must use long-polling timeout=25")
	assert.EqualValues(t, 1, connected.Load())
}
