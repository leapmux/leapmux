package notify

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type testSettlement struct {
	card  Card
	state v1.ControlResponseState
}

type testNotificationChannel struct {
	sent    chan testMessage
	settled chan testSettlement
}

type testMessage struct {
	event   Event
	buttons []ActionButton
}

func (*testNotificationChannel) ID() string          { return "channel-1" }
func (*testNotificationChannel) AllowsActions() bool { return true }
func (*testNotificationChannel) Accepts(Event) bool  { return true }
func (ch *testNotificationChannel) Settle(ctx context.Context, card Card, state v1.ControlResponseState) error {
	if ch.settled == nil {
		return nil
	}
	select {
	case ch.settled <- testSettlement{card: card, state: state}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (ch *testNotificationChannel) Send(ctx context.Context, event Event, buttons []ActionButton) (Card, error) {
	select {
	case ch.sent <- testMessage{event: event, buttons: buttons}:
		return Card{DestinationID: "destination", MessageID: event.Claim.RequestID}, nil
	case <-ctx.Done():
		return Card{}, ctx.Err()
	}
}

func TestDispatcherSendsOnlyALinkForSecretPrompts(t *testing.T) {
	t.Parallel()
	db, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), db))
	owner := userid.MustNew("owner")
	dispatcher := NewDispatcher(t.Context(), db, quartz.NewReal(), "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)
	ch := &testNotificationChannel{sent: make(chan testMessage, 2)}
	t.Cleanup(dispatcher.Register(ch))
	prompt := &v1.AgentControlRequest{
		RequestId: "request-1", ClaimToken: "private-claim",
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        &v1.ControlPrompt{Kind: &v1.ControlPrompt_Dialog{Dialog: &v1.DialogPrompt{Variant: v1.DialogVariant_DIALOG_VARIANT_SECRET}}},
	}
	dispatcher.ObservePrompts(owner, "agent", "private-title", "/?tab=agent", []*v1.AgentControlRequest{prompt})
	message := testutil.Receive(t, ch.sent, "the secret prompt link")
	assert.Equal(t, "Open LeapMux to respond", message.event.Title)
	assert.Empty(t, message.event.Body)
	assert.Empty(t, message.buttons)
	assert.Equal(t, "/?tab=agent", message.event.URL)

	copy := &v1.AgentControlRequest{
		RequestId: "request-2", ClaimToken: "second-private-claim",
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        &v1.ControlPrompt{Kind: &v1.ControlPrompt_Plan{Plan: &v1.PlanPrompt{}}},
	}
	dispatcher.ObservePrompts(owner, "agent", "Ready", "/?tab=agent", []*v1.AgentControlRequest{prompt, copy})
	message = testutil.Receive(t, ch.sent, "the next new prompt")
	require.Len(t, message.buttons, 2)
	require.Equal(t, copy.GetRequestId(), message.event.Claim.RequestID)
	require.Len(t, message.buttons[0].Token, 35)
	assert.NotContains(t, message.buttons[0].Token, copy.GetClaimToken())
	action, err := dispatcher.Action(t.Context(), message.buttons[0].Token, ch.ID())
	require.NoError(t, err)
	assert.Equal(t, "approve", action.Action)
	assert.Equal(t, copy.GetClaimToken(), action.ClaimToken)
	_, err = dispatcher.Action(t.Context(), message.buttons[0].Token, "another-channel")
	require.Error(t, err)

	// Zero-ID denial: Dispatcher.run rejects events when either d.owner() or event.Owner is zero.
	ownerCalled := make(chan struct{}, 8)
	var currentOwner atomic.Pointer[userid.UserID]
	zeroDispatcher := NewDispatcher(t.Context(), db, quartz.NewReal(), "worker-zero", func() userid.UserID {
		ownerCalled <- struct{}{}
		if u := currentOwner.Load(); u != nil {
			return *u
		}
		return userid.UserID{}
	})
	t.Cleanup(zeroDispatcher.Close)
	zeroCh := &testNotificationChannel{sent: make(chan testMessage, 4)}
	t.Cleanup(zeroDispatcher.Register(zeroCh))
	zeroDispatcher.mu.Lock()
	zeroSender := zeroDispatcher.senders[zeroCh.ID()]
	zeroDispatcher.mu.Unlock()
	zeroSender.events <- Event{Kind: TurnError, Owner: userid.UserID{}, Title: "zero-owner-event"}
	testutil.Receive(t, ownerCalled, "zero-owner event checked")
	zeroSender.events <- Event{Kind: TurnError, Owner: owner, Title: "non-zero-owner-event"}
	testutil.Receive(t, ownerCalled, "non-zero-owner event checked while owner is zero")
	currentOwner.Store(&owner)
	zeroSender.events <- Event{Kind: TurnError, Owner: userid.UserID{}, Title: "zero-event-for-nonzero-owner"}
	testutil.Receive(t, ownerCalled, "zero-owner event checked while owner is non-zero")
	zeroSender.events <- Event{Kind: TurnError, Owner: owner, Title: "sentinel-after-owner-set"}
	sentinel := testutil.Receive(t, zeroCh.sent, "sentinel event after owner becomes non-zero")
	assert.Equal(t, "sentinel-after-owner-set", sentinel.event.Title)
}

func TestDispatcherResolvePromptAndSettlementStates(t *testing.T) {
	t.Parallel()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))
	queries := db.New(database)
	owner := userid.MustNew("owner")

	dispatcher := NewDispatcher(t.Context(), database, quartz.NewReal(), "worker-1", func() userid.UserID { return owner })
	ch := &testNotificationChannel{sent: make(chan testMessage, 8), settled: make(chan testSettlement, 8)}
	unregister := dispatcher.Register(ch)

	planPrompt := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Plan{Plan: &v1.PlanPrompt{}}}
	claim1 := Claim{AgentID: "agent-1", RequestID: "req-1", Token: "tok-1"}
	req1 := &v1.AgentControlRequest{
		RequestId: claim1.RequestID, ClaimToken: claim1.Token,
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        planPrompt,
	}
	dispatcher.ObservePrompts(owner, claim1.AgentID, "Needs approval", "/?tab=agent-1", []*v1.AgentControlRequest{req1})
	_ = testutil.Receive(t, ch.sent, "prompt 1 sent")
	testutil.RequireEventually(t, func() bool {
		rows, readErr := queries.ListMessagingSentCards(t.Context(), db.ListMessagingSentCardsParams{
			AgentID: claim1.AgentID, RequestID: claim1.RequestID, ClaimToken: claim1.Token,
		})
		return readErr == nil && len(rows) == 1
	}, "sent card persisted")

	// Move to PENDING, then resolve via ResolvePrompt as DELIVERED and then COMPLETED.
	req1Pending := &v1.AgentControlRequest{
		RequestId: claim1.RequestID, ClaimToken: claim1.Token,
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING,
		Prompt:        planPrompt,
	}
	dispatcher.ObservePrompts(owner, claim1.AgentID, "Needs approval", "/?tab=agent-1", []*v1.AgentControlRequest{req1Pending})
	// Non-settling states and incomplete arguments are ignored.
	var nilDispatcher *Dispatcher
	nilDispatcher.ResolvePrompt(owner, claim1, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED)
	dispatcher.ResolvePrompt(userid.UserID{}, claim1, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED)
	dispatcher.ResolvePrompt(owner, Claim{AgentID: claim1.AgentID, RequestID: claim1.RequestID}, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED)
	dispatcher.ResolvePrompt(owner, claim1, v1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING)

	dispatcher.ResolvePrompt(owner, claim1, v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED)
	settled := testutil.Receive(t, ch.settled, "delivered settlement")
	assert.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, settled.state)
	assert.Equal(t, Card{DestinationID: "destination", MessageID: claim1.RequestID}, settled.card)

	// Stale PENDING observation must not downgrade DELIVERED or emit duplicate settlement.
	dispatcher.ObservePrompts(owner, claim1.AgentID, "Needs approval", "/?tab=agent-1", []*v1.AgentControlRequest{req1Pending})

	dispatcher.ResolvePrompt(owner, claim1, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED)
	settled = testutil.Receive(t, ch.settled, "completed settlement")
	assert.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, settled.state)
	// Subsequent empty ObservePrompts cleans up d.pending without emitting a bogus CANCELED.
	dispatcher.ObservePrompts(owner, claim1.AgentID, "Needs approval", "/?tab=agent-1", nil)
	dispatcher.mu.Lock()
	assert.Empty(t, dispatcher.pending)
	dispatcher.mu.Unlock()
	testutil.RequireEventually(t, func() bool {
		rows, readErr := queries.ListMessagingSentCards(t.Context(), db.ListMessagingSentCardsParams{
			AgentID: claim1.AgentID, RequestID: claim1.RequestID, ClaimToken: claim1.Token,
		})
		return readErr == nil && len(rows) == 0
	}, "final settlement removes sent card row")
	assert.Empty(t, ch.settled)

	// Send a second prompt, then simulate Worker restart by recreating Dispatcher with empty d.pending.
	claim2 := Claim{AgentID: "agent-1", RequestID: "req-2", Token: "tok-2"}
	req2 := &v1.AgentControlRequest{
		RequestId: claim2.RequestID, ClaimToken: claim2.Token,
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        planPrompt,
	}
	dispatcher.ObservePrompts(owner, claim2.AgentID, "Needs approval", "/?tab=agent-1", []*v1.AgentControlRequest{req2})
	_ = testutil.Receive(t, ch.sent, "prompt 2 sent")
	testutil.RequireEventually(t, func() bool {
		rows, readErr := queries.ListMessagingSentCards(t.Context(), db.ListMessagingSentCardsParams{
			AgentID: claim2.AgentID, RequestID: claim2.RequestID, ClaimToken: claim2.Token,
		})
		return readErr == nil && len(rows) == 1
	}, "pre-restart card persisted")
	unregister()
	dispatcher.Close()

	restarted := NewDispatcher(t.Context(), database, quartz.NewReal(), "worker-1", func() userid.UserID { return owner })
	t.Cleanup(restarted.Close)
	restartedCh := &testNotificationChannel{sent: make(chan testMessage, 8), settled: make(chan testSettlement, 8)}
	t.Cleanup(restarted.Register(restartedCh))

	// ResolvePrompt without prior ObservePrompts settles the pre-restart card from SQLite
	// and does not retain the claim in d.pending.
	restarted.ResolvePrompt(owner, claim2, v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN)
	settled = testutil.Receive(t, restartedCh.settled, "post-restart uncertain settlement")
	assert.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_UNCERTAIN, settled.state)
	assert.Equal(t, Card{DestinationID: "destination", MessageID: claim2.RequestID}, settled.card)
	restarted.mu.Lock()
	assert.Empty(t, restarted.pending)
	restarted.mu.Unlock()
}

func TestDispatcherReapsExpiredActionTokensPeriodically(t *testing.T) {
	t.Parallel()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))

	clock := quartz.NewMock(t)
	tickerTrap := clock.Trap().NewTicker(actionReapTickerTag)
	t.Cleanup(tickerTrap.Close)

	owner := userid.MustNew("owner")
	dispatcher := NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)

	ch := &testNotificationChannel{sent: make(chan testMessage, 4)}
	t.Cleanup(dispatcher.Register(ch))
	require.Equal(t, actionReapInterval, testutil.WaitForTimer(t, t.Context(), tickerTrap))

	// Mint buttons for a prompt (expiring at now + actionTTL).
	prompt := &v1.AgentControlRequest{
		RequestId: "req-reap", ClaimToken: "claim-reap",
		ResponseState: v1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt:        &v1.ControlPrompt{Kind: &v1.ControlPrompt_Plan{Plan: &v1.PlanPrompt{}}},
	}
	dispatcher.ObservePrompts(owner, "agent-reap", "Ready", "/?tab=agent-reap", []*v1.AgentControlRequest{prompt})
	msg := testutil.Receive(t, ch.sent, "prompt with action buttons")
	require.Len(t, msg.buttons, 2)

	// Insert an extra token expiring much later to verify unexpired tokens survive reaping.
	queries := db.New(database)
	require.NoError(t, queries.InsertMessagingActionToken(t.Context(), db.InsertMessagingActionTokenParams{
		Token: "act_future_token", ChannelID: ch.ID(), AgentID: "agent-reap", RequestID: "req-future",
		ClaimToken: "claim-future", Action: "approve", OptionValue: "",
		ExpiresAt: sqltime.NewSQLiteTime(clock.Now().Add(2 * actionTTL)),
	}))

	countTokens := func() int {
		var count int
		require.NoError(t, database.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messaging_action_tokens`).Scan(&count))
		return count
	}
	require.Equal(t, 3, countTokens())

	// Advance fake clock past actionTTL one ticker interval at a time without minting any new buttons.
	steps := int(actionTTL / actionReapInterval)
	for range steps {
		clock.Advance(actionReapInterval).MustWait(t.Context())
	}

	testutil.RequireEventually(t, func() bool { return countTokens() == 1 }, "expired action tokens reaped periodically")
	row, err := dispatcher.Action(t.Context(), "act_future_token", ch.ID())
	require.NoError(t, err)
	assert.Equal(t, "req-future", row.RequestID)
}

func TestDispatcherReconcilesPreRestartSentCardsAndReapsExpiredCards(t *testing.T) {
	t.Parallel()
	database, err := workerdb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), database))

	queries := db.New(database)
	owner := userid.MustNew("owner")
	_, err = queries.InsertMessagingSentCard(t.Context(), db.InsertMessagingSentCardParams{
		ChannelID: "channel-1", AgentID: "agent-1", RequestID: "req-orphan", ClaimToken: "tok-orphan",
		ExternalChannelID: "dest-1", ExternalMessageID: "msg-orphan",
	})
	require.NoError(t, err)
	_, err = queries.InsertMessagingSentCard(t.Context(), db.InsertMessagingSentCardParams{
		ChannelID: "channel-1", AgentID: "agent-closed", RequestID: "req-old", ClaimToken: "tok-old",
		ExternalChannelID: "dest-1", ExternalMessageID: "msg-old",
	})
	require.NoError(t, err)

	clock := quartz.NewMock(t)
	tickerTrap := clock.Trap().NewTicker(actionReapTickerTag)
	t.Cleanup(tickerTrap.Close)
	dispatcher := NewDispatcher(t.Context(), database, clock, "worker-1", func() userid.UserID { return owner })
	t.Cleanup(dispatcher.Close)
	require.Equal(t, actionReapInterval, testutil.WaitForTimer(t, t.Context(), tickerTrap))

	ch := &testNotificationChannel{sent: make(chan testMessage, 4), settled: make(chan testSettlement, 4)}
	t.Cleanup(dispatcher.Register(ch))

	// Observing agent-1 with no active prompts reconciles its pre-restart card as CANCELED.
	dispatcher.ObservePrompts(owner, "agent-1", "Agent 1", "/?tab=agent-1", nil)
	settled := testutil.Receive(t, ch.settled, "pre-restart orphan card settled as canceled")
	assert.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, settled.state)
	assert.Equal(t, Card{DestinationID: "dest-1", MessageID: "msg-orphan"}, settled.card)

	// Unobserved pre-restart cards are pruned once they age past actionTTL.
	_, err = database.ExecContext(t.Context(), `UPDATE messaging_sent_cards SET created_at = ? WHERE request_id = 'req-old'`,
		sqltime.NewSQLiteTime(clock.Now().Add(-2*actionTTL)))
	require.NoError(t, err)
	clock.Advance(actionReapInterval).MustWait(t.Context())
	testutil.RequireEventually(t, func() bool {
		rows, qErr := queries.ListAllMessagingSentCards(t.Context())
		return qErr == nil && len(rows) == 0
	}, "expired messaging sent cards must be reaped")
}
