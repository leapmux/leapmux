package storetest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func (s *Suite) testMailboxes(t *testing.T) {
	st := s.NewStore(t)
	user := SeedUser(t, st, "mailbox-owner")
	owner := userid.MustNew(user.ID)
	worker := SeedWorker(t, st, user.ID)
	otherWorker := SeedWorker(t, st, user.ID)
	otherOwner := userid.MustNew(SeedUser(t, st, "other-mailbox-owner").ID)
	now := time.Now().UTC().Truncate(time.Millisecond)
	payload, err := seal.SealAutomationWebhookEvent(worker.PublicKeys.Proto(), worker.ID, "automation", "event", seal.AutomationWebhookEvent{})
	require.NoError(t, err)
	deposit := func(eventID string, created time.Time) error {
		return store.DepositAutomationEvent(t.Context(), st, store.SealedAutomationEvent{
			ID: eventID, Owner: owner, WorkerID: worker.ID, AutomationID: "automation", EventID: "event", Payload: payload, CreatedAt: created,
		})
	}
	expiredID := id.Generate()
	require.NoError(t, deposit(expiredID, now.Add(-seal.AutomationMailboxTTL)))
	firstID, secondID := id.Generate(), id.Generate()
	require.NoError(t, deposit(secondID, now.Add(-time.Minute)))
	require.NoError(t, deposit(firstID, now.Add(-time.Hour)))

	mailbox := st.AutomationMailbox()
	events, err := mailbox.Claim(t.Context(), owner, worker.ID, now, 1)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, firstID, events[0].ID)
	assert.Equal(t, payload, events[0].Payload)
	count, err := mailbox.Ack(t.Context(), owner, otherWorker.ID, []string{firstID})
	require.NoError(t, err)
	assert.Zero(t, count)
	count, err = mailbox.Ack(t.Context(), otherOwner, worker.ID, []string{firstID})
	require.NoError(t, err)
	assert.Zero(t, count)
	count, err = mailbox.Ack(t.Context(), owner, worker.ID, []string{firstID})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	count, err = mailbox.DeleteExpired(t.Context(), now, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
	events, err = mailbox.Claim(t.Context(), owner, worker.ID, now, seal.AutomationMailboxBatch)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, secondID, events[0].ID)
	assert.Equal(t, now.Add(-time.Minute).Add(seal.AutomationMailboxTTL), events[0].ExpiresAt)
	for i := 1; i < seal.AutomationMailboxMaxEvents; i++ {
		require.NoError(t, deposit(id.Generate(), now))
	}
	require.ErrorIs(t, deposit(id.Generate(), now), store.ErrAutomationMailboxFull)

	large, err := seal.SealAutomationWebhookEvent(otherWorker.PublicKeys.Proto(), otherWorker.ID, "automation", "event", seal.AutomationWebhookEvent{
		RawBody: make([]byte, seal.AutomationWebhookMaxBody),
	})
	require.NoError(t, err)
	limit := seal.AutomationMailboxMaxBytes / len(large)
	require.Less(t, limit, seal.AutomationMailboxMaxEvents)
	depositLarge := func() error {
		return store.DepositAutomationEvent(t.Context(), st, store.SealedAutomationEvent{
			ID: id.Generate(), Owner: owner, WorkerID: otherWorker.ID, AutomationID: "automation", EventID: "event", Payload: large, CreatedAt: now,
		})
	}
	for range limit - 1 {
		require.NoError(t, depositLarge())
	}
	// Only one of two concurrent deposits fits in the remaining byte quota.
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- depositLarge() }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, store.ErrAutomationMailboxFull)
}
