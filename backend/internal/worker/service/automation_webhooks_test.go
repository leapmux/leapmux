package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

type webhookMailboxFixture struct {
	mu       sync.Mutex
	events   []*v1.SealedAutomationEvent
	failErr  error
	failAck  bool
	checkAck func([]string)
	acked    [][]string
	onClaim  func()
}

func (f *webhookMailboxFixture) ClaimMailboxEvents(context.Context, uint32) ([]*v1.SealedAutomationEvent, error) {
	f.mu.Lock()
	hook := f.onClaim
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		return nil, f.failErr
	}
	if len(f.events) == 0 {
		return nil, nil
	}
	out := make([]*v1.SealedAutomationEvent, len(f.events))
	copy(out, f.events)
	return out, nil
}

func (f *webhookMailboxFixture) AckMailboxEvents(_ context.Context, ids []string) error {
	f.mu.Lock()
	check := f.checkAck
	failAck := f.failAck
	f.mu.Unlock()
	if check != nil {
		check(ids)
	}
	if failAck {
		return errors.New("the ACK reply was lost")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]string(nil), ids...)
	f.acked = append(f.acked, cp)
	ackedSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		ackedSet[id] = struct{}{}
	}
	remaining := f.events[:0]
	for _, ev := range f.events {
		if _, ok := ackedSet[ev.GetId()]; !ok {
			remaining = append(remaining, ev)
		}
	}
	f.events = remaining
	return nil
}

func (f *webhookMailboxFixture) remainingCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

func (f *webhookMailboxFixture) ackedBatches() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.acked))
	copy(out, f.acked)
	return out
}

func signWebhookBody(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func sealTestWebhookEvent(t *testing.T, keys *v1.WorkerPublicKeys, workerID, automationID, eventID, mailboxID string, expiresAt time.Time, ev seal.AutomationWebhookEvent) *v1.SealedAutomationEvent {
	t.Helper()
	data, err := seal.SealAutomationWebhookEvent(keys, workerID, automationID, eventID, ev)
	require.NoError(t, err)
	return &v1.SealedAutomationEvent{
		Id:            mailboxID,
		AutomationId:  automationID,
		EventId:       eventID,
		SealedPayload: data,
		ExpiresAt:     timestamppb.New(expiresAt),
	}
}

func releaseOpenWebhookRuns(t *testing.T, f *eventsFixture) {
	t.Helper()
	now := f.clock.Now().UTC().Format(time.RFC3339Nano)
	f.exec(t, `UPDATE automation_runs SET status = 3, ended_at = ?, released_at = ? WHERE released_at IS NULL`, now, now)
}

func TestAutomationWebhookRetriesWhenNoScheduledEventCanWakeTheLoop(t *testing.T) {
	t.Parallel()
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)

	newWebhookOnlyFixture := func(t *testing.T) (*eventsFixture, *v1.SealedAutomationEvent) {
		t.Helper()
		f := newEventsFixture(t, &v1.AutomationSpec{
			Name: "Deploy", Instruction: "Inspect the event.", Launch: &v1.AgentLaunch{Scratch: true},
			Events: []*v1.AutomationEvent{{
				EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode}},
			}},
		})
		ev := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "external", "retry-row-1", f.clock.Now().Add(seal.AutomationMailboxTTL), seal.AutomationWebhookEvent{
			RawBody: []byte(`{"retry":"ok"}`),
		})
		return f, ev
	}

	t.Run("claim error drains without a second nudge", func(t *testing.T) {
		t.Parallel()
		f, ev := newWebhookOnlyFixture(t)
		claimed := make(chan int, 4)
		acked := make(chan struct{}, 1)
		var attempt int
		mailbox := &webhookMailboxFixture{
			events:  []*v1.SealedAutomationEvent{ev},
			failErr: errors.New("the mailbox read failed"),
		}
		mailbox.onClaim = func() {
			mailbox.mu.Lock()
			attempt++
			n := attempt
			mailbox.mu.Unlock()
			claimed <- n
		}
		mailbox.checkAck = func([]string) { acked <- struct{}{} }
		f.svc.ConfigureAutomationWebhooks(mailbox, keypair)

		trap := f.clock.Trap().NewTimer(automationTimerTag)
		closeTrap := sync.OnceFunc(trap.Close)
		defer closeTrap()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := f.svc.StartAutomationLoop(ctx)

		f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
		assert.Equal(t, 1, testutil.Receive(t, claimed, "initial failing claim"))
		timer := trap.MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, webhookRetryDelay, timer.Duration)
		timer.MustRelease(testutil.DeadlineContext(t))
		closeTrap()

		// Clear the claim failure and advance the clock without sending any new nudge.
		mailbox.mu.Lock()
		mailbox.failErr = nil
		mailbox.mu.Unlock()
		f.clock.Advance(webhookRetryDelay).MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, 2, testutil.Receive(t, claimed, "retried claim without new nudge"))
		testutil.Receive(t, acked, "event acked after retry")

		cancel()
		testutil.Receive(t, done, "automation loop stopped")
		f.quiet(t)
		assert.Zero(t, mailbox.remainingCount())
		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, webhookStarted, rows[0].Status)
	})

	t.Run("commit error drains without a second nudge", func(t *testing.T) {
		t.Parallel()
		f, ev := newWebhookOnlyFixture(t)
		claimed := make(chan int, 4)
		acked := make(chan struct{}, 1)
		var attempt int
		mailbox := &webhookMailboxFixture{events: []*v1.SealedAutomationEvent{ev}}
		mailbox.onClaim = func() {
			mailbox.mu.Lock()
			attempt++
			n := attempt
			mailbox.mu.Unlock()
			claimed <- n
		}
		mailbox.checkAck = func([]string) { acked <- struct{}{} }
		f.svc.ConfigureAutomationWebhooks(mailbox, keypair)
		f.exec(t, `CREATE TRIGGER reject_delivery BEFORE INSERT ON automation_webhook_deliveries BEGIN SELECT RAISE(ABORT, 'commit failed'); END`)

		trap := f.clock.Trap().NewTimer(automationTimerTag)
		closeTrap := sync.OnceFunc(trap.Close)
		defer closeTrap()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := f.svc.StartAutomationLoop(ctx)

		f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
		assert.Equal(t, 1, testutil.Receive(t, claimed, "initial claim hitting commit error"))
		timer := trap.MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, webhookRetryDelay, timer.Duration)
		timer.MustRelease(testutil.DeadlineContext(t))
		closeTrap()

		// Drop the failing trigger and advance clock without a new nudge.
		f.exec(t, `DROP TRIGGER reject_delivery`)
		f.clock.Advance(webhookRetryDelay).MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, 2, testutil.Receive(t, claimed, "retried claim after commit error"))
		testutil.Receive(t, acked, "event acked after commit recovery")

		cancel()
		testutil.Receive(t, done, "automation loop stopped")
		f.quiet(t)
		assert.Zero(t, mailbox.remainingCount())
		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, webhookStarted, rows[0].Status)
	})

	t.Run("ack error drains without a second nudge and deduplicates redelivery", func(t *testing.T) {
		t.Parallel()
		f, ev := newWebhookOnlyFixture(t)
		claimed := make(chan int, 4)
		ackAttempts := make(chan int, 4)
		var claimCount, ackCount int
		mailbox := &webhookMailboxFixture{events: []*v1.SealedAutomationEvent{ev}, failAck: true}
		mailbox.onClaim = func() {
			mailbox.mu.Lock()
			claimCount++
			n := claimCount
			mailbox.mu.Unlock()
			claimed <- n
		}
		mailbox.checkAck = func([]string) {
			mailbox.mu.Lock()
			ackCount++
			n := ackCount
			mailbox.mu.Unlock()
			ackAttempts <- n
		}
		f.svc.ConfigureAutomationWebhooks(mailbox, keypair)

		trap := f.clock.Trap().NewTimer(automationTimerTag)
		closeTrap := sync.OnceFunc(trap.Close)
		defer closeTrap()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := f.svc.StartAutomationLoop(ctx)

		f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
		assert.Equal(t, 1, testutil.Receive(t, claimed, "initial claim"))
		assert.Equal(t, 1, testutil.Receive(t, ackAttempts, "first failing ack"))
		timer := trap.MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, webhookRetryDelay, timer.Duration)
		timer.MustRelease(testutil.DeadlineContext(t))
		closeTrap()

		// Allow ACK to succeed and advance clock without a new nudge.
		mailbox.mu.Lock()
		mailbox.failAck = false
		mailbox.mu.Unlock()
		f.clock.Advance(webhookRetryDelay).MustWait(testutil.DeadlineContext(t))
		assert.Equal(t, 2, testutil.Receive(t, claimed, "retried claim after ack error"))
		assert.Equal(t, 2, testutil.Receive(t, ackAttempts, "retried ack succeeds"))

		cancel()
		testutil.Receive(t, done, "automation loop stopped")
		f.quiet(t)
		assert.Zero(t, mailbox.remainingCount())
		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
		require.NoError(t, err)
		require.Len(t, rows, 1, "receipt deduplication must prevent a second delivery or run on redelivery")
		assert.Equal(t, webhookStarted, rows[0].Status)
	})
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
	ev := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "external", "event-1", f.clock.Now().Add(seal.AutomationMailboxTTL), seal.AutomationWebhookEvent{
		RawBody: raw, SignatureHeaderValue: signWebhookBody(secret, raw),
	})
	mailbox := &webhookMailboxFixture{
		events:  []*v1.SealedAutomationEvent{ev},
		failAck: true,
	}
	mailbox.checkAck = func([]string) {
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
	require.Zero(t, mailbox.remainingCount())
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
	f.commands.mu.Lock()
	ran := append([]string(nil), f.commands.ran...)
	f.commands.mu.Unlock()
	assert.Empty(t, ran, "only_if condition must not run for a forged signature")
}

func TestAutomationWebhookDeliveryDedupAndHourlyRateLimit(t *testing.T) {
	t.Parallel()
	t.Run("producer delivery_id deduplicates within dedup_window_seconds", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t, &v1.AutomationSpec{
			Name: "Deploy", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
			Events: []*v1.AutomationEvent{{
				EventId: "external",
				Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{
					Mode: mailboxMode, DedupWindowSeconds: 60, MaxRunsPerHour: 10,
				}},
			}},
		})
		deliver := func(mailboxID, deliveryID string) {
			t.Helper()
			require.NoError(t, f.engine().processWebhook(webhookDelivery{
				automationID: "automation", eventID: "external", mailboxID: mailboxID, mode: mailboxMode,
				expiresAt: f.clock.Now().Add(seal.AutomationMailboxTTL),
				event:     seal.AutomationWebhookEvent{RawBody: []byte("body"), DeliveryID: deliveryID},
			}))
			f.quiet(t)
		}

		deliver("mb-1", "gh-delivery-1")
		releaseOpenWebhookRuns(t, f)

		// Same delivery_id within the 60s window is deduplicated even with a new mailbox row ID.
		f.clock.jump(30 * time.Second)
		deliver("mb-2", "gh-delivery-1")

		// A distinct delivery_id within the window starts a run.
		f.clock.jump(time.Second)
		deliver("mb-3", "gh-delivery-2")
		releaseOpenWebhookRuns(t, f)

		// Once past dedup_window_seconds, the earlier delivery_id is accepted again.
		f.clock.jump(30 * time.Second)
		deliver("mb-4", "gh-delivery-1")
		releaseOpenWebhookRuns(t, f)

		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 4)
		// Rows are returned newest first.
		assert.Equal(t, webhookStarted, rows[0].Status)
		assert.NotEmpty(t, rows[0].RunID)
		assert.Equal(t, webhookStarted, rows[1].Status)
		assert.NotEmpty(t, rows[1].RunID)
		assert.Equal(t, webhookDuplicate, rows[2].Status)
		assert.Empty(t, rows[2].RunID)
		assert.Equal(t, webhookStarted, rows[3].Status)
		assert.NotEmpty(t, rows[3].RunID)
	})

	t.Run("max_runs_per_hour caps started runs and recovers after one hour", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t, &v1.AutomationSpec{
			Name: "Deploy", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
			Events: []*v1.AutomationEvent{{
				EventId: "external",
				Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{
					Mode: mailboxMode, MaxRunsPerHour: 2,
				}},
			}},
		})
		deliver := func(mailboxID string) {
			t.Helper()
			require.NoError(t, f.engine().processWebhook(webhookDelivery{
				automationID: "automation", eventID: "external", mailboxID: mailboxID, mode: mailboxMode,
				expiresAt: f.clock.Now().Add(seal.AutomationMailboxTTL),
				event:     seal.AutomationWebhookEvent{RawBody: []byte(mailboxID)},
			}))
			f.quiet(t)
		}

		deliver("mb-1")
		releaseOpenWebhookRuns(t, f)
		f.clock.jump(time.Minute)
		deliver("mb-2")
		releaseOpenWebhookRuns(t, f)
		f.clock.jump(time.Minute)
		deliver("mb-3") // 3rd within the hour -> rate limited

		// After the first run ages out of the 1-hour window, a new delivery starts a run.
		f.clock.jump(time.Hour)
		deliver("mb-4")
		releaseOpenWebhookRuns(t, f)

		rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 10})
		require.NoError(t, err)
		require.Len(t, rows, 4)
		assert.Equal(t, webhookStarted, rows[0].Status)
		assert.NotEmpty(t, rows[0].RunID)
		assert.Equal(t, webhookRateLimited, rows[1].Status)
		assert.Empty(t, rows[1].RunID)
		assert.Equal(t, webhookStarted, rows[2].Status)
		assert.Equal(t, webhookStarted, rows[3].Status)
	})
}

func TestAutomationWebhookPoisonRowDoesNotBlockNextValidEvent(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Deploy", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "X-Signature"}},
		}},
	})
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)
	secret := []byte("poison-test-signing-secret")
	require.NoError(t, f.svc.Queries.UpsertAutomationWebhookSecret(t.Context(), db.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "external", SecretBytes: secret,
	}))
	validBody := []byte(`{"status":"healthy"}`)
	expires := f.clock.Now().Add(seal.AutomationMailboxTTL)
	corruptRow := &v1.SealedAutomationEvent{
		Id: "poison-corrupt", AutomationId: "automation", EventId: "external",
		SealedPayload: []byte("not-a-valid-sealed-envelope"), ExpiresAt: timestamppb.New(expires),
	}
	unknownAutomationRow := &v1.SealedAutomationEvent{
		Id: "poison-unknown", AutomationId: "missing-automation", EventId: "external",
		SealedPayload: []byte("also-corrupt"), ExpiresAt: timestamppb.New(expires),
	}
	validRow := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "external", "valid-after-poison", expires, seal.AutomationWebhookEvent{
		RawBody: validBody, SignatureHeaderValue: signWebhookBody(secret, validBody), DeliveryID: "del-valid",
	})
	mailbox := &webhookMailboxFixture{events: []*v1.SealedAutomationEvent{corruptRow, unknownAutomationRow, validRow}}
	f.svc.ConfigureAutomationWebhooks(mailbox, keypair)

	more, err := f.engine().drainWebhookMailboxBatch()
	require.NoError(t, err)
	assert.False(t, more)
	f.quiet(t)

	assert.Zero(t, mailbox.remainingCount())
	require.Equal(t, [][]string{{"poison-corrupt", "poison-unknown", "valid-after-poison"}}, mailbox.ackedBatches())

	rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	statuses := map[v1.AutomationWebhookDeliveryStatus]db.AutomationWebhookDelivery{}
	for _, row := range rows {
		statuses[row.Status] = row
	}
	require.Contains(t, statuses, webhookInvalid)
	assert.Empty(t, statuses[webhookInvalid].RunID)
	require.Contains(t, statuses, webhookStarted)
	require.NotEmpty(t, statuses[webhookStarted].RunID)
	run, err := f.svc.Queries.GetAutomationRun(t.Context(), statuses[webhookStarted].RunID)
	require.NoError(t, err)
	assert.Equal(t, string(validBody), run.CauseText)
}

func TestAutomationWebhookSecondEventOnSameAutomation(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "MultiWebhook", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{
			{EventId: "event-a", Title: "GitHub", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "X-Hub-Signature-256"}}},
			{EventId: "event-b", Title: "Linear", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "Linear-Signature"}}},
		},
	})
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)
	secretA := []byte("secret-for-first-webhook-event")
	secretB := []byte("secret-for-second-webhook-event")
	require.NoError(t, f.svc.Queries.UpsertAutomationWebhookSecret(t.Context(), db.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "event-a", SecretBytes: secretA,
	}))
	require.NoError(t, f.svc.Queries.UpsertAutomationWebhookSecret(t.Context(), db.UpsertAutomationWebhookSecretParams{
		AutomationID: "automation", EventID: "event-b", SecretBytes: secretB,
	}))

	expires := f.clock.Now().Add(seal.AutomationMailboxTTL)
	bodyA := []byte(`{"event":"a"}`)
	bodyB := []byte(`{"event":"b"}`)
	rowA := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "event-a", "mb-a", expires, seal.AutomationWebhookEvent{
		RawBody: bodyA, SignatureHeaderValue: signWebhookBody(secretA, bodyA),
	})
	rowBWrongSecret := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "event-b", "mb-b-bad", expires, seal.AutomationWebhookEvent{
		RawBody: bodyB, SignatureHeaderValue: signWebhookBody(secretA, bodyB),
	})
	rowB := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "event-b", "mb-b-ok", expires, seal.AutomationWebhookEvent{
		RawBody: bodyB, SignatureHeaderValue: signWebhookBody(secretB, bodyB),
	})

	mailbox := &webhookMailboxFixture{events: []*v1.SealedAutomationEvent{rowA, rowBWrongSecret, rowB}}
	f.svc.ConfigureAutomationWebhooks(mailbox, keypair)
	_, err = f.engine().drainWebhookMailboxBatch()
	require.NoError(t, err)
	f.quiet(t)
	assert.Zero(t, mailbox.remainingCount())

	rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	startedByEvent := map[string]db.AutomationWebhookDelivery{}
	var badSigCount int
	for _, row := range rows {
		switch row.Status {
		case webhookStarted:
			startedByEvent[row.EventID] = row
		case webhookBadSignature:
			assert.Equal(t, "event-b", row.EventID)
			badSigCount++
		default:
			t.Fatalf("unexpected delivery status %v for event %s", row.Status, row.EventID)
		}
	}
	assert.Equal(t, 1, badSigCount, "event-b must reject event-a's secret")
	require.Contains(t, startedByEvent, "event-a")
	require.Contains(t, startedByEvent, "event-b")
	assert.NotEqual(t, startedByEvent["event-a"].RunID, startedByEvent["event-b"].RunID)

	runA, err := f.svc.Queries.GetAutomationRun(t.Context(), startedByEvent["event-a"].RunID)
	require.NoError(t, err)
	assert.Equal(t, string(bodyA), runA.CauseText)
	runB, err := f.svc.Queries.GetAutomationRun(t.Context(), startedByEvent["event-b"].RunID)
	require.NoError(t, err)
	assert.Equal(t, string(bodyB), runB.CauseText)
}

func TestAutomationWebhookNudgeArrivingAsDrainBecomesIdle(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Deploy", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode}},
		}},
	})
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(keypair)
	require.NoError(t, err)
	lateEvent := sealTestWebhookEvent(t, keys, f.svc.WorkerID, "automation", "external", "late-row", f.clock.Now().Add(seal.AutomationMailboxTTL), seal.AutomationWebhookEvent{
		RawBody: []byte(`{"arrived":"during-idle-transition"}`),
	})

	inFirstClaim := make(chan struct{})
	releaseFirstClaim := make(chan struct{})
	acked := make(chan struct{}, 1)
	var claimCalls int
	mailbox := &webhookMailboxFixture{}
	mailbox.onClaim = func() {
		mailbox.mu.Lock()
		claimCalls++
		call := claimCalls
		mailbox.mu.Unlock()
		if call == 1 {
			close(inFirstClaim)
			<-releaseFirstClaim
		}
	}
	mailbox.checkAck = func([]string) { acked <- struct{}{} }
	f.svc.ConfigureAutomationWebhooks(mailbox, keypair)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationLoop(ctx)

	// Trigger an initial drain while the mailbox is empty.
	f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
	testutil.Receive(t, inFirstClaim, "first claim entered")

	// While the first (empty) drain is in flight, deposit a new event and nudge.
	mailbox.mu.Lock()
	mailbox.events = []*v1.SealedAutomationEvent{lateEvent}
	mailbox.mu.Unlock()
	f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
	close(releaseFirstClaim)

	// The latched nudge must trigger a second pass without any further nudge.
	testutil.Receive(t, acked, "late event drained and acked")

	cancel()
	testutil.Receive(t, done, "automation loop stopped")
	f.quiet(t)
	assert.Zero(t, mailbox.remainingCount())
	rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{AutomationID: "automation", Limit: 8})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, webhookStarted, rows[0].Status)
}

func TestAutomationWebhookSecretManagementAndAccessControl(t *testing.T) {
	t.Parallel()
	spec := &v1.AutomationSpec{
		Name: "Secrets", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{
			{EventId: "signed-mailbox", Title: "Signed Mailbox", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode, SignatureHeader: "X-Signature"}}},
			{EventId: "unsigned-mailbox", Title: "Unsigned Mailbox", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode}}},
			{EventId: "doorbell", Title: "Doorbell", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: doorbellMode}}},
		},
	}
	f := newCallsFixture(t, spec)
	owner := userid.MustNew("user-1")
	foreign := userid.MustNew("user-2")
	directOwner := liveDirectAdminCaller(t, owner, authscope.UnscopedGrant())
	foreignDirect := liveDirectAdminCaller(t, foreign, authscope.UnscopedGrant())
	agentCaller := channel.LocalIPCCaller(owner)
	agentCaller.Agents = []channel.CallingAgent{{ID: "agent-1", Provider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}
	relayedOwner := channel.Caller{
		UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginRelay,
		RelayWorkerID: "worker-peer", ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
	endedCtx, endedCancel := context.WithCancel(t.Context())
	endedCancel()
	endedDirect := channel.Caller{
		UserID: owner, Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(endedCtx),
	}

	genReq := &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Generate{Generate: true},
	}

	// Dispatched RPC denies zero, foreign, agent, relayed, and ended-channel callers.
	zeroScoped := channel.Caller{
		Scopes: authscope.UnscopedGrant(), Origin: channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}
	for name, tc := range map[string]struct {
		caller channel.Caller
		want   string
	}{
		"zero caller":          {channel.Caller{}, "automation:write"},
		"zero owner scoped":    {zeroScoped, "worker owner"},
		"foreign direct owner": {foreignDirect, "worker owner"},
		"agent local IPC":      {agentCaller, "Worker owner"},
		"relayed owner":        {relayedOwner, "live direct account"},
		"ended direct channel": {endedDirect, "live direct account"},
	} {
		t.Run(name, func(t *testing.T) {
			_, refused := callRPC[v1.SetAutomationWebhookSecretResponse](t, f, tc.caller, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, genReq)
			requireCallRefused(t, refused, codes.PermissionDenied, tc.want)
		})
	}

	// Registrar gate denies zero caller and zero Worker RegisteredBy().
	_, refusedZero := callRPC[v1.SetAutomationWebhookSecretResponse](t, f, channel.Caller{
		Origin: channel.CallerOriginDirect, ChannelLifetime: channel.NewChannelLifetime(t.Context()),
	}, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, genReq)
	requireCallRefused(t, refusedZero, codes.PermissionDenied, "")

	unownedSvc, unownedDispatcher, _ := setupTestService(t)
	unownedSvc.owner.Store(nil)
	require.True(t, unownedSvc.RegisteredBy().IsZero())
	unownedWriter := newTestWriter()
	dispatchWithCaller(unownedDispatcher, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, genReq, unownedWriter)
	require.Len(t, unownedWriter.rejections(), 1)
	assert.Equal(t, int32(codes.PermissionDenied), unownedWriter.rejections()[0].code)

	// Live direct owner can generate a secret.
	genResp, refused := callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, genReq)
	require.Nil(t, refused)
	assert.True(t, genResp.GetHasSecret())
	require.Len(t, genResp.GetGeneratedSecret(), 64)
	stored, err := f.svc.Queries.GetAutomationWebhookSecret(t.Context(), db.GetAutomationWebhookSecretParams{AutomationID: "automation", EventID: "signed-mailbox"})
	require.NoError(t, err)
	assert.Equal(t, genResp.GetGeneratedSecret(), string(stored))

	// GetAutomation exposes HasSecret=true and never echoes the secret value.
	got := f.gets(t, "automation")
	assert.NotContains(t, got.GetFile(), genResp.GetGeneratedSecret())
	require.True(t, got.GetAutomation().GetEvents()[0].GetWebhook().GetHasSecret())

	// Live direct owner can set an explicit secret.
	const customSecret = "explicit-webhook-signing-secret-012345"
	setResp, refused := callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Secret{Secret: customSecret},
	})
	require.Nil(t, refused)
	assert.True(t, setResp.GetHasSecret())
	assert.Empty(t, setResp.GetGeneratedSecret())
	stored, err = f.svc.Queries.GetAutomationWebhookSecret(t.Context(), db.GetAutomationWebhookSecretParams{AutomationID: "automation", EventID: "signed-mailbox"})
	require.NoError(t, err)
	assert.Equal(t, customSecret, string(stored))

	// Invalid secret length and invalid clear=false are refused with InvalidArgument.
	_, refused = callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Secret{Secret: "too-short"},
	})
	requireCallRefused(t, refused, codes.InvalidArgument, "16 to 4096 bytes")
	_, refused = callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Clear{Clear: false},
	})
	requireCallRefused(t, refused, codes.InvalidArgument, "choose a webhook secret operation")

	// Doorbell and unsigned Mailbox events refuse secret configuration with FailedPrecondition.
	for _, eventID := range []string{"doorbell", "unsigned-mailbox"} {
		_, refused = callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
			AutomationId: "automation", EventId: eventID,
			Operation: &v1.SetAutomationWebhookSecretRequest_Generate{Generate: true},
		})
		requireCallRefused(t, refused, codes.FailedPrecondition, "does not verify mailbox signatures")
	}

	// Live direct owner can clear the secret.
	clearResp, refused := callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Clear{Clear: true},
	})
	require.Nil(t, refused)
	assert.False(t, clearResp.GetHasSecret())
	_, err = f.svc.Queries.GetAutomationWebhookSecret(t.Context(), db.GetAutomationWebhookSecretParams{AutomationID: "automation", EventID: "signed-mailbox"})
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Setting a secret and then changing the event away from signed Mailbox clears the stored secret.
	_, refused = callRPC[v1.SetAutomationWebhookSecretResponse](t, f, directOwner, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, &v1.SetAutomationWebhookSecretRequest{
		AutomationId: "automation", EventId: "signed-mailbox",
		Operation: &v1.SetAutomationWebhookSecretRequest_Secret{Secret: customSecret},
	})
	require.Nil(t, refused)
	f.save(t, func(s *v1.AutomationSpec) {
		s.Events[0].GetWebhook().SignatureHeader = ""
	})
	_, err = f.svc.Queries.GetAutomationWebhookSecret(t.Context(), db.GetAutomationWebhookSecretParams{AutomationID: "automation", EventID: "signed-mailbox"})
	require.ErrorIs(t, err, sql.ErrNoRows, "changing away from signed Mailbox must clear the stored secret")
}

func TestAutomationWebhooksConfigureConcurrentWithNudgeAndDrain(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Concurrent", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: mailboxMode}},
		}},
	})
	keypair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	mailbox := &webhookMailboxFixture{}
	f.svc.ConfigureAutomationWebhooks(mailbox, keypair)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			f.svc.ConfigureAutomationWebhooks(mailbox, keypair)
		}
	}()
	for range 50 {
		f.svc.NoteAutomationNudge(&v1.AutomationNudge{MailboxPending: true})
		_, _ = f.engine().drainWebhookMailboxBatch()
	}
	<-done
}

func TestWebhookConditionFailureRecordsStateNoticeAndPrunesOldDeliveries(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, &v1.AutomationSpec{
		Name: "Guarded", Instruction: "Inspect.", Launch: &v1.AgentLaunch{Scratch: true},
		OnlyIf: &v1.AutomationCondition{Command: "exit 2"},
		Events: []*v1.AutomationEvent{{
			EventId: "external", Kind: &v1.AutomationEvent_Webhook{Webhook: &v1.AutomationWebhook{Mode: doorbellMode}},
		}},
	})
	f.commands.mu.Lock()
	f.commands.ask = func(context.Context) (*v1.AutomationCommandOutcome, error) {
		exitCode := int32(2)
		return &v1.AutomationCommandOutcome{
			Answer: answerOfNobody, ExitCode: &exitCode, Output: "script exploded",
		}, nil
	}
	f.commands.mu.Unlock()
	rec := startPrivateEventRecorder(t, f.svc, automationsDomain)

	require.NoError(t, f.engine().processWebhook(webhookDelivery{
		automationID: "automation", eventID: "external", mode: doorbellMode,
	}))
	f.quiet(t)

	row, err := f.svc.Queries.GetAutomation(t.Context(), "automation")
	require.NoError(t, err)
	assert.True(t, row.ConditionFailingSince.Valid, "failed webhook only_if must record ConditionFailingSince")
	assert.NotEmpty(t, row.ConditionFailure)
	assert.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			if n := evt.GetCommand().GetAutomationNotice(); n != nil && n.GetKind() == v1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond)

	// Old webhook deliveries beyond listedLineAge are pruned by shortenLists.
	f.clock.jump(listedLineAge + time.Hour)
	require.NoError(t, f.engine().shortenLists(t.Context()))
	rows, err := f.svc.Queries.ListAutomationWebhookDeliveries(t.Context(), db.ListAutomationWebhookDeliveriesParams{
		AutomationID: "automation", Limit: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, rows, "shortenLists must prune expired webhook deliveries")
}
