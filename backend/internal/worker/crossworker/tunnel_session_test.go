package crossworker

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestOpenTunnelSession_RejectsEmptyTarget(t *testing.T) {
	dp := &stubDelegationProvider{bearer: "x"}
	c := New(context.Background(), testEndpoint(t), nil, dp)
	t.Cleanup(c.Close)

	session, err := c.OpenTunnelSession(context.Background(), "", userid.MustNew("user-1"))
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Contains(t, err.Error(), "target_worker_id required")
	assert.Zero(t, dp.calls, "a refused open must not mint a delegation token")
}

func TestOpenTunnelSession_RequiresUserID(t *testing.T) {
	dp := &stubDelegationProvider{bearer: "x"}
	c := New(context.Background(), testEndpoint(t), nil, dp)
	t.Cleanup(c.Close)

	session, err := c.OpenTunnelSession(context.Background(), "worker-B", userid.UserID{})
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Contains(t, err.Error(), "user_id required")
	assert.Zero(t, dp.calls)
}

func TestOpenTunnelSession_PropagatesDelegationError(t *testing.T) {
	c := New(context.Background(), testEndpoint(t), nil, &stubDelegationProvider{err: errors.New("mint denied")})
	t.Cleanup(c.Close)

	session, err := c.OpenTunnelSession(context.Background(), "worker-B", userid.MustNew("user-1"))
	require.Error(t, err)
	assert.Nil(t, session)
	assert.Contains(t, err.Error(), "mint denied")
}

func TestOpenTunnelSession_RefusesAClosedClient(t *testing.T) {
	dp := &stubDelegationProvider{bearer: "x"}
	c := New(context.Background(), testEndpoint(t), nil, dp)
	c.Close()

	session, err := c.OpenTunnelSession(context.Background(), "worker-B", userid.MustNew("user-1"))
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, session)
	assert.Zero(t, dp.calls)
}

// pairedChannelService answers GetWorkerHandshakeParams only after two calls
// arrived, and then refuses both.
type pairedChannelService struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	calls  atomic.Int32
	paired chan struct{}
}

func (f *pairedChannelService) GetWorkerHandshakeParams(
	ctx context.Context,
	_ *leapmuxv1.GetWorkerHandshakeParamsRequest,
) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	if f.calls.Add(1) == 2 {
		close(f.paired)
	}
	select {
	case <-f.paired:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return nil, connect.NewError(connect.CodeNotFound, "sibling worker is not registered")
}

// Two sessions to one target must open two channels. The pooled path joins two
// concurrent opens for one target into one: with it, the second call would
// never reach the hub, the hub would never answer the first, and this test
// would end at its deadline.
func TestOpenTunnelSession_DoesNotShareAnOpen(t *testing.T) {
	fake := &pairedChannelService{paired: make(chan struct{})}
	mux := http.NewServeMux()
	server := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(server, fake)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)

	c := New(context.Background(), testEndpointFor(t, srv.URL), nil, &fixedBearer{bearer: "delegation-bearer"})
	t.Cleanup(c.Close)

	ctx := testutil.DeadlineContext(t)
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := c.OpenTunnelSession(ctx, "worker-B", userid.MustNew("user-1"))
			errs <- err
		}()
	}
	for range 2 {
		err := <-errs
		require.Error(t, err)
		assert.Contains(t, err.Error(), "sibling worker is not registered",
			"each open must reach the hub by itself and return the hub's refusal")
	}
	assert.Equal(t, int32(2), fake.calls.Load())
}

// fixedBearer is a delegation provider for two goroutines. It keeps no call
// count, which stubDelegationProvider writes without a lock.
type fixedBearer struct {
	bearer string
}

func (s *fixedBearer) GetBearer(context.Context, userid.UserID) (string, error) {
	return s.bearer, nil
}
