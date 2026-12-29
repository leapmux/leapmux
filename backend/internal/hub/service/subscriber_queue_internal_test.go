package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/sendq"
)

func TestDropLabelVocabularyIsStable(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "frames", dropBoundFrames.Label())
	assert.Equal(t, "bytes", dropBoundBytes.Label())
	assert.Equal(t, "capacity", dropBoundCapacity.Label())

	assert.Equal(t, "unknown", dropBound(99).Label())
}

func evt(id string) *marshaledUserEvent {
	return newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{
		Event: &leapmuxv1.WatchUserEvent_Delta{
			Delta: &leapmuxv1.UserSyncDelta{
				AckedClientSeqs: map[string]uint64{id: 1},
			},
		},
	})
}

func frameOfSize(t *testing.T, n int) *marshaledUserEvent {
	t.Helper()
	e := evt(strings.Repeat("x", n))
	require.GreaterOrEqual(t, e.Size(), int64(n), "the padding must survive into the marshaled frame")
	return e
}

func newTestPool(t *testing.T, capacity, floor int64) *sendq.Pool {
	t.Helper()
	p := sendq.NewPool(sendq.PoolConfig{Capacity: capacity, MinFloor: floor, MaxFloor: floor})
	t.Cleanup(func() {
		assert.Zero(t, p.Used(), "every charged byte must return to the pool")
		assert.Zero(t, p.Members(), "every queue must leave the pool")
	})
	return p
}

func roomyPool(t *testing.T) *sendq.Pool {
	t.Helper()
	return newTestPool(t, 64<<20, sendq.DefaultMinFloor)
}

func newTestQueue(t *testing.T, pool *sendq.Pool) *subscriberQueue {
	t.Helper()
	q := newSubscriberQueue(pool, func(error) {
		t.Error("unexpected eviction")
	})
	t.Cleanup(q.Close)
	return q
}

func next(t *testing.T, q *subscriberQueue) *marshaledUserEvent {
	t.Helper()
	got, ok := q.Next(context.Background())
	require.True(t, ok, "a frame was expected")
	return got
}

func originID(e *marshaledUserEvent) string {
	raw, err := e.Bytes()
	if err != nil {
		return ""
	}
	var decoded leapmuxv1.WatchUserEvent
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		return ""
	}
	for k := range decoded.GetDelta().GetAckedClientSeqs() {
		return k
	}
	return ""
}

func TestSubscriberQueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("admits and releases bootstrap frame cleanly", func(t *testing.T) {
		t.Parallel()
		pool := roomyPool(t)
		q := newTestQueue(t, pool)
		b := frameOfSize(t, 4096)

		require.Equal(t, bootstrapAdmitted, q.AdmitBootstrap(b))
		assert.Equal(t, b.Size(), pool.Used())
		assert.Equal(t, bootstrapNotAdmissible, q.AdmitBootstrap(b), "second bootstrap must be refused while active")

		q.BootstrapSent()
		assert.Zero(t, pool.Used(), "BootstrapSent must refund the bootstrap charge")
	})

	t.Run("rejects unfittable and pool-full bootstrap frames", func(t *testing.T) {
		t.Parallel()
		pool := newTestPool(t, 1024, 1024)
		q := newTestQueue(t, pool)

		assert.Equal(t, bootstrapUnfittable, q.AdmitBootstrap(frameOfSize(t, 2048)))
		assert.Zero(t, pool.Used())

		pool2 := newTestPool(t, 4096, 2048)
		holder := newTestQueue(t, pool2)
		require.Equal(t, bootstrapAdmitted, holder.AdmitBootstrap(frameOfSize(t, 1500)))

		q2 := newTestQueue(t, pool2)
		assert.Equal(t, bootstrapPoolFull, q2.AdmitBootstrap(frameOfSize(t, 1500)))
	})

	t.Run("streams live frames in FIFO order and refunds on Next", func(t *testing.T) {
		t.Parallel()
		pool := roomyPool(t)
		q := newTestQueue(t, pool)

		require.NoError(t, q.Send(ctx, evt("a")))
		require.NoError(t, q.Send(ctx, evt("b")))
		assert.Positive(t, pool.Used())

		assert.Equal(t, "a", originID(next(t, q)))
		assert.Equal(t, "b", originID(next(t, q)))
		assert.Zero(t, pool.Used())
	})

	t.Run("reports errSubscriberSlow when live frame cap overflows", func(t *testing.T) {
		t.Parallel()
		q := newTestQueue(t, roomyPool(t))
		for i := range liveQueueDepth {
			require.NoError(t, q.Send(ctx, evt("x")), "frame %d fits within liveQueueDepth", i)
		}
		err := q.Send(ctx, evt("overflow"))
		require.ErrorIs(t, err, errSubscriberSlow)
		var refusal queueRefusal
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, dropBoundFrames, refusal.bound)
	})

	t.Run("reports errQueueClosed after Close and drains charges", func(t *testing.T) {
		t.Parallel()
		pool := roomyPool(t)
		q := newSubscriberQueue(pool, func(error) {})
		require.NoError(t, q.Send(ctx, frameOfSize(t, 2048)))
		assert.Positive(t, pool.Used())

		q.Close()
		assert.Zero(t, pool.Used(), "Close must refund queued frames")
		assert.ErrorIs(t, q.Send(ctx, evt("after")), errQueueClosed)
		assert.Equal(t, bootstrapNotAdmissible, q.AdmitBootstrap(evt("after")))
	})

	t.Run("Next unblocks when context cancels without leaking charge", func(t *testing.T) {
		t.Parallel()
		q := newTestQueue(t, roomyPool(t))
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		got, ok := q.Next(cctx)
		assert.False(t, ok)
		assert.Nil(t, got)
	})

	t.Run("marshal drops proto graph and Send coalesces superseded full-domain deltas", func(t *testing.T) {
		t.Parallel()
		pool := roomyPool(t)
		q := newTestQueue(t, pool)

		older := newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{
			Event: &leapmuxv1.WatchUserEvent_Delta{
				Delta: &leapmuxv1.UserSyncDelta{
					Rev:    1,
					Layout: &leapmuxv1.LayoutStateSnapshot{UserId: "u1", Rev: 1},
				},
			},
		})
		newer := newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{
			Event: &leapmuxv1.WatchUserEvent_Delta{
				Delta: &leapmuxv1.UserSyncDelta{
					Rev:        2,
					Layout:     &leapmuxv1.LayoutStateSnapshot{UserId: "u1", Rev: 2},
					Workspaces: &leapmuxv1.WorkspacesDelta{},
				},
			},
		})
		disjoint := newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{
			Event: &leapmuxv1.WatchUserEvent_Delta{
				Delta: &leapmuxv1.UserSyncDelta{
					Rev:          3,
					UserSettings: &leapmuxv1.UserSettingsDelta{},
				},
			},
		})

		require.NoError(t, q.Send(ctx, older))
		assert.Nil(t, older.event, "marshal must release proto graph immediately")
		require.NoError(t, q.Send(ctx, newer))
		require.NoError(t, q.Send(ctx, disjoint))

		// older (Layout) was superseded by newer (Layout|Workspaces), while disjoint (UserSettings) stays.
		first := next(t, q)
		second := next(t, q)
		var d1, d2 leapmuxv1.WatchUserEvent
		b1, err := first.Bytes()
		require.NoError(t, err)
		require.NoError(t, proto.Unmarshal(b1, &d1))
		b2, err := second.Bytes()
		require.NoError(t, err)
		require.NoError(t, proto.Unmarshal(b2, &d2))
		assert.Equal(t, uint64(2), d1.GetDelta().GetRev())
		assert.Equal(t, uint64(3), d2.GetDelta().GetRev())
		assert.Zero(t, pool.Used())
	})
}

func TestSubscriberQueue_RefusalStatesItsLimit(t *testing.T) {
	t.Parallel()
	pool := newTestPool(t, 1024, 1024)
	q := newTestQueue(t, pool)

	err := q.Send(context.Background(), frameOfSize(t, 2048))
	require.Error(t, err)
	var refusal queueRefusal
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, dropBoundCapacity, refusal.bound)
	assert.ErrorContains(t, err, "limit=capacity")
}

func TestSubscriberQueueLayoutSync(t *testing.T) {
	t.Parallel()
	q := newTestQueue(t, roomyPool(t))
	for _, v := range []struct{ id, base string }{{"A", ""}, {"B", "A"}, {"C", ""}} {
		d := &leapmuxv1.UserSyncDelta{LayoutSync: &leapmuxv1.LayoutSync{SnapshotId: v.id, BaseId: v.base}, UserSettings: &leapmuxv1.UserSettingsDelta{}, AckedClientSeqs: map[string]uint64{v.id: 1}}
		require.NoError(t, q.Send(t.Context(), newMarshaledUserEvent(&leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{Delta: d}})))
	}
	require.Len(t, q.pending, 3)
	for _, want := range []string{"A", "B", "C"} {
		assert.Equal(t, want, originID(next(t, q)))
	}
}
