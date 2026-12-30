package service_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/hub/workermgr/workermgrtest"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func openOwnedMessagingConn(
	t *testing.T,
	mgr *workermgr.Manager,
	ownerID string,
	workerID string,
) (func() *leapmuxv1.MessagingListenerAssignment, func()) {
	t.Helper()
	var mu sync.Mutex
	var latest *leapmuxv1.MessagingListenerAssignment

	ctx, cancel := context.WithCancel(t.Context())
	conn, pump := workermgr.NewConn(ctx, cancel, workermgr.ConnConfig{
		WorkerID: workerID,
		Owner:    ownerID,
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(_ context.Context, msg *leapmuxv1.ConnectResponse) error {
			if assignment := msg.GetMessagingListenerAssignment(); assignment != nil {
				mu.Lock()
				latest = assignment
				mu.Unlock()
			}
			return nil
		},
		OnChannelShed: func(string) {},
		Hello:         workermgrtest.TestHello(),
	})
	t.Cleanup(conn.Fence)
	go func() {
		for {
			select {
			case <-pump.Ready():
				_ = pump.Drain()
			case <-conn.Done():
				return
			}
		}
	}()
	_, err := mgr.Register(conn)
	require.NoError(t, err)
	return func() *leapmuxv1.MessagingListenerAssignment {
			mu.Lock()
			defer mu.Unlock()
			return latest
		}, func() {
			mgr.Unregister(workerID, conn)
			conn.Fence()
		}
}

func commitMessagingChannelRevision(t *testing.T, w *accountWorker, objectID string, revision uint64, deleted bool) {
	t.Helper()
	sealed, _, err := seal.SealChange("user", "change", []byte("messaging-channel"))
	require.NoError(t, err)
	req := &leapmuxv1.CommitAccountChangeRequest{
		ChangeId: id.Generate(),
		Held:     w.position(),
		Sealed:   sealed,
		Objects: []*leapmuxv1.AccountChangeObject{
			{ObjectId: objectID, Revision: revision, Deleted: deleted},
		},
	}
	snapshot, err := w.env.store.Workers().InventorySnapshot(t.Context(), userid.MustNew(w.env.adminID(t)))
	require.NoError(t, err)
	for _, workerID := range snapshot.WorkerIDs {
		req.Keys = append(req.Keys, &leapmuxv1.WrappedAccountKey{WorkerId: workerID, WrappedKey: wrappedChangeKey(t, workerID)})
	}
	resp, err := w.env.connectorClient.CommitAccountChange(w.ctx(t), req)
	require.NoError(t, err)
	require.NotNil(t, resp.GetCommitted())
	w.read(t)
}

func TestWorkerMessagingListener_ExclusiveLeaseAndConfigFencing(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	clock := quartz.NewMock(t)
	env.wMgr.EnableMessagingListeners(clock)

	ownerID := env.adminID(t)
	workerA := newAccountWorker(t, env)
	workerB := newAccountWorker(t, env)

	getAssignA, closeA := openOwnedMessagingConn(t, env.wMgr, ownerID, workerA.id)
	defer closeA()
	getAssignB, closeB := openOwnedMessagingConn(t, env.wMgr, ownerID, workerB.id)
	defer closeB()

	require.Eventually(t, func() bool {
		a, b := getAssignA(), getAssignB()
		return a != nil && b != nil && len(a.GetOnlineWorkerIds()) == 2 && a.GetGeneration() == b.GetGeneration()
	}, 5*time.Second, time.Millisecond)

	const channelID = "chan-ops"
	const objectID = seal.MessagingChannelObjectPrefix + channelID
	commitMessagingChannelRevision(t, workerA, objectID, 1, false)

	// Invalid channel ID is refused with CodeInvalidArgument.
	_, err := env.connectorClient.RenewMessagingListener(workerA.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            "../bad",
		ConnectionId:         getAssignA().GetConnectionId(),
		ConfigRevision:       1,
		MembershipGeneration: getAssignA().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Hub restart cooldown refuses lease acquisition until one full lease interval elapses.
	_, err = env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		ConfigRevision:       1,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	clock.Advance(workermgr.MessagingLeaseDuration).MustWait(t.Context())

	// workerB (preferred Worker) acquires the exclusive lease for revision 1.
	grant1, err := env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		ConfigRevision:       1,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, grant1.GetLeaseId())
	assert.Equal(t, uint32(workermgr.MessagingLeaseDuration.Milliseconds()), grant1.GetLeaseMilliseconds())

	// workerA cannot take authority while workerB holds the active lease.
	_, err = env.connectorClient.RenewMessagingListener(workerA.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignA().GetConnectionId(),
		ConfigRevision:       1,
		MembershipGeneration: getAssignA().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	// GetMessagingListener returns workerB's active lease for both Workers.
	seen, err := env.connectorClient.GetMessagingListener(workerA.ctx(t), &leapmuxv1.GetMessagingListenerRequest{ChannelId: channelID})
	require.NoError(t, err)
	assert.Equal(t, workerB.id, seen.GetWorkerId())
	assert.Equal(t, grant1.GetLeaseId(), seen.GetLeaseId())
	assert.Equal(t, uint64(1), seen.GetConfigRevision())

	// Updating the channel config to revision 2 immediately invalidates GetMessagingListener
	// and refuses stale revision-1 renewals.
	commitMessagingChannelRevision(t, workerA, objectID, 2, false)

	staleLookup, err := env.connectorClient.GetMessagingListener(workerA.ctx(t), &leapmuxv1.GetMessagingListenerRequest{ChannelId: channelID})
	require.NoError(t, err)
	assert.Empty(t, staleLookup.GetLeaseId())

	_, err = env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		LeaseId:              grant1.GetLeaseId(),
		ConfigRevision:       1,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// Even at revision 2, workerA still cannot steal authority while workerB has not released or expired.
	_, err = env.connectorClient.RenewMessagingListener(workerA.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignA().GetConnectionId(),
		ConfigRevision:       2,
		MembershipGeneration: getAssignA().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	// Once workerB releases the lease, workerA acquires exclusive authority at revision 2.
	_, err = env.connectorClient.ReleaseMessagingListener(workerB.ctx(t), &leapmuxv1.ReleaseMessagingListenerRequest{
		ChannelId:    channelID,
		ConnectionId: getAssignB().GetConnectionId(),
		LeaseId:      grant1.GetLeaseId(),
	})
	require.NoError(t, err)

	grant2, err := env.connectorClient.RenewMessagingListener(workerA.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignA().GetConnectionId(),
		ConfigRevision:       2,
		MembershipGeneration: getAssignA().GetGeneration(),
	})
	require.NoError(t, err)
	require.NotEmpty(t, grant2.GetLeaseId())
	assert.NotEqual(t, grant1.GetLeaseId(), grant2.GetLeaseId())

	// If workerA stalls/disconnects without explicit release, workerB must still wait for lease expiry.
	closeA()
	require.Eventually(t, func() bool {
		b := getAssignB()
		return b != nil && len(b.GetOnlineWorkerIds()) == 1
	}, 5*time.Second, time.Millisecond)

	clock.Advance(workermgr.MessagingLeaseDuration - time.Millisecond).MustWait(t.Context())
	_, err = env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		ConfigRevision:       2,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

	clock.Advance(time.Millisecond).MustWait(t.Context())
	grant3, err := env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		ConfigRevision:       2,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.NoError(t, err)
	assert.NotEqual(t, grant2.GetLeaseId(), grant3.GetLeaseId())

	// Deleting the channel in AccountStore immediately refuses lookup and renewals.
	workerB.read(t)
	commitMessagingChannelRevision(t, workerB, objectID, 3, true)

	deletedLookup, err := env.connectorClient.GetMessagingListener(workerB.ctx(t), &leapmuxv1.GetMessagingListenerRequest{ChannelId: channelID})
	require.NoError(t, err)
	assert.Empty(t, deletedLookup.GetLeaseId())

	_, err = env.connectorClient.RenewMessagingListener(workerB.ctx(t), &leapmuxv1.RenewMessagingListenerRequest{
		ChannelId:            channelID,
		ConnectionId:         getAssignB().GetConnectionId(),
		LeaseId:              grant3.GetLeaseId(),
		ConfigRevision:       3,
		MembershipGeneration: getAssignB().GetGeneration(),
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
}
