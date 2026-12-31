package messaging

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func TestMessagingCandidateAndActionRouting(t *testing.T) {
	t.Parallel()
	called := 0
	manager := New(Options{
		WorkerID: "listener",
		Resolve: func(_ context.Context, worker string, req *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error) {
			called++
			require.Equal(t, "prompt-owner", worker)
			require.Equal(t, "lease", req.GetLeaseId())
			require.EqualValues(t, 7, req.GetConfigRevision())
			return &v1.ResolveMessagingActionResponse{State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED}, nil
		},
	})
	config := &v1.MessagingChannelConfig{Id: "channel", TargetChannelId: "dest", AllowedUserIds: []string{"user"}, PreferredWorkerId: "preferred"}
	membership := &v1.MessagingListenerAssignment{ConnectionId: "connection", ActiveWorkerId: "listener", OnlineWorkerIds: []string{"listener", "preferred", "prompt-owner"}}
	require.False(t, manager.isCandidate(config, membership))
	membership.OnlineWorkerIds = []string{"listener", "prompt-owner"}
	require.True(t, manager.isCandidate(config, membership))
	item := &managedChannel{version: ChannelVersion{Config: config, Revision: 7}}
	click := Callback{Token: "act_" + notify.WorkerTag("prompt-owner") + "_token", UserID: "other", DestinationID: "dest"}
	require.True(t, manager.resolve(t.Context(), item, membership, "lease", click).Final)
	require.Zero(t, called)
	click.UserID = "user"
	result := manager.resolve(t.Context(), item, membership, "lease", click)
	require.True(t, result.Final)
	require.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, result.State)
	require.Equal(t, 1, called)
	membership.OnlineWorkerIds = []string{"listener"}
	require.Contains(t, manager.resolve(t.Context(), item, membership, "lease", click).Message, "offline")
	require.Equal(t, 1, called)

	// Zero-ID denial: reconcile treats a zero owner as mismatched even when both sides are zero.
	testDB, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testDB.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), testDB))
	validOwner := userid.MustNew("owner")
	readOwner := validOwner
	ver := ChannelVersion{
		Config: &v1.MessagingChannelConfig{
			Id: "chan-zero", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
			Enabled: true, TargetChannelId: "42", BotToken: "bot-zero",
		},
		Revision: 1,
	}
	dispatcher := notify.NewDispatcher(t.Context(), testDB, quartz.NewReal(), "listener", func() userid.UserID { return validOwner })
	t.Cleanup(dispatcher.Close)
	reconcileMgr := New(Options{
		WorkerID:   "listener",
		Dispatcher: dispatcher,
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			return readOwner, []ChannelVersion{ver}, nil
		},
	})
	unregistered := 0
	keepItem := &managedChannel{owner: validOwner, version: ver, unregister: func() { unregistered++ }}
	current := map[string]*managedChannel{"chan-zero": keepItem}
	reconcileMgr.reconcile(t.Context(), current)
	require.Zero(t, unregistered, "matching non-zero owners must keep the managed channel")
	require.Same(t, keepItem, current["chan-zero"])

	readOwner = userid.UserID{}
	zeroItem := &managedChannel{owner: userid.UserID{}, version: ver, unregister: func() { unregistered++ }}
	current["chan-zero"] = zeroItem
	reconcileMgr.reconcile(t.Context(), current)
	require.Equal(t, 1, unregistered, "zero owner must not match zero owner")
	require.NotSame(t, zeroItem, current["chan-zero"])
	current["chan-zero"].close()

	current["chan-zero"] = keepItem
	reconcileMgr.reconcile(t.Context(), current)
	require.Equal(t, 2, unregistered, "non-zero item owner must not match zero read owner")
	require.NotSame(t, keepItem, current["chan-zero"])
	current["chan-zero"].close()
}

type fakeMessagingHub struct {
	mu      sync.Mutex
	leases  map[string]*fakeLease
	nextSeq int
}

type fakeLease struct {
	workerID       string
	leaseID        string
	connectionID   string
	configRevision uint64
}

func newFakeMessagingHub() *fakeMessagingHub {
	return &fakeMessagingHub{leases: make(map[string]*fakeLease)}
}

func (h *fakeMessagingHub) forWorker(workerID string) Hub {
	return workerHubView{hub: h, workerID: workerID}
}

type workerHubView struct {
	hub      *fakeMessagingHub
	workerID string
}

func (v workerHubView) RenewMessagingListener(_ context.Context, req *v1.RenewMessagingListenerRequest) (*v1.RenewMessagingListenerResponse, error) {
	v.hub.mu.Lock()
	defer v.hub.mu.Unlock()
	cur := v.hub.leases[req.GetChannelId()]
	if cur != nil && cur.workerID != v.workerID {
		return nil, errors.New("another worker holds the lease")
	}
	if req.GetLeaseId() != "" {
		if cur == nil || cur.leaseID != req.GetLeaseId() || cur.workerID != v.workerID {
			return nil, errors.New("lease no longer active")
		}
		cur.configRevision = req.GetConfigRevision()
		return &v1.RenewMessagingListenerResponse{LeaseId: cur.leaseID, LeaseMilliseconds: 20000}, nil
	}
	v.hub.nextSeq++
	leaseID := fmt.Sprintf("lease-%d", v.hub.nextSeq)
	v.hub.leases[req.GetChannelId()] = &fakeLease{
		workerID:       v.workerID,
		leaseID:        leaseID,
		connectionID:   req.GetConnectionId(),
		configRevision: req.GetConfigRevision(),
	}
	return &v1.RenewMessagingListenerResponse{LeaseId: leaseID, LeaseMilliseconds: 20000}, nil
}

func (v workerHubView) ReleaseMessagingListener(_ context.Context, req *v1.ReleaseMessagingListenerRequest) error {
	v.hub.mu.Lock()
	defer v.hub.mu.Unlock()
	cur := v.hub.leases[req.GetChannelId()]
	if cur != nil && cur.workerID == v.workerID && cur.leaseID == req.GetLeaseId() {
		delete(v.hub.leases, req.GetChannelId())
	}
	return nil
}

func (v workerHubView) GetMessagingListener(_ context.Context, channelID string) (*v1.GetMessagingListenerResponse, error) {
	v.hub.mu.Lock()
	defer v.hub.mu.Unlock()
	cur := v.hub.leases[channelID]
	if cur == nil {
		return &v1.GetMessagingListenerResponse{}, nil
	}
	return &v1.GetMessagingListenerResponse{
		WorkerId:       cur.workerID,
		LeaseId:        cur.leaseID,
		ConfigRevision: cur.configRevision,
	}, nil
}

func (h *fakeMessagingHub) replaceLease(channelID, workerID, leaseID string, rev uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.leases[channelID] = &fakeLease{workerID: workerID, leaseID: leaseID, configRevision: rev}
}

func (h *fakeMessagingHub) holder(channelID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur := h.leases[channelID]; cur != nil {
		return cur.workerID
	}
	return ""
}

func openTestWorkerDB(t *testing.T) (*sql.DB, *db.Queries) {
	t.Helper()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	return database, db.New(database)
}

func TestManager_WorkerSuspendWhileTransportStaysOpenCannotAnswerOrAdvanceOffset(t *testing.T) {
	t.Parallel()
	database, queries := openTestWorkerDB(t)
	clock := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	pollEntered := make(chan struct{}, 1)
	releasePoll := make(chan struct{})
	var answerCalls atomic.Int32
	var getUpdatesCalls atomic.Int32
	var resolveCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot-tok/getMe":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":777}}`))
		case "/botbot-tok/getUpdates":
			n := getUpdatesCalls.Add(1)
			if n == 1 {
				pollEntered <- struct{}{}
				<-releasePoll
				// Outer transport returns a callback while this worker was suspended and lost its lease.
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":88,"callback_query":{"id":"cb-88","data":"act_` + notify.WorkerTag("worker-1") + `_0123456789abcdefghijkl","from":{"id":42},"message":{"chat":{"id":99}}}}]}`))
				return
			}
			t.Errorf("stale generation must not issue a second getUpdates poll after lease loss")
			w.WriteHeader(http.StatusConflict)
		case "/botbot-tok/answerCallbackQuery":
			answerCalls.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	hub := newFakeMessagingHub()
	cfg := &v1.MessagingChannelConfig{
		Id:              "chan-suspend",
		Kind:            v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName:     "Ops",
		Enabled:         true,
		TargetChannelId: "99",
		AllowedUserIds:  []string{"42"},
		BotToken:        "bot-tok",
		Routing:         &v1.MessagingChannelRouting{AgentPrompts: true},
	}
	manager := New(Options{
		Hub:        hub.forWorker("worker-1"),
		Clock:      clock,
		Queries:    queries,
		Dispatcher: dispatcher,
		WorkerID:   "worker-1",
		Owner:      func() userid.UserID { return owner },
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			return owner, []ChannelVersion{{Config: cfg, Revision: 1, ChangeID: "chg-1"}}, nil
		},
		Resolve: func(context.Context, string, *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error) {
			resolveCalls.Add(1)
			return &v1.ResolveMessagingActionResponse{State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED}, nil
		},
	})
	manager.transport = transport{http: server.Client(), telegramURL: server.URL}
	manager.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId:    "conn-1",
		Generation:      1,
		ActiveWorkerId:  "worker-1",
		OnlineWorkerIds: []string{"worker-1", "worker-2"},
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go manager.Run(ctx)

	testutil.Receive(t, pollEntered, "initial getUpdates poll entered")
	require.Equal(t, "worker-1", hub.holder("chan-suspend"))

	// Simulate Worker suspend: Hub turns the lease over to worker-2 while outer HTTP poll stays open.
	hub.replaceLease("chan-suspend", "worker-2", "lease-worker-2", 1)
	close(releasePoll)

	testutil.RequireEventually(t, func() bool {
		st := manager.Status("chan-suspend")
		return st.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR && st.Error != ""
	}, "stale listener must exit with authority loss error")

	cancel()
	testutil.Receive(t, manager.Done(), "manager stopped")

	assert.Zero(t, resolveCalls.Load(), "resumed stale generation must not answer a prompt")
	assert.Zero(t, answerCalls.Load(), "resumed stale generation must not answer Telegram callback")
}

func TestManager_DuplicateBotExclusionAllowsOutboundREST(t *testing.T) {
	t.Parallel()
	database, queries := openTestWorkerDB(t)
	clock := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	var sentMessages atomic.Int32
	sentCh := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/bottoken-a/getMe", "/bottoken-b/getMe":
			// Two distinct tokens returning the SAME bot ID must still collide.
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":9001}}`))
		case "/bottoken-a/sendMessage", "/bottoken-b/sendMessage":
			sentMessages.Add(1)
			sentCh <- req.URL.Path
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"chat":{"id":42}}}`))
		case "/bottoken-a/getUpdates", "/bottoken-b/getUpdates":
			t.Errorf("conflicting bot channel must never open inbound getUpdates: %s", req.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	hub := newFakeMessagingHub()
	chA := &v1.MessagingChannelConfig{
		Id: "chan-a", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName: "Bot A", Enabled: true, TargetChannelId: "42", AllowedUserIds: []string{"7"},
		BotToken: "token-a", Routing: &v1.MessagingChannelRouting{NotifyCommands: true},
	}
	chB := &v1.MessagingChannelConfig{
		Id: "chan-b", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName: "Bot B", Enabled: true, TargetChannelId: "43", AllowedUserIds: []string{"7"},
		BotToken: "token-b", Routing: &v1.MessagingChannelRouting{NotifyCommands: true},
	}
	manager := New(Options{
		Hub:        hub.forWorker("worker-1"),
		Clock:      clock,
		Queries:    queries,
		Dispatcher: dispatcher,
		WorkerID:   "worker-1",
		Owner:      func() userid.UserID { return owner },
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			return owner, []ChannelVersion{
				{Config: chA, Revision: 1, ChangeID: "c1"},
				{Config: chB, Revision: 1, ChangeID: "c2"},
			}, nil
		},
	})
	manager.transport = transport{http: server.Client(), telegramURL: server.URL}
	manager.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-1", Generation: 1, ActiveWorkerId: "worker-1", OnlineWorkerIds: []string{"worker-1"},
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go manager.Run(ctx)

	testutil.RequireEventually(t, func() bool {
		stA := manager.Status("chan-a")
		stB := manager.Status("chan-b")
		return stA.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR &&
			stB.State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR
	}, "both conflicting channels must report duplicate bot error")
	assert.Contains(t, manager.Status("chan-a").Error, "same bot")
	assert.Contains(t, manager.Status("chan-b").Error, "same bot")
	assert.Empty(t, hub.holder("chan-a"))
	assert.Empty(t, hub.holder("chan-b"))

	// Outbound REST remains available even when inbound listener is excluded due to bot conflict.
	dispatcher.Publish(notify.Event{Kind: notify.Command, Owner: owner, Title: "Build finished", Body: "All green"})
	testutil.Receive(t, sentCh, "first outbound REST message")
	testutil.Receive(t, sentCh, "second outbound REST message")
	assert.EqualValues(t, 2, sentMessages.Load())

	require.NoError(t, manager.Test(t.Context(), chA))
	assert.EqualValues(t, 3, sentMessages.Load())

	cancel()
	testutil.Receive(t, manager.Done(), "manager stopped")
}

func TestManager_SingleListenerElectionFailoverAndStandbyRESTSend(t *testing.T) {
	t.Parallel()
	dbA, queriesA := openTestWorkerDB(t)
	dbB, queriesB := openTestWorkerDB(t)
	clockA := quartz.NewMock(t)
	clockB := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispA := notify.NewDispatcher(t.Context(), dbA, clockA, "worker-a", func() userid.UserID { return owner })
	dispB := notify.NewDispatcher(t.Context(), dbB, clockB, "worker-b", func() userid.UserID { return owner })
	t.Cleanup(dispA.Close)
	t.Cleanup(dispB.Close)

	type sendBody struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	sentCh := make(chan sendBody, 4)
	var polls atomic.Int32
	stopServer := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/botbot-elect/getMe":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":500}}`))
		case "/botbot-elect/getUpdates":
			n := polls.Add(1)
			if n == 1 || n == 3 {
				_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
				return
			}
			// Hold subsequent polls until the listener cancels or the test ends.
			select {
			case <-req.Context().Done():
			case <-stopServer:
			}
		case "/botbot-elect/sendMessage":
			var body sendBody
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode sendMessage: %v", err)
			}
			sentCh <- body
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":71,"chat":{"id":100}}}`))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	defer close(stopServer)

	hub := newFakeMessagingHub()
	cfg := &v1.MessagingChannelConfig{
		Id:                "chan-elect",
		Kind:              v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName:       "Ops",
		Enabled:           true,
		TargetChannelId:   "100",
		AllowedUserIds:    []string{"42"},
		BotToken:          "bot-elect",
		PreferredWorkerId: "worker-b",
		Routing:           &v1.MessagingChannelRouting{NotifyCommands: true},
	}
	readChannels := func(context.Context) (userid.UserID, []ChannelVersion, error) {
		return owner, []ChannelVersion{{Config: cfg, Revision: 1, ChangeID: "chg-1"}}, nil
	}

	mgrA := New(Options{
		Hub: hub.forWorker("worker-a"), Clock: clockA, Queries: queriesA, Dispatcher: dispA,
		WorkerID: "worker-a", WorkerName: func() string { return "Laptop-A" },
		Owner: func() userid.UserID { return owner }, ReadChannels: readChannels,
	})
	mgrB := New(Options{
		Hub: hub.forWorker("worker-b"), Clock: clockB, Queries: queriesB, Dispatcher: dispB,
		WorkerID: "worker-b", WorkerName: func() string { return "Desktop-B" },
		Owner: func() userid.UserID { return owner }, ReadChannels: readChannels,
	})
	mgrA.transport = transport{http: server.Client(), telegramURL: server.URL}
	mgrB.transport = transport{http: server.Client(), telegramURL: server.URL}

	// Both Workers online; ActiveWorkerId is worker-a, but preferred_worker_id is worker-b -> worker-b wins.
	mgrA.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-a", Generation: 1, ActiveWorkerId: "worker-a", OnlineWorkerIds: []string{"worker-a", "worker-b"},
	})
	mgrB.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-b", Generation: 1, ActiveWorkerId: "worker-a", OnlineWorkerIds: []string{"worker-a", "worker-b"},
	})

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(t.Context())
	defer cancelB()
	go mgrA.Run(ctxA)
	go mgrB.Run(ctxB)

	testutil.RequireEventually(t, func() bool {
		return mgrB.Status("chan-elect").State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
	}, "preferred worker-b must connect as active listener")
	assert.Equal(t, "worker-b", hub.holder("chan-elect"))
	activeOnA, statusOnA := mgrA.ActiveListener(t.Context(), "chan-elect", 1)
	assert.Equal(t, "worker-b", activeOnA)
	assert.Equal(t, v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY, statusOnA.State)

	// Standby worker-a sends outbound REST alerts directly without holding the inbound lease.
	dispA.Publish(notify.Event{Kind: notify.Command, Owner: owner, Title: "Standby Alert", Body: "Sent from A"})
	got := testutil.Receive(t, sentCh, "standby REST send from worker-a")
	assert.Equal(t, "100", got.ChatID)
	assert.Contains(t, got.Text, "Standby Alert · Laptop-A")

	// worker-b disconnects: cancel worker-b (which releases its Hub lease) and update worker-a's membership.
	cancelB()
	testutil.Receive(t, mgrB.Done(), "worker-b stopped and released lease")
	assert.Empty(t, hub.holder("chan-elect"))

	mgrA.Assignment(&v1.MessagingListenerAssignment{
		ConnectionId: "conn-a", Generation: 2, ActiveWorkerId: "worker-a", OnlineWorkerIds: []string{"worker-a"},
	})
	testutil.RequireEventually(t, func() bool {
		return mgrA.Status("chan-elect").State == v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED
	}, "worker-a must take over listener lease after preferred worker-b disconnects")
	assert.Equal(t, "worker-a", hub.holder("chan-elect"))

	cancelA()
	testutil.Receive(t, mgrA.Done(), "worker-a stopped")
}

func TestOutputChannel_EmptyAllowedUsersCreatesZeroButtonsAndZeroActionTokens(t *testing.T) {
	t.Parallel()
	database, _ := openTestWorkerDB(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, quartz.NewReal(), "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	var gotPayload map[string]any
	sentCh := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/botbot-ro/sendMessage", req.URL.Path)
		assert.NoError(t, json.NewDecoder(req.Body).Decode(&gotPayload))
		sentCh <- struct{}{}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":5,"chat":{"id":42}}}`))
	}))
	defer server.Close()

	cfg := &v1.MessagingChannelConfig{
		Id:              "chan-readonly",
		Kind:            v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName:     "Read-only Alerts",
		Enabled:         true,
		TargetChannelId: "42",
		AllowedUserIds:  nil,
		BotToken:        "bot-ro",
		Routing:         &v1.MessagingChannelRouting{AgentPrompts: true},
	}
	ch := outputChannel{
		config: cfg,
		driver: telegramAdapter{http: server.Client(), telegramURL: server.URL, config: cfg},
	}
	require.False(t, ch.AllowsActions(), "empty allowed_user_ids must disable actions")
	t.Cleanup(dispatcher.Register(ch))

	dispatcher.ObservePrompts(owner, "agent-1", "Approve Bash", "/?tab=agent-1", []*v1.AgentControlRequest{{
		RequestId:     "req-ro-1",
		ClaimToken:    "claim-ro-1",
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        &v1.ControlPrompt{Kind: &v1.ControlPrompt_Plan{Plan: &v1.PlanPrompt{}}},
	}})
	testutil.Receive(t, sentCh, "read-only prompt alert sent")
	_, hasKeyboard := gotPayload["reply_markup"]
	assert.False(t, hasKeyboard, "empty allowed_user_ids must render zero buttons")

	var tokenCount int
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messaging_action_tokens`).Scan(&tokenCount))
	assert.Zero(t, tokenCount, "empty allowed_user_ids must mint zero action tokens")
}

func TestManagerPreservesChannelsOnReadErrorAndHonorsAnsweredBefore(t *testing.T) {
	t.Parallel()
	database, queries := openTestWorkerDB(t)
	clock := quartz.NewMock(t)
	owner := userid.MustNew("user-1")
	dispatcher := notify.NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	cfg := &v1.MessagingChannelConfig{
		Id: "chan-err", Kind: v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM,
		DisplayName: "Ops", Enabled: true, TargetChannelId: "42", AllowedUserIds: []string{"7"}, BotToken: "bot-tok",
	}
	var failRead atomic.Bool
	manager := New(Options{
		Clock: clock, Queries: queries, Dispatcher: dispatcher, WorkerID: "worker-1",
		Owner: func() userid.UserID { return owner },
		ReadChannels: func(context.Context) (userid.UserID, []ChannelVersion, error) {
			if failRead.Load() {
				return userid.UserID{}, nil, errors.New("transient sqlite busy")
			}
			return owner, []ChannelVersion{{Config: cfg, Revision: 1, ChangeID: "chg-1"}}, nil
		},
		Resolve: func(context.Context, string, *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error) {
			return &v1.ResolveMessagingActionResponse{
				State:          v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
				AnsweredBefore: true,
			}, nil
		},
	})

	current := make(map[string]*managedChannel)
	assert.False(t, manager.reconcile(t.Context(), current))
	require.Len(t, current, 1)

	failRead.Store(true)
	assert.True(t, manager.reconcile(t.Context(), current), "transient ReadChannels error must request retry")
	require.Len(t, current, 1, "transient ReadChannels error must preserve active channels")

	// Manager.resolve must honor AnsweredBefore with a distinct already-answered message.
	assignment := &v1.MessagingListenerAssignment{OnlineWorkerIds: []string{"worker-1"}}
	disp := manager.resolve(t.Context(), current["chan-err"], assignment, "lease-1", Callback{
		Token: "act_" + notify.WorkerTag("worker-1") + "_0123456789abcdefghijkl", UserID: "7", DestinationID: "42",
	})
	assert.True(t, disp.Final)
	assert.Equal(t, "This request was already answered.", disp.Message)

	current["chan-err"].close()
}
