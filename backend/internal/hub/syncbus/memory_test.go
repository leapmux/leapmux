package syncbus

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestMemoryBroadcasterCoalescesBursts(t *testing.T) {
	t.Parallel()

	b := NewMemoryBroadcaster()
	defer b.Close()

	u1 := userid.MustNew("user-1")
	ch, unsub := b.Subscribe(t.Context(), u1, false)
	defer unsub()

	for i := uint64(1); i <= 1000; i++ {
		var domains DomainMask
		switch i % 3 {
		case 0:
			domains = DomainWorkspaces
		case 1:
			domains = DomainSections
		case 2:
			domains = DomainUserSettings
		}
		b.Publish(u1, Notification{
			Rev:     i,
			Domains: domains,
		})
	}
	b.Publish(u1, Notification{
		Rev:     500,
		Domains: DomainLayout,
	})
	b.PublishPresence(u1, PresenceNotification{
		ActiveClientID:     "client-old",
		Seq:                1,
		UpdatedAtUnixMilli: 100,
	})
	b.PublishPresence(u1, PresenceNotification{
		ActiveClientID:     "client-new",
		Seq:                2,
		UpdatedAtUnixMilli: 100,
	})

	note, ok := <-ch
	require.True(t, ok)
	assert.Equal(t, uint64(1000), note.Rev)
	assert.Equal(t, DomainWorkspaces|DomainSections|DomainUserSettings|DomainLayout, note.Domains)
	require.NotNil(t, note.Presence)
	assert.Equal(t, "client-new", note.Presence.ActiveClientID)
	assert.Equal(t, uint64(2), note.Presence.Seq)
	assert.Equal(t, int64(100), note.Presence.UpdatedAtUnixMilli)

	// Channel must be empty now because all 1003 publications coalesced into one.
	select {
	case extra := <-ch:
		t.Fatalf("unexpected second notification after coalesced burst: %+v", extra)
	default:
	}
}

func TestMemoryBroadcasterAudienceAndCleanup(t *testing.T) {
	t.Parallel()

	b := NewMemoryBroadcaster()

	adminID := userid.MustNew("admin-1")
	userID := userid.MustNew("user-2")

	adminCh, adminUnsub := b.Subscribe(t.Context(), adminID, true)
	userCh, userUnsub := b.Subscribe(t.Context(), userID, false)

	// PublishAdmins reaches only admin subscribers.
	b.PublishAdmins(Notification{AccountDomains: AccountDomainAdminSettings})
	adminNote, ok := <-adminCh
	require.True(t, ok)
	assert.Equal(t, AccountDomainAdminSettings, adminNote.AccountDomains)
	select {
	case extra := <-userCh:
		t.Fatalf("non-admin received admin notification: %+v", extra)
	default:
	}

	// PublishAll reaches every connected subscriber.
	b.PublishAll(Notification{AccountDomains: AccountDomainApps})
	adminAll, ok := <-adminCh
	require.True(t, ok)
	assert.Equal(t, AccountDomainApps, adminAll.AccountDomains)
	userAll, ok := <-userCh
	require.True(t, ok)
	assert.Equal(t, AccountDomainApps, userAll.AccountDomains)

	// Cross-user isolation: Publish(userID) must not reach adminID.
	b.Publish(userID, Notification{Rev: 7, Domains: DomainWorkers})
	userWorkers, ok := <-userCh
	require.True(t, ok)
	assert.Equal(t, DomainWorkers, userWorkers.Domains)
	select {
	case extra := <-adminCh:
		t.Fatalf("admin received other user's notification: %+v", extra)
	default:
	}

	// Unsubscribe cleans up empty user and admin maps cleanly.
	userUnsub()
	_, ok = <-userCh
	assert.False(t, ok, "unsubscribed channel must close")
	userUnsub() // idempotent

	b.mu.RLock()
	_, hasUser := b.users[userID.String()]
	assert.False(t, hasUser, "empty user map entry must be deleted on unsubscribe")
	assert.Len(t, b.all, 1)
	b.mu.RUnlock()

	// Close closes remaining channels with zero spurious frames.
	b.Close()
	_, ok = <-adminCh
	assert.False(t, ok, "Close must close channel without emitting any spurious frame")
	adminUnsub() // idempotent after Close
	b.Close()    // idempotent

	// Subsequent Subscribe returns an already-closed channel.
	afterCh, afterUnsub := b.Subscribe(t.Context(), adminID, true)
	defer afterUnsub()
	_, ok = <-afterCh
	assert.False(t, ok, "Subscribe after Close must return a closed channel")
}

func TestMemoryBroadcasterConcurrentRaceAndContextCancel(t *testing.T) {
	t.Parallel()

	b := NewMemoryBroadcaster()
	defer b.Close()

	u := userid.MustNew("race-user")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch, _ := b.Subscribe(ctx, u, true)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for i := uint64(1); i <= 200; i++ {
				b.Publish(u, Notification{
					Rev:     i,
					Domains: DomainLayout,
				})
				b.PublishPresence(u, PresenceNotification{
					ActiveClientID:     "c",
					Seq:                i,
					UpdatedAtUnixMilli: int64(i),
				})
			}
		})
	}

	// Coalescing keeps at most one pending signal, so a fixed receive count
	// deadlocks once publishers finish with fewer deliveries than that count.
	// Cancel is what closes the channel. Stop on the earlier of three live
	// signals (cancel still races in-flight publishes) or publisher completion,
	// then drain until that cancellation is observed.
	publishersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(publishersDone)
	}()

	const wantLiveSignals = 3
	observed := 0
	publishersFinished := false
	for observed < wantLiveSignals && !publishersFinished {
		select {
		case _, ok := <-ch:
			if !ok {
				t.Fatal("subscriber channel closed before cancel")
			}
			observed++
		case <-publishersDone:
			publishersFinished = true
		}
	}
	cancel()
	for range ch {
		observed++
	}
	wg.Wait()
	require.Positive(t, observed)

	b.mu.RLock()
	assert.Empty(t, b.users)
	assert.Empty(t, b.admins)
	assert.Empty(t, b.all)
	b.mu.RUnlock()
}

func TestMergeDevtoolsDismissals(t *testing.T) {
	t.Parallel()
	note := Notification{AccountDomains: AccountDomainProfile}
	dismiss := func(sender string) {
		note.Merge(Notification{AccountDomains: AccountDomainDevtoolsInvitationDismissed, DevtoolsInvitationSender: sender})
	}
	dismiss("a")
	dismiss("a")
	note.Merge(Notification{Domains: DomainWorkers})
	assert.Equal(t, "a", note.DevtoolsInvitationSender)
	dismiss("b")
	dismiss("a")
	assert.Empty(t, note.DevtoolsInvitationSender)
	assert.Equal(t, AccountDomainProfile|AccountDomainDevtoolsInvitationDismissed, note.AccountDomains)
	assert.Equal(t, DomainWorkers, note.Domains)
}
