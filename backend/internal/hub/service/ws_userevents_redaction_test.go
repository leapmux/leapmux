package service_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/metrics"
	"github.com/leapmux/leapmux/internal/sendq"
	utiltest "github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestUserEventsHandler_LogsBootstrapFailureWithoutDisclosingItsCause(t *testing.T) {
	// The default logger and the metric are process-global.
	logs := utiltest.CaptureDefaultLogger(t)
	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "bootstrap-failure")
	bearer := newDelegationBearer(t, st, user.ID)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, service.NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)

	const marker = "injected worker snapshot backend detail"
	var calls atomic.Int32
	handler := service.NewUserEventsHandler(
		st, hubtestutil.TestSecretHasher(), broadcaster, engine, bearer.sessionCache, nil, insecureCookies, sendq.NewMaxBytesPoolForTest(),
	).WithTokenValidator(bearer.tv).WithWorkerSnapshotter(func(_ context.Context, _ userid.UserID) ([]*leapmuxv1.Worker, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("list workers: " + marker)
		}
		return nil, nil
	})

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	before := testutil.ToFloat64(metrics.UserEventsSubscribeTotal.WithLabelValues("initial", "error"))
	ctx, cancel := context.WithCancel(utiltest.WallClockContext(t))
	defer cancel()

	// First connection: bootstrap fails internally, logs full cause, and closes
	// with a redacted reason.
	conn1, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{HTTPHeader: bearer.authHeader()})
	require.NoError(t, err)
	_, err = channelwire.ReadFramedBytes(ctx, conn1)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusTryAgainLater, websocket.CloseStatus(err))
	assert.NotContains(t, err.Error(), marker)
	assert.NotContains(t, err.Error(), "list workers")
	assert.Contains(t, logs.String(), marker)
	assert.Contains(t, logs.String(), "level=ERROR")
	assert.Contains(t, logs.String(), user.ID)
	assert.Equal(t, before+1, testutil.ToFloat64(metrics.UserEventsSubscribeTotal.WithLabelValues("initial", "error")))

	// Second connection: succeeds and delivers UserSyncBootstrap.
	conn2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{HTTPHeader: bearer.authHeader()})
	require.NoError(t, err)
	defer func() { _ = conn2.Close(websocket.StatusNormalClosure, "") }()
	payload, err := channelwire.ReadFramedBytes(ctx, conn2)
	require.NoError(t, err)
	var event leapmuxv1.WatchUserEvent
	require.NoError(t, proto.Unmarshal(payload, &event))
	require.NotNil(t, event.GetBootstrap())
	assert.Equal(t, int32(2), calls.Load())
}
