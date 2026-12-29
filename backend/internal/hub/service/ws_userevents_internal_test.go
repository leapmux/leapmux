package service

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/sendq"
	utiltest "github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// The log line of a dropped connection states the limit that refused the update.
// "frames" means a slow client, and "bytes" means that the shared memory is full.
func TestEnqueueUserEvent_LogsTheLimitThatRefusedTheUpdate(t *testing.T) {
	// Not parallel: the default logger is process-global.
	const frameBytes = 1500
	for _, tc := range []struct {
		limit string
		pool  func(t *testing.T) *sendq.Pool
	}{
		{"frames", roomyPool},
		{"bytes", func(t *testing.T) *sendq.Pool {
			pool := newTestPool(t, 4096, 2048)
			other := newTestQueue(t, pool)
			require.NoError(t, other.Send(t.Context(), frameOfSize(t, frameBytes)))
			return pool
		}},
		{"capacity", func(t *testing.T) *sendq.Pool { return newTestPool(t, 1024, 1024) }},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			queue := newTestQueue(t, tc.pool(t))
			logs := utiltest.CaptureDefaultLogger(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			conn := &userEventsConn{ctx: ctx, cancel: cancel}
			update := &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
				Delta: &leapmuxv1.UserSyncDelta{AckedClientSeqs: map[string]uint64{strings.Repeat("x", frameBytes): 1}},
			}}

			var err error
			for i := 0; err == nil && i <= liveQueueDepth; i++ {
				err = (&UserEventsHandler{}).enqueueUserEvent(conn, &auth.UserInfo{ID: userid.MustNew("user-1")}, queue, update)
			}

			require.ErrorIs(t, err, errSubscriberSlow)
			require.ErrorIs(t, ctx.Err(), context.Canceled, "the refusal must drop the connection")
			assert.Contains(t, logs.String(), "subscriber buffer full, dropping connection")
			assert.Contains(t, logs.String(), "limit="+tc.limit)
		})
	}
}

func TestEnqueueUserEvent_EnforcesFramedMessageLimit(t *testing.T) {
	t.Parallel()
	padding := strings.Repeat("x", contracts.MaxMessageSize)
	update := func(padding string) *leapmuxv1.WatchUserEvent {
		return &leapmuxv1.WatchUserEvent{Event: &leapmuxv1.WatchUserEvent_Delta{
			Delta: &leapmuxv1.UserSyncDelta{AckedClientSeqs: map[string]uint64{padding: 1}},
		}}
	}
	overhead := proto.Size(update(padding)) - len(padding)
	for _, tc := range []struct {
		name   string
		excess int
	}{
		{"exact limit", 0},
		{"one byte over", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			queue := newTestQueue(t, roomyPool(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			conn := &userEventsConn{ctx: ctx, cancel: cancel}
			message := update(padding[:contracts.MaxMessageSize-contracts.LengthPrefixBytes-overhead+tc.excess])
			require.Equal(t, contracts.MaxMessageSize+tc.excess, proto.Size(message)+contracts.LengthPrefixBytes)
			err := (&UserEventsHandler{}).enqueueUserEvent(conn, &auth.UserInfo{ID: userid.MustNew("user-1")}, queue, message)
			if tc.excess == 0 {
				require.NoError(t, err)
				assert.NoError(t, ctx.Err())
			} else {
				require.ErrorContains(t, err, "live delta exceeds max message size")
				assert.ErrorIs(t, ctx.Err(), context.Canceled)
			}
		})
	}
}

func TestParseUserEventsRequest(t *testing.T) {
	t.Parallel()

	parse := func(t *testing.T, query string) (userEventsRequest, error) {
		t.Helper()
		return parseUserEventsRequest(httptest.NewRequest("GET", "/ws/userevents?"+query, nil))
	}

	t.Run("a bare connect narrows nothing and defaults to state and workers", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "")
		require.NoError(t, err)
		assert.True(t, req.wantState)
		assert.True(t, req.wantWorkers)
		assert.False(t, req.explicitTopics)
		assert.False(t, req.wantLayoutJournal)
		assert.Empty(t, req.workspaceIDs)
		assert.Nil(t, req.requested)
		assert.Empty(t, req.clientID)
	})

	t.Run("a narrowed connect carries workspace_ids in both shapes", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "workspace_ids=ws1,%20ws2%20,,ws3")
		require.NoError(t, err)
		assert.Equal(t, []string{"ws1", "ws2", "ws3"}, req.workspaceIDs)
		assert.Equal(t, map[string]bool{"ws1": true, "ws2": true, "ws3": true}, req.requested)
	})

	t.Run("layout sync requires one valid value and state", func(t *testing.T) {
		t.Parallel()
		for _, q := range []string{"layout_sync=", "layout_sync=bad", "layout_sync=full&layout_sync=full", "topics=workers&layout_sync=full"} {
			_, err := parse(t, q)
			assert.Error(t, err, q)
		}
	})
	t.Run("malformed raw query parameters are refused", func(t *testing.T) {
		t.Parallel()
		for _, q := range []string{
			"layout_sync=%ZZ",
			"layout_sync=full&layout_sync=%",
			"topics=state&layout_sync=full;bad",
			"workspace_ids=%ZZ&layout_sync=full",
		} {
			_, err := parse(t, q)
			assert.Error(t, err, q)
		}
	})

	t.Run("valid client_id is parsed", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "client_id=tab-instance-42")
		require.NoError(t, err)
		assert.Equal(t, "tab-instance-42", req.clientID)
	})

	t.Run("invalid client_id values are refused", func(t *testing.T) {
		t.Parallel()
		for _, q := range []string{
			"client_id=bad:colon",
			"client_id=bad%00nul",
			"client_id=%FF%FE",
			"client_id=" + strings.Repeat("a", channelwire.MaxUserEventsClientIDBytes+1),
		} {
			_, err := parse(t, q)
			assert.Error(t, err, "expected error for %q", q)
		}
	})

	t.Run("topics=workers sets lightweight worker mode", func(t *testing.T) {
		t.Parallel()
		req, err := parse(t, "topics=workers")
		require.NoError(t, err)
		assert.False(t, req.wantState)
		assert.True(t, req.wantWorkers)
		assert.False(t, req.wantLayoutJournal)
	})

	t.Run("layout_workspace_id without layout_journal topic is refused", func(t *testing.T) {
		t.Parallel()
		_, err := parse(t, "topics=workers&layout_workspace_id=ws1")
		require.Error(t, err)
	})
}
