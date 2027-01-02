package workermgr

import (
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestMessagingListenerLease(t *testing.T) {
	t.Parallel()
	const owner, channel = "owner", "channel"
	clock := quartz.NewMock(t)
	mgr := New(DenyAllReach())
	mgr.EnableMessagingListeners(clock)
	type worker struct {
		conn       *Conn
		pump       *SendPump
		membership *v1.MessagingListenerAssignment
	}
	register := func(id, account string) *worker {
		w := new(worker)
		w.conn, w.pump = newOwnedTestConn(t, id, account, func(msg *v1.ConnectResponse) error {
			if assignment := msg.GetMessagingListenerAssignment(); assignment != nil {
				w.membership = assignment
			}
			return nil
		}, nil)
		_, err := mgr.Register(w.conn)
		require.NoError(t, err)
		require.NoError(t, w.pump.Drain())
		return w
	}
	one := register("a", owner)
	two := register("b", owner)
	other := register("a-other", "other")
	require.NoError(t, one.pump.Drain())
	require.Equal(t, []string{"a", "b"}, one.membership.GetOnlineWorkerIds())
	require.Equal(t, "a", two.membership.GetActiveWorkerId())
	require.Equal(t, one.membership.GetGeneration(), two.membership.GetGeneration())
	require.NotEqual(t, one.membership.GetConnectionId(), two.membership.GetConnectionId())
	renew := func(w *worker, account, workerID, lease string, revision uint64) (MessagingLease, error) {
		return mgr.RenewMessagingLease(account, workerID, channel, w.membership.GetConnectionId(), lease, revision, w.membership.GetGeneration())
	}
	_, err := renew(two, owner, "b", "", 1)
	require.ErrorIs(t, err, ErrMessagingLeaseUnavailable)
	clock.Advance(MessagingLeaseDuration).MustWait(t.Context())
	first, err := renew(two, owner, "b", "", 1)
	require.NoError(t, err) // b can be the preferred Worker.
	media, _ := newOwnedTestConn(t, "b", owner, nil, nil)
	replaced, err := mgr.AttachMediaConn("b", two.conn.ConnID(), media)
	require.NoError(t, err)
	require.Nil(t, replaced)
	checkMembership := func() {
		t.Helper()
		for _, sibling := range []*worker{one, two} {
			require.NoError(t, sibling.pump.Drain())
			require.Equal(t, first.Generation, sibling.membership.GetGeneration())
			require.Equal(t, []string{"a", "b"}, sibling.membership.GetOnlineWorkerIds())
		}
		renewed, err := renew(two, owner, "b", first.LeaseID, 1)
		require.NoError(t, err)
		require.Equal(t, first.LeaseID, renewed.LeaseID)
	}
	checkMembership()
	require.True(t, mgr.DetachMediaConn("b", two.conn.ConnID(), media))
	checkMembership()
	_, err = renew(one, owner, "a", "", 1)
	require.ErrorIs(t, err, ErrMessagingLeaseUnavailable)
	_, err = renew(two, owner, "b", first.LeaseID, 2)
	require.ErrorIs(t, err, ErrMessagingLeaseUnavailable)
	_, err = renew(other, "other", "a-other", "", 1)
	require.NoError(t, err)
	mgr.ReleaseMessagingLease(owner, "a", channel, one.membership.GetConnectionId(), first.LeaseID)
	_, active := mgr.MessagingLease(owner, channel)
	require.True(t, active)
	require.True(t, mgr.Unregister("b", two.conn))
	require.NoError(t, one.pump.Drain())
	_, active = mgr.MessagingLease(owner, channel)
	require.False(t, active)
	clock.Advance(MessagingLeaseDuration - time.Millisecond).MustWait(t.Context())
	_, err = renew(one, owner, "a", "", 2)
	require.ErrorIs(t, err, ErrMessagingLeaseUnavailable)
	clock.Advance(time.Millisecond).MustWait(t.Context())
	second, err := renew(one, owner, "a", "", 2)
	require.NoError(t, err)
	require.NotEqual(t, first.LeaseID, second.LeaseID)
	mgr.ReleaseMessagingLease(owner, "a", channel, one.membership.GetConnectionId(), second.LeaseID)
	_, active = mgr.MessagingLease(owner, channel)
	require.False(t, active)
}

func TestMessagingLeaseSurvivesSiblingMembershipChurn(t *testing.T) {
	t.Parallel()
	const owner, channel = "owner", "channel"
	clock := quartz.NewMock(t)
	mgr := New(DenyAllReach())
	mgr.EnableMessagingListeners(clock)

	type worker struct {
		conn       *Conn
		pump       *SendPump
		membership *v1.MessagingListenerAssignment
	}
	register := func(id string) *worker {
		w := new(worker)
		w.conn, w.pump = newOwnedTestConn(t, id, owner, func(msg *v1.ConnectResponse) error {
			if assignment := msg.GetMessagingListenerAssignment(); assignment != nil {
				w.membership = assignment
			}
			return nil
		}, nil)
		_, err := mgr.Register(w.conn)
		require.NoError(t, err)
		require.NoError(t, w.pump.Drain())
		return w
	}

	w1 := register("a")
	clock.Advance(MessagingLeaseDuration).MustWait(t.Context())
	lease, err := mgr.RenewMessagingLease(owner, "a", channel, w1.membership.GetConnectionId(), "", 1, w1.membership.GetGeneration())
	require.NoError(t, err)
	require.True(t, mgr.HasActiveMessagingLease(owner, "a"))
	require.False(t, mgr.HasActiveMessagingLease(owner, "b"))

	// Another sibling Worker joins, bumping membership generation.
	w2 := register("b")
	require.NoError(t, w1.pump.Drain())
	require.Greater(t, w1.membership.GetGeneration(), lease.Generation)

	// Surviving listener's lease must remain active and renewable across sibling churn.
	activeLease, ok := mgr.MessagingLease(owner, channel)
	require.True(t, ok)
	require.Equal(t, lease.LeaseID, activeLease.LeaseID)
	require.True(t, mgr.HasActiveMessagingLease(owner, "a"))

	renewed, err := mgr.RenewMessagingLease(owner, "a", channel, w1.membership.GetConnectionId(), lease.LeaseID, 1, w1.membership.GetGeneration())
	require.NoError(t, err)
	require.Equal(t, lease.LeaseID, renewed.LeaseID)

	// Sibling leaves -> surviving listener still keeps its lease.
	require.True(t, mgr.Unregister("b", w2.conn))
	require.NoError(t, w1.pump.Drain())
	activeLease, ok = mgr.MessagingLease(owner, channel)
	require.True(t, ok)
	require.Equal(t, lease.LeaseID, activeLease.LeaseID)
}
