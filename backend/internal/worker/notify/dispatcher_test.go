package notify

import (
	"context"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
)

type testNotificationChannel struct {
	sent chan testMessage
}

type testMessage struct {
	event   Event
	buttons []ActionButton
}

func (*testNotificationChannel) ID() string          { return "channel-1" }
func (*testNotificationChannel) AllowsActions() bool { return true }
func (*testNotificationChannel) Accepts(Event) bool  { return true }
func (*testNotificationChannel) Settle(context.Context, Card, v1.ControlResponseState) error {
	return nil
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
}
