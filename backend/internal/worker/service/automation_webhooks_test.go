package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

type webhookMailboxFixture struct {
	event    *v1.SealedAutomationEvent
	failAck  bool
	checkAck func()
}

type retryingWebhookMailbox struct {
	attempts chan struct{}
}

func (f *retryingWebhookMailbox) ClaimMailboxEvents(context.Context, uint32) ([]*v1.SealedAutomationEvent, error) {
	select {
	case f.attempts <- struct{}{}:
	default:
	}
	return nil, errors.New("the mailbox read failed")
}

func (*retryingWebhookMailbox) AckMailboxEvents(context.Context, []string) error {
	return errors.New("there is no delivery to acknowledge")
}

func TestAutomationWebhookRetriesWhenNoScheduledEventCanWakeTheLoop(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Deploy", Instruction: "Inspect the event.",
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode}},
		}},
	})
	mailbox := &retryingWebhookMailbox{attempts: make(chan struct{}, 2)}
	f.svc.ConfigureAutomationWebhooks(mailbox, nil)
	trap := f.clock.Trap().NewTimer(automationTimerTag)
	defer trap.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationLoop(ctx)
	f.svc.NoteAutomationNudge(nil)
	testutil.Receive(t, mailbox.attempts, "initial mailbox read")
	timer := trap.MustWait(testutil.DeadlineContext(t))
	assert.Equal(t, webhookRetryDelay, timer.Duration)
	timer.MustRelease(testutil.DeadlineContext(t))
	trap.Close()
	f.clock.Advance(webhookRetryDelay).MustWait(testutil.DeadlineContext(t))
	testutil.Receive(t, mailbox.attempts, "mailbox retry without another nudge")
	cancel()
	testutil.Receive(t, done, "automation loop stopped")
}

func (f *webhookMailboxFixture) ClaimMailboxEvents(context.Context, uint32) ([]*v1.SealedAutomationEvent, error) {
	if f.event == nil {
		return nil, nil
	}
	return []*v1.SealedAutomationEvent{f.event}, nil
}

func (f *webhookMailboxFixture) AckMailboxEvents(context.Context, []string) error {
	f.checkAck()
	if f.failAck {
		return errors.New("the ACK reply was lost")
	}
	f.event = nil
	return nil
}

func TestAutomationWebhookCommitsBeforeAckAndDeduplicatesRedelivery(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Deploy", Instruction: "Inspect the event.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "X-Signature"}},
		}},
	})
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)
	secret := []byte("test-webhook-signing-secret")
	require.NoError(t, f.svc.Queries.UpsertAutomationWebhookSecret(t.Context(), db.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "external", SecretBytes: secret,
	}))
	raw := []byte("{\"fixture\":\"payload\"}")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(raw)
	data, err := seal.SealAutomationWebhookEvent(keys, f.svc.WorkerID, "automation", "external", seal.AutomationWebhookEvent{
		RawBody: raw, SignatureHeaderValue: "sha256=" + hex.EncodeToString(mac.Sum(nil)),
	})
	require.NoError(t, err)
	mailbox := &webhookMailboxFixture{
		event: &v1.SealedAutomationEvent{Id: "event-1", AutomationId: "automation", EventId: "external", SealedPayload: data,
			ExpiresAt: timestamppb.New(f.clock.Now().Add(seal.AutomationMailboxTTL))},
		failAck: true,
	}
	mailbox.checkAck = func() {
		t.Helper()
		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, webhookStarted, rows[0].Status)
		assert.Empty(t, rows[0].DeliveryKey, "this sender supplies no delivery ID")
		run, err := f.svc.Queries.GetAutomationRun(t.Context(), rows[0].RunID)
		require.NoError(t, err)
		assert.Equal(t, string(raw), run.CauseText)
	}
	f.svc.ConfigureAutomationWebhooks(mailbox, keypair)
	f.exec(t, `CREATE TRIGGER reject_delivery BEFORE INSERT ON automation_webhook_deliveries BEGIN SELECT RAISE(ABORT, 'delivery write failed'); END`)
	_, err = f.engine().drainWebhookMailboxBatch()
	require.ErrorContains(t, err, "delivery write failed")
	var receipts, runs int
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM automation_mailbox_receipts").Scan(&receipts))
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM automation_runs").Scan(&runs))
	require.Zero(t, receipts, "the receipt rolls back with the delivery")
	require.Zero(t, runs, "the run intent rolls back with the delivery")
	f.exec(t, "DROP TRIGGER reject_delivery")
	_, err = f.engine().drainWebhookMailboxBatch()
	require.ErrorContains(t, err, "ACK reply was lost")
	mailbox.failAck = false
	_, err = f.engine().drainWebhookMailboxBatch()
	require.NoError(t, err)
	require.Nil(t, mailbox.event)
}

func TestAutomationWebhookRejectsForgedSignatureBeforeCondition(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Deploy", Instruction: "Inspect the event.", Launch: &v1.AgentLaunch{Scratch: true},
		OnlyIf: &v1.AutomationCondition{Command: "check-deploy"},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "X-Signature"}},
		}},
	})
	require.NoError(t, f.svc.Queries.UpsertAutomationWebhookSecret(t.Context(), db.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "external", SecretBytes: []byte("test-webhook-signing-secret"),
	}))
	err := f.engine().processWebhook(webhookDelivery{
		automationID: "automation", eventID: "external", mailboxID: "event-2", mode: mailboxMode,
		expiresAt: f.clock.Now().Add(seal.AutomationMailboxTTL),
		event:     seal.AutomationWebhookEvent{RawBody: []byte("forged"), SignatureHeaderValue: "sha256=0000"},
	})
	require.NoError(t, err)
	rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, webhookBadSignature, rows[0].Status)
	assert.Empty(t, rows[0].RunID)
}
